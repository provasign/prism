package graphui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

// bomTestServer: the Libraries fixture (npm a@1.0.0 -> c@2.0.0) with an
// SBOM where c has no license, a CBOM with a weak and a strong asset, and
// library sites in a/a.go.
func bomTestServer(t *testing.T, calls *int) *httptest.Server {
	t.Helper()
	snap := func(context.Context) ([]grove.SymbolRecord, []grove.Edge, error) {
		return []grove.SymbolRecord{sym("a/a.go", "A", "function", 1), sym("a/a_test.go", "TestA", "function", 1)}, nil, nil
	}
	srv, err := NewServer(context.Background(), "/repo/demo", "test", snap, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	unit := grove.DependencyGraphNode{Ecosystem: "npm", Unit: "."}
	a := grove.DependencyGraphNode{Ecosystem: "npm", Name: "a", Version: "1.0.0"}
	c := grove.DependencyGraphNode{Ecosystem: "npm", Name: "c", Version: "2.0.0"}
	srv.SetPackages(func(context.Context) ([]grove.DependencyGraphEdge, []grove.DependencyGraphGap, error) {
		return []grove.DependencyGraphEdge{{From: unit, To: a}, {From: a, To: c}}, nil, nil
	})
	srv.SetBOMs(func(context.Context, SBOMAsk) (*SBOMData, error) {
		*calls++
		return &SBOMData{Complete: true, Components: 2, CycloneDX: []byte(`{"bomFormat":"CycloneDX"}`),
			Libraries: map[string]*LibraryInfo{
				LibraryKey("npm", "a", "1.0.0"): {PURL: "pkg:npm/a@1.0.0", Evidence: "locked", Direct: true, Licenses: []string{"MIT"}},
				LibraryKey("npm", "c", "2.0.0"): {PURL: "pkg:npm/c@2.0.0", Evidence: "locked", Issues: []string{IssueNoLicense}},
			}}, nil
	}, func(context.Context) (*CryptoData, error) {
		return &CryptoData{Complete: true, CycloneDX: []byte(`{"bomFormat":"CycloneDX","cbom":1}`), Assets: []CryptoAssetInfo{
			{Ref: "crypto/algorithm/sha-256", Type: "algorithm", Name: "SHA-256", Sites: []CryptoSite{{File: "a/a.go", Line: 2}}},
			{Ref: "crypto/algorithm/md5", Type: "algorithm", Name: "MD5", Weak: "broken",
				Sites: []CryptoSite{{File: "a/a.go", Line: 1, Fn: "digest"}, {File: "a/a.go", Line: 3, Fn: "digest"}, {File: "a/a_test.go", Line: 2, Test: true}}},
		}, Providers: []CryptoProvider{
			{Name: "Go", Kind: "runtime", Version: "1.26", Sites: 3},
			{Name: "c", Kind: "package", Version: "2.0.0", Sites: 2, QuantumVulnerable: 1, Library: "pp:npm|c|2.0.0", Assets: []string{"RSA"}},
		}}, nil
	}, func(_ context.Context, eco, name, version string) ([]LibrarySite, string, error) {
		if eco != "npm" || name != "c" || version != "2.0.0" {
			return nil, "", nil
		}
		return []LibrarySite{{File: "a/a.go", Line: 2, From: "A"}, {File: "a/other.go", Line: 9}}, "", nil
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func TestBOMDownloads(t *testing.T) {
	calls := 0
	ts := bomTestServer(t, &calls)
	for kind, want := range map[string]string{"sbom": `{"bomFormat":"CycloneDX"}`, "cbom": `{"bomFormat":"CycloneDX","cbom":1}`} {
		resp, err := http.Get(ts.URL + "/api/" + kind + ".cdx.json")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || string(body) != want {
			t.Errorf("%s: %d %s", kind, resp.StatusCode, body)
		}
		if cd := resp.Header.Get("Content-Disposition"); cd != `attachment; filename="demo.`+kind+`.cdx.json"` {
			t.Errorf("%s: Content-Disposition %q", kind, cd)
		}
	}
	var meta map[string]any
	getJSON(t, ts.URL+"/api/meta", &meta)
	if meta["canSBOM"] != true || meta["canCBOM"] != true || meta["canLibrarySites"] != true {
		t.Errorf("meta: %v", meta)
	}
}

func TestBOMRetryAfterFailedStartupRefresh(t *testing.T) {
	stamp := ""
	s := NewPendingServer(t.TempDir(), "test", func(context.Context) ([]grove.SymbolRecord, []grove.Edge, error) {
		return []grove.SymbolRecord{sym("app.go", "A", "function", 1)}, nil, nil
	}, func(context.Context) error {
		stamp = "refreshed"
		return nil
	}, nil)
	s.SetBOMStamp(func() string { return stamp })
	s.SetBOMs(func(context.Context, SBOMAsk) (*SBOMData, error) { return &SBOMData{}, nil },
		func(context.Context) (*CryptoData, error) { return &CryptoData{}, nil }, nil)
	if err := s.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.sbomData(t.Context()); err == nil || !strings.Contains(err.Error(), "Re-index") {
		t.Fatal("expected recovery advice for a stale index", err)
	}
	if _, err := s.cbomData(t.Context()); err == nil {
		t.Fatal("unverified CBOM served")
	}
	req := httptest.NewRequest(http.MethodPost, "/api/reload", nil)
	req.Header.Set("X-Prism-Graph", "1")
	rec := httptest.NewRecorder()
	s.reload(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	if _, err := s.sbomData(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.cbomData(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestBOMStampChecksCachedResults(t *testing.T) {
	stamp := "one"
	s := &Server{}
	s.SetBOMStamp(func() string { return stamp })
	calls := 0
	s.SetBOMs(nil, func(context.Context) (*CryptoData, error) { calls++; return &CryptoData{}, nil }, nil)
	s.serve(&Model{})
	if _, err := s.cbomData(context.Background()); err != nil {
		t.Fatal(err)
	}
	stamp = "two"
	if _, err := s.cbomData(context.Background()); err == nil {
		t.Fatal("served a stale download")
	}
	s.serve(&Model{})
	if _, err := s.cbomData(context.Background()); err != nil || calls != 2 {
		t.Fatal("reload did not invalidate the cache", calls, err)
	}
}

func TestSBOMInLibrariesView(t *testing.T) {
	calls := 0
	ts := bomTestServer(t, &calls)
	var root PackagesGraph
	getJSON(t, ts.URL+"/api/packages?scope=pp:npm%7Ca%7C1.0.0", &root)
	issues := map[string]string{}
	for _, n := range root.Nodes {
		issues[n.ID] = n.Issue
	}
	if issues["pp:npm|c|2.0.0"] != IssueNoLicense || issues["pp:npm|a|1.0.0"] != "" {
		t.Errorf("issues on nodes: %v", issues)
	}

	var sum SBOMSummary
	getJSON(t, ts.URL+"/api/sbom", &sum)
	if !sum.Complete || sum.Components != 2 || sum.NoLicense != 1 || len(sum.Issues) != 1 || sum.Issues[0].ID != "pp:npm|c|2.0.0" {
		t.Errorf("summary: %+v", sum)
	}
	if calls != 1 {
		t.Errorf("the SBOM was computed %d times for one index, want once", calls)
	}

	var lib LibraryView
	getJSON(t, ts.URL+"/api/library?id="+url.QueryEscape("pp:npm|a|1.0.0"), &lib)
	if !lib.Known || lib.PURL != "pkg:npm/a@1.0.0" || !lib.Direct || len(lib.Licenses) != 1 {
		t.Errorf("library a: %+v", lib)
	}
	lib = LibraryView{}
	getJSON(t, ts.URL+"/api/library?id="+url.QueryEscape("pp:npm|zz|9"), &lib)
	if lib.Known {
		t.Errorf("an unknown library is known: %+v", lib)
	}
	if code := getJSON(t, ts.URL+"/api/library?id=pu:npm%7C.", nil); code != 404 {
		t.Errorf("a build unit is not a library: %d", code)
	}

	var sites struct {
		Sites []LibrarySite `json:"sites"`
	}
	getJSON(t, ts.URL+"/api/library-sites?id="+url.QueryEscape("pp:npm|c|2.0.0"), &sites)
	if len(sites.Sites) != 2 || sites.Sites[0].NodeID != "s:a/a.go::A@sha1" || sites.Sites[1].NodeID != "" {
		t.Errorf("library sites: %+v", sites.Sites)
	}
}

// /api/sbom/crypto: the CBOM's packages, each with its Libraries node,
// and the sites that go through a runtime.
func TestSBOMCryptoView(t *testing.T) {
	calls := 0
	ts := bomTestServer(t, &calls)
	var v SBOMCryptoView
	if code := getJSON(t, ts.URL+"/api/sbom/crypto", &v); code != 200 {
		t.Fatalf("sbom/crypto: %d", code)
	}
	if v.RuntimeSites != 3 || len(v.Packages) != 1 || v.Packages[0].Library != "pp:npm|c|2.0.0" || v.Packages[0].QuantumVulnerable != 1 {
		t.Errorf("sbom/crypto: %+v", v)
	}
}

func TestCryptoView(t *testing.T) {
	calls := 0
	ts := bomTestServer(t, &calls)
	var g CryptoGraph
	if code := getJSON(t, ts.URL+"/api/crypto", &g); code != 200 {
		t.Fatalf("crypto: %d", code)
	}
	nodes := map[string]Node{}
	for _, n := range g.Nodes {
		nodes[n.ID] = n
	}
	md5, sha := nodes["ca:crypto/algorithm/md5"], nodes["ca:crypto/algorithm/sha-256"]
	if md5.Type != "crypto" || md5.Issue != "broken" || md5.In != 1 || sha.Issue != "" {
		t.Errorf("asset nodes: %+v %+v", md5, sha)
	}
	if g.Nodes[0].ID != md5.ID {
		t.Errorf("the weak asset is not drawn first: %v", g.Nodes[0].ID)
	}
	// One link per symbol and asset, weighted by sites; no test symbol.
	if len(g.Links) != 2 {
		t.Fatalf("links: %+v", g.Links)
	}
	for _, l := range g.Links {
		if l.From != "s:a/a.go::A@sha1" {
			t.Errorf("link from %s", l.From)
		}
		if l.To == md5.ID && (l.Weight != 2 || l.Kinds["digest"] != 2) {
			t.Errorf("md5 link: %+v", l)
		}
	}
	if _, ok := nodes["s:a/a_test.go::TestA@sha1"]; ok {
		t.Error("a test symbol is drawn with tests off")
	}
	// The panel keeps every site, each placed on its symbol.
	for _, a := range g.Assets {
		for _, s := range a.Sites {
			if s.NodeID == "" {
				t.Errorf("%s site %s:%d has no symbol", a.Name, s.File, s.Line)
			}
		}
	}
	var withTests CryptoGraph
	getJSON(t, ts.URL+"/api/crypto?tests=1", &withTests)
	found := false
	for _, n := range withTests.Nodes {
		found = found || strings.Contains(n.ID, "a_test.go")
	}
	if !found || !withTests.IncludeTests {
		t.Error("tests on: the test symbol is not drawn")
	}
}

// The page's permission: POST /api/sbom/ask sets what the SBOM may do
// beyond reading this machine. It needs the header a cross-origin request
// cannot set, the SBOM is computed again with it, and the answer says what
// was allowed.
func TestSBOMAsk(t *testing.T) {
	snap := func(context.Context) ([]grove.SymbolRecord, []grove.Edge, error) {
		return []grove.SymbolRecord{sym("a/a.go", "A", "function", 1)}, nil, nil
	}
	srv, err := NewServer(context.Background(), "/repo/demo", "test", snap, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var asks []SBOMAsk
	srv.SetBOMs(func(_ context.Context, ask SBOMAsk) (*SBOMData, error) {
		asks = append(asks, ask)
		d := &SBOMData{Complete: true, Components: 1, Asked: ask, Unpinned: 2, Libraries: map[string]*LibraryInfo{
			LibraryKey("npm", "a", "1.0.0"): {PURL: "pkg:npm/a@1.0.0", Evidence: "locked"}}}
		if ask.Vulnerabilities {
			v := VulnInfo{ID: "GHSA-aaaa", Severity: "high", Library: "a@1.0.0"}
			d.Vulnerabilities = []VulnInfo{v}
			d.Libraries[LibraryKey("npm", "a", "1.0.0")].Vulnerabilities = []VulnInfo{v}
			d.Libraries[LibraryKey("npm", "a", "1.0.0")].Issues = []string{IssueVulnerable}
		}
		return d, nil
	}, nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	var sum SBOMSummary
	getJSON(t, ts.URL+"/api/sbom", &sum)
	if sum.Asked != (SBOMAsk{}) || sum.Vulnerable != 0 || len(sum.Vulnerabilities) != 0 {
		t.Errorf("before asking: %+v", sum)
	}
	post := func(header bool, body string) (int, SBOMSummary) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/sbom/ask", strings.NewReader(body))
		if header {
			req.Header.Set("X-Prism-Graph", "1")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var s SBOMSummary
		_ = json.NewDecoder(resp.Body).Decode(&s)
		return resp.StatusCode, s
	}
	if code, _ := post(false, `{"vulnerabilities":true}`); code != http.StatusForbidden {
		t.Errorf("without the header: %d", code)
	}
	if len(asks) != 1 {
		t.Fatalf("a refused request computed the SBOM: %v", asks)
	}
	code, s := post(true, `{"vulnerabilities":true}`)
	if code != http.StatusOK || !s.Asked.Vulnerabilities || s.Asked.Resolve || s.Vulnerable != 1 || len(s.Vulnerabilities) != 1 {
		t.Errorf("asked: %d %+v", code, s)
	}
	// It holds for later requests, and the same answer is not computed twice.
	getJSON(t, ts.URL+"/api/sbom", &sum)
	if !sum.Asked.Vulnerabilities || len(asks) != 2 || asks[1] != (SBOMAsk{Vulnerabilities: true}) {
		t.Errorf("after asking: %+v, computed with %v", sum.Asked, asks)
	}
	if _, s := post(true, `{}`); s.Asked != (SBOMAsk{}) || len(s.Vulnerabilities) != 0 || len(asks) != 3 {
		t.Errorf("turned off: %+v, computed with %v", s.Asked, asks)
	}
}
