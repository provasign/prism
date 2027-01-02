package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFreshnessCLI(t *testing.T) {
	tree, store := t.TempDir(), filepath.Join(t.TempDir(), "db")
	status := func() map[string]any { return command(t, "status", "-store", store, "-freshness") }
	if status()["Freshness"].(map[string]any)["State"] != "unindexed" {
		t.Fatal("missing unindexed state")
	}
	edit := func(body string) {
		if err := os.WriteFile(filepath.Join(tree, "app.py"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	edit("def hello(): return 1\ndef run(): return hello()\n")
	snap := command(t, "index", "-repo", tree, "-store", store)["Snapshot"]
	edit("def hello(): return 2\ndef run(): return hello()\n")
	for _, op := range []string{"lookup", "callers", "refs", "search"} {
		r := command(t, op, "-store", store, "hello")
		f := r["Freshness"].(map[string]any)
		// A query gives up on the check rather than wait for a busy machine.
		for try := 0; try < 20 && f["Reason"] == "check-timeout"; try++ {
			r = command(t, op, "-store", store, "hello")
			f = r["Freshness"].(map[string]any)
		}
		if r["Snapshot"] != snap || f["State"] != "stale" || f["QueryImpact"] != "direct" || f["Paths"] != nil {
			t.Fatal(r)
		}
	}
	r := status()
	f := r["Freshness"].(map[string]any)
	if r["Snapshot"] != snap || r["Parts"] != nil || f["Paths"].(map[string]any)["Modified"].([]any)[0] != "app.py" {
		t.Fatal(r)
	}
	if command(t, "status", "-store", store)["Parts"] == nil {
		t.Fatal("default status lost the part directory")
	}
	if command(t, "index", "-repo", tree, "-store", store)["Snapshot"] == snap || status()["Freshness"].(map[string]any)["State"] != "current" {
		t.Fatal("explicit refresh failed")
	}
}
