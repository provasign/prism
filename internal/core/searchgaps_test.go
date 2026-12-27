package core

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/textsearch"
)

// A term that is only in a file past the size limit is not "absent", and a
// removed name found there is not clean.
func TestSearchNamesLargeFilesThatMatch(t *testing.T) {
	h := evidenceHandler(t, map[string]string{
		"go.mod":  "module example.com/app\n\ngo 1.22\n",
		"a.go":    "package app\n\nfunc Ocelot() {}\n",
		"big.sql": strings.Repeat("-- filler\n", 300000) + "SELECT giraffeTable, Ocelot;\n",
	})
	text := func(args map[string]any) string {
		t.Helper()
		out, err := h.Invoke("prism_search", args)
		if err != nil {
			t.Fatal(err)
		}
		s, ok := renderSearchAsText(out.(map[string]any))
		if !ok {
			s = fmt.Sprint(out) // an index warning makes it JSON
		}
		return s
	}
	limited := textsearch.Backend() != "grep"
	for _, q := range []string{"giraffeTable", "Ocelot"} {
		for _, args := range []map[string]any{
			{"query": q, "scope": "text"}, {"query": q, "scope": "text", "exhaustive": true},
			{"query": q}, {"query": q, "scope": "text", "files_only": true},
		} {
			got := text(args)
			if strings.Contains(got, "NOT searched, over 2 MB: big.sql (") != (limited && args["exhaustive"] == nil) {
				t.Errorf("%v: the large file is not named:\n%s", args, got)
			}
			if args["exhaustive"] != nil {
				if !strings.Contains(got, "big.sql") || !strings.Contains(got, "300001: SELECT giraffeTable") {
					t.Errorf("%v: not every line:\n%s", args, got)
				}
				continue
			}
			if limited && (strings.Contains(got, "COMPLETE") && !strings.Contains(got, "INCOMPLETE") || strings.Contains(got, "search completed")) {
				t.Errorf("%v: claims to be complete:\n%s", args, got)
			}
		}
	}
	if got := text(map[string]any{"query": "absentEverywhere", "scope": "text"}); strings.Contains(got, "NOT searched") || !strings.Contains(got, "search completed") {
		t.Errorf("nothing was missed, and the answer says otherwise:\n%s", got)
	}

	out, err := h.Invoke("prism_verify", map[string]any{"removed_symbols": []any{"giraffeTable"}})
	if err != nil {
		t.Fatal(err)
	}
	if m := out.(map[string]any); m["gateFailure"] != true {
		t.Errorf("verify --removed: %v", m)
	}
	impact, err := h.Invoke("prism_change_impact", map[string]any{"query": "Ocelot"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(toStrings(anySlice(impact.(map[string]any)["otherMentions"])), "\n"); strings.Contains(got, "Not among them: NOT searched, over 2 MB: big.sql") != limited {
		t.Errorf("change-impact's line count:\n%s", got)
	}

	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		return
	}
	writeIn(t, h.Root, "locked.txt", "zebra\n")
	if err := os.Chmod(filepath.Join(h.Root, "locked.txt"), 0); err != nil {
		t.Fatal(err)
	}
	if got := text(map[string]any{"query": "zebra", "scope": "text"}); !strings.Contains(got, "could not be read: locked.txt") {
		t.Errorf("an unreadable file is not named:\n%s", got)
	}
	if got := text(map[string]any{"query": "Ocelot", "scope": "text", "exhaustive": true}); strings.Contains(got, "COMPLETE — every match") {
		t.Errorf("claims every line with a file unread:\n%s", got)
	}
	if out, err := h.Invoke("prism_verify", map[string]any{"removed_symbols": []any{"zebra"}}); err == nil {
		t.Errorf("verify --removed with a file it could not read: %v", out)
	}
}
