package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/graphui"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/httpguard"
	"github.com/provasign/prism/v2/internal/version"
	"github.com/provasign/prism/v2/internal/workspace"
)

// defaultGraphPort is tried first so the page's address is stable across
// runs; when it is taken and --port was not given, the OS picks a free one.
const defaultGraphPort = 8787

// cmdGraph serves the interactive graph explorer on localhost and opens it
// in the browser. It runs until interrupted.
func cmdGraph(args []string) int {
	dir, dirSet := ".", false
	port, portSet := defaultGraphPort, false
	open, tests := true, false
	it := newArgIter("graph", args)
	for it.next() {
		switch it.Flag {
		case "--port":
			p, err := it.positiveInt()
			if err == nil && p > 65535 {
				err = fmt.Errorf("graph: --port must be 1-65535, got %d", p)
			}
			if err != nil {
				return usageError(err)
			}
			port, portSet = p, true
		case "--no-open":
			open = false
		case "--tests":
			tests = true
		default:
			return it.unknown()
		}
	}
	for _, a := range it.Pos {
		if err := positionalDir("graph", &dir, &dirSet, a); err != nil {
			return usageError(err)
		}
	}

	// Run from a subdirectory: serve the whole repository, open on that
	// directory.
	root, sub := cliRoot(dir)
	cfg, client, err := newClientMode(root, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, "graph:", err)
		return 1
	}
	defer client.Shutdown()
	ctx := context.Background()
	snapshot := func(ctx context.Context) ([]grove.SymbolRecord, []grove.Edge, error) {
		return client.SnapshotGraph(ctx)
	}
	var refreshed atomic.Bool
	reindex := func(ctx context.Context) error {
		_, err := client.Index(ctx, root)
		refreshed.Store(err == nil)
		return err
	}
	// Change impact is the same answer `prism change-impact` gives: the
	// MCP tool, run in process.
	handler := core.NewHandler(cfg, root, client)
	impact := func(_ context.Context, query, file string) (map[string]any, error) {
		out, err := handler.Do(core.ChangeImpactRequest{Query: query, File: file})
		if err != nil {
			return nil, err
		}
		b, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("change impact: unexpected answer: %w", err)
		}
		return m, nil
	}
	// The page is served before the index is ready and shows where the
	// index run is: a first index can take minutes.
	srv := graphui.NewPendingServer(root, version.Version, snapshot, reindex, impact)
	srv.SetIndexProgress(client.IndexProgress)
	// Other repositories on the root view: the same cross-repository edges
	// prism map lists, at directory granularity.
	srv.SetCrossRepo(crossRepoOf(handler))
	// Double-clicking another repository starts its own explorer.
	linked := func() []workspace.Root {
		if handler.Workspace == nil {
			return nil
		}
		return handler.Workspace.Roots
	}
	repos := newRepoGraphs(linked)
	defer repos.Close()
	srv.SetOpenRepo(repos.Open)
	srv.SetPackages(packagesOf(root))
	srv.SetBOMs(sbomOf(root), cbomOf(root, client), librarySitesOf(root))
	srv.SetBOMStamp(func() string {
		if !refreshed.Load() {
			return ""
		}
		return core.BOMStamp(root)
	})
	srv.SetAdvisory(advisoryOf(root, linked))

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil && !portSet {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "graph:", err)
		return 1
	}
	token, err := httpguard.NewToken()
	if err != nil {
		fmt.Fprintln(os.Stderr, "graph:", err)
		return 1
	}
	srv.SetToken(token)
	page := graphURL(ln.Addr().(*net.TCPAddr).Port, sub, tests, token)
	return serveGraph(ctx, ln, srv, reindex, root, page, open)
}

// serveGraph serves the page, opens it, and brings the index up to date
// behind it. It returns when interrupted (0), when there is no graph to
// show (1) or when the server stops.
func serveGraph(ctx context.Context, ln net.Listener, srv *graphui.Server, reindex func(context.Context) error, root, page string, open bool) int {
	server := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	fmt.Fprintln(os.Stderr, "open", page, " (Ctrl+C to stop)")
	fmt.Println(page)
	if open {
		if err := openBrowser(page); err != nil {
			fmt.Fprintln(os.Stderr, "graph: could not open a browser:", err)
		}
	}
	ready := make(chan error, 1)
	go func() { ready <- prepareGraph(ctx, srv, reindex, root) }()
	shutdown := func() {
		shut, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(shut)
	}
	for {
		select {
		case <-stop:
			shutdown()
			return 0
		case err := <-ready:
			if err == nil {
				ready = nil // keep serving
				continue
			}
			fmt.Fprintln(os.Stderr, "graph:", err)
			// A page that is watching is told why before the server goes.
			if shown, watching := srv.FailureShown(); watching {
				select {
				case <-shown:
					time.Sleep(200 * time.Millisecond) // let the answer leave
				case <-time.After(3 * time.Second):
				case <-stop:
				}
			}
			shutdown()
			return 1
		case err := <-done:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				fmt.Fprintln(os.Stderr, "graph:", err)
				return 1
			}
			return 0
		}
	}
}

// prepareGraph brings the index up to date with the working tree (a delta
// run; a first run indexes everything) and loads the graph into srv. A
// failed refresh is not fatal: the stored graph is still worth looking
// at. An error is also recorded on srv, for the page.
func prepareGraph(ctx context.Context, srv *graphui.Server, reindex func(context.Context) error, root string) error {
	fmt.Fprintln(os.Stderr, "prism graph: checking the index…")
	if err := reindex(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "graph: warning: index refresh failed, showing the stored graph:", err)
	}
	err := srv.Load(ctx)
	if errors.Is(err, graphui.ErrNoSymbols) {
		err = fmt.Errorf("the index holds no code symbols for %s — run `prism index` and check `prism doctor`", root)
	}
	if err != nil {
		srv.Fail(err.Error())
		return err
	}
	meta := srv.Model().Meta()
	fmt.Fprintf(os.Stderr, "prism graph: %d files, %d symbols, %d dependency edges in %s\n",
		meta.Files, meta.Symbols, meta.Edges, root)
	return nil
}

// graphURL builds the page address. View state lives in the URL fragment,
// which the page reads: s = scope, t = include tests.
func graphURL(port int, sub string, tests bool, token string) string {
	frag := url.Values{}
	if token != "" {
		frag.Set("k", token)
	}
	if sub != "" {
		frag.Set("s", "d:"+sub)
	}
	if tests {
		frag.Set("t", "1")
	}
	u := fmt.Sprintf("http://127.0.0.1:%d/", port)
	if len(frag) > 0 {
		u += "#" + frag.Encode()
	}
	return u
}

func openBrowser(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}

// packagesOf serves the explorer's Libraries view: the dependency graph
// prism deps --tree prints.
func packagesOf(root string) graphui.PackagesFunc {
	return func(context.Context) ([]grove.DependencyGraphEdge, []grove.DependencyGraphGap, error) {
		g := core.DependencyGraph(root)
		return g.Edges, g.Gaps, nil
	}
}

// crossRepoOf serves the root view's other repositories.
func crossRepoOf(handler *core.Handler) graphui.CrossRepoFunc {
	return func(ctx context.Context, tests bool) (map[string]any, error) {
		cr, err := handler.CrossRepoMap(ctx, 0, 8, tests)
		if err != nil || cr == nil {
			return nil, err
		}
		b, err := json.Marshal(cr)
		if err != nil {
			return nil, err
		}
		var m map[string]any
		return m, json.Unmarshal(b, &m)
	}
}
