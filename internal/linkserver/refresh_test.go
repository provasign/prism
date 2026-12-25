package linkserver

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// refsCounter counts reads of refs objects and full listings.
type refsCounter struct {
	Blob
	refs, fullLists atomic.Int64
}

func (c *refsCounter) Get(ctx context.Context, key, tag string) ([]byte, string, error) {
	if strings.HasSuffix(key, "/refs.json") {
		c.refs.Add(1)
	}
	return c.Blob.Get(ctx, key, tag)
}

func (c *refsCounter) List(ctx context.Context, prefix string) ([]string, error) {
	if prefix == "" {
		c.fullLists.Add(1)
	}
	return c.Blob.List(ctx, prefix)
}

// A replica reading the change log sees another replica's uploads, new
// commits and deletions, and reads only the repositories that changed.
func TestRefreshChangesReadsOnlyWhatChanged(t *testing.T) {
	ctx := context.Background()
	fs, _ := OpenFS(t.TempDir())
	writer, _ := OpenStore(ctx, fs, Options{})
	for i := 0; i < 50; i++ {
		if err := writer.Put(Bundle{Format: 1, Repo: fmt.Sprintf("example.org/r%02d", i), SHA: "c1", Ref: "main",
			Refs: []Site{{Key: "go:example.org/lib#F", File: "a.go", Line: 1}}}); err != nil {
			t.Fatal(err)
		}
	}
	counted := &refsCounter{Blob: fs}
	reader, err := OpenStore(ctx, counted, Options{})
	if err != nil {
		t.Fatal(err)
	}
	uses := func(key string) int {
		return len(reader.ConsumersFor(ctx, ConsumersRequest{Keys: []string{key}}, nil).Repos)
	}
	if got := uses("go:example.org/lib#F"); got != 50 {
		t.Fatalf("after open: %d repositories, want 50", got)
	}
	// The markers of the 50 first uploads are new to this replica: one
	// catch-up read each, all unchanged.
	if err := reader.RefreshChanges(ctx); err != nil {
		t.Fatal(err)
	}
	counted.refs.Store(0)
	counted.fullLists.Store(0)

	if err := writer.Put(Bundle{Format: 1, Repo: "example.org/r07", SHA: "c2", Ref: "main",
		Refs: []Site{{Key: "go:example.org/lib#G", File: "a.go", Line: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Put(Bundle{Format: 1, Repo: "example.org/new", SHA: "c1", Ref: "main",
		Refs: []Site{{Key: "go:example.org/lib#G", File: "a.go", Line: 1}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.DeleteRepo(ctx, "example.org/r09"); err != nil {
		t.Fatal(err)
	}
	if err := reader.RefreshChanges(ctx); err != nil {
		t.Fatal(err)
	}
	if f, g := uses("go:example.org/lib#F"), uses("go:example.org/lib#G"); f != 48 || g != 2 {
		t.Fatalf("after the changes: F in %d repositories (want 48), G in %d (want 2)", f, g)
	}
	if n := counted.refs.Load(); n != 3 {
		t.Fatalf("read %d refs objects for 3 changed repositories", n)
	}
	if n := counted.fullLists.Load(); n != 0 {
		t.Fatalf("listed the whole store %d time(s)", n)
	}
	// Nothing new: no refs are read.
	if err := reader.RefreshChanges(ctx); err != nil {
		t.Fatal(err)
	}
	if n := counted.refs.Load(); n != 3 {
		t.Fatalf("an idle refresh read %d refs objects", n-3)
	}
	// The writer does not re-read what it wrote itself.
	wc := &refsCounter{Blob: fs}
	writer.blob = wc
	if err := writer.RefreshChanges(ctx); err != nil {
		t.Fatal(err)
	}
	if n := wc.refs.Load(); n != 0 {
		t.Fatalf("the uploading replica re-read %d of its own changes", n)
	}
}

// Markers older than an hour are deleted; a change whose marker is gone is
// still found by the full refresh. The integrity check ignores markers.
func TestChangeMarkersAreTrimmedAndNotRequired(t *testing.T) {
	ctx := context.Background()
	fs, _ := OpenFS(t.TempDir())
	writer, _ := OpenStore(ctx, fs, Options{})
	reader, _ := OpenStore(ctx, fs, Options{})
	if err := writer.Put(Bundle{Format: 1, Repo: "example.org/app", SHA: "c1", Ref: "main"}); err != nil {
		t.Fatal(err)
	}
	if _, _, problems, err := writer.Check(ctx); err != nil || len(problems) > 0 {
		t.Fatalf("check with markers present: %v %v", problems, err)
	}
	old := fmt.Sprintf("%s%013d-aaaaaaaaaaaa", logPrefix, time.Now().Add(-2*time.Hour).UnixMilli())
	if err := fs.Put(ctx, old, []byte("example.org~app")); err != nil {
		t.Fatal(err)
	}
	marks, _ := fs.List(ctx, logPrefix)
	if len(marks) != 2 {
		t.Fatalf("markers before: %v", marks)
	}
	for _, k := range marks { // lose every marker before the reader lists them
		_ = fs.Delete(ctx, k)
	}
	if err := reader.RefreshChanges(ctx); err != nil {
		t.Fatal(err)
	}
	if got := reader.Stats().Repositories; got != 0 {
		t.Fatalf("the reader saw %d repositories without a marker", got)
	}
	if err := reader.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if got := reader.Stats().Repositories; got != 1 {
		t.Fatalf("the full refresh found %d repositories, want 1", got)
	}
	if err := fs.Put(ctx, old, []byte("example.org~app")); err != nil {
		t.Fatal(err)
	}
	if err := reader.RefreshChanges(ctx); err != nil {
		t.Fatal(err)
	}
	if marks, _ := fs.List(ctx, logPrefix); len(marks) != 0 {
		t.Fatalf("a two-hour-old marker was kept: %v", marks)
	}
	if err := writer.Put(Bundle{Format: 1, Repo: "~log", SHA: "c1", Ref: "main"}); err == nil {
		t.Fatal("a repository named like the change log was accepted")
	}
}
