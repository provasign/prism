package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPublicCLI(t *testing.T) {
	work := t.TempDir()
	tree, local, upload, server := filepath.Join(work, "checkout"), filepath.Join(work, "primary"), filepath.Join(work, "upload"), filepath.Join(work, "receiver")
	for _, d := range []string{tree, server} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tree, "a.py"), []byte("def declared(): return 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	grant := func(read, write bool) {
		rules := map[string]any{"Repository": "app"}
		if read {
			rules["Readers"] = []int{os.Geteuid()}
		}
		if write {
			rules["Writers"] = []int{os.Geteuid()}
		}
		b, err := json.Marshal(rules)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(server, "access.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	command(t, "index", "-repo", tree, "-store", local)
	result := command(t, "stage", "-store", local, "-to", upload, "-repository", "app")
	grant(false, true)
	receive := []string{"receive", "-store", server, "-from", upload, "-repository", "app"}
	if os.Geteuid() < 0 {
		if err := run(t.Context(), receive); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("receive without a POSIX identity: %v", err)
		}
		return
	}
	if command(t, receive...)["Snapshot"] != result["Snapshot"] {
		t.Fatal("ID mismatch")
	}
	for _, op := range []string{"lookup", "callers", "refs", "search"} {
		args := []string{op, "-store", server, "-repository", "app", "declared"}
		if err := run(t.Context(), args); !errors.Is(err, os.ErrPermission) {
			t.Fatal(op, err)
		}
	}
	grant(true, false)
	if err := run(t.Context(), receive); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	for _, op := range []string{"lookup", "callers", "refs", "search", "status", "verify"} {
		args := []string{op, "-store", server, "-repository", "app"}
		if op != "status" && op != "verify" {
			args = append(args, "declared")
		}
		if command(t, args...)["Snapshot"] != result["Snapshot"] {
			t.Fatal(op)
		}
	}
	if run(t.Context(), []string{"status", "-store", filepath.Join(server, "objects"), "-snapshot", result["Snapshot"].(string)}) == nil {
		t.Fatal("exposed public history through ordinary store")
	}
}
