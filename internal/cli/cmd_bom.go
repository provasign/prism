package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/version"
	"github.com/provasign/prism/v2/internal/workspace"
)

// bomArgs are the flags prism cbom and prism sbom share.
type bomArgs struct {
	root    string
	format  string // cyclonedx | text | json
	output  string
	noTests bool
	// callers (cbom): mark sites in functions the call graph finds no
	// caller for; it reads the whole graph, seconds on a large repository.
	callers bool
	// fetchLicenses (sbom): look up licenses that are not on this machine.
	fetchLicenses bool
	// resolve (sbom): ask package managers about build files nothing pins.
	resolve bool
	// vulnerabilities (sbom): look up known vulnerabilities at OSV.
	vulnerabilities bool
	// fixtures (sbom): read the build files below test-fixture
	// directories too.
	fixtures bool
	// crypto (sbom): mark the packages the code's cryptography goes
	// through, from the CBOM; it needs the index.
	crypto bool
}

func parseBOMArgs(cmd string, args []string) (bomArgs, int) {
	b := bomArgs{format: "cyclonedx"}
	dir := "."
	it := newArgIter(cmd, args)
	for it.next() {
		switch it.Flag {
		case "--no-tests":
			if cmd != "cbom" {
				return b, it.unknown()
			}
			b.noTests = true
		case "--callers":
			if cmd != "cbom" {
				return b, it.unknown()
			}
			b.callers = true
		case "--fetch-licenses":
			if cmd != "sbom" {
				return b, it.unknown()
			}
			b.fetchLicenses = true
		case "--resolve":
			if cmd != "sbom" {
				return b, it.unknown()
			}
			b.resolve = true
		case "--fixtures":
			if cmd != "sbom" {
				return b, it.unknown()
			}
			b.fixtures = true
		case "--crypto":
			if cmd != "sbom" {
				return b, it.unknown()
			}
			b.crypto = true
		case "--vulnerabilities":
			if cmd != "sbom" {
				return b, it.unknown()
			}
			b.vulnerabilities = true
		case "--format":
			v, err := choiceFlag(cmd, it.args, it.i, "cyclonedx", "text", "json")
			it.i++
			if err != nil {
				return b, usageError(err)
			}
			b.format = v
		case "--json":
			b.format = "json"
		case "--output", "-o":
			v, err := it.value()
			if err != nil {
				return b, usageError(err)
			}
			b.output = v
		case "--dir":
			v, err := it.value()
			if err != nil {
				return b, usageError(err)
			}
			dir = v
		default:
			return b, it.unknown()
		}
	}
	if len(it.Pos) > 1 {
		return b, usageError(fmt.Errorf("%s: one repository at a time", cmd))
	}
	if len(it.Pos) == 1 {
		dir = it.Pos[0]
	}
	b.root, _ = cliRoot(dir)
	return b, 0
}

// writeBOM writes v as indented JSON to the output file, or stdout.
func writeBOM(cmd, output string, v any) int {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, cmd+":", err)
		return exitInternal
	}
	data = append(data, '\n')
	if output == "" {
		_, _ = os.Stdout.Write(data)
		return 0
	}
	if err := os.WriteFile(output, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, cmd+":", err)
		return exitInternal
	}
	return 0
}

func writeBOMText(cmd, output, text string) int {
	if output == "" {
		fmt.Print(text)
		return 0
	}
	if err := os.WriteFile(output, []byte(text), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, cmd+":", err)
		return exitInternal
	}
	return 0
}

// cmdCBOM writes a CycloneDX cryptography bill of materials.
func cmdCBOM(args []string) int {
	b, rc := parseBOMArgs("cbom", args)
	if rc != 0 {
		return rc
	}
	ctx := context.Background()
	if rc := bomIndexReady(ctx, "cbom", b.root); rc != 0 {
		return rc
	}
	rep, err := core.CBOM(ctx, b.root, core.CBOMOptions{NoTests: b.noTests})
	var stale *core.StaleIndexError
	if errors.As(err, &stale) {
		fmt.Fprintln(os.Stderr, "cbom:", err)
		return exitUsage
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "cbom:", err)
		return exitInternal
	}
	if b.callers {
		if _, client, err := newClient(b.root); err == nil {
			cbomCallers(ctx, client, &rep)
			client.Shutdown()
		}
	}
	name := filepath.Base(b.root)
	switch b.format {
	case "text":
		return writeBOMText("cbom", b.output, core.FormatCBOMText(rep, name))
	case "json":
		return writeBOM("cbom", b.output, rep)
	}
	return writeBOM("cbom", b.output, core.CycloneDXCBOM(rep, name, version.Version))
}

// indexAbsent reports whether root is a project with no index. A
// directory that is no project is not "absent": bomIndexReady says what
// is wrong with it.
func indexAbsent(root string) bool {
	if !workspace.LooksLikeProject(root) {
		return false
	}
	_, err := os.Stat(filepath.Join(root, ".grove", "grove.db"))
	return err != nil
}

// bomIndexReady makes sure the repository has an index this build can
// read, as every query command does: a repository never indexed is indexed
// now, and an index an older engine wrote is rebuilt.
func bomIndexReady(ctx context.Context, cmd, root string) int {
	_, client, err := newClient(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, cmd+":", err)
		if strings.HasPrefix(err.Error(), "no project here") {
			return exitUsage
		}
		return exitInternal
	}
	err = client.AutoIndexIfEmpty(ctx)
	client.Shutdown()
	if err != nil {
		fmt.Fprintln(os.Stderr, cmd+":", err)
		return exitInternal
	}
	return 0
}

// sbomCrypto marks the SBOM's packages the code's cryptography goes
// through: the CBOM, computed on the same components.
func sbomCrypto(ctx context.Context, root string, rep *core.SBOMReport) int {
	cb, err := core.CBOM(ctx, root, core.CBOMOptions{SBOM: rep.Components})
	if err != nil {
		fmt.Fprintln(os.Stderr, "sbom --crypto:", err)
		var stale *core.StaleIndexError
		if errors.As(err, &stale) {
			return exitUsage
		}
		return exitInternal
	}
	core.MarkSBOMCrypto(rep, cb)
	return 0
}

// cmdSBOM writes a CycloneDX software bill of materials.
func cmdSBOM(args []string) int {
	b, rc := parseBOMArgs("sbom", args)
	if rc != 0 {
		return rc
	}
	ctx := context.Background()
	// A repository with no index and no Java or Kotlin is read from its
	// build files: building an index first adds nothing to its SBOM.
	var sources map[string][]string
	if indexAbsent(b.root) && !b.crypto { // the CBOM reads the index
		sources, _ = core.SBOMSourcesUnindexed(b.root)
	}
	if sources == nil {
		if rc := bomIndexReady(ctx, "sbom", b.root); rc != 0 {
			return rc
		}
	}
	rep, err := core.SBOM(ctx, b.root, core.SBOMOptions{FetchLicenses: b.fetchLicenses, Resolve: b.resolve, Vulnerabilities: b.vulnerabilities, Fixtures: b.fixtures, Sources: sources})
	if err != nil {
		fmt.Fprintln(os.Stderr, "sbom:", err)
		return exitInternal
	}
	if b.crypto {
		if rc := sbomCrypto(ctx, b.root, &rep); rc != 0 {
			return rc
		}
	}
	name := filepath.Base(b.root)
	rc = 0
	switch b.format {
	case "text":
		rc = writeBOMText("sbom", b.output, core.FormatSBOMText(rep, name))
	case "json":
		rc = writeBOM("sbom", b.output, rep)
	default:
		rc = writeBOM("sbom", b.output, core.CycloneDXSBOM(rep, name, version.Version))
	}
	if note := sbomImpactNote(rep, sources == nil); rc == 0 && note != "" {
		fmt.Fprintln(os.Stderr, note)
	}
	return rc
}

// sbomImpactNote says what the SBOM does not: which of the repository's
// code uses a package. That comes from the code index, which an SBOM
// read from the build files alone never built. It is said when the SBOM
// lists vulnerabilities (the next question is "does my code call it?")
// and when no index exists.
func sbomImpactNote(rep core.SBOMReport, indexed bool) string {
	const how = "`prism deps <package> --sites` lists the code that uses a package, and the Vulnerability view of\n" +
		"       `prism graph` draws the code that calls one of its functions and what reaches that code."
	needs := "Both read the code index."
	if !indexed {
		needs = "Both read the code index, which this repository does not have yet: they build it on first use\n" +
			"       and show their progress, or run `prism index` now."
	}
	if n := len(rep.Vulnerabilities); n > 0 {
		hit := map[string]bool{}
		for _, v := range rep.Vulnerabilities {
			for _, a := range v.Affects {
				hit[a.Ref] = true
			}
		}
		return fmt.Sprintf("prism: %d known vulnerabilities in %d package(s). The SBOM names the packages; it does not say whether\n"+
			"       your code calls the vulnerable part. %s\n       %s", n, len(hit), how, needs)
	}
	if !indexed {
		return "prism: this SBOM was read from the build files; no index was built.\n       " + how + "\n       " + needs
	}
	return ""
}
