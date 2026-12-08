package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/grove"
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
	graphMode := ""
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
		case "--tree":
			graphMode = "tree"
		case "--why":
			graphMode = "why"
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
	if graphMode != "" {
		return depsGraph(dir, graphMode, opts.Package, format)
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
	ctx := context.Background()
	if rc := depsIndexReady(ctx, root); rc != 0 {
		return rc
	}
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
	ctx := context.Background()
	if rc := depsIndexReady(ctx, root); rc != 0 {
		return rc
	}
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

// depsIndexReady checks that root has an index to answer from. deps is a
// read: it answers from the index as last written and never indexes, so
// it runs no build tool (Maven, Gradle, npm) and goes to no network.
func depsIndexReady(ctx context.Context, root string) int {
	if _, err := os.Stat(filepath.Join(root, ".grove", "grove.db")); err != nil {
		fmt.Fprintf(os.Stderr, "deps: no index in %s; run `prism index` there first (deps reads the index and does not build one)\n", root)
		return exitUsage
	}
	if _, err := grove.ReadIndexState(ctx, root); err != nil {
		fmt.Fprintln(os.Stderr, "deps: the index could not be read:", err)
		return exitInternal
	}
	return 0
}

// depsGraph answers `prism deps --tree [package]` and `--why <package>`:
// which package depends on which, read from the lockfiles, the Go module
// cache and the Java resolution the index recorded.
func depsGraph(dir, mode, pkg string, format outputFormat) int {
	if mode == "why" && pkg == "" {
		return usageError(fmt.Errorf("deps: --why needs a package (prism deps --why <package>)"))
	}
	root, _ := cliRoot(dir)
	if rc := depsIndexReady(context.Background(), root); rc != 0 {
		return rc
	}
	var rep core.DepGraphReport
	if mode == "why" {
		rep = core.DependencyWhy(root, pkg)
	} else {
		rep = core.DependencyTree(root, pkg)
	}
	if format != formatText {
		printJSON(rep)
		return 0
	}
	if mode == "why" {
		fmt.Print(core.FormatDependencyWhy(rep))
	} else {
		fmt.Print(core.FormatDependencyTree(rep))
	}
	return 0
}
