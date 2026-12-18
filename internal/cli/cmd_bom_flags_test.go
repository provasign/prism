package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/core"
)

func TestCBOMRefreshAndCombinedScope(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(t.TempDir(), "report.json")
	write := func(file, src string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.org/refresh\n\ngo 1.23\n")
	scan := func(want string) {
		t.Helper()
		if rc := cmdCBOM([]string{root, "--json", "-o", out}); rc != 0 {
			t.Fatal(rc)
		}
		raw, err := os.ReadFile(out)
		var cb core.CBOMReport
		if err != nil || json.Unmarshal(raw, &cb) != nil || len(cb.Assets) != 1 || cb.Assets[0].Asset.Name != want || cb.Source == nil || cb.Source.Resolver == "" {
			t.Fatalf("expected %s, got %s, %v", want, raw, err)
		}
	}
	write("main.go", "package main\nimport \"crypto/sha256\"\nfunc main(){_=sha256.Sum256(nil)}\n")
	scan("SHA-256")
	write("main.go", "package main\nimport \"crypto/sha512\"\nfunc main(){_=sha512.Sum512(nil)}\n")
	scan("SHA-512")
	write("main_test.go", "package main\nimport \"crypto/md5\"\nfunc check(){_=md5.Sum(nil)}\n")
	if rc := cmdSBOM([]string{root, "--crypto", "--no-tests", "--json", "-o", out}); rc != 0 {
		t.Fatal(rc)
	}
	raw, err := os.ReadFile(out)
	var sb core.SBOMReport
	if err != nil || json.Unmarshal(raw, &sb) != nil || sb.Crypto == nil || !sb.Crypto.NoTests || sb.Crypto.RuntimeSites != 1 {
		t.Fatalf("unexpected production scope %s, %v", raw, err)
	}
}

// --resolve and --vulnerabilities are prism sbom's, off unless given.
func TestSBOMOptInFlags(t *testing.T) {
	b, rc := parseBOMArgs("sbom", []string{"--dir", t.TempDir()})
	if rc != 0 || b.resolve || b.vulnerabilities || b.fetchLicenses {
		t.Errorf("defaults: rc %d %+v", rc, b)
	}
	b, rc = parseBOMArgs("sbom", []string{"--resolve", "--vulnerabilities", "--dir", t.TempDir()})
	if rc != 0 || !b.resolve || !b.vulnerabilities {
		t.Errorf("given: rc %d %+v", rc, b)
	}
	for _, f := range []string{"--resolve", "--vulnerabilities"} {
		if _, rc := parseBOMArgs("cbom", []string{f}); rc == 0 {
			t.Errorf("prism cbom accepted %s", f)
		}
	}
}

// --crypto is prism sbom's, off unless given.
func TestSBOMCryptoFlag(t *testing.T) {
	if b, rc := parseBOMArgs("sbom", []string{"--dir", t.TempDir()}); rc != 0 || b.crypto {
		t.Errorf("default: rc %d %+v", rc, b)
	}
	if b, rc := parseBOMArgs("sbom", []string{"--crypto", "--dir", t.TempDir()}); rc != 0 || !b.crypto {
		t.Errorf("given: rc %d %+v", rc, b)
	}
	if _, rc := parseBOMArgs("cbom", []string{"--crypto"}); rc == 0 {
		t.Error("prism cbom accepted --crypto")
	}
}

// --fixtures is prism sbom's, off unless given.
func TestSBOMFixturesFlag(t *testing.T) {
	if b, rc := parseBOMArgs("sbom", []string{"--dir", t.TempDir()}); rc != 0 || b.fixtures {
		t.Errorf("default: rc %d %+v", rc, b)
	}
	if b, rc := parseBOMArgs("sbom", []string{"--fixtures", "--dir", t.TempDir()}); rc != 0 || !b.fixtures {
		t.Errorf("given: rc %d %+v", rc, b)
	}
	if _, rc := parseBOMArgs("cbom", []string{"--fixtures"}); rc == 0 {
		t.Error("prism cbom accepted --fixtures")
	}
}

// A repository with no index and no Java or Kotlin gets its SBOM from
// its build files: no index is built for it. --fixtures adds the
// lockfiles below fixture directories, which are named otherwise.
func TestSBOMWithoutIndex(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", `{"name":"app","version":"1.0.0","dependencies":{"left-pad":"1.3.0"}}`)
	write("package-lock.json", `{"name":"app","version":"1.0.0","lockfileVersion":3,"packages":{"":{"name":"app","version":"1.0.0","dependencies":{"left-pad":"1.3.0"}},"node_modules/left-pad":{"version":"1.3.0"}}}`)
	write("src/index.js", "require('left-pad')\n")
	write("fixtures/demo/package.json", `{"name":"demo","version":"1.0.0","dependencies":{"is-odd":"3.0.1"}}`)
	write("fixtures/demo/package-lock.json", `{"name":"demo","version":"1.0.0","lockfileVersion":3,"packages":{"":{"name":"demo","version":"1.0.0","dependencies":{"is-odd":"3.0.1"}},"node_modules/is-odd":{"version":"3.0.1"}}}`)
	out := filepath.Join(t.TempDir(), "sbom.txt")
	run := func(args ...string) string {
		t.Helper()
		if rc := cmdSBOM(append(args, "--format", "text", "-o", out, "--dir", root)); rc != 0 {
			t.Fatalf("prism sbom %v: rc %d", args, rc)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	got := run()
	if !strings.Contains(got, "left-pad") || strings.Contains(got, "is-odd") || !strings.Contains(got, "fixtures (test fixtures)") {
		t.Errorf("default:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(root, ".grove")); err == nil {
		t.Error("prism sbom built an index for a repository that needs none")
	}
	got = run("--fixtures")
	if !strings.Contains(got, "left-pad") || !strings.Contains(got, "is-odd") || strings.Contains(got, "test fixtures") {
		t.Errorf("--fixtures:\n%s", got)
	}
	// A later run without the flag leaves them out again.
	if got = run(); strings.Contains(got, "is-odd") {
		t.Errorf("after --fixtures:\n%s", got)
	}
}

// The SBOM does not say which code uses a package; the note after it says
// what does, and that it needs the index when there is none.
func TestSBOMImpactNote(t *testing.T) {
	vuln := core.SBOMReport{Vulnerabilities: []core.SBOMVulnerability{
		{ID: "GHSA-1", Affects: []core.SBOMVulnAffects{{Ref: "pkg:npm/a@1.0.0"}}},
		{ID: "GHSA-2", Affects: []core.SBOMVulnAffects{{Ref: "pkg:npm/a@1.0.0"}, {Ref: "pkg:npm/b@2.0.0"}}},
	}}
	if got := sbomImpactNote(core.SBOMReport{}, true); got != "" {
		t.Errorf("indexed, no vulnerabilities: %q", got)
	}
	got := sbomImpactNote(core.SBOMReport{}, false)
	for _, want := range []string{"no index was built", "prism deps <package> --sites", "Vulnerability view", "does not have yet", "`prism index`"} {
		if !strings.Contains(got, want) {
			t.Errorf("no index: %q lacks %q", got, want)
		}
	}
	got = sbomImpactNote(vuln, true)
	if !strings.Contains(got, "2 known vulnerabilities in 2 package(s)") || !strings.Contains(got, "Both read the code index.") || strings.Contains(got, "does not have yet") {
		t.Errorf("vulnerabilities, indexed: %q", got)
	}
	if got = sbomImpactNote(vuln, false); !strings.Contains(got, "2 known vulnerabilities") || !strings.Contains(got, "does not have yet") {
		t.Errorf("vulnerabilities, no index: %q", got)
	}
}
