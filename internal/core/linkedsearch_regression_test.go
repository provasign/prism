package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/session"
	"github.com/provasign/prism/v2/internal/textsearch"
	"github.com/provasign/prism/v2/internal/workspace"
)

func linkedSearchFixture(t *testing.T, n int) (*Handler, string) {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRISM_STATE_DIR", filepath.Join(parent, "state"))
	write := func(rel, s string) {
		p := filepath.Join(parent, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	var yaml strings.Builder
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("lib%02d", i)
		fmt.Fprintf(&yaml, "workspace_repo: %s=../%s\n", id, id)
		write(id+"/go.mod", "module example.org/"+id+"\n")
		write(id+"/a.go", "package sample\n// CompassLong\n// lowertest\n// SharedRoute\n// ExtraRoute\n")
	}
	write("app/prism.yaml", yaml.String())
	root := filepath.Join(parent, "app")
	cfg, err := config.LoadFromDir(root)
	if err != nil {
		t.Fatal(err)
	}
	workspace.ConfirmLinks(root, cfg)
	h := NewHandlerWithLedger(cfg, root, nil, session.NewLedger("t"))
	if len(h.Workspace.Linked()) != n {
		t.Fatalf("workspace: %+v", h.Workspace)
	}
	return h, filepath.Join(parent, "lib00")
}

var linkedRow = regexp.MustCompile(`:\d+: `)

// flatLinked undoes the grouping of linked results: every line under a path
// becomes path:line: text again.
func flatLinked(s string) string {
	var b strings.Builder
	path := ""
	for _, l := range strings.SplitAfter(s, "\n") {
		if rest, ok := strings.CutPrefix(l, "  "); ok && path != "" {
			b.WriteString(path + ":" + rest)
			continue
		}
		path = ""
		if p, ok := strings.CutSuffix(l, ":\n"); ok && !strings.HasPrefix(l, "//") && !linkedRow.MatchString(l) {
			path = p
			continue
		}
		b.WriteString(l)
	}
	return b.String()
}

func checkLinkedModes(t *testing.T, h *Handler, args map[string]any, want, avoid string) {
	t.Helper()
	for _, id := range []string{"", "all", "lib00"} {
		args["repo"] = id
		var got string
		if id == "lib00" {
			result, err := h.toolSearch(t.Context(), args)
			if err != nil {
				t.Fatal(err)
			}
			got = result.(map[string]any)["linkedSearch"].(string)
		} else {
			got = flatLinked(h.LinkedSearchTail(t.Context(), args))
		}
		if !strings.Contains(got, want) || avoid != "" && strings.Contains(got, avoid) {
			t.Errorf("repo=%q want %q without %q: %s", id, want, avoid, got)
		}
	}
}

func TestLinkedSearchSemantics(t *testing.T) {
	h, _ := linkedSearchFixture(t, 1)
	checkLinkedModes(t, h, map[string]any{"query": "Compass", "word": true}, "lib00", "CompassLong")
	checkLinkedModes(t, h, map[string]any{"query": "LOWERTEST", "case": "sensitive"}, "lib00", "lowertest")
	checkLinkedModes(t, h, map[string]any{"query": "LOWERTEST", "case": "insensitive"}, "lowertest", "")
	checkLinkedModes(t, h, map[string]any{"query": []string{"LOWERTEST", "sharedroute"}, "case": "smart"}, "SharedRoute", "lowertest")
	checkLinkedModes(t, h, map[string]any{"query": "SharedRoute", "files_only": true}, "../lib00/a.go", "// SharedRoute")
	got := flatLinked(h.LinkedSearchTail(t.Context(), map[string]any{"query": []string{"SharedRoute", "ExtraRoute"}}))
	if !strings.Contains(got, "lib00 2 in 1 file(s)") {
		t.Error(got)
	}
}

func TestLinkedSearchUnreadable(t *testing.T) {
	h, lib := linkedSearchFixture(t, 1)
	path := filepath.Join(lib, "locked.go")
	if err := os.WriteFile(path, []byte("// LockedNeedle\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(path, 0600)
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("account can read mode 000")
	}
	for _, q := range []string{"LockedNeedle", "SharedRoute"} {
		for _, files := range []bool{true, false} {
			args := map[string]any{"query": q, "files_only": files}
			checkLinkedModes(t, h, args, "INCOMPLETE", "")
			checkLinkedModes(t, h, args, "locked.go", "")
		}
	}
}

func TestLinkedSearchDense(t *testing.T) {
	h, lib := linkedSearchFixture(t, 1)
	if err := os.WriteFile(filepath.Join(lib, "z.go"), []byte(strings.Repeat("// SharedRoute\n", 51)), 0644); err != nil {
		t.Fatal(err)
	}
	got := flatLinked(h.LinkedSearchTail(t.Context(), map[string]any{"query": "SharedRoute"}))
	if !strings.Contains(got, "52 in 2 file(s)") || !strings.Contains(got, "47 more") {
		t.Error(got)
	}
	checkLinkedModes(t, h, map[string]any{"query": "SharedRoute", "files_only": true, "limit": 1}, "1 more file(s)", "// SharedRoute")
	checkLinkedModes(t, h, map[string]any{"query": "SharedRoute", "files_only": true, "limit": 1, "exhaustive": true}, "../lib00/z.go", "// SharedRoute")
	listing := flatLinked(h.LinkedSearchTail(t.Context(), map[string]any{"query": "SharedRoute", "repo": "all"}))
	if strings.Contains(listing, "INCOMPLETE") || !strings.Contains(listing, "--exhaustive") || strings.Count(listing, "// SharedRoute") != 21 {
		t.Error(listing)
	}
	all := flatLinked(h.LinkedSearchTail(t.Context(), map[string]any{"query": "SharedRoute", "repo": "all", "exhaustive": true}))
	if strings.Contains(all, "INCOMPLETE") || strings.Count(all, "// SharedRoute") != 52 {
		t.Error(all)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := h.LinkedSearchTail(ctx, map[string]any{"query": "SharedRoute"}); strings.Contains(got, "lib00 0") || !strings.Contains(got, "timed out") {
		t.Error(got)
	}
}

func TestLinkedSearchWide(t *testing.T) {
	h, _ := linkedSearchFixture(t, 12)
	args := map[string]any{"query": []string{"SharedRoute", "ExtraRoute"}}
	got := flatLinked(h.LinkedSearchTail(t.Context(), args))
	if strings.Count(got, "// SharedRoute")+strings.Count(got, "// ExtraRoute") != 24 {
		t.Error(got)
	}
	for i := 0; i < 12; i++ {
		path := fmt.Sprintf("../lib%02d/a.go", i)
		if !strings.Contains(got, path+":4: // SharedRoute") || !strings.Contains(got, path+":5: // ExtraRoute") {
			t.Errorf("lost locations for %s: %s", path, got)
		}
	}
	args["repo"] = "all"
	listing := flatLinked(h.LinkedSearchTail(t.Context(), args))
	if strings.Count(listing, "// SharedRoute") != 12 || strings.Count(listing, "// ExtraRoute") != 12 || listing != flatLinked(h.LinkedSearchTail(t.Context(), args)) {
		t.Error(listing)
	}
}

func TestLinkedSearchDefinitionAfterUses(t *testing.T) {
	h, lib := linkedSearchFixture(t, 8)
	for i := range 8 {
		text := "package p\nfunc init(){\n" + strings.Repeat("  RunLater()\n", 10) + "}\n"
		if i == 7 {
			text += "func RunLater() {}\n"
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(lib), fmt.Sprintf("lib%02d", i), "run.go"), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	got := flatLinked(h.LinkedSearchTail(t.Context(), map[string]any{"query": "RunLater"}))
	if !strings.Contains(got, "func RunLater()") || strings.Count(got, "/run.go:") != 40 {
		t.Error(got)
	}
}

func TestLinkedSearchPreviewDeadlineKeepsCount(t *testing.T) {
	h, _ := linkedSearchFixture(t, 1)
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // The deadline elapses between the count and preview.
	q := linkedSearchArgs(map[string]any{"query": "SharedRoute"})
	status, lines := h.previewCounted(ctx, h.Workspace.Linked()[0], q, 1, map[string]bool{"a.go": true}, nil)
	if !strings.Contains(status, "1 in 1 file(s)") || !strings.Contains(status, "INCOMPLETE") || !strings.Contains(lines, "--exhaustive") {
		t.Fatal(status, lines)
	}
}

func TestLinkedSearchPreviewUsesCountedPaths(t *testing.T) {
	h, lib := linkedSearchFixture(t, 1)
	// Simulate a file added after the count. Its definition would otherwise
	// jump ahead of the single hit that actually belongs to this result.
	if err := os.WriteFile(filepath.Join(lib, "new.go"), []byte("package sample\nfunc SharedRoute(){}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	q := linkedSearchArgs(map[string]any{"query": "SharedRoute"})
	status, lines := h.previewCounted(t.Context(), h.Workspace.Linked()[0], q, 1, map[string]bool{"a.go": true}, nil)
	if !strings.Contains(status, "1 in 1 file(s)") || !strings.Contains(lines, "a.go:4:") || strings.Contains(lines, "new.go") {
		t.Fatal(status, lines)
	}
}

func TestLinkedSearchFileCaps(t *testing.T) {
	h, lib := linkedSearchFixture(t, 1)
	for i := range 120 {
		if err := os.WriteFile(filepath.Join(lib, fmt.Sprintf("item%03d.go", i)), []byte("// ManyItems\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		repo  string
		limit int
	}{{"", 5}, {"all", 100}, {"lib00", 100}} {
		args := map[string]any{"query": "ManyItems", "files_only": true, "repo": tc.repo}
		var got string
		if tc.repo == "lib00" {
			got = h.linkedSearchListing(t.Context(), h.Workspace.Linked(), args)
		} else {
			got = flatLinked(h.LinkedSearchTail(t.Context(), args))
		}
		if strings.Count(got, "../lib00/item") != tc.limit || !strings.Contains(got, fmt.Sprintf("%d more file(s)", 120-tc.limit)) || !strings.Contains(got, "--exhaustive") || strings.Contains(got, "INCOMPLETE") {
			t.Error(got)
		}
	}
}

func TestLinkedSearchOversize(t *testing.T) {
	h, lib := linkedSearchFixture(t, 1)
	if err := os.WriteFile(filepath.Join(lib, "large.go"), []byte("// OnlyInLarge\n"+strings.Repeat("//padding\n", 220000)), 0644); err != nil {
		t.Fatal(err)
	}
	explicit := h.linkedSearchListing(t.Context(), h.Workspace.Linked(), map[string]any{"query": "OnlyInLarge", "path": []string{"large.go"}})
	if !strings.Contains(explicit, "large.go:1: // OnlyInLarge") || strings.Contains(explicit, "INCOMPLETE") {
		t.Error(explicit)
	}
	for _, all := range []bool{false, true} {
		for _, files := range []bool{false, true} {
			args := map[string]any{"query": "OnlyInLarge", "exhaustive": all, "files_only": files}
			checkLinkedModes(t, h, args, "large.go", "")
			if textsearch.Backend() != "grep" {
				checkLinkedModes(t, h, args, "INCOMPLETE", "")
			}
		}
	}
}

func TestLinkedSearchUnreadableCap(t *testing.T) {
	h, lib := linkedSearchFixture(t, 1)
	for i := range 12 {
		path := filepath.Join(lib, fmt.Sprintf("locked%02d.go", i))
		if err := os.WriteFile(path, []byte("// source\n"), 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(path, 0600)
	}
	if _, err := os.ReadFile(filepath.Join(lib, "locked00.go")); err == nil {
		t.Skip("account can read mode 000")
	}
	checkLinkedModes(t, h, map[string]any{"query": "SharedRoute"}, "and 7 more", "locked11.go")
}

func TestLinkedSearchGrouping(t *testing.T) {
	h, lib := linkedSearchFixture(t, 6)
	put := func(repo, name, s string) {
		if err := os.WriteFile(filepath.Join(filepath.Dir(lib), repo, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("lib02", "two words.go", "// OnlyHere a: b\nvar x = 1 // OnlyHere\n")
	put("lib02", "z.go", "// OnlyHere\n")
	put("lib04", "a.go", "// OnlyHere\n")
	put("lib04", "b.go", "// OnlyHere\n")

	got := h.LinkedSearchTail(t.Context(), map[string]any{"query": "OnlyHere"})
	for _, want := range []string{
		"lists them): lib02 3 in 2 file(s); lib04 2 in 2 file(s); no matches in lib00, lib01, lib03, lib05\n",
		"../lib02/two words.go:\n  2: var x = 1 // OnlyHere\n  1: // OnlyHere a: b\n../lib02/z.go:1: // OnlyHere\n",
		"../lib04/a.go:1: // OnlyHere\n../lib04/b.go:1: // OnlyHere\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in\n%s", want, got)
		}
	}
	if flat := flatLinked(got); !strings.Contains(flat, "../lib02/two words.go:2: var x = 1 // OnlyHere\n") {
		t.Error(flat)
	}

	all := h.LinkedSearchTail(t.Context(), map[string]any{"query": []string{"OnlyHere", "Nowhere"}, "repo": "all"})
	if !strings.Contains(all, "// \"OnlyHere\": no matches in lib00, lib01, lib03, lib05\n// \"Nowhere\": no matches in lib00, lib01, lib02, lib03, lib04, lib05\n") ||
		strings.Contains(all, "0 match") {
		t.Error(all)
	}
	// One repository was asked for: its answer names it, also without a match.
	if one := h.linkedSearchListing(t.Context(), h.Workspace.Linked()[:1], map[string]any{"query": "Nowhere"}); one != "// repo lib00  ../lib00  \"Nowhere\": 0 match(es)\n" {
		t.Error(one)
	}
}

// A repository that could not be read in full is never among those without a match.
func TestLinkedSearchGapIsNotNoMatch(t *testing.T) {
	h, lib := linkedSearchFixture(t, 3)
	if err := os.WriteFile(filepath.Join(lib, "large.go"), []byte("// InLarge\n"+strings.Repeat("//padding\n", 220000)), 0o644); err != nil {
		t.Fatal(err)
	}
	if textsearch.Backend() == "grep" {
		t.Skip("grep reads large files")
	}
	for _, repo := range []string{"", "all"} {
		got := h.LinkedSearchTail(t.Context(), map[string]any{"query": "InLarge", "repo": repo})
		if !strings.Contains(got, "no matches in lib01, lib02\n") || !strings.Contains(got, "INCOMPLETE") || !strings.Contains(got, "large.go") {
			t.Errorf("repo=%q: %s", repo, got)
		}
	}
}
