package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/provasign/prism/v2/internal/core"
)

// cmdDeps lists the dependencies a repository uses, at the version each
// build unit resolves, with the reference sites attributed to each.
func cmdDeps(args []string) int {
	dir, dirSet := ".", false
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
		case "--unused":
			opts.Unused = true
		case "--all":
			opts.All = true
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
