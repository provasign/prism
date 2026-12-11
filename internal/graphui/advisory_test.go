package graphui

import (
	"context"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

func TestMatchLibrarySymbol(t *testing.T) {
	for _, c := range []struct {
		key, want string
		ok        bool
	}{
		{"go:golang.org/x/crypto/bcrypt#GenerateFromPassword", "GenerateFromPassword", true},
		{"go:golang.org/x/crypto/bcrypt#GenerateFromPassword", "bcrypt.GenerateFromPassword", true},
		{"go:golang.org/x/crypto/bcrypt#GenerateFromPassword", "golang.org/x/crypto/bcrypt#GenerateFromPassword", true},
		{"go:golang.org/x/crypto/bcrypt#GenerateFromPassword", "go:golang.org/x/crypto/bcrypt#GenerateFromPassword", true},
		{"go:golang.org/x/crypto/bcrypt#GenerateFromPassword", "bcrypt", true}, // a package: every member
		{"go:golang.org/x/crypto/bcrypt#GenerateFromPassword", "generatefrompassword()", true},
		{"go:golang.org/x/crypto/bcrypt#GenerateFromPassword", "Generate", false},
		{"go:golang.org/x/crypto/bcrypt#GenerateFromPassword", "ssh.GenerateFromPassword", false},
		{"go:golang.org/x/crypto/bcrypt#GenerateFromPassword", "", true},
		{"go:github.com/acme/lib/v2#Client.Do", "lib.Client.Do", true},
		{"jvm:com.fasterxml.jackson.databind#ObjectMapper.readValue", "ObjectMapper.readValue", true},
		{"jvm:com.fasterxml.jackson.databind#ObjectMapper.readValue", "com.fasterxml.jackson.databind.ObjectMapper", true},
		{"jvm:com.fasterxml.jackson.databind#ObjectMapper.readValue", "ObjectReader.readValue", false},
		{"rs:regex#Regex::new", "Regex::new", true},
		{"rs:regex#bytes::RegexSetBuilder::new", "RegexSetBuilder", true},
		{"rs:regex#Regex::new", "std::new", false},
		{"py:pygments.lexers#get_lexer_by_name", "pygments.lexers.get_lexer_by_name", true},
		{`php:Illuminate\Support\Facades#DB.table`, "DB::table", true},
		{`php:Illuminate\Support\Facades#DB.table`, `Illuminate\Support\Facades\DB::table`, true},
	} {
		if got := MatchLibrarySymbol(c.key, c.want); got != c.ok {
			t.Errorf("MatchLibrarySymbol(%q, %q) = %v, want %v", c.key, c.want, got, c.ok)
		}
	}
	if got := librarySymbolLabel("go:golang.org/x/crypto/bcrypt#GenerateFromPassword"); got != "bcrypt.GenerateFromPassword" {
		t.Errorf("label: %q", got)
	}
}

// advisoryFixture: main -> register -> hash, TestHash -> hash, and a file
// with a site outside every symbol.
func advisoryFixture() *Model {
	hash := sym("auth/hash.go", "hash", "function", 10)
	register := sym("api/register.go", "register", "function", 5)
	mainFn := sym("cmd/main.go", "main", "function", 3)
	thash := sym("auth/hash_test.go", "TestHash", "function", 4)
	return BuildModel("/repo/demo", []grove.SymbolRecord{hash, register, mainFn, thash},
		[]grove.Edge{edge(register, hash, "calls"), edge(mainFn, register, "calls"), edge(thash, hash, "calls")})
}

const bcryptKey = "go:golang.org/x/crypto/bcrypt#GenerateFromPassword"

func advisoryCalls() *AdvisoryData {
	return &AdvisoryData{Library: "golang.org/x/crypto", Function: "GenerateFromPassword",
		Deps:    []AdvisoryDep{{Ecosystem: "go", Name: "golang.org/x/crypto", Version: "v0.58.0", Evidence: "locked"}},
		Symbols: []AdvisorySymbol{{Key: bcryptKey, Sites: 3, TestSites: 1, Matched: true}, {Key: "go:golang.org/x/crypto/bcrypt#Cost", Sites: 1}},
		Sites: []LibrarySite{
			{File: "auth/hash.go", Line: 11, From: "hash", Key: bcryptKey},
			{File: "auth/hash_test.go", Line: 5, From: "TestHash", Key: bcryptKey, Test: true},
			{File: "scripts/init.go", Line: 2, Key: bcryptKey},
		}}
}

func TestAdvisoryView(t *testing.T) {
	m := advisoryFixture()
	roles := func(v *AdvisoryGraph) map[string]string {
		out := map[string]string{}
		for _, n := range v.Nodes {
			out[n.Label] = n.Role
		}
		return out
	}

	v := buildAdvisoryView(m, advisoryCalls(), 1, false)
	if v.Verdict != AdvisoryCalls || v.Counts["sites"] != 2 || v.Counts["testSites"] != 1 || v.Counts["callers"] != 2 {
		t.Errorf("direct: %s %v", v.Verdict, v.Counts)
	}
	got := roles(v)
	if got["golang.org/x/crypto"] != RoleTarget || got["bcrypt.GenerateFromPassword"] != RoleFamily ||
		got["hash"] != RoleCaller || got["init.go"] != RoleCaller || len(got) != 4 {
		t.Errorf("direct nodes: %v", got)
	}
	if v.TestsHidden != 1 || v.Scope.Detail != "v0.58.0" {
		t.Errorf("tests hidden %d, version %q", v.TestsHidden, v.Scope.Detail)
	}
	if v.Sites[0].NodeID == "" || v.Sites[2].NodeID != "f:scripts/init.go" {
		t.Errorf("site nodes: %+v", v.Sites)
	}
	// The cached answer is not written to.
	if d := advisoryCalls(); d.Sites[0].NodeID != "" {
		t.Error("fixture changed")
	}

	v = buildAdvisoryView(m, advisoryCalls(), 3, false)
	got = roles(v)
	if got["register"] != RoleTransitive || got["main"] != RoleTransitive || v.Counts["reached"] != 2 {
		t.Errorf("depth 3: %v %v", got, v.Counts)
	}
	if _, drawn := got["TestHash"]; drawn {
		t.Error("a test caller is drawn with tests off")
	}
	links := map[string]bool{}
	for _, l := range v.Links {
		links[l.From+" -> "+l.To] = true
	}
	for _, want := range []string{
		"al:golang.org/x/crypto -> af:" + bcryptKey,
		"s:auth/hash.go::hash@sha1 -> af:" + bcryptKey,
		"s:api/register.go::register@sha1 -> s:auth/hash.go::hash@sha1",
		"s:cmd/main.go::main@sha1 -> s:api/register.go::register@sha1",
	} {
		if !links[want] {
			t.Errorf("no link %s in %v", want, links)
		}
	}

	v = buildAdvisoryView(m, advisoryCalls(), 1, true)
	if roles(v)["TestHash"] != RoleCaller || v.TestsHidden != 0 {
		t.Errorf("tests on: %v", roles(v))
	}

	// The whole library: no function nodes, sites link to the library.
	d := advisoryCalls()
	d.Function = ""
	v = buildAdvisoryView(m, d, 1, false)
	for _, n := range v.Nodes {
		if n.Type == "libfn" {
			t.Errorf("function node with no function named: %+v", n)
		}
	}
	if len(v.Links) != 2 || v.Links[0].To != "al:golang.org/x/crypto" {
		t.Errorf("library links: %+v", v.Links)
	}

	only := advisoryCalls()
	only.Sites = only.Sites[1:2]
	if v = buildAdvisoryView(m, only, 1, false); v.Verdict != AdvisoryTestsOnly {
		t.Errorf("tests only: %s", v.Verdict)
	}
	none := advisoryCalls()
	none.Sites, none.Symbols[0].Matched = nil, false
	if v = buildAdvisoryView(m, none, 1, false); v.Verdict != AdvisoryUnreferenced || len(v.Nodes) != 1 {
		t.Errorf("unreferenced: %s, %d nodes", v.Verdict, len(v.Nodes))
	}
	if v = buildAdvisoryView(m, &AdvisoryData{Library: "left-pad"}, 1, false); v.Verdict != AdvisoryAbsent || v.Deps == nil || v.Symbols == nil {
		t.Errorf("absent: %s", v.Verdict)
	}
}

func TestAdvisoryEndpoint(t *testing.T) {
	calls := 0
	snap := func(context.Context) ([]grove.SymbolRecord, []grove.Edge, error) {
		return []grove.SymbolRecord{sym("auth/hash.go", "hash", "function", 10)}, nil, nil
	}
	srv, err := NewServer(context.Background(), "/repo/demo", "test", snap, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	if code := getJSON(t, ts.URL+"/api/advisory?lib=x", nil); code != 501 {
		t.Errorf("no advisory function: %d", code)
	}
	srv.SetAdvisory(func(_ context.Context, lib, fn string) (*AdvisoryData, error) {
		calls++
		if lib != "golang.org/x/crypto" {
			return &AdvisoryData{Library: lib, Function: fn}, nil
		}
		return advisoryCalls(), nil
	})
	srv.SetBOMs(func(context.Context, SBOMAsk) (*SBOMData, error) {
		return &SBOMData{Incomplete: "pom.xml has no lockfile"}, nil
	}, nil, nil)
	var meta map[string]any
	getJSON(t, ts.URL+"/api/meta", &meta)
	if meta["canAdvisory"] != true {
		t.Errorf("meta: %v", meta)
	}
	q := url.Values{"lib": {"golang.org/x/crypto"}, "fn": {"GenerateFromPassword"}}
	var v AdvisoryGraph
	if code := getJSON(t, ts.URL+"/api/advisory?"+q.Encode(), &v); code != 200 || v.Verdict != AdvisoryCalls || v.Depth != 1 {
		t.Fatalf("advisory: %d %+v", code, v)
	}
	// Depth and tests are drawn from the same answer.
	q.Set("depth", "9")
	q.Set("tests", "1")
	v = AdvisoryGraph{}
	getJSON(t, ts.URL+"/api/advisory?"+q.Encode(), &v)
	if v.Depth != maxTransitiveDepth || !v.IncludeTests || calls != 1 {
		t.Errorf("depth %d, tests %v, %d calls", v.Depth, v.IncludeTests, calls)
	}
	// "Not in the build" says when the package list is not whole.
	v = AdvisoryGraph{}
	getJSON(t, ts.URL+"/api/advisory?lib=left-pad", &v)
	if v.Verdict != AdvisoryAbsent || v.SBOMIncomplete != "pom.xml has no lockfile" {
		t.Errorf("absent: %s %q", v.Verdict, v.SBOMIncomplete)
	}
	if code := getJSON(t, ts.URL+"/api/advisory?lib=+", nil); code != 400 {
		t.Errorf("no library: %d", code)
	}
}
