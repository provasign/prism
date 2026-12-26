package linkserver

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const frameworkKey = "npm:testkit#expect"

// heavyBundle has a test function used 5 times in each of n files, beside
// one ordinary reference and one call across a boundary in each.
func heavyBundle(n int) Bundle {
	b := Bundle{Format: FormatVersion, Repo: "example.org/app", SHA: "c1", Ref: "main", Dependencies: []Dependency{{Ecosystem: "npm", Name: "testkit", Evidence: "locked"}}}
	for f := 0; f < n; f++ {
		file := fmt.Sprintf("src/f%05d.test.ts", f)
		for l := 1; l <= 5; l++ {
			b.Refs = append(b.Refs, Site{Key: frameworkKey, File: file, Line: l * 10, Col: 3, From: "case", Test: true, Dep: 1, Text: "expect(value" + strings.Repeat("x", 100) + ").toBe(1)"})
		}
		b.Refs = append(b.Refs, Site{Key: "npm:lib#call", File: file, Line: 99, Text: "call()"},
			Site{Key: "http:GET /x", File: file, Line: 100, Target: "orders"}, Site{Key: "http:GET /x", File: file, Line: 101, Target: "other"})
	}
	return b
}

func TestCompactFoldsAndTheServerUnfolds(t *testing.T) {
	const files = 1500
	b := heavyBundle(files)
	before, size := len(b.Refs), b.size()
	b.Compact()
	if got := len(b.Refs); got != files*4 {
		t.Fatalf("%d records, want one per file for the heavy symbol and the others as they were (%d)", got, files*4)
	}
	if b.RefCount() != before || b.size() > size/2 {
		t.Fatalf("references %d of %d, size %d of %d", b.RefCount(), before, b.size(), size)
	}
	if again := len(b.Refs); func() int { b.Compact(); return len(b.Refs) }() != again {
		t.Fatal("folding twice changed the bundle")
	}
	s, _ := Open(t.TempDir())
	if err := s.Put(b); err != nil {
		t.Fatal(err)
	}
	sites := s.Consumers(ConsumersRequest{Keys: []string{frameworkKey}}).Repos[0].Sites
	if len(sites) != files*5 {
		t.Fatalf("the server answers %d sites, want %d", len(sites), files*5)
	}
	for i, st := range sites[:5] {
		if st.File != "src/f00000.test.ts" || st.Line != (i+1)*10 || st.Also != nil || !st.Test || st.Dep != 1 {
			t.Fatalf("site %d: %+v", i, st)
		}
	}
}

// A repository no fixed limit fits is folded further.
func TestCompactReachesItsTarget(t *testing.T) {
	b := heavyBundle(300) // 1,500 uses: under the first threshold
	size := b.size()
	b.compactTo(compactAbove, size*2/3)
	if b.size() > size*2/3 || b.RefCount() != 300*8 {
		t.Fatalf("size %d of %d, %d references", b.size(), size, b.RefCount())
	}
	for _, r := range b.Refs {
		if IsBoundaryKey(r.Key) && len(r.Also) > 0 {
			t.Fatalf("a call across a boundary was folded: %+v", r)
		}
	}
}

// A server from before format 7 is sent every line, unless it would refuse
// the symbol: then the files are kept.
func TestDowngradeWritesFoldedSitesOut(t *testing.T) {
	b := heavyBundle(1500)
	want := map[string]bool{}
	for _, r := range b.Refs {
		want[fmt.Sprint(r.Key, r.File, r.Line)] = true
	}
	b.Compact()
	b.Downgrade(6)
	got := map[string]bool{}
	for _, r := range b.Refs {
		if r.Also != nil {
			t.Fatalf("a format 6 bundle holds a folded site: %+v", r)
		}
		got[fmt.Sprint(r.Key, r.File, r.Line)] = true
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%d sites, want %d", len(got), len(want))
	}
	b = heavyBundle(5000) // 25,000 uses
	b.Compact()
	b.Downgrade(6)
	n := 0
	for _, r := range b.Refs {
		if r.Key == frameworkKey {
			n++
		}
	}
	if n != 5000 {
		t.Fatalf("%d records of a symbol an older server refuses above %d, want one per file", n, maxRefsPerKeyBefore7)
	}
}
