package linkserver

import (
	"context"
	"strings"
	"testing"
)

// A damaged repository never makes a copy look good, never replaces what the
// copy had in order, and never keeps the others from being copied.
func TestCopyOfADamagedRepository(t *testing.T) {
	ctx := context.Background()
	const bad, next = "a/bad", "b/next"
	refs := refsKey(slug(bad))
	bundle := func(b Blob) string {
		t.Helper()
		keys, err := b.List(ctx, slug(bad)+"/c1")
		for _, k := range keys {
			if strings.HasSuffix(k, ".json") {
				return k
			}
		}
		t.Fatalf("no bundle in %v: %v", keys, err)
		return ""
	}
	put := func(b Blob, key, text string) {
		t.Helper()
		if err := b.Put(ctx, key, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	read := func(b Blob, key string) string {
		data, _, err := b.Get(ctx, key, "")
		if err != nil {
			return err.Error()
		}
		return string(data)
	}
	for _, c := range []struct {
		name    string
		earlier bool
		damage  func(src, dst Blob)
		said    string
		good    bool // the copy has the repository in order
	}{
		{"refs, first copy", false, func(src, _ Blob) { put(src, refs, "nonsense") }, "copied as it is", false},
		{"refs, over a good copy", true, func(src, _ Blob) { put(src, refs, "nonsense") }, "the earlier copy was kept", true},
		{"refs and bundle, over a good copy", true, func(src, _ Blob) { put(src, refs, ""); put(src, bundle(src), "nonsense") }, "the earlier copy was kept", true},
		{"refs, over a damaged copy", true, func(src, dst Blob) { put(src, refs, "nonsense"); put(dst, refs, "{") }, "copied as it is", false},
		{"refs in both, and a bundle that differs", true, func(src, dst Blob) {
			put(src, refs, "nonsense")
			put(src, bundle(src), "nonsense")
			put(dst, refs, "{")
		}, "copied as it is", false},
		{"bundle of the copy", true, func(_, dst Blob) { put(dst, bundle(dst), "nonsense") }, "different content", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			src, dst := mustFS(t), mustFS(t)
			s := mustStore(t, src, Options{})
			mustPut(t, s, oneUse(bad, "c1", "main"))
			if c.earlier {
				if _, err := Copy(ctx, src, dst); err != nil {
					t.Fatal(err)
				}
			}
			mustPut(t, s, oneUse(next, "c2", "main"))
			had := read(dst, refs)
			c.damage(src, dst)
			kept := ""
			if c.earlier {
				kept = read(dst, bundle(dst))
			}
			// Again and again: a second backup says it as the first did.
			for range 2 {
				_, err := Copy(ctx, src, dst)
				if err == nil || !strings.Contains(err.Error(), slug(bad)+"/") || !strings.Contains(err.Error(), c.said) || strings.Contains(err.Error(), slug(next)+"/") {
					t.Fatalf("copy: %v", err)
				}
			}
			if c.good && read(dst, refs) != had || c.earlier && read(dst, bundle(dst)) != kept {
				t.Error("what the copy had was replaced")
			}
			there := mustStore(t, dst, Options{})
			if r := there.refsOf(next); r.Latest != "c2" {
				t.Errorf("the other repository: %+v", r)
			}
			if _, _, problems, err := there.Check(ctx); err != nil || (len(problems) == 0) != c.good {
				t.Errorf("check: %v %v", problems, err)
			}
			// To restore from it says the same.
			_, err := Copy(ctx, dst, mustFS(t))
			if (err == nil) != c.good || err != nil && !strings.Contains(err.Error(), slug(bad)+"/") {
				t.Errorf("restore: %v", err)
			}
		})
	}
	// Once repaired, the source replaces what was copied as it was.
	src, dst := mustFS(t), mustFS(t)
	mustPut(t, mustStore(t, src, Options{}), oneUse(bad, "c1", "main"))
	good := read(src, refs)
	put(src, refs, "nonsense")
	if _, err := Copy(ctx, src, dst); err == nil {
		t.Error("damaged refs were not reported")
	}
	put(src, refs, good)
	if _, err := Copy(ctx, src, dst); err != nil {
		t.Error(err)
	}
	if _, _, problems, err := mustStore(t, dst, Options{}).Check(ctx); err != nil || len(problems) != 0 {
		t.Errorf("after the repair: %v %v", problems, err)
	}
}
