package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

// A type-level answer's edit sites are the type's code references in the
// files the graph ties to it (import, implements, field and parameter types,
// casts, a qualified nested type), never its comments or strings
// (jackson-core BufferRecyclerPool, 2026-11-28: 1 edit site for a rename
// with 37 code sites).
func TestTypeReferenceSites(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"pool/Pool.java": "package pool;\n/** A Pool of things. */\npublic interface Pool<P extends Pool.WithPool<P>> {\n  interface WithPool<P> {}\n}\n",
		"app/Factory.java": "package app;\nimport pool.Pool;\n// Pool is configured here\npublic class Factory implements Pool.WithPool<Factory> {\n" +
			"  protected Pool<Factory> pool;\n  String name = \"Pool\";\n  void set(Pool<Factory> p, Pool<Factory> q) { Object o = (Pool<Factory>) p; }\n}\n",
		"other/Unrelated.java": "package other;\nclass Unrelated { Pool p; }\n",
	}
	for p, src := range files {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{Root: dir}
	r := &grove.ChangeImpactResult{
		Query:        "Pool",
		Completeness: "type-level",
		Declarations: []grove.SymbolRecord{{Name: "Pool", FilePath: "pool/Pool.java", Span: grove.SpanInfo{Start: 3, End: 5}}},
		Callers:      []grove.SymbolRecord{{Name: "Factory", FilePath: "app/Factory.java", Span: grove.SpanInfo{Start: 4, End: 8}}},
	}
	c := newEditCollector(dir)
	c.addDecl(r.Declarations[0])
	h.typeReferenceSites(context.Background(), r, c, "Pool")
	rows, keys := c.finish()
	got := strings.Join(rows, "\n")
	for _, want := range []string{
		"app/Factory.java:2:", // import
		"app/Factory.java:4:", // implements Pool.WithPool
		"app/Factory.java:5:", // field type
		"app/Factory.java:7:", // parameters and cast
		"pool/Pool.java:3:",   // declaration and its own bound
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s:\n%s", want, got)
		}
	}
	if n := strings.Count(got, "app/Factory.java:7:"); n != 3 {
		t.Errorf("line 7 has 3 references, got %d:\n%s", n, got)
	}
	for _, bad := range []string{"Factory.java:3:", "Factory.java:6:", "Pool.java:2:", "Unrelated.java"} {
		if strings.Contains(got, bad) {
			t.Errorf("%s is a comment, a string or an untied file:\n%s", bad, got)
		}
	}
	// The untied file's line is left for the partition, and a type-level
	// answer files it as undecided, not as another symbol's.
	out := map[string]any{"completeness": "type-level"}
	h.attachEditSites(context.Background(), out, r, c, "Pool", nil)
	other := strings.Join(anyStrings(out["otherMentions"]), "\n")
	if strings.Contains(other, "naming another Pool") || !strings.Contains(other, "other/Unrelated.java:2:") {
		t.Errorf("partition wrong:\n%s", other)
	}
	_ = keys
}

// A method answer is unchanged: typeReferenceSites adds nothing.
func TestTypeReferenceSitesOnlyForTypeLevel(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\ntype T struct{}\nvar x T\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &Handler{Root: dir}
	r := &grove.ChangeImpactResult{Completeness: "closed", Declarations: []grove.SymbolRecord{{Name: "T", FilePath: "a.go", Span: grove.SpanInfo{Start: 2}}}}
	c := newEditCollector(dir)
	h.typeReferenceSites(context.Background(), r, c, "T")
	if c.count() != 0 {
		t.Errorf("closed answer got %d type references", c.count())
	}
}

func anyStrings(v any) []string {
	var out []string
	switch s := v.(type) {
	case []string:
		return s
	case []any:
		for _, x := range s {
			if t, ok := x.(string); ok {
				out = append(out, t)
			}
		}
	}
	return out
}
