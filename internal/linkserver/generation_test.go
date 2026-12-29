package linkserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func generation(line int) Bundle {
	b := oneUse("app", "v1.2", "main")
	b.Refs[0].Line = line
	return b
}

func wantLine(t *testing.T, s *Store, ref string, line int) {
	t.Helper()
	got := s.Consumers(ConsumersRequest{Keys: []string{libF}, Refs: map[string]string{"app": ref}})
	if len(got.Repos) != 1 || len(got.Repos[0].Sites) != 1 || got.Repos[0].Sites[0].Line != line {
		t.Fatalf("want line %d on %q, got %+v", line, ref, got)
	}
}

// Fail each write independently. The two objects may arrive in
// either order. Also exercise a lost acknowledgement of the final swap.
type failGeneration struct {
	Blob
	fail string
}

var errInjectedWrite = errors.New("injected write failure")

func (f failGeneration) Put(ctx context.Context, k string, b []byte) error {
	if strings.HasSuffix(k, ".keys") && f.fail == "keys" {
		return errInjectedWrite
	}
	return f.Blob.Put(ctx, k, b)
}

func (f failGeneration) PutIf(ctx context.Context, k string, b []byte, tag string) (string, error) {
	step := "bundle"
	if k == refsKey("app") {
		r, _ := parseRefs(b)
		switch {
		case tag == "":
			step = "claim"
		case len(r.Uploads) > 0:
			step = "reserve"
		default:
			step = "publish"
		}
	}
	if step == f.fail || f.fail == "abandoned" && step == "publish" {
		if step == "publish" && f.fail != "abandoned" {
			// The cleanup CAS releases the lease without publishing.
			r, _ := parseRefs(b)
			old, _ := plainJSON(generation(1))
			if r.Digests["v1.2"] == bundleDigest(old) {
				return f.Blob.PutIf(ctx, k, b, tag)
			}
		}
		return "", errInjectedWrite
	}
	out, err := f.Blob.PutIf(ctx, k, b, tag)
	if step == "publish" && f.fail == "lost" && err == nil {
		return "", errInjectedWrite
	}
	return out, err
}

func TestGenerationFailedWrite(t *testing.T) {
	ctx := t.Context()
	for _, step := range []string{"claim", "reserve", "bundle", "keys", "publish", "abandoned", "lost"} {
		t.Run(step, func(t *testing.T) {
			fs := mustFS(t)
			s := mustStore(t, fs, Options{})
			if step != "claim" {
				mustPut(t, s, generation(1))
			}
			s.blob = failGeneration{fs, step}
			if err := s.Put(generation(2)); !errors.Is(err, errInjectedWrite) {
				t.Fatalf("failure: %v", err)
			}
			fresh := mustStore(t, fs, Options{})
			if step == "claim" {
				if keys, _ := fs.List(ctx, "app/"); len(keys) != 0 {
					t.Fatal(keys)
				}
				return
			}
			line := 1
			if step == "lost" {
				line = 2
			}
			wantLine(t, fresh, "", line)
			sound(t, fresh)
			if step == "abandoned" {
				if _, err := fresh.Prune(ctx, "app", 100); err != nil {
					t.Fatal(err)
				}
				if keys, _ := fs.List(ctx, "app/"); len(keys) != 5 {
					t.Fatalf("pruned before expiry: %v", keys)
				}
				if err := fresh.editMarks(ctx, "app", func(r *refsFile) error {
					for id, l := range r.Uploads {
						l.At = time.Now().Add(-2 * removalLease).UnixMilli()
						r.Uploads[id] = l
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			// Routine retention has no bucket listing. An expired lease must
			// identify the abandoned files even when no manual prune runs.
			if step == "abandoned" {
				if _, err := fresh.prune(ctx, "app", 100, false); err != nil {
					t.Fatal(err)
				}
			} else if step == "lost" {
				if _, err := fresh.Prune(ctx, "app", 100); err != nil {
					t.Fatal(err)
				}
			}
			if keys, _ := fs.List(ctx, "app/"); len(keys) != 3 {
				t.Fatalf("cleanup: %v", keys)
			}
			wantLine(t, mustStore(t, fs, Options{}), "", line)
		})
	}
}

type atPublication struct {
	Blob
	before func()
}

func (x *atPublication) PutIf(ctx context.Context, k string, b []byte, tag string) (string, error) {
	if k == refsKey("app") && x.before != nil {
		if r, ok := parseRefs(b); ok && len(r.Uploads) == 0 && r.Latest != "" {
			f := x.before
			x.before = nil
			f()
		}
	}
	return x.Blob.PutIf(ctx, k, b, tag)
}

func TestGenerationConcurrentReplacement(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	a, b := mustStore(t, fs, Options{}), mustStore(t, fs, Options{})
	mustPut(t, a, generation(1))
	hook := &atPublication{Blob: fs}
	a.blob = hook
	hook.before = func() {
		keys, _ := fs.List(ctx, "app/")
		if len(keys) != 5 {
			t.Fatalf("staged objects: %v", keys)
		}
		if _, err := b.Prune(ctx, "app", 1); err != nil {
			t.Fatal(err)
		}
		if after, _ := fs.List(ctx, "app/"); len(after) != 5 {
			t.Fatalf("pruned a live upload: %v", after)
		}
		wantLine(t, mustStore(t, fs, Options{}), "", 1)
		mustPut(t, b, generation(3))
		wantLine(t, mustStore(t, fs, Options{}), "", 3)
	}
	mustPut(t, a, generation(2))
	if hook.before != nil {
		t.Fatal("missed publication")
	}
	fresh := mustStore(t, fs, Options{})
	wantLine(t, fresh, "", 2)
	sound(t, fresh)
	// The last of the overlapping writers must finish deferred cleanup.
	if keys, _ := fs.List(ctx, "app/"); len(keys) != 3 {
		t.Fatal(keys)
	}
	mustPut(t, a, generation(4))
	if err := b.DeleteCommit(ctx, "app", "v1.2"); err != nil {
		t.Fatal(err)
	}
	if keys, _ := fs.List(ctx, "app/"); len(keys) != 1 || keys[0] != refsKey("app") {
		t.Fatal(keys)
	}
}

func TestGenerationBackupDuringReplacement(t *testing.T) {
	ctx := t.Context()
	fs, backup, restore := mustFS(t), mustFS(t), mustFS(t)
	s := mustStore(t, fs, Options{})
	mustPut(t, s, generation(1))
	// The source bytes are already in hand when the writer removes the old
	// generation. The backup can finish publishing that exact snapshot.
	key := keysKey("app", "v1.2", s.refsOf("app").Digests["v1.2"])
	hook := &onceBlob{Blob: fs, after: map[string]func(){"GET " + key: func() { mustPut(t, s, generation(2)) }}}
	if n, err := Copy(ctx, hook, backup); err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
	wantLine(t, s, "", 2)
	if _, err := Copy(ctx, backup, restore); err != nil {
		t.Fatal(err)
	}
	for _, dst := range []Blob{backup, restore} {
		snapshot := mustStore(t, dst, Options{})
		sound(t, snapshot)
		wantLine(t, snapshot, "", 1)
	}
	// A damaged source cannot replace the destination's healthy refs.
	if err := fs.Put(ctx, s.refsOf("app").bundle("app", "v1.2"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, _, p, err := s.Check(ctx); err != nil || len(p) == 0 {
		t.Fatalf("check: %v %v", p, err)
	}
	if _, err := Copy(ctx, fs, backup); err == nil {
		t.Fatal("copied incorrect bytes")
	}
	wantLine(t, mustStore(t, backup, Options{}), "", 1)
}

type afterBundleRead struct {
	Blob
	key   string
	after func()
}

func (x *afterBundleRead) GetRange(ctx context.Context, k string, o, n int64) ([]byte, error) {
	data, err := x.Blob.GetRange(ctx, k, o, n)
	if k == x.key && x.after != nil {
		f := x.after
		x.after = nil
		f()
	}
	return data, err
}
func TestGenerationResumeInterruptedCleanup(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	s := mustStore(t, fs, Options{})
	mustPut(t, s, generation(1))
	// Simulate the state after refs dropped a commit but deleting its
	// objects failed. A new upload takes over the abandoned mark.
	if err := s.editMarks(ctx, "app", func(r *refsFile) error {
		r.History, r.Refs, r.Digests, r.Latest = nil, nil, nil, ""
		r.Removing = map[string]removal{"v1.2": {By: "abandoned"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	mustPut(t, s, generation(2))
	if files, err := fs.List(ctx, "app/"); err != nil || len(files) != 3 {
		t.Fatalf("abandoned removal left files: %v %v", files, err)
	}
	wantLine(t, mustStore(t, fs, Options{}), "", 2)
}

func TestGenerationLateIndexRebuild(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	writer := mustStore(t, fs, Options{})
	mustPut(t, writer, generation(1))
	reader := mustStore(t, fs, Options{})
	e := reader.entry("app")
	old := keysKey("app", "v1.2", e.refs.Digests["v1.2"])
	if err := fs.Delete(ctx, old); err != nil {
		t.Fatal(err)
	}
	// The reader has fetched the old bundle when a replacement sweeps
	// its files. Finishing the read must not recreate that old index.
	hook := &afterBundleRead{fs, e.cur, func() { mustPut(t, writer, generation(2)) }}
	reader.blob = hook
	if sm := reader.readSummary(ctx, e); sm == nil || hook.after != nil {
		t.Fatal("missed concurrent replacement")
	}
	if files, err := fs.List(ctx, "app/"); err != nil || len(files) != 3 {
		t.Fatalf("late reader resurrected a file: %v %v", files, err)
	}
	wantLine(t, mustStore(t, fs, Options{}), "", 2)
}

func TestGenerationLateReadAndNondefaultCache(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	s := mustStore(t, fs, Options{})
	mustPut(t, s, generation(1))
	key := s.refsOf("app").bundle("app", "v1.2")
	s.blob = &afterBundleRead{fs, key, func() { mustPut(t, s, generation(2)) }}
	if s.load(ctx, key) == nil {
		t.Fatal("late load failed")
	}
	replica := mustStore(t, fs, Options{})
	for i := 2; i <= 4; i++ {
		b := generation(i)
		if i > 2 {
			b.Ref, b.SHA = "dev", "dev1"
			mustPut(t, s, b)
		}
		if err := fs.Delete(ctx, keysKey("app", b.SHA, s.refsOf("app").Digests[b.SHA])); err != nil {
			t.Fatal(err)
		}
		if err := replica.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		wantLine(t, replica, b.Ref, i)
		wantLine(t, s, b.Ref, i)
	}
}

func TestGenerationRetainedHistory(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	s := mustStore(t, fs, Options{})
	mustPut(t, s, generation(1))
	mustPut(t, s, generation(2))
	mustPut(t, s, oneUse("app", "next", "main"))
	// A retained key index cannot stand in for a missing non-tip bundle.
	selected := s.refsOf("app").bundle("app", "v1.2")
	if err := fs.Delete(ctx, selected); err != nil {
		t.Fatal(err)
	}
	if _, _, p, err := s.Check(ctx); err != nil || len(p) != 1 || p[0].Key != selected || !strings.Contains(p[0].Issue, "history") {
		t.Fatalf("retained history: %+v, %v", p, err)
	}
	dst := mustFS(t)
	if _, err := Copy(ctx, fs, dst); err == nil || !strings.Contains(err.Error(), selected) {
		t.Fatalf("backup: %v", err)
	}
	if _, _, err := dst.Get(ctx, refsKey("app"), ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("published incomplete backup: %v", err)
	}
}

func TestGenerationLegacyStore(t *testing.T) {
	ctx := t.Context()
	for _, recorded := range []bool{false, true} {
		fs := mustFS(t)
		legacy := bundleKey("app", "v1.2")
		data, _ := plainJSON(generation(1))
		refs := refsFile{Repo: "app", Refs: map[string]string{"main": "v1.2"}, Latest: "v1.2"}
		if recorded {
			refs.History = []string{"v1.2"}
			refs.Digests = map[string]string{"v1.2": etagOf(data)}
		}
		raw, _ := json.Marshal(refs)
		if err := fs.Put(ctx, legacy, data); err != nil {
			t.Fatal(err)
		}
		if err := fs.Put(ctx, refsKey("app"), raw); err != nil {
			t.Fatal(err)
		}
		s := mustStore(t, fs, Options{})
		wantLine(t, s, "", 1)
		sound(t, s)
		mustPut(t, s, generation(2))
		// An old server looks at the now retired fixed path. Its unpublished
		// write there must never be visible through a new digest.
		if _, _, err := fs.Get(ctx, legacy, ""); !errors.Is(err, ErrNotFound) {
			t.Fatalf("fixed path was not retired: %v", err)
		}
		oldWrite, _ := plainJSON(generation(3))
		if err := fs.Put(ctx, legacy, oldWrite); err != nil {
			t.Fatal(err)
		}
		wantLine(t, mustStore(t, fs, Options{}), "", 2)
		if _, err := s.Prune(ctx, "app", 100); err != nil {
			t.Fatal(err)
		}
		if _, _, err := fs.Get(ctx, legacy, ""); !errors.Is(err, ErrNotFound) {
			t.Fatal("legacy object remains")
		}
		sound(t, s)
	}
}

func TestGenerationConcurrentDeletion(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	s, other := mustStore(t, fs, Options{}), mustStore(t, fs, Options{})
	mustPut(t, s, generation(1))

	// The check for an identical bundle loses the old file after PutIf
	// reports a conflict. The upload must reacquire its reservation.
	bundle := s.refsOf("app").bundle("app", "v1.2")
	hook := &onceBlob{Blob: fs, before: map[string]func(){"GET " + bundle: func() {
		if err := other.DeleteCommit(ctx, "app", "v1.2"); err != nil {
			t.Fatal(err)
		}
	}}}
	s.blob = hook
	mustPut(t, s, generation(1))
	if len(hook.before) != 0 {
		t.Fatal("missed verification read")
	}
	sound(t, s)
	wantLine(t, mustStore(t, fs, Options{}), "", 1)

	// DeleteRepo wins immediately after DeleteCommit locates the repo.
	// The command must return its ordinary missing-repository error.
	hook.after = map[string]func(){"GET " + refsKey("app"): func() {
		if _, err := other.DeleteRepo(ctx, "app"); err != nil {
			t.Fatal(err)
		}
	}}
	if err := s.DeleteCommit(ctx, "app", "v1.2"); !errors.Is(err, errGone) {
		t.Fatalf("delete after repo removal: %v", err)
	}
}

func TestGenerationAutomaticCleanup(t *testing.T) {
	for _, keep := range []int{0, 20} {
		fs := mustFS(t)
		s := mustStore(t, fs, Options{Keep: keep})
		for i := 1; i <= 30; i++ {
			b := generation(i)
			b.Created = fmt.Sprintf("2026-12-%02dT00:00:00Z", i)
			mustPut(t, s, b)
		}
		keys, err := fs.List(t.Context(), "app/")
		if err != nil || len(keys) != 3 {
			t.Fatalf("keep=%d: left %d objects: %v", keep, len(keys), err)
		}
		fresh := mustStore(t, fs, Options{})
		wantLine(t, fresh, "", 30)
		sound(t, fresh)
	}
}

func TestGenerationReaderAndBackupRetryAfterCleanup(t *testing.T) {
	ctx := t.Context()
	fs, dst := mustFS(t), mustFS(t)
	s := mustStore(t, fs, Options{})
	mustPut(t, s, generation(1))
	reader := mustStore(t, fs, Options{})
	old := s.refsOf("app").bundle("app", "v1.2")
	// The backup has read refs but not the bytes. The reader has the old
	// key table. Both must recover even though the old files are gone.
	hook := &onceBlob{Blob: fs, before: map[string]func(){"GET " + old: func() { mustPut(t, s, generation(2)) }}}
	if n, err := Copy(ctx, hook, dst); err != nil || n != 3 {
		t.Fatalf("copied %d: %v", n, err)
	}
	if _, _, err := fs.Get(ctx, old, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old file still present: %v", err)
	}
	wantLine(t, reader, "", 2)
	backup := mustStore(t, dst, Options{})
	wantLine(t, backup, "", 2)
	sound(t, backup)
}

func TestGenerationBackupSkipsCorruptRepository(t *testing.T) {
	ctx := t.Context()
	fs, existing, empty := mustFS(t), mustFS(t), mustFS(t)
	s := mustStore(t, fs, Options{})
	mustPut(t, s, generation(1))
	if _, err := Copy(ctx, fs, existing); err != nil {
		t.Fatal(err)
	}
	// Damage a history member so the backup has staged newer objects by
	// the time it detects the mismatch. Healthy neighbors still copy.
	mustPut(t, s, generation(2))
	mustPut(t, s, oneUse("app", "tip", "main"))
	for _, name := range []string{"a", "z"} {
		b := oneUse(name, "c1", "main")
		b.Refs[0].Key = "go:example.org/lib#G"
		mustPut(t, s, b)
	}
	bad := s.refsOf("app").bundle("app", "v1.2")
	if err := fs.Put(ctx, bad, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	for _, dst := range []Blob{existing, empty} {
		before, _ := dst.List(ctx, "app/")
		n, err := Copy(ctx, fs, dst)
		if n != 6 || err == nil || !strings.Contains(err.Error(), bad) || !strings.Contains(err.Error(), "digest mismatch") {
			t.Fatalf("copied %d: %v", n, err)
		}
		after, _ := dst.List(ctx, "app/")
		if fmt.Sprint(before) != fmt.Sprint(after) {
			t.Fatalf("changed bad repository: %v -> %v", before, after)
		}
		got := mustStore(t, dst, Options{})
		sound(t, got)
		if got.refsOf("a").Latest != "c1" || got.refsOf("z").Latest != "c1" {
			t.Fatal(got.Repos())
		}
		if len(before) > 0 {
			if got.refsOf("app").Latest != "v1.2" {
				t.Fatal(got.Repos())
			}
			wantLine(t, got, "", 1)
		}
	}
}

func TestGenerationRepairOnlyDerivedObject(t *testing.T) {
	ctx := t.Context()
	fs := mustFS(t)
	s := mustStore(t, fs, Options{})
	mustPut(t, s, generation(1))
	r := s.refsOf("app")
	key := keysKey("app", "v1.2", r.Digests["v1.2"])
	original, _, err := fs.Get(ctx, key, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := fs.Put(ctx, key, []byte("obsolete index")); err != nil {
		t.Fatal(err)
	}
	mustPut(t, s, generation(1))
	if got, _, err := fs.Get(ctx, key, ""); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("index was not rebuilt: %v", err)
	}
	bundle := r.bundle("app", "v1.2")
	if err := fs.Put(ctx, bundle, []byte("damaged")); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(generation(1)); err == nil {
		t.Fatal("accepted a different bundle under the same digest")
	}
	if got, _, err := fs.Get(ctx, bundle, ""); err != nil || string(got) != "damaged" {
		t.Fatal("overwrote a bundle")
	}
}
