package textsearch

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// A search asks LargeFiles once per term. When the files of a large tree
// cannot be listed in time, the terms after the first must not wait again.
func TestUnfinishedListingIsNotRepeated(t *testing.T) {
	if Backend() != "rg" || runtime.GOOS == "windows" {
		t.Skip("needs ripgrep and a shell")
	}
	slow, root := filepath.Join(t.TempDir(), "rg"), t.TempDir()
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	defer func(p string) { backendPath = p }(backendPath)
	backendPath = slow

	// A caller that ran out of time leaves nothing behind for the next one.
	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	LargeFiles(short, root, "x", Options{})
	start := time.Now()
	for range 4 {
		if _, complete := LargeFiles(t.Context(), root, "x", Options{}); complete {
			t.Fatal("an unfinished listing reported as complete")
		}
	}
	if d := time.Since(start); d < largeListBudget/2 || d > 2*largeListBudget {
		t.Errorf("four terms took %s, want one listing budget (%s)", d, largeListBudget)
	}
}
