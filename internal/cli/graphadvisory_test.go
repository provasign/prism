package cli

import (
	"testing"

	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/linkserver"
)

func TestAdvisoryData(t *testing.T) {
	gen, cmp := "go:golang.org/x/crypto/bcrypt#GenerateFromPassword", "go:golang.org/x/crypto/bcrypt#CompareHashAndPassword"
	rep := core.DepsReport{
		Coverage: []core.DepsCoverage{
			{Language: "go", Files: 3, State: "complete"},
			{Language: "javascript", Files: 2, State: "absent", Detail: "no compiler pass"},
		},
		Dependencies: []core.DepsDependency{
			{Scope: ".", Ecosystem: "go", Name: "golang.org/x/crypto", Version: "v0.58.0", Evidence: "locked", Direct: true},
			{Scope: ".", Ecosystem: "go", Name: "golang.org/x/crypto", Version: "v0.58.0", Evidence: "locked", Direct: true},
		},
		Symbols: []core.DepsSymbol{{Key: gen, Sites: 2, TestSites: 1}, {Key: cmp, Sites: 1}},
		Sites: []core.DepsSite{
			{Key: gen, File: "a.go", Line: 3, From: "hash"},
			{Key: gen, File: "a_test.go", Line: 9, From: "TestHash", Test: true},
			{Key: cmp, File: "b.go", Line: 4, From: "check"},
		},
	}
	d := advisoryData(rep, "golang.org/x/crypto", "bcrypt.GenerateFromPassword")
	if len(d.Deps) != 1 || len(d.Symbols) != 2 || !d.Symbols[0].Matched || d.Symbols[1].Matched {
		t.Errorf("deps and symbols: %+v %+v", d.Deps, d.Symbols)
	}
	if len(d.Sites) != 2 || d.Sites[0].File != "a.go" || !d.Sites[1].Test {
		t.Errorf("sites: %+v", d.Sites)
	}
	// A JavaScript gap says nothing about a Go module.
	if d.Note != "" {
		t.Errorf("note: %q", d.Note)
	}
	row := advisoryRow("other", d)
	if row.Sites != 1 || row.TestSites != 1 || !row.InBuild || !row.CanOpen || len(row.Versions) != 1 || row.Versions[0] != "golang.org/x/crypto v0.58.0" {
		t.Errorf("row: %+v", row)
	}

	// The whole library, and a library that is not there.
	if d = advisoryData(rep, "golang.org/x/crypto", ""); len(d.Sites) != 3 {
		t.Errorf("whole library: %d sites", len(d.Sites))
	}
	gone := advisoryData(core.DepsReport{Coverage: rep.Coverage, Missing: "left-pad"}, "left-pad", "pad")
	if len(gone.Deps) != 0 || gone.Note == "" || advisoryRow("x", gone).InBuild {
		t.Errorf("absent: %+v", gone)
	}
}

func TestAdvisoryServerRow(t *testing.T) {
	row := advisoryServerRow(linkserver.RepoSites{Repo: "billing",
		Sites: []linkserver.Site{{File: "a.go", Line: 1, Dep: 2}, {File: "a_test.go", Line: 2, Dep: 2, Test: true}, {File: "own.go", Line: 3, Own: true}},
		Dependencies: []linkserver.Dependency{
			{Ecosystem: "go", Name: "golang.org/x/net", Version: "v0.1.0"},
			{Ecosystem: "go", Name: "golang.org/x/crypto", Version: "v0.59.0"},
		}})
	if row.Where != "server" || row.Sites != 1 || row.TestSites != 1 || len(row.Versions) != 1 || row.Versions[0] != "golang.org/x/crypto v0.59.0" || row.CanOpen {
		t.Errorf("row: %+v", row)
	}
	old := advisoryServerRow(linkserver.RepoSites{Repo: "old", Requires: "^1.2", Sites: []linkserver.Site{{File: "a.js", Line: 1}}})
	if len(old.Versions) != 1 || old.Versions[0] != "requires ^1.2" {
		t.Errorf("old upload: %+v", old)
	}
}
