package parts

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/provasign/grove/pkg/backend"
)

func TestJavaEvidenceSharedAndSplitTasks(t *testing.T) {
	file := func(name string) record {
		sym := backend.Symbol{ID: name, FilePath: name, Name: "run", Kind: "method"}
		sym.Span.Start = 1
		return record{Source: source{Path: name}, Symbols: []backend.Symbol{sym}}
	}
	base := state{
		"open":  {Files: []record{file("A"), file("B")}},
		"split": {Files: []record{file("C")}},
		"dep":   {Files: []record{file("D")}},
		"other": {Files: []record{file("E")}},
	}
	m := &javaModel{Order: []javaTask{
		{Task: "a", Files: []string{"A", "C"}, Classpath: []javaEntry{{Task: "d"}}},
		{Task: "b", Files: []string{"B"}},
		{Task: "d", Files: []string{"D"}, Classpath: []javaEntry{{Task: "e"}}},
		{Task: "e", Files: []string{"E"}},
	}}
	decl := func(name string) string { return "D\t" + name + "\t1:1\t" + name + "\trun\n" }
	copies := map[string]*javaOutput{
		"a": {Slots: []string{"d"}, Facts: []byte(decl("A") + decl("C") + "C\tC\t1:3\tA\t-1\nC\tA\t1:7\tmissing\t0\n")},
		"b": {Facts: []byte(decl("B") + "C\tB\t1:4\tB\t-1\n")},
		"d": {Slots: []string{"e"}, Facts: []byte(decl("D") + "C\tD\t1:5\tE\t0\n")},
		"e": {Facts: []byte(decl("E") + "C\tE\t1:6\tE\t-1\n")},
	}
	var old JavaSnapshot
	_, err := linkJava(base, copies, &old)
	must(t, err)
	if old.CallSites != 4 || old.UnmappedSites != 1 {
		t.Fatal(old)
	}
	now := maps.Clone(copies)
	now["a"] = &javaOutput{Slots: []string{"d"}, Facts: []byte(decl("A") + decl("C") + "C\tC\t1:3\tA\t-1\nC\tA\t1:7\tD\t0\n")}
	var want, got JavaSnapshot
	full, err := linkJava(base, now, &want)
	must(t, err)
	unread := map[string]string{"split": "x", "dep": "y", "other": "z"}
	plan := javaEvidenceTasks(m, base, unread, map[string]*javaOutput{"a": copies["a"]})
	if !maps.Equal(plan.callers, map[string]bool{"a": true, "b": true}) || !maps.Equal(plan.needed, map[string]bool{"a": true, "b": true, "d": true}) {
		t.Fatal(plan)
	}
	delete(now, "e")
	scoped, err := plan.linkJavaEvidence(base, now, &old, &got)
	must(t, err)
	if !reflect.DeepEqual(got, want) || got.CallSites != 5 || got.UnmappedSites != 0 ||
		!slices.Equal(full["open"].Links, scoped["open"].Links) {
		t.Fatal(got, want, scoped["open"].Links)
	}
	for name := range unread {
		if scoped[name] != base[name] {
			t.Fatal("replaced deferred part", name)
		}
	}
	old.UnmappedSites = 0
	if _, err := plan.linkJavaEvidence(base, now, &old, &got); err == nil {
		t.Fatal("accepted impossible prior call counts")
	}
}

func TestScopedOrderingAndEndpoints(t *testing.T) {
	rec := func(path string, ids ...string) record {
		f := record{Source: source{Path: path}}
		for _, id := range ids {
			sym := backend.Symbol{ID: id + "@hash", BlobSHA: "hash", FilePath: path}
			sym.Span.Start = 1
			f.Symbols = append(f.Symbols, sym)
		}
		return f
	}
	st := state{"left": {Files: []record{rec("z", "discard"), rec("a", "y", "x", "z")}}, "right": {Files: []record{rec("b", "caller")}}}
	st["left"].Files[1].Symbols[0].Span.Start = 2
	syms, err := st.orderedSymbols()
	must(t, err)
	var ids []string
	for i := range syms {
		ids = append(ids, syms[i].ID)
	}
	if !slices.Equal(ids, []string{"x@hash", "z@hash", "y@hash", "caller@hash", "discard@hash"}) {
		t.Fatal(ids)
	}
	scope := backend.Scope{Owners: []string{"caller@hash", "file:a"}, Edges: []backend.Edge{{From: "caller@hash", To: "x@hash"}}}
	fresh := &st["right"].Files[0]
	d, err := st.scopeDictionary(scope, []*record{fresh})
	must(t, err)
	if len(d.encode) != 2 || d.owner["file:a"] != "left" || d.owner["caller@hash"] != "right" || d.stable("x@hash") != "sym:x" || d.stable("external") != "raw:external" {
		t.Fatal(d)
	}
	st["left"].Files[0].Symbols[0].ID = "caller@hash"
	if _, err := st.scopeDictionary(backend.Scope{}, []*record{fresh}); err == nil {
		t.Fatal("accepted duplicate fresh ID")
	}
}
