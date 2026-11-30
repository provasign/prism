package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/provasign/prism/v2/internal/version"
)

// cmdExport writes the indexed graph in an interchange format. SCIP is the
// one worth interoperating with (MKT-10): Sourcegraph and Glean read it.
func cmdExport(args []string) int {
	dir, dirSet := ".", false
	format, output := "", "index.scip"
	it := newArgIter("export", args)
	for it.next() {
		switch it.Flag {
		case "--format":
			v, err := it.value()
			if err != nil {
				return usageError(err)
			}
			format = v
		case "--output", "-o":
			v, err := it.value()
			if err != nil {
				return usageError(err)
			}
			output = v
		default:
			return it.unknown()
		}
	}
	for _, a := range it.Pos {
		if err := positionalDir("export", &dir, &dirSet, a); err != nil {
			return usageError(err)
		}
	}
	if format != "scip" {
		return usageError(fmt.Errorf("export: --format scip is required (the only export format)"))
	}
	root, _ := cliRoot(dir)
	_, client, err := newClient(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
		return exitInternal
	}
	defer client.Shutdown()
	ctx := context.Background()
	if err := client.AutoIndexIfEmpty(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
		return exitInternal
	}
	raw, err := client.ExportSCIP(ctx, "prism", version.Version)
	if err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
		return exitInternal
	}
	if err := os.WriteFile(output, raw, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
		return exitInternal
	}
	fmt.Printf("wrote %s (%d bytes, SCIP)\n", output, len(raw))
	return 0
}
