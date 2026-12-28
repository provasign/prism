package linkserver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"syscall"
	"testing"
)

func TestFSBlobContract(t *testing.T) {
	b, err := OpenFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	blobContract(t, b)
}

func TestFSTwoStoresOnOneDirectory(t *testing.T) {
	dir := t.TempDir()
	b1, _ := OpenFS(dir)
	b2, _ := OpenFS(dir)
	s1, err := OpenStore(context.Background(), b1, Options{Keep: 5})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := OpenStore(context.Background(), b2, Options{Keep: 5})
	if err != nil {
		t.Fatal(err)
	}
	replicaContract(t, s1, s2)
}

// blobContract is what every backend must do.
func blobContract(t *testing.T, b Blob) {
	t.Helper()
	ctx := context.Background()
	if _, _, err := b.Get(ctx, "r/missing.json", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing object: %v", err)
	}
	if err := b.Put(ctx, "r/a.json", []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	data, tag, err := b.Get(ctx, "r/a.json", "")
	if err != nil || string(data) != `{"a":1}` || tag == "" {
		t.Fatalf("get: %q %q %v", data, tag, err)
	}
	if _, _, err := b.Get(ctx, "r/a.json", tag); !errors.Is(err, ErrNotModified) {
		t.Fatalf("conditional get with the current etag: %v", err)
	}
	// Ranged reads: the middle, past the end, and a missing object.
	if err := b.Put(ctx, "r/range.bin", []byte("0123456789")); err != nil {
		t.Fatal(err)
	}
	if got, err := b.GetRange(ctx, "r/range.bin", 3, 4); err != nil || string(got) != "3456" {
		t.Fatalf("range 3+4: %q %v", got, err)
	}
	if got, err := b.GetRange(ctx, "r/range.bin", 8, 10); err != nil || string(got) != "89" {
		t.Fatalf("range past the end: %q %v", got, err)
	}
	if got, err := b.GetRange(ctx, "r/range.bin", 0, 1); err != nil || string(got) != "0" {
		t.Fatalf("range 0+1: %q %v", got, err)
	}
	if _, err := b.GetRange(ctx, "r/none.bin", 0, 4); !errors.Is(err, ErrNotFound) {
		t.Fatalf("range of a missing object: %v", err)
	}
	if err := b.Delete(ctx, "r/range.bin"); err != nil {
		t.Fatal(err)
	}
	// Create-only, then compare-and-swap.
	if _, err := b.PutIf(ctx, "r/refs.json", []byte(`1`), ""); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := b.PutIf(ctx, "r/refs.json", []byte(`2`), ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("create over an existing object: %v", err)
	}
	_, t1, _ := b.Get(ctx, "r/refs.json", "")
	t2, err := b.PutIf(ctx, "r/refs.json", []byte(`3`), t1)
	if err != nil {
		t.Fatalf("swap with the current etag: %v", err)
	}
	if _, err := b.PutIf(ctx, "r/refs.json", []byte(`4`), t1); !errors.Is(err, ErrConflict) {
		t.Fatalf("swap with a stale etag: %v", err)
	}
	if got, _, _ := b.Get(ctx, "r/refs.json", ""); string(got) != "3" {
		t.Fatalf("after the lost swap: %q", got)
	}
	keys, err := b.List(ctx, "r/")
	if err != nil || fmt.Sprint(keys) != "[r/a.json r/refs.json]" {
		t.Fatalf("list: %v %v", keys, err)
	}
	if err := b.Delete(ctx, "r/a.json"); err != nil {
		t.Fatal(err)
	}
	if err := b.Delete(ctx, "r/a.json"); err != nil {
		t.Fatalf("deleting a missing object: %v", err)
	}
	if keys, _ := b.List(ctx, "r/"); fmt.Sprint(keys) != "[r/refs.json]" {
		t.Fatalf("list after delete: %v", keys)
	}
	if err := b.Delete(ctx, "r/refs.json"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.PutIf(ctx, "r/refs.json", []byte(`5`), t2); !errors.Is(err, ErrConflict) {
		t.Fatalf("swap of a deleted object: %v", err)
	}
}

// replicaContract: two stores on one backend.
func replicaContract(t *testing.T, s1, s2 *Store) {
	t.Helper()
	ctx := context.Background()
	if err := s1.Put(Bundle{Format: 1, Repo: "example.org/app", SHA: "c1", Ref: "main",
		Refs: []Site{{Key: "go:example.com/lib#F", File: "a.go", Line: 1}}}); err != nil {
		t.Fatal(err)
	}
	if got := s2.Consumers(ConsumersRequest{Keys: []string{"go:example.com/lib#F"}}); len(got.Repos) != 0 {
		t.Fatalf("replica 2 answered before a refresh: %+v", got)
	}
	if err := s2.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s2.Consumers(ConsumersRequest{Keys: []string{"go:example.com/lib#F"}}); len(got.Repos) != 1 || got.Repos[0].SHA != "c1" {
		t.Fatalf("replica 2 after refresh: %+v", got)
	}
	// Concurrent uploads of different branches through both replicas:
	// compare-and-swap keeps every branch.
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 10; i++ {
		for j, s := range []*Store{s1, s2} {
			wg.Add(1)
			go func(i, j int, s *Store) {
				defer wg.Done()
				errs <- s.Put(Bundle{Format: 1, Repo: "example.org/app", SHA: fmt.Sprintf("b%d-%d", i, j), Ref: fmt.Sprintf("br%d-%d", i, j)})
			}(i, j, s)
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s1.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	refs := s1.refsOf("example.org/app")
	if len(refs.Refs) != 21 { // main + 20 branches
		t.Fatalf("branches after concurrent uploads: %d, want 21: %v", len(refs.Refs), refs.Refs)
	}
	if _, err := s1.DeleteRepo(ctx, "example.org/app"); err != nil {
		t.Fatal(err)
	}
}

func TestWarmLoadsEveryDefaultBundle(t *testing.T) {
	dir := t.TempDir()
	b, _ := OpenFS(dir)
	s1, _ := OpenStore(context.Background(), b, Options{})
	for i := 0; i < 20; i++ {
		if err := s1.Put(Bundle{Format: 1, Repo: fmt.Sprintf("example.org/r%d", i), SHA: "c1", Ref: "main"}); err != nil {
			t.Fatal(err)
		}
	}
	s2, _ := OpenStore(context.Background(), b, Options{})
	if got := s2.Stats().Indexed; got != 0 {
		t.Fatalf("indexed before warm: %d", got)
	}
	s2.Warm(context.Background())
	if got := s2.Stats().Indexed; got != 20 {
		t.Fatalf("indexed after warm: %d, want 20", got)
	}
	// Warm reads each bundle's keyed object, not the bundle.
	if got := s2.Stats().CachedBundles; got != 0 {
		t.Fatalf("warm held %d bundles in memory", got)
	}
}

// ignoresConditions is a store that accepts conditional headers and ignores
// them, as LocalStack 3.8 does.
type ignoresConditions struct{ *FSBlob }

func (b ignoresConditions) PutIf(ctx context.Context, key string, data []byte, _ string) (string, error) {
	if err := b.FSBlob.Put(ctx, key, data); err != nil {
		return "", err
	}
	return etagOf(data), nil
}

func TestVerifyConditionalWrites(t *testing.T) {
	fs, _ := OpenFS(t.TempDir())
	if err := VerifyConditionalWrites(context.Background(), fs); err != nil {
		t.Fatalf("filesystem store: %v", err)
	}
	if keys, _ := fs.List(context.Background(), probePrefix); len(keys) != 0 {
		t.Fatalf("the probe left %v", keys)
	}
	err := VerifyConditionalWrites(context.Background(), ignoresConditions{fs})
	if !errors.Is(err, ErrNoConditionalWrites) {
		t.Fatalf("a store ignoring conditions passed the probe: %v", err)
	}
}

// One replica on such a store is still safe: refs edits are serialised in
// the process.
func TestOneReplicaIsSafeWithoutConditionalWrites(t *testing.T) {
	fs, _ := OpenFS(t.TempDir())
	s, err := OpenStore(context.Background(), ignoresConditions{fs}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := s.Put(Bundle{Format: 1, Repo: "example.org/app", SHA: fmt.Sprintf("c%d", i), Ref: fmt.Sprintf("b%d", i)}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if n := len(s.refsOf("example.org/app").Refs); n != 30 {
		t.Fatalf("%d of 30 branches survived concurrent uploads", n)
	}
	_ = s.Refresh(context.Background())
	if n := len(s.refsOf("example.org/app").Refs); n != 30 {
		t.Fatalf("stored refs: %d of 30 branches", n)
	}
}

// A reader that opens a file while a rename is replacing it gets a sharing
// violation on Windows, not "access is denied". Both mean the file is held
// for a moment, and only on Windows.
func TestHeldOnWindows(t *testing.T) {
	sharing := &fs.PathError{Op: "open", Path: "refs.json", Err: syscall.Errno(32)}
	denied := &fs.PathError{Op: "rename", Path: "refs.json", Err: fs.ErrPermission}
	missing := &fs.PathError{Op: "open", Path: "refs.json", Err: fs.ErrNotExist}
	if !heldOnWindows("windows", sharing) || !heldOnWindows("windows", denied) || heldOnWindows("windows", missing) {
		t.Fatal("on Windows a sharing violation and a denied access are retried, a missing file is not")
	}
	if heldOnWindows("linux", sharing) || heldOnWindows("linux", denied) {
		t.Fatal("nothing is retried off Windows")
	}
}
