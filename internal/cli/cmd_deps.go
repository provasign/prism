package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/linkserver"
)

// cmdDeps lists the dependencies a repository uses, at the version each
// build unit resolves, with the reference sites attributed to each.
func cmdDeps(args []string) int {
	dir, dirSet := ".", false
	server := ""
	capabilities, capCategory := false, ""
	format := formatText
	var opts core.DepsOptions
	it := newArgIter("deps", args)
	for it.next() {
		switch it.Flag {
		case "--symbol":
			v, err := it.value()
			if err != nil {
				return usageError(err)
			}
			opts.Symbol = v
		case "--sites":
			opts.Sites = true
		case "--capabilities":
			capabilities = true
		case "--unused":
			opts.Unused = true
		case "--all":
			opts.All = true
		case "--server":
			v, err := it.value()
			if err != nil {
				return usageError(err)
			}
			server = v
		case "--dir":
			v, err := it.value()
			if err != nil {
				return usageError(err)
			}
			dir, dirSet = v, true
		case "--json":
			format = formatJSON
		case "--format":
			f, err := it.format()
			if err != nil {
				return usageError(err)
			}
			format = f
		default:
			return it.unknown()
		}
	}
	if capabilities {
		// "prism deps --capabilities [category] [dir]".
		for _, a := range it.Pos {
			if st, err := os.Stat(a); err == nil && st.IsDir() && !dirSet {
				dir, dirSet = a, true
			} else if capCategory == "" {
				capCategory = a
			} else {
				return usageError(fmt.Errorf("deps --capabilities: one category at a time"))
			}
		}
		return depsCapabilities(dir, capCategory, opts.Sites, format)
	}
	for _, a := range it.Pos {
		// A positional that is a directory is the repository; anything else
		// names the package.
		if st, err := os.Stat(a); err == nil && st.IsDir() && !dirSet {
			dir, dirSet = a, true
			continue
		}
		if opts.Package != "" {
			return usageError(fmt.Errorf("deps: one package at a time (got %q and %q)", opts.Package, a))
		}
		opts.Package = a
	}
	if opts.Sites && opts.Package == "" && opts.Symbol == "" {
		return usageError(fmt.Errorf("deps: --sites needs a package (prism deps <package> --sites) or --symbol"))
	}
	root, _ := cliRoot(dir)
	if server != "" {
		// "--server ." takes the server prism.yaml names.
		if opts.Symbol == "" || opts.Package != "" {
			return usageError(fmt.Errorf("deps: --server answers --symbol only"))
		}
		if server == "." {
			if server = workspaceServerOf(root); server == "" {
				return usageError(fmt.Errorf("deps: no workspace_server in prism.yaml"))
			}
		}
		return depsFromServer(server, opts.Symbol, format)
	}
	_, client, err := newClient(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "deps:", err)
		return exitInternal
	}
	ctx := context.Background()
	if err := client.AutoIndexIfEmpty(ctx); err != nil {
		client.Shutdown()
		fmt.Fprintln(os.Stderr, "deps:", err)
		return exitInternal
	}
	if _, err := client.Index(ctx, root); err != nil {
		fmt.Fprintln(os.Stderr, "deps: index refresh failed, answering from the existing index:", err)
	}
	client.Shutdown()
	rep, err := core.Deps(ctx, root, opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "deps:", err)
		return exitInternal
	}
	if format != formatText {
		printJSON(rep)
		return 0
	}
	fmt.Print(core.FormatDepsText(rep, opts, filepath.Base(root)))
	return 0
}

// workspaceServerOf is the link server prism.yaml names, if any.
func workspaceServerOf(root string) string {
	if cfg, err := config.LoadFromDir(root); err == nil {
		return cfg.WorkspaceServer
	}
	return ""
}

// depsFromServer answers `prism deps --symbol` from a link server: every
// uploaded repository that references the key, with the dependency
// instance each site uses where the repository uploaded format 2.
func depsFromServer(server, key string, format outputFormat) int {
	resp, err := linkserver.AskConsumers(context.Background(), server, linkserver.ConsumersRequest{Keys: []string{key}})
	if err != nil {
		fmt.Fprintln(os.Stderr, "deps:", err)
		return exitInternal
	}
	if format != formatText {
		printJSON(resp)
		return 0
	}
	fmt.Print(core.FormatServerDeps(key, server, resp))
	return 0
}

// depsCapabilities answers `prism deps --capabilities [category]`.
func depsCapabilities(dir, category string, sites bool, format outputFormat) int {
	if category != "" && !containsCapability(category) {
		return usageError(fmt.Errorf("deps --capabilities: unknown category %q (one of %s)", category, strings.Join(core.CapabilityCategories, ", ")))
	}
	root, _ := cliRoot(dir)
	_, client, err := newClient(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "deps:", err)
		return exitInternal
	}
	ctx := context.Background()
	if err := client.AutoIndexIfEmpty(ctx); err != nil {
		client.Shutdown()
		fmt.Fprintln(os.Stderr, "deps:", err)
		return exitInternal
	}
	if _, err := client.Index(ctx, root); err != nil {
		fmt.Fprintln(os.Stderr, "deps: index refresh failed, answering from the existing index:", err)
	}
	client.Shutdown()
	rep, err := core.Capabilities(ctx, root, category, sites)
	if err != nil {
		fmt.Fprintln(os.Stderr, "deps:", err)
		return exitInternal
	}
	if format != formatText {
		printJSON(rep)
		return 0
	}
	fmt.Print(core.FormatCapabilitiesText(rep, filepath.Base(root)))
	return 0
}

func containsCapability(c string) bool {
	for _, x := range core.CapabilityCategories {
		if x == c {
			return true
		}
	}
	return false
}
