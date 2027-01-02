package parts

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPartitionThresholds(t *testing.T) {
	layout := func(count int, size int64, previous []Part) ([]Part, []source) {
		t.Helper()
		inv := inventory{sizes: map[string]int64{}}
		for i := 0; i < count; i++ {
			file := fmt.Sprintf("mod/%d.java", i)
			inv.Files = append(inv.Files, source{Path: file, Part: "mod"})
			inv.sizes[file] = size
		}
		inv.autoPartition(previous)
		var out []Part
		seen := map[string]bool{}
		for _, s := range inv.Files {
			if !seen[s.Part] {
				seen[s.Part] = true
				out = append(out, Part{Name: s.Part})
			}
		}
		return out, inv.Files
	}
	one, _ := layout(splitFiles, 1, nil)
	if len(one) != 1 || one[0].Name != "mod" {
		t.Fatal(one)
	}
	two, paths := layout(splitFiles+1, 1, one)
	if len(two) != 2 {
		t.Fatal(two)
	}
	retained, again := layout(splitFiles-1, 1, two)
	if len(retained) != 2 || !slices.Equal(paths[:splitFiles-1], again) {
		t.Fatal(retained)
	}
	merged, _ := layout(splitFiles/2, 1, retained)
	if len(merged) != 1 || merged[0].Name != one[0].Name {
		t.Fatal(merged)
	}
	big, _ := layout(8, splitBytes/4, nil)
	if len(big) < 2 {
		t.Fatal(big)
	}
	single, _ := layout(1, splitBytes*2, big)
	if len(single) != 1 {
		t.Fatal(single)
	}
	nested, old := layout(2000, 10, nil)
	same, fresh := layout(2000, 10, nested)
	if len(nested) != len(same) || !slices.Equal(old, fresh) {
		t.Fatal("layout drift")
	}
	// Literal suffixes cannot collide with a generated leaf or keep an
	// unrelated module split when its volume drops below the high mark.
	escaped := inventory{Files: []source{{Path: "mod#~0/a", Part: "mod#~0"}}, sizes: map[string]int64{}}
	escaped.autoPartition(nil)
	if escaped.Files[0].Part != "mod##~0" {
		t.Fatal(escaped.Files)
	}
	small, _ := layout(splitFiles-1, 1, []Part{{Name: escaped.Files[0].Part}})
	if len(small) != 1 {
		t.Fatal(small)
	}
}

func TestAutomaticLayoutLifecycle(t *testing.T) {
	s, dir := setup(t)
	opt := Options{Check: true, Resolver: true}
	add := func(i int) {
		write(t, dir, fmt.Sprintf("large/f%d.go", i), fmt.Sprintf("package large\nfunc F%d() int { return %d }\n", i, i))
	}
	write(t, dir, "peer/a.go", "package peer\nfunc Peer() {}\n")
	for i := 0; i < splitFiles; i++ {
		add(i)
	}
	first := update(t, s, dir, opt)
	if first.Parts != 2 {
		t.Fatal(first.Parts)
	}
	add(splitFiles)
	split := update(t, s, dir, opt)
	if split.Parsed != 1 || split.Parts != 3 || !slices.Equal(split.Removed, []string{"large"}) || slices.Contains(split.FactsChanged, "peer") {
		t.Fatal(split)
	}
	write(t, dir, "large/f2.go", "package large\nfunc F2() int { return 900 }\n")
	edit := update(t, s, dir, opt)
	if edit.Parsed != 1 || len(edit.FactsChanged) != 1 || !strings.HasPrefix(edit.FactsChanged[0], "large#~") {
		t.Fatal(edit)
	}
	must(t, os.Remove(filepath.Join(dir, fmt.Sprintf("large/f%d.go", splitFiles))))
	keep := update(t, s, dir, opt)
	if keep.Parts != 3 {
		t.Fatal(keep)
	}
	mirror, _ := setup(t)
	_, e := s.Sync(t.Context(), mirror, "")
	must(t, e)
	must(t, mirror.Verify(t.Context(), keep.Snapshot, dir, opt))
	if r := update(t, mirror, dir, opt); r.Mode != "reuse" || r.Snapshot != keep.Snapshot {
		t.Fatal(r)
	}
	fixed := opt
	fixed.Buckets = 1
	if r := update(t, s, dir, fixed); r.Parts != 2 || r.Parsed != 0 {
		t.Fatal(r)
	}
	fixed.Buckets = 3
	if r := update(t, s, dir, fixed); r.Parts != 4 || r.Parsed != 0 {
		t.Fatal(r)
	}
	for i := splitFiles / 2; i < splitFiles; i++ {
		must(t, os.Remove(filepath.Join(dir, fmt.Sprintf("large/f%d.go", i))))
	}
	if r := update(t, mirror, dir, opt); r.Parts != 2 || r.Deleted != splitFiles/2 {
		t.Fatal(r)
	}
	must(t, mirror.Verify(t.Context(), keep.Snapshot, "", opt))
}

func TestGeneratedJavaPackage(t *testing.T) {
	s, dir := setup(t)
	opt := Options{Check: true, Resolver: true}
	const file = "code/src/main/generated-src/com/extra/model/Child.java"
	const child = "/* package wrong; */\npackage com.model;\nclass Child extends Base { int n(){return 1;} }\n"
	write(t, dir, file, child)
	write(t, dir, "code/src/main/java/com/model/Base.java", "package com.model;\nclass Base {}\n")
	write(t, dir, "peer/src/main/java/com/other/Base.java", "package com.other;\nclass Base {}\n")
	check := func(r Result, want string) {
		t.Helper()
		hits, e := s.Query(t.Context(), r.Snapshot, "Base", "extends")
		must(t, e)
		if len(hits.References) != 1 || !strings.Contains(hits.References[0].To, want) || !strings.Contains(hits.References[0].From, file) {
			t.Fatal(hits)
		}
		_, m, e := s.Snapshot(r.Snapshot)
		must(t, e)
		st, e := s.load(t.Context(), m, 1)
		must(t, e)
		for _, u := range st {
			for _, e := range u.Links {
				if e.Type == "imports" && strings.Contains(e.To, "com.model.*") {
					t.Fatal("synthetic import persisted", e)
				}
			}
			for _, f := range u.Files {
				for _, sym := range f.Symbols {
					if slices.Contains(sym.Imports, "com.model.*") {
						t.Fatal("import leaked into facts")
					}
				}
			}
		}
	}
	check(update(t, s, dir, opt), "com/model/Base")
	// Legal whitespace between package components is outside the pinned
	// parser's declaration pattern. Preserve the resolver-only fallback.
	write(t, dir, file, strings.Replace(child, "com.model;", "com /* gap */ . model;", 1))
	check(update(t, s, dir, opt), "com/model/Base")
	write(t, dir, file, strings.Replace(child, "return 1", "return 2", 1))
	check(update(t, s, dir, opt), "com/model/Base")
	write(t, dir, file, strings.Replace(child, "package com.model;", "package com.model;\nimport com.other.Base;", 1))
	check(update(t, s, dir, opt), "com/other/Base")
	write(t, dir, file, strings.Replace(child, "package com.model;", "package com.other;", 1))
	check(update(t, s, dir, opt), "com/other/Base")
}
