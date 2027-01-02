package parts

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Construct a flat manifest, including its inline routing filters. A
// legacy replica can seed pages without rereading any files from source.
func TestManifestMigrationAndHistory(t *testing.T) {
	s, dir := setup(t)
	dst, _ := setup(t)
	ctx := t.Context()
	for i := 0; i < 245; i++ {
		write(t, dir, fmt.Sprintf("pkg%03d/x.go", i), fmt.Sprintf("package x\nfunc Read%d() int { return 1 }", i))
	}
	initial := update(t, s, dir, Options{})
	_, m, err := s.Snapshot(initial.Snapshot)
	must(t, err)
	data, err := json.Marshal(m)
	must(t, err)
	if len(data) <= inlineLimit {
		t.Fatal("fixture too small")
	}
	flat, err := s.put(data)
	must(t, err)
	must(t, s.atomic("CURRENT", []byte(flat+"\n")))
	first, err := s.Sync(ctx, dst, "")
	must(t, err)
	if first.Snapshot != flat {
		t.Fatal(first)
	}
	write(t, dir, "pkg003/x.go", "package x\nfunc Read3() int { return 2 }")
	edited := update(t, s, dir, Options{Check: true})
	raw, err := s.read(edited.Snapshot)
	must(t, err)
	var root manifestRoot
	must(t, json.Unmarshal(raw, &root))
	if root.Format != pagedFormat || len(root.Pages) < 3 {
		t.Fatal(root)
	}
	delta, err := s.Sync(ctx, dst, "")
	must(t, err)
	if delta.LocalPages == 0 || delta.Bytes >= first.Bytes {
		t.Fatal(delta)
	}
	must(t, dst.Verify(ctx, flat, "", Options{}))
	must(t, dst.Verify(ctx, edited.Snapshot, dir, Options{}))
	_, want, err := s.Snapshot(edited.Snapshot)
	must(t, err)
	_, got, err := dst.Snapshot("")
	must(t, err)
	if !reflect.DeepEqual(want, got) {
		t.Fatal("replica changed paged manifest")
	}
	// A fresh receiver must collect missing pages from intermediate revisions.
	write(t, dir, "pkg019/x.go", "package x\nfunc Read19() int { return 3 }")
	latest := update(t, s, dir, Options{})
	fresh, _ := setup(t)
	_, err = s.Sync(ctx, fresh, "")
	must(t, err)
	for _, id := range []string{flat, edited.Snapshot, latest.Snapshot} {
		must(t, fresh.Verify(ctx, id, "", Options{}))
	}
	root.Size++
	malformed, err := json.Marshal(root)
	must(t, err)
	k, err := s.put(malformed)
	must(t, err)
	if _, _, err = s.Snapshot(k); err == nil {
		t.Fatal("wrong size")
	}
	must(t, os.WriteFile(filepath.Join(dst.dir, root.Pages[0]), []byte("damaged"), 0600))
	if _, _, err = dst.Snapshot(""); err == nil {
		t.Fatal("damaged page accepted")
	}
	if _, err = s.Sync(ctx, dst, ""); err == nil {
		t.Fatal("sync ignored damaged parent")
	}
	id, err := dst.head()
	must(t, err)
	if id != edited.Snapshot {
		t.Fatal("published on failure")
	}
	must(t, dst.Verify(ctx, flat, "", Options{}))
}

func TestJavaRowSelection(t *testing.T) {
	const d = "D\tapp/A.java\t1:1\tA#go()\tgo\nD\tapp/B.java\t1:1\tB#go()\tgo\n"
	a := &javaOutput{Facts: []byte(d + "C\tA#go()\t3:2\tLib#x()\t0\n"), Slots: []string{"dep"}}
	b := &javaOutput{Facts: []byte(d + "C\tB#go()\t2:1\tLib#y()\t0\n"), Slots: a.Slots}
	changed := map[string]bool{}
	parts := map[string]string{"app/A.java": "a", "app/B.java": "b"}
	if !changedJavaCallers(a, b, parts, changed) || !changed["a"] || !changed["b"] {
		t.Fatal(changed)
	}
	for _, other := range []*javaOutput{
		{Facts: b.Facts, Slots: []string{"other"}},
		{Facts: []byte(d + "D\tapp/C.java\t1:1\tC#go()\tgo\n"), Slots: a.Slots},
		{Facts: []byte(d + "C\tX#go()\t2:1\tLib#y()\t0\n"), Slots: a.Slots},
	} {
		if changedJavaCallers(a, other, parts, changed) {
			t.Fatal("unsafe narrowing")
		}
	}
}
