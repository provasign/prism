package graphui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

func pkgTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	snap := func(context.Context) ([]grove.SymbolRecord, []grove.Edge, error) {
		a := sym("a/a.go", "A", "function", 1)
		return []grove.SymbolRecord{a}, nil, nil
	}
	srv, err := NewServer(context.Background(), "/repo/demo", "test", snap, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	unit := grove.DependencyGraphNode{Ecosystem: "npm", Unit: "."}
	web := grove.DependencyGraphNode{Ecosystem: "npm", Unit: "web"}
	a := grove.DependencyGraphNode{Ecosystem: "npm", Name: "a", Version: "1.0.0"}
	c := grove.DependencyGraphNode{Ecosystem: "npm", Name: "c", Version: "2.0.0"}
	srv.SetPackages(func(context.Context) ([]grove.DependencyGraphEdge, []grove.DependencyGraphGap, error) {
		return []grove.DependencyGraphEdge{
				{From: unit, To: a}, {From: a, To: c}, {From: web, To: c, Kind: "dev"},
			}, []grove.DependencyGraphGap{{File: "x/requirements.txt", Reason: "records no edges"}},
			nil
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func getJSON(t *testing.T, url string, v any) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if v != nil {
		_ = json.NewDecoder(resp.Body).Decode(v)
	}
	return resp.StatusCode
}

func TestPackagesView(t *testing.T) {
	ts := pkgTestServer(t)
	var meta map[string]any
	getJSON(t, ts.URL+"/api/meta", &meta)
	if meta["canPackages"] != true {
		t.Errorf("meta says the Libraries view is available: %v", meta)
	}

	var root PackagesGraph
	if code := getJSON(t, ts.URL+"/api/packages?scope=", &root); code != 200 {
		t.Fatalf("root: %d", code)
	}
	ids := map[string]string{}
	for _, n := range root.Nodes {
		ids[n.ID] = n.Type
	}
	// The units and their direct libraries; c is web's direct one.
	for id, typ := range map[string]string{"pu:npm|.": "unit", "pu:npm|web": "unit", "pp:npm|a|1.0.0": "pkg", "pp:npm|c|2.0.0": "pkg"} {
		if ids[id] != typ {
			t.Errorf("root view node %s: %q, want %q (%v)", id, ids[id], typ, ids)
		}
	}
	if root.Units != 2 || root.Packages != 2 || len(root.Gaps) != 1 {
		t.Errorf("counts and gaps: %+v", root)
	}

	var pc PackagesGraph
	getJSON(t, ts.URL+"/api/packages?scope="+"pp:npm%7Cc%7C2.0.0", &pc)
	if pc.Scope.ID != "pp:npm|c|2.0.0" || len(pc.Nodes) != 3 {
		t.Fatalf("c's view: its dependents a and web: %+v", pc)
	}
	var chains []string
	for _, ch := range pc.Why {
		var parts []string
		for _, c := range ch {
			parts = append(parts, c.Label)
		}
		chains = append(chains, strings.Join(parts, " > "))
	}
	if strings.Join(chains, "|") != "(root) > a@1.0.0 > c@2.0.0|web > c@2.0.0" {
		t.Errorf("why chains: %q", chains)
	}
	var dev bool
	for _, l := range pc.Links {
		if l.From == "pu:npm|web" && l.Kinds["dev"] == 1 {
			dev = true
		}
	}
	if !dev {
		t.Errorf("the dev edge keeps its kind: %+v", pc.Links)
	}

	var hits struct{ Hits []Hit }
	getJSON(t, ts.URL+"/api/search?pkgs=1&q=C", &hits)
	if len(hits.Hits) != 1 || hits.Hits[0].ID != "pp:npm|c|2.0.0" || hits.Hits[0].Type != "pkg" {
		t.Errorf("package search: %+v", hits)
	}
	if code := getJSON(t, ts.URL+"/api/packages?scope=pp:npm%7Cnope%7C1", nil); code != 404 {
		t.Errorf("an unknown library: %d", code)
	}
}
