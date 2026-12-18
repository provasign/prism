package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSBOMExternalOrigin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake npm uses sh")
	}
	for _, locked := range []bool{true, false} {
		for _, origin := range []string{"public", "private", "missing", "mixed"} {
			t.Run(fmt.Sprintf("%s/locked=%v", origin, locked), func(t *testing.T) {
				root, bin := t.TempDir(), t.TempDir()
				loc := filepath.Join(root, "fixtures")
				writeCacheFile(t, filepath.Join(loc, "package.json"), []byte(`{"name":"app","dependencies":{"@org/lib":"^1.0.0"}}`))
				url := "https://registry.npmjs.org/@org/lib/-/lib-1.1.0.tgz"
				if origin == "private" {
					url = "https://internal.invalid/lib.tgz"
				}
				if origin == "missing" {
					url = ""
				}
				extra := ""
				if origin == "mixed" {
					extra = `,"node_modules/b/node_modules/@org/lib":{"version":"1.1.0","resolved":"https://internal.invalid/lib.tgz"}`
				}
				lock := fmt.Sprintf(`{"name":"app","lockfileVersion":3,"packages":{"":{"name":"app","dependencies":{"@org/lib":"^1.0.0"}},"node_modules/@org/lib":{"version":"1.1.0","resolved":"%s"}%s}}`, url, extra)
				if locked {
					writeCacheFile(t, filepath.Join(loc, "package-lock.json"), []byte(lock))
				}
				fakeTool(t, bin, "npm", "echo '"+lock+"' > package-lock.json")
				t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
				t.Setenv("HOME", t.TempDir())
				var requests atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					if r.URL.Path == "/v1/querybatch" {
						fmt.Fprint(w, `{"results":[{}]}`)
					} else {
						fmt.Fprint(w, `{"licenses":["MIT"]}`)
					}
				}))
				defer srv.Close()
				rep, err := SBOM(context.Background(), root, SBOMOptions{Sources: map[string][]string{}, Fixtures: true, Resolve: !locked, FetchLicenses: true, Vulnerabilities: true, licenseAPI: srv.URL, vulnAPI: srv.URL})
				if err != nil || len(rep.ResolveFailed) > 0 || len(rep.Components) != 1 || rep.Components[0].Version != "1.1.0" {
					t.Fatalf("inventory %+v, %v", rep, err)
				}
				want := int32(0)
				if origin == "public" {
					want = 2
				}
				if requests.Load() != want {
					t.Fatalf("requests %d want %d, report %+v", requests.Load(), want, rep)
				}
			})
		}
	}
}

func TestSBOMGoPrivacy(t *testing.T) {
	file := filepath.Join(t.TempDir(), "goenv")
	writeCacheFile(t, file, []byte("GONOSUMDB=private.example\n"))
	t.Setenv("GOENV", file)
	lr := newLicenseReader(t.TempDir())
	comps := []*SBOMComponent{{Ecosystem: "go", Name: "private.example/lib", Version: "v1.0.0", Ref: "pkg:golang/private.example/lib@v1.0.0"}}
	if len(osvAskable(lr, comps, &SBOMVulnLookup{})) != 0 || fetchLicenses(context.Background(), lr, ":", comps) != "" || len(comps[0].Notes) != 1 {
		t.Fatal("persisted Go privacy setting ignored")
	}
}

func TestOSVFixIntervals(t *testing.T) {
	var v osvVuln
	if err := json.Unmarshal([]byte(`{"affected":[{"package":{"ecosystem":"npm","name":"sample","purl":"pkg:npm/sample"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.1.0"},{"introduced":"2.0.0"},{"fixed":"2.1.0"}]}]},{"package":{"ecosystem":"PyPI","name":"sample","purl":"pkg:pypi/sample"},"ranges":[{"type":"SEMVER","events":[{"fixed":"42.0.0"}]}]}]}`), &v); err != nil {
		t.Fatal(err)
	}
	for version, want := range map[string]string{"1.0.0": "1.1.0", "1.1.0": "", "2.0.2": "2.1.0", "2.1.0": "", "bogus": ""} {
		got := v.fixedFor(&SBOMComponent{Ref: "pkg:npm/sample@" + version, Name: "sample", Version: version, Ecosystem: "npm"})
		if strings.Join(got, ",") != want {
			t.Errorf("%s: fixes %v want %s", version, got, want)
		}
	}
}

func TestOSVEcosystemFixes(t *testing.T) {
	for _, tc := range []struct {
		eco, group, name, osvName, start, current, fixed string
	}{
		{"maven", "org.test", "lib", "org.test:lib", "2.0-M1", "2.0-RC1", "2.0.Final"},
		{"pypi", "", "Some_Lib", "some-lib", "2.0b1", "2.0rc2", "2.0"},
		{"pypi", "", "demo", "demo", "2.0", "2.0.post1", "2.0.post2"},
		{"nuget", "", "My.Lib", "my.lib", "2.0.0.1", "2.0.0.9", "2.0.0.10"},
		{"composer", "", "acme/lib", "acme/lib", "2.0.0-beta1", "v2.0.0-RC1", "2.0.0"},
	} {
		t.Run(tc.eco+"/"+tc.name, func(t *testing.T) {
			var v osvVuln
			c := SBOMComponent{Ecosystem: tc.eco, Name: tc.name, Group: tc.group}
			purl := purlOf(c)
			raw := fmt.Sprintf(`{"affected":[{"package":{"ecosystem":%q,"name":%q,"purl":%q},
				 "ranges":[{"type":"ECOSYSTEM","events":[{"fixed":%q},{"introduced":"0"},
				 {"fixed":"1.0.0"},{"introduced":%q}]}]}]}`,
				osvEcosystems[tc.eco], tc.osvName, strings.ToLower(purl), tc.fixed, tc.start)
			if err := json.Unmarshal([]byte(raw), &v); err != nil {
				t.Fatal(err)
			}
			for version, want := range map[string]string{
				tc.start: tc.fixed, tc.current: tc.fixed, tc.fixed: "", "1.0.0": "", "1.5.0": "", "9.0.0": "", "*": "",
			} {
				c.Version = version
				c.Ref = purlOf(c)
				if got := strings.Join(v.fixedFor(&c), ","); got != want {
					t.Errorf("%q got %q, want %q", version, got, want)
				}
			}
			c.Version = tc.current
			c.Ref = purlOf(c)
			v.Affected[0].Package.PURL = "pkg:npm/unrelated"
			if got := v.fixedFor(&c); len(got) != 0 {
				t.Errorf("mismatched purl suggested %v", got)
			}
		})
	}
}

func TestCBOMScopeAndProvider(t *testing.T) {
	pk := providerKey{eco: "npm", names: []string{"jose"}}
	a := SBOMComponent{Ecosystem: "npm", Name: "jose", Version: "6.1.0", Paths: []string{"node_modules/jose"}, Scopes: []string{"."}}
	b := a
	b.Paths = []string{"node_modules/b/node_modules/jose"}
	b.Version = "4.0.0"
	for file, want := range map[string]string{"main.js": "6.1.0", "node_modules/b/app.js": "4.0.0"} {
		c, ok := sbomProviderComponent([]SBOMComponent{b, a}, pk, file)
		if !ok || c.Version != want {
			t.Errorf("%s got %+v, %v", file, c, ok)
		}
	}
	b.Paths = nil
	a.Paths = nil
	if _, ok := sbomProviderComponent([]SBOMComponent{b, a}, pk, "main.js"); ok {
		t.Fatal("ambiguous provider selected")
	}
	b.Scopes = []string{"a"}
	if _, ok := sbomProviderComponent([]SBOMComponent{b}, pk, "b/main.js"); ok {
		t.Fatal("sibling provider selected")
	}
	scoped := SBOMComponent{Ecosystem: "npm", Group: "@noble", Name: "curves", Paths: []string{"node_modules/@noble/curves"}}
	if providerDepth(scoped, "main.js") < 0 {
		t.Fatal("scoped npm provider missing")
	}
	root := t.TempDir()
	writeCacheFile(t, filepath.Join(root, "package.json"), []byte(`{"engines":{"node":"<24.7.0"}}`))
	if v := newRuntimeVersions(root).of("node", "a.js"); v.version != "" {
		t.Fatal(v)
	}
	if pqStatus("48.0.0rc1", "48.0.0") != pqUnknown {
		t.Fatal("prerelease treated as a stable version")
	}
}

func TestCBOMTestMaterialCoverage(t *testing.T) {
	root := cbomFixture(t, map[string]string{
		"go.mod":       "module demo\n\ngo 1.24\n",
		"a.go":         "package demo\nimport \"crypto/sha256\"\nfunc hash() { _ = sha256.Sum256(nil) }\n",
		"keys_test.go": "package demo\n\nconst example = `\n-----BEGIN PGP PUBLIC KEY BLOCK-----\n\nAA==\n-----END PGP PUBLIC KEY BLOCK-----\n`\n",
	}, nil)
	for _, noTests := range []bool{false, true} {
		rep, err := CBOM(t.Context(), root, CBOMOptions{NoTests: noTests})
		// The compiler can have independent gaps. This check covers only
		// the unread test material and its effect on the selected scope.
		if err != nil || (!noTests && rep.Complete) || strings.Contains(rep.Incomplete, "unread material in test") == noTests ||
			(noTests && (len(rep.Materials) != 0 || len(rep.FileGaps) != 0)) {
			t.Fatalf("noTests=%v complete=%v gaps=%q error=%v", noTests, rep.Complete, rep.Incomplete, err)
		}
	}
}

func TestBOMCoverageExport(t *testing.T) {
	rep := SBOMReport{GraphIncomplete: "GAP", LicenseLookup: "FAILURE"}
	cb := CBOMReport{Incomplete: "uncovered", NoTests: true, Providers: []CBOMProvider{{Kind: "runtime", Sites: 2}}, Sites: []CBOMSite{{File: "f", Line: 1, Decision: "asset", Provider: "runtime:x"}, {File: "f", Line: 1, Decision: "asset", Provider: "runtime:x"}}}
	MarkSBOMCrypto(&rep, cb)
	if rep.Crypto.Locations != 1 || rep.Crypto.UnmatchedSites != 0 || !strings.Contains(FormatSBOMText(rep, "test"), "uncovered") {
		t.Fatal(rep.Crypto)
	}
	out, _ := json.Marshal(CycloneDXSBOM(rep, "test", "dev"))
	for _, key := range []string{"GAP", "FAILURE", "uncovered", "prism:crypto:runtime-sites", "prism:crypto:no-tests"} {
		if !strings.Contains(string(out), key) {
			t.Fatal(key)
		}
	}
	if spdxExpression("MIT WITH Apache-2.0") || spdxExpression("Classpath-exception-2.0") || !spdxExpression("GPL-2.0-only WITH Classpath-exception-2.0") {
		t.Fatal("SPDX license and exception handling")
	}
	a, ok := joseAlgorithm("A256KW")
	if !ok || cdxCryptoProperties(CBOMAsset{Asset: a}, nil).AlgorithmProperties.Mode != "other" {
		t.Fatalf("invalid mode %+v", a)
	}
	if strings.Contains(CryptoWeakness(CryptoAsset{Name: "HMAC-SHA-1"}), "collision") {
		t.Fatal("collision warning on MAC")
	}
}

func TestCBOMUnsupportedSelector(t *testing.T) {
	root := cbomFixture(t, map[string]string{"requirements.txt": "", "app.py": "import hashlib\nhashlib.new('PRIVATE_SELECTOR')\n"}, nil)
	rep, err := CBOM(context.Background(), root, CBOMOptions{})
	if err != nil || len(rep.Assets) != 1 || !rep.Assets[0].Asset.Unresolved {
		t.Fatalf("unknown hash %+v %v", rep, err)
	}
	for _, doc := range []any{rep, CycloneDXCBOM(rep, "test", "dev"), FormatCBOMText(rep, "test")} {
		raw, err := json.Marshal(doc)
		if err != nil || strings.Contains(string(raw), "PRIVATE_SELECTOR") {
			t.Fatal("unrecognized selector in output", err)
		}
	}
}

func TestCBOMFileBoundaries(t *testing.T) {
	root := t.TempDir()
	writeCacheFile(t, filepath.Join(root, "large.txt"), make([]byte, cbomTextFileCap+1))
	files := []string{"large.txt"}
	if runtime.GOOS != "windows" {
		outside := filepath.Join(t.TempDir(), "other.sh")
		writeCacheFile(t, outside, []byte("openssl genrsa 2048"))
		if err := os.Symlink(outside, filepath.Join(root, "link.sh")); err != nil {
			t.Fatal(err)
		}
		files = append(files, "link.sh")
	}
	skips := map[string]int{}
	_, _, names := scanScopedFiles(root, false, files, skips)
	if len(names) != 0 || len(skips) != len(files) {
		t.Fatal(names, skips)
	}
}

func TestSBOMJavaPaths(t *testing.T) {
	rep := SBOMReport{Units: []SBOMUnit{{Ref: "root"}}, Edges: []SBOMEdge{{From: "root", To: "test", Kind: "dev"}, {From: "test", To: "child"}, {From: "test", To: "shared"}, {From: "root", To: "shared"}}}
	comps := map[string]*SBOMComponent{}
	for _, r := range []string{"test", "child", "shared"} {
		comps[r] = &SBOMComponent{Ref: r, Ecosystem: "maven"}
	}
	markJavaScope(&rep, comps)
	if !comps["child"].Dev || !comps["test"].Dev || comps["shared"].Dev {
		t.Fatal(comps)
	}
	rep.Components = []SBOMComponent{{Ref: "direct", Name: "direct", Direct: true}}
	if !strings.Contains(strings.Join(CycloneDXSBOM(rep, "app", "dev").Dependencies[0].DependsOn, ","), "direct") {
		t.Fatal("direct package disconnected")
	}
}
