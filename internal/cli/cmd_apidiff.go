package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/provasign/prism/v2/internal/core"
)

// cmdAPIDiff reports the exported-API difference between a git base and the
// working tree (MKT-07). Exit 1 when the change is breaking, 3
// when part of it could not be compared.
func cmdAPIDiff(args []string) int {
	dir, dirSet := ".", false
	base, jsonOut := "HEAD", false
	var opts core.APIDiffOptions
	it := newArgIter("api-diff", args)
	for it.next() {
		switch it.Flag {
		case "--base":
			v, err := it.value()
			if err != nil {
				return usageError(err)
			}
			base = v
		case "--json":
			jsonOut = true
		case "--include-untracked":
			opts.IncludeUntracked = true
		case "--format":
			f, err := it.format()
			if err != nil {
				return usageError(err)
			}
			jsonOut = f != formatText
		default:
			return it.unknown()
		}
	}
	for _, a := range it.Pos {
		if err := positionalDir("api-diff", &dir, &dirSet, a); err != nil {
			return usageError(err)
		}
	}
	root, _ := cliRoot(dir)
	cfg, client, err := newClient(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "api-diff:", err)
		return exitInternal
	}
	defer client.Shutdown()
	ctx := context.Background()
	if err := client.AutoIndexIfEmpty(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "api-diff:", err)
		return exitInternal
	}
	res, err := core.NewHandler(cfg, root, client).APIDiffWith(ctx, base, opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "api-diff:", err)
		return 2
	}
	if jsonOut {
		printJSON(res)
	} else {
		fmt.Print(core.APIDiffText(res))
	}
	switch res.Verdict {
	case "breaking":
		return exitFinding
	case "unverified":
		return exitDegraded
	}
	return 0
}
