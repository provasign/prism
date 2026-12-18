package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// With Vulnerabilities, each public package version is looked up by its
// package URL; a package built from a directory, one with no version, an
// npm package from a private registry, a Go module GOPRIVATE covers and an
// ecosystem OSV does not index are not asked about. Records that are one
// vulnerability under two ids are one entry; a withdrawn record is none.
func TestLookupVulnerabilities(t *testing.T) {
	var asked []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/querybatch":
			body, _ := io.ReadAll(r.Body)
			var q struct {
				Queries []struct {
					Package   map[string]string `json:"package"`
					PageToken string            `json:"page_token"`
				} `json:"queries"`
			}
			if err := json.Unmarshal(body, &q); err != nil {
				t.Errorf("query: %v", err)
			}
			type vuln struct {
				ID string `json:"id"`
			}
			type result struct {
				Vulns []vuln `json:"vulns,omitempty"`
				Next  string `json:"next_page_token,omitempty"`
			}
			var res []result
			for _, x := range q.Queries {
				if len(x.Package) != 1 {
					t.Errorf("a query carries more than the package URL: %v", x.Package)
				}
				mu.Lock()
				asked = append(asked, x.Package["purl"]+x.PageToken)
				mu.Unlock()
				switch x.Package["purl"] + x.PageToken {
				case "pkg:npm/lodash@4.17.20":
					res = append(res, result{Vulns: []vuln{{"GHSA-aaaa"}}, Next: "#2"})
				case "pkg:npm/lodash@4.17.20#2":
					res = append(res, result{Vulns: []vuln{{"GHSA-gone"}}})
				case "pkg:golang/example.com/mod@v1.2.3":
					res = append(res, result{Vulns: []vuln{{"GHSA-bbbb"}, {"GO-2026-0001"}}})
				default:
					res = append(res, result{})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": res})
		case r.URL.Path == "/v1/vulns/GHSA-aaaa":
			_, _ = w.Write([]byte(`{"id":"GHSA-aaaa","summary":"Command injection","aliases":["CVE-2021-23337"],
				"severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:L/PR:H/UI:N/S:U/C:H/I:H/A:H"}],"database_specific":{"severity":"HIGH"},
				"published":"2021-05-06T16:05:51Z","modified":"2024-04-17T18:39:19Z",
				"affected":[{"package":{"name":"lodash","ecosystem":"npm","purl":"pkg:npm/lodash"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"4.17.21"}]}]},
				            {"package":{"name":"lodash-es","ecosystem":"npm","purl":"pkg:npm/lodash-es"},"ranges":[{"type":"SEMVER","events":[{"fixed":"9.9.9"}]}]}]}`))
		case r.URL.Path == "/v1/vulns/GHSA-gone":
			_, _ = w.Write([]byte(`{"id":"GHSA-gone","withdrawn":"2024-01-01T00:00:00Z"}`))
		case r.URL.Path == "/v1/vulns/GHSA-bbbb":
			_, _ = w.Write([]byte(`{"id":"GHSA-bbbb","summary":"Bypass","aliases":["CVE-2026-1","GO-2026-0001"],"database_specific":{"severity":"MODERATE"},
				"affected":[{"package":{"name":"example.com/mod","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"fixed":"1.3.0"}]}]}]}`))
		case r.URL.Path == "/v1/vulns/GO-2026-0001":
			_, _ = w.Write([]byte(`{"id":"GO-2026-0001","details":"Bypass in mod.\nMore.","aliases":["CVE-2026-1","GHSA-bbbb"],
				"affected":[{"package":{"name":"example.com/mod","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"fixed":"1.3.1"}]}]}]}`))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("GOPRIVATE", "corp.example/*,*.internal.example")
	root := t.TempDir()
	writeCacheFile(t, filepath.Join(root, "package-lock.json"), []byte(`{"packages":{"node_modules/lodash":{"resolved":"https://registry.npmjs.org/lodash/-/lodash-4.17.20.tgz"}}}`))
	writeCacheFile(t, filepath.Join(root, "yarn.lock"), []byte("# yarn lockfile v1\n\n\n"+
		"\"@corp/internal@^1.0.0\":\n  version \"1.0.0\"\n  resolved \"https://npm.corp.example/@corp/internal/-/internal-1.0.0.tgz#abc\"\n  integrity sha512-y\n"))
	comps := []*SBOMComponent{
		{Ref: "pkg:npm/lodash@4.17.20", Ecosystem: "npm", Name: "lodash", Version: "4.17.20", Sources: []string{"package-lock.json"}, Paths: []string{"node_modules/lodash"}},
		{Ref: "pkg:golang/example.com/mod@v1.2.3", Ecosystem: "go", Name: "example.com/mod", Version: "v1.2.3"},
		{Ref: "pkg:golang/corp.example/secret@v1.0.0", Ecosystem: "go", Name: "corp.example/secret", Version: "v1.0.0"},
		{Ref: "pkg:golang/git.internal.example/x/y@v1.0.0", Ecosystem: "go", Name: "git.internal.example/x/y", Version: "v1.0.0"},
		{Ref: "pkg:npm/%40corp/internal@1.0.0", Ecosystem: "npm", Group: "@corp", Name: "internal", Version: "1.0.0", Sources: []string{"yarn.lock"}},
		{Ref: "pkg:npm/web@1.0.0", Ecosystem: "npm", Name: "web", Version: "1.0.0", Local: true},
		{Ref: "pkg:npm/express", Ecosystem: "npm", Name: "express"},
		{Ref: "pkg:cocoapods/AFNetworking@4.0.1", Ecosystem: "cocoapods", Name: "AFNetworking", Version: "4.0.1"},
		{Ref: "pkg:maven/org.example/bom@1.0", Ecosystem: "maven", Group: "org.example", Name: "bom", Version: "1.0", POMOnly: true},
	}
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	vulns, look := lookupVulnerabilities(context.Background(), newLicenseReader(root), srv.URL, comps, now)
	sort.Strings(asked)
	if got, want := strings.Join(asked, " "), "pkg:golang/example.com/mod@v1.2.3 pkg:npm/lodash@4.17.20 pkg:npm/lodash@4.17.20#2"; got != want {
		t.Errorf("asked about:\n%s\nwant:\n%s", got, want)
	}
	if look.Asked != 2 || look.Failed != "" || look.At != "2026-12-11T09:00:00Z" {
		t.Errorf("lookup: %+v", look)
	}
	wantNot := "1 built from a directory, 1 in an ecosystem OSV does not index (cocoapods), 2 private Go modules, " +
		"1 with no artifact (a Maven platform or BOM), 1 with private or unknown npm origin, 1 without a version"
	if got := look.notAskedText(); got != wantNot {
		t.Errorf("not asked:\n%s\nwant:\n%s", got, wantNot)
	}
	b, _ := json.Marshal(vulns)
	want := `[{"id":"GHSA-aaaa","aliases":["CVE-2021-23337"],"summary":"Command injection","severity":"high",` +
		`"vector":"CVSS:3.1/AV:N/AC:L/PR:H/UI:N/S:U/C:H/I:H/A:H","published":"2021-05-06T16:05:51Z","modified":"2024-04-17T18:39:19Z",` +
		`"affects":[{"ref":"pkg:npm/lodash@4.17.20","fixed":["4.17.21"]}]},` +
		`{"id":"GHSA-bbbb","aliases":["CVE-2026-1","GO-2026-0001"],"summary":"Bypass","severity":"medium",` +
		`"affects":[{"ref":"pkg:golang/example.com/mod@v1.2.3","fixed":["1.3.0","1.3.1"]}]}]`
	if string(b) != want {
		t.Errorf("vulnerabilities:\n%s\nwant:\n%s", b, want)
	}

	// In the document: a list when asked, even an empty one; nothing when not.
	rep := SBOMReport{Components: []SBOMComponent{{Ref: "pkg:npm/lodash@4.17.20", Ecosystem: "npm", Name: "lodash", Version: "4.17.20", Evidence: "locked"}},
		Complete: true, Vulnerabilities: vulns, VulnerabilityLookup: look}
	doc, _ := json.Marshal(CycloneDXSBOM(rep, "app", "test"))
	for _, s := range []string{`"vulnerabilities":[{"id":"GHSA-aaaa","source":{"name":"OSV","url":"https://osv.dev/vulnerability/GHSA-aaaa"}`,
		`"ratings":[{"source":{"name":"OSV"},"severity":"high","method":"CVSSv31"`, `"recommendation":"pkg:npm/lodash: fixed in 4.17.21"`,
		`"affects":[{"ref":"pkg:npm/lodash@4.17.20"}]`, `"lifecycles":[{"phase":"pre-build"}]`,
		`{"name":"prism:vulnerabilities:lookup","value":"OSV (api.osv.dev), asked 2026-12-11T09:00:00Z about 2 package(s)"}`} {
		if !strings.Contains(string(doc), s) {
			t.Errorf("the document lacks %s", s)
		}
	}
	rep.Vulnerabilities = []SBOMVulnerability{}
	if doc, _ := json.Marshal(CycloneDXSBOM(rep, "app", "test")); !strings.Contains(string(doc), `"vulnerabilities":[]`) {
		t.Error("a lookup that found nothing does not say so")
	}
	rep.VulnerabilityLookup = nil
	if doc, _ := json.Marshal(CycloneDXSBOM(rep, "app", "test")); strings.Contains(string(doc), "vulnerabilities") {
		t.Error("an SBOM that asked nothing speaks of vulnerabilities")
	}
	text := FormatSBOMText(SBOMReport{Vulnerabilities: vulns, VulnerabilityLookup: look}, "app")
	if !strings.Contains(text, "vulnerabilities: 2 known, in 2 of 2 package(s) asked about") ||
		!strings.Contains(text, "high     GHSA-aaaa (CVE-2021-23337)") || !strings.Contains(text, "npm/lodash@4.17.20 fixed in 4.17.21") {
		t.Errorf("text:\n%s", text)
	}
}

// A service that does not answer leaves the list partial, and says so.
func TestLookupVulnerabilitiesFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	comps := []*SBOMComponent{{Ref: "pkg:golang/example.org/lib@v1.0.0", Ecosystem: "go", Name: "example.org/lib", Version: "v1.0.0"}}
	vulns, look := lookupVulnerabilities(context.Background(), newLicenseReader(t.TempDir()), srv.URL, comps, time.Now())
	if vulns == nil || len(vulns) != 0 || !strings.Contains(look.Failed, "the list is partial (OSV answered 503") {
		t.Errorf("vulns %v, lookup %+v", vulns, look)
	}
	if props := vulnLookupProps(look); len(props) != 2 || props[1].Name != "prism:vulnerabilities:incomplete" {
		t.Errorf("properties: %v", props)
	}
}

func TestGoPrivate(t *testing.T) {
	t.Setenv("GOPRIVATE", "")
	t.Setenv("GONOPROXY", "")
	t.Setenv("GONOSUMDB", "github.com/acme")
	for mod, want := range map[string]bool{"github.com/acme/tool": true, "github.com/acme": true, "github.com/acmeco/x": false, "golang.org/x/text": false} {
		if got := goPrivate(mod); got != want {
			t.Errorf("goPrivate(%q) = %v, want %v", mod, got, want)
		}
	}
}
