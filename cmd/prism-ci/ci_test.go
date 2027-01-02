package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCICLI(t *testing.T) {
	root, source, receiver := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("PRISM_CACHE_DIR", filepath.Join(root, "cache"))
	t.Setenv("PRISM_PARTS_MEMORY_MIB", "0")
	put := func(dir, name string, data any) string {
		t.Helper()
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, b, 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(source, "file.py"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("def f(): return 1\n")
	put(receiver, "access.json", map[string]any{"Repository": "demo", "Readers": []int{os.Geteuid()}, "Writers": []int{os.Geteuid()}})
	if os.Geteuid() < 0 {
		if err := run(t.Context(), []string{"ci-plan", "-store", receiver, "-repository", "demo"}); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("plan without a POSIX identity: %v", err)
		}
		return
	}
	server := func(name string, args ...string) map[string]any {
		return command(t, append([]string{name, "-store", receiver, "-repository", "demo"}, args...)...)
	}
	plan := put(root, "plan", server("ci-plan"))
	out := filepath.Join(root, "upload")
	args := []string{"ci", "-repo", source, "-repository", "demo", "-plan", plan, "-to", out, "-check"}
	reject := func(args ...string) {
		t.Helper()
		if err := run(t.Context(), args); err == nil {
			t.Fatal("accepted", args)
		}
		if _, err := os.Lstat(out); !os.IsNotExist(err) {
			t.Fatal("unexpected upload", err)
		}
	}
	reject("ci-plan", "-repository", "demo")
	reject(append(args, "-checkpoint")...)
	reject(append(args, "-memory-mib", "-1")...)
	reject(append(args, "-memory-mib", "1")...)
	first := command(t, args...)
	if first["Unchanged"] != false || server("receive", "-from", out)["Snapshot"] != first["Snapshot"] {
		t.Fatal(first)
	}
	planData := server("ci-plan")
	put(root, "plan", planData)
	out = filepath.Join(root, "second")
	args[8] = out
	if command(t, args...)["Unchanged"] != true {
		t.Fatal("unexpected publication")
	}
	write("def f(): return 2\n")
	second := command(t, args...)
	if server("receive", "-from", out)["Snapshot"] != second["Snapshot"] {
		t.Fatal(second)
	}
	out = filepath.Join(root, "third")
	args[8] = out
	planData = server("ci-plan")
	put(root, "plan", planData)
	args = append(args, "-store", filepath.Join(root, "restored"))
	reject(args...)
	base := put(root, "base", server("ci-base"))
	recovered := command(t, append(args, "-recover-from", base)...)
	if recovered["Unchanged"] != true || recovered["Objects"] != float64(0) || recovered["Snapshot"] != second["Snapshot"] || recovered["CacheKey"] != planData["CacheKey"] {
		t.Fatal(recovered)
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		t.Fatal("unchanged recovery left an upload")
	}
	write("def f(): return 3\n")
	next := command(t, args...)
	if server("receive", "-from", out)["Snapshot"] != next["Snapshot"] {
		t.Fatal(next)
	}
}
