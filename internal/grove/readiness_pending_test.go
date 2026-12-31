package grove

import (
	"strings"
	"testing"

	groveeng "github.com/provasign/grove/pkg/grove"
)

// A pass that did not get through the changed files is an issue whatever
// its message says, for every analyzer, also in a run with nothing to do
// (django 7b09ce8280: Python ran out of time, exit code 0).
func TestReadinessPendingAnalysis(t *testing.T) {
	late := groveeng.PendingAnalysis{Analyzer: "python", Languages: []string{"python"}, Files: 9, Reason: "timed out after 11.696s", TimedOut: true, Stale: true}
	idle := []string{"skipped: no file changes since last index; python has not got through 9 changed file(s)"}
	got := Readiness(t.TempDir(), idle, late)
	if len(got) != 1 || got[0].Language != "python" || !got[0].Stale || !strings.Contains(got[0].Problem, "9 changed file(s) (timed out after 11.696s)") || !strings.Contains(got[0].Fix, "prism index") {
		t.Errorf("late Python pass: %+v", got)
	}
	late.Stale, late.Files = false, 0
	if got := Readiness(t.TempDir(), nil, late); len(got) != 1 || got[0].Stale || strings.Contains(got[0].Problem, "before the change") {
		t.Errorf("first pass: %+v", got)
	}
	// One issue per language, with the remedy for the cause where it is known.
	got = Readiness(t.TempDir(), []string{"java: javac resolver failed: exit status 1"},
		groveeng.PendingAnalysis{Analyzer: "java", Languages: []string{"java"}, Files: 1, Reason: "javac resolver failed: exit status 1", Stale: true})
	if len(got) != 1 || !got[0].Stale || !strings.Contains(got[0].Fix, "compiles") {
		t.Errorf("failed Java pass: %+v", got)
	}
	if got := Readiness(t.TempDir(), nil, groveeng.PendingAnalysis{Analyzer: "js-ts", Languages: []string{"typescript", "tsx", "javascript"}, Reason: "x", Stale: true}); len(got) != 1 || got[0].Language != "typescript" {
		t.Errorf("TypeScript: %+v", got)
	}
}
