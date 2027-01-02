package main

import (
	"errors"
	"github.com/provasign/prism/v2/internal/parts/budget"
	"os"
	"path/filepath"
	"testing"
)

func TestMemoryBudgetPrecedence(t *testing.T) {
	repo := t.TempDir()
	file := filepath.Join(repo, "one.go")
	write := func(text string) {
		t.Helper()
		if e := os.WriteFile(file, []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("package example\nfunc A() {}\n")
	store := filepath.Join(t.TempDir(), "db")
	args := []string{"index", "-store", store, "-repo", repo}
	t.Setenv("PRISM_PARTS_MEMORY_MIB", "1")
	initial := command(t, append(args, "-memory-mib", "1024")...)["Snapshot"]
	write("package example\nfunc B() {}\n")
	if e := run(t.Context(), args); !errors.Is(e, budget.ErrLimit) {
		t.Fatal(e)
	}
	if command(t, "status", "-store", store)["Snapshot"] != initial {
		t.Fatal("failed update published")
	}
	if e := run(t.Context(), []string{"verify", "-store", store}); !errors.Is(e, budget.ErrLimit) {
		t.Fatal(e)
	}
	for _, value := range []string{"-1", "bad", "1.5", ""} {
		if run(t.Context(), append(args, "-memory-mib", value)) == nil {
			t.Fatal(value)
		}
	}
	if command(t, append(args, "-memory-mib", "0")...)["Snapshot"] == initial {
		t.Fatal("retry failed")
	}
	t.Setenv("PRISM_PARTS_MEMORY_MIB", "1024")
	if command(t, "verify", "-store", store, "-repo", repo)["ComparedToSource"] != true {
		t.Fatal("verification failed")
	}
}
