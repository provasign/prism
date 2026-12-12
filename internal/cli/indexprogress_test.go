package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

func progressEv(step int, text string, pct, sec int) grove.IndexProgress {
	return grove.IndexProgress{Running: true, Step: step, Steps: 6, Text: text, Percent: pct, Seconds: sec}
}

// Away from a terminal: nothing for the first ten seconds, then a line
// per phase and one every thirty seconds, and how long the run took.
func TestIndexProgressPipe(t *testing.T) {
	var buf bytes.Buffer
	p := newIndexProgressPrinter(&buf, false, nil)
	p.on(progressEv(1, "listing files", -1, 0))
	p.on(progressEv(2, "parsing files: 100 of 900", 11, 3))
	if buf.Len() != 0 {
		t.Fatalf("printed in the first ten seconds: %q", buf.String())
	}
	p.on(progressEv(2, "parsing files: 700 of 900", 77, 12))
	p.on(progressEv(2, "parsing files: 800 of 900", 88, 13)) // same phase, too soon
	p.on(progressEv(4, "compiler pass: go, 532 files", -1, 20))
	p.on(progressEv(4, "compiler pass: go, 532 files", -1, 49)) // 29 s later
	p.on(progressEv(4, "compiler pass: go, 532 files", -1, 51)) // 31 s later
	p.on(grove.IndexProgress{Running: false, Percent: -1, Seconds: 75})
	want := "prism: indexing [2/6] parsing files: 700 of 900 (77%) · 12s\n" +
		"prism: indexing [4/6] compiler pass: go, 532 files · 20s\n" +
		"prism: indexing [4/6] compiler pass: go, 532 files · 51s\n" +
		"prism: index ready in 1m 15s\n"
	if buf.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", buf.String(), want)
	}
	// A short run prints nothing at all.
	buf.Reset()
	p.on(progressEv(1, "listing files", -1, 0))
	p.on(grove.IndexProgress{Running: false, Percent: -1, Seconds: 2})
	if buf.Len() != 0 {
		t.Errorf("a two-second run printed: %q", buf.String())
	}
}

// On a terminal: one line rewritten in place from the first second, and
// cleared when the run ends.
func TestIndexProgressTerminal(t *testing.T) {
	var buf bytes.Buffer
	p := newIndexProgressPrinter(&buf, true, nil)
	p.on(progressEv(1, "listing files", -1, 0))
	if buf.Len() != 0 {
		t.Fatalf("printed before the first second: %q", buf.String())
	}
	p.on(progressEv(2, "parsing files: 100 of 900", 11, 1))
	p.on(progressEv(2, "parsing files: 100 of 900", 11, 1)) // unchanged: not redrawn
	p.on(progressEv(5, "building edges: symbols 4000 of 8000", 50, 2))
	p.on(grove.IndexProgress{Running: false, Percent: -1, Failed: "interrupted", Seconds: 3})
	got := buf.String()
	want := "\r\033[Kprism: indexing [2/6] parsing files: 100 of 900 (11%) · 1s" +
		"\r\033[Kprism: indexing [5/6] building edges: symbols 4000 of 8000 (50%) · 2s" +
		"\r\033[K"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if strings.Contains(got, "index ready") {
		t.Error("a failed run said the index is ready")
	}
}
