//go:build ignore

// Run explicitly with go run on a directory of previously indexed, pinned
// checkouts. This measures reporting against those indexes, not indexing.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/provasign/prism/v2/internal/core"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	if len(os.Args) != 4 {
		panic("usage: go run replay.go repos.txt checkout-dir new-output-dir")
	}
	check(os.Setenv("PRISM_UNTRUSTED", "1"))
	pins, err := os.ReadFile(os.Args[1])
	check(err)
	check(os.Mkdir(os.Args[3], 0700))
	ctx := context.Background()
	for line := range strings.Lines(string(pins)) {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			panic("invalid pin")
		}
		name := fields[0]
		if filepath.Base(name) != name || !filepath.IsLocal(name) {
			panic(name)
		}
		root, err := filepath.Abs(filepath.Join(os.Args[2], name))
		check(err)
		head, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
		check(err)
		if strings.TrimSpace(string(head)) != fields[2] {
			panic("commit mismatch for " + name)
		}
		save := func(ext string, doc any) {
			b, err := json.Marshal(doc)
			check(err)
			check(os.WriteFile(filepath.Join(os.Args[3], name+ext), b, 0600))
		}
		sb, err := core.SBOM(ctx, root, core.SBOMOptions{})
		check(err)
		cb, err := core.CBOM(ctx, root, core.CBOMOptions{SBOM: sb.Components})
		check(err)
		save(".json", cb)
		save(".cbom.cdx", core.CycloneDXCBOM(cb, name, "replay"))
		save(".sbom.cdx", core.CycloneDXSBOM(sb, name, "replay"))
		core.MarkSBOMCrypto(&sb, cb)
		save(".crypto.cdx", core.CycloneDXSBOM(sb, name, "replay"))
		save(".sbom.json", sb)
		fmt.Println(name, len(sb.Components), len(cb.Sites), cb.Complete)
	}
}
