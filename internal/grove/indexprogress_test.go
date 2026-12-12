package grove

import (
	"testing"

	groveeng "github.com/provasign/grove/pkg/grove"
)

func TestIndexProgressText(t *testing.T) {
	for _, c := range []struct {
		phase, detail, text string
		pct                 int
	}{
		{"walking", "", "listing files", -1},
		{"parsing", "120/900 changed files parsed", "parsing files: 120 of 900", 13},
		{"persisting", "900/900 changed files written", "storing files: 900 of 900", 100},
		{"native", "", "compiler passes", -1},
		{"native", "js-ts: full pass over 532 file(s)", "compiler pass: js-ts, 532 files", -1},
		{"resolving", "4000/8000 symbols resolved (calls)", "building edges: symbols 4000 of 8000", 50},
		{"writing-edges", "68539 edges", "writing 68539 edges", -1},
		{"vacuum", "", "compacting the index", -1},
	} {
		if text, pct := indexProgressText(c.phase, c.detail); text != c.text || pct != c.pct {
			t.Errorf("%s %q = %q %d, want %q %d", c.phase, c.detail, text, pct, c.text, c.pct)
		}
	}
}

// The tracker follows a run from its first step to its end and tells
// whoever listens; a failed run keeps its reason.
func TestIndexTracker(t *testing.T) {
	var tr indexTracker
	var seen []IndexProgress
	tr.notify = func(p IndexProgress) { seen = append(seen, p) }
	if tr.state().Running {
		t.Fatal("running before any step")
	}
	tr.on(groveeng.IndexProgress{Phase: "parsing", Detail: "1/4 changed files parsed"})
	if s := tr.state(); !s.Running || s.Step != 2 || s.Steps != 6 || s.Percent != 25 || s.Text != "parsing files: 1 of 4" {
		t.Errorf("state = %+v", s)
	}
	tr.on(groveeng.IndexProgress{Phase: "complete"})
	if s := tr.state(); s.Running || s.Failed != "" {
		t.Errorf("after complete = %+v", s)
	}
	tr.on(groveeng.IndexProgress{Phase: "walking"})
	tr.on(groveeng.IndexProgress{Phase: "failed: context canceled"})
	if s := tr.state(); s.Running || s.Failed != "context canceled" {
		t.Errorf("after a failure = %+v", s)
	}
	if len(seen) != 4 || !seen[0].Running || seen[1].Running {
		t.Errorf("notified %+v", seen)
	}
}
