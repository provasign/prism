package linkserver

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

// Retention after one upload must leave alone the bundle of another that is
// still being stored: it is written before the branch table names it, so for
// a moment it looks like a leftover. Its branch then pointed at a commit
// that was gone (2026-12-26).
func TestRetentionSparesAnUploadInProgress(t *testing.T) {
	dir := t.TempDir()
	fs, err := OpenFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(context.Background(), fs, Options{Keep: 3})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for w := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 40 {
				b := Bundle{Format: FormatVersion, Repo: "example.org/app", SHA: fmt.Sprintf("%d-%d", w, i), Ref: fmt.Sprintf("b%d", w),
					Refs: []Site{{Key: "go:example.org/lib#F", File: "a.go", Line: 1}}}
				if err := s.Put(b); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	_, _, problems, err := s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Errorf("%s: %s", p.Key, p.Issue)
	}
}
