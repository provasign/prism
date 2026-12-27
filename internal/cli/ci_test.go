package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ciFixture(t *testing.T, baseYAML string) string {
	t.Helper()
	dir := t.TempDir()
	writeCLIFile(t, dir, "go.mod", "module example.com/ci\n\ngo 1.22\n")
	writeCLIFile(t, dir, "a.go", "package ci\n\nfunc Sum(a int) int { return a }\n")
	writeCLIFile(t, dir, "b.go", "package ci\n\nfunc One() int { return Sum(1) }\n\nfunc Two() int { return Sum(2) }\n")
	if baseYAML != "" {
		writeCLIFile(t, dir, "prism.yaml", baseYAML)
	}
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "base")
	if rc := cmdIndex([]string{dir, "--allow-heuristic"}); rc != 0 {
		t.Fatalf("index rc=%d", rc)
	}
	// The change: Sum gains a parameter; One is updated, Two is missed.
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package ci\n\nfunc Sum(a, b int) int { return a + b }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.go"), []byte("package ci\n\nfunc One() int { return Sum(1, 0) }\n\nfunc Two() int { return Sum(2) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// MKT-01: prism ci fails a change that misses a caller, annotates it, and
// takes its settings from the base revision only.
func TestCIGateFailsOnMissedCaller(t *testing.T) {
	dir := ciFixture(t, "")
	var rc int
	out := captureStdout(func() { _ = captureStderr(func() { rc = cmdCI([]string{dir, "--format", "github"}) }) })
	if rc != exitFinding || !strings.Contains(out, "::error file=b.go,line=5") {
		t.Fatalf("rc=%d\n%s", rc, out)
	}
	sarif := captureStdout(func() { _ = captureStderr(func() { _ = cmdCI([]string{dir, "--format", "sarif"}) }) })
	var doc map[string]any
	if err := json.Unmarshal([]byte(sarif), &doc); err != nil || doc["version"] != "2.1.0" {
		t.Fatalf("sarif: %v\n%s", err, sarif)
	}
	js := captureStdout(func() { _ = captureStderr(func() { _ = cmdCI([]string{dir, "--format", "json"}) }) })
	var rep ciReport
	if err := json.Unmarshal([]byte(js), &rep); err != nil || rep.SchemaVersion != 1 || rep.Verdict != "fail" || len(rep.Findings) != 1 {
		t.Fatalf("json: %v %+v", err, rep)
	}
}

func TestCIGateSettingsComeFromBase(t *testing.T) {
	// Base says only arch fails the gate: the missed site is a warning.
	dir := ciFixture(t, "ci_fail_on: arch\n")
	var rc int
	out := captureStdout(func() { _ = captureStderr(func() { rc = cmdCI([]string{dir, "--format", "github"}) }) })
	if rc != exitOK || !strings.Contains(out, "::warning file=b.go,line=5") {
		t.Fatalf("base ci_fail_on: arch: rc=%d\n%s", rc, out)
	}
	// A change that tries to switch its own gate off has no effect.
	dir = ciFixture(t, "")
	writeCLIFile(t, dir, "prism.yaml", "ci_fail_on: []\n")
	_ = captureStdout(func() { _ = captureStderr(func() { rc = cmdCI([]string{dir}) }) })
	if rc != exitFinding {
		t.Fatalf("working-tree prism.yaml must not change the gate: rc=%d", rc)
	}
}

func runCI(t *testing.T, args ...string) (int, ciReport, string) {
	t.Helper()
	var rc int
	js := captureStdout(func() { _ = captureStderr(func() { rc = cmdCI(append(args, "--format", "json")) }) })
	var rep ciReport
	if err := json.Unmarshal([]byte(js), &rep); err != nil {
		t.Fatalf("rc=%d: %v\n%s", rc, err, js)
	}
	text := captureStdout(func() { _ = captureStderr(func() { _ = cmdCI(args) }) })
	return rc, rep, text
}

func ciRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	writeCLIFile(t, dir, "go.mod", "module example.com/ci\n\ngo 1.22\n")
	for rel, content := range files {
		writeCLIFile(t, dir, rel, content)
	}
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "base")
	return dir
}

// A change that could not be verified is not a pass.
func TestCIReportsWhatItDidNotVerify(t *testing.T) {
	files := map[string]string{
		"a.go": "package ci\n\nconst Limit = 1\n",
		"b.go": "package ci\n\nfunc Over(n int) bool { return n > Limit }\n",
	}
	dir := ciRepo(t, files)
	writeCLIFile(t, dir, "a.go", "package ci\n\nconst Maximum = 1\n")
	rc, rep, text := runCI(t, dir)
	if rc != exitOK || rep.Verdict != "review" || len(rep.Unverified) == 0 || !strings.Contains(text, "not verified: const") {
		t.Fatalf("rc=%d %+v\n%s", rc, rep, text)
	}
	summary := filepath.Join(t.TempDir(), "summary.md")
	t.Setenv("GITHUB_STEP_SUMMARY", summary)
	out := captureStdout(func() { _ = captureStderr(func() { _ = cmdCI([]string{dir, "--format", "github"}) }) })
	md, _ := os.ReadFile(summary)
	if strings.Count(out, "::warning title=prism not verified::") != 1 || !strings.HasPrefix(string(md), "## prism ci: review\n") || !strings.Contains(string(md), "**Not verified (") {
		t.Fatalf("annotations:\n%s\nsummary:\n%s", out, md)
	}

	files["prism.yaml"] = "ci_fail_on: missed_sites, unverified\n"
	dir = ciRepo(t, files)
	writeCLIFile(t, dir, "a.go", "package ci\n\nconst Maximum = 1\n")
	if rc, rep, _ := runCI(t, dir); rc != exitFinding || rep.Verdict != "fail" {
		t.Fatalf("ci_fail_on: unverified: rc=%d %+v", rc, rep)
	}
}

// A misspelled ci_fail_on is reported and leaves the gate on.
func TestCIFailOnMisspelled(t *testing.T) {
	dir := ciFixture(t, "ci_fail_on: missed-sites\n")
	rc, rep, text := runCI(t, dir)
	if rc != exitFinding || rep.Verdict != "fail" || !strings.Contains(text, "note: ci_fail_on in HEAD:prism.yaml names missed-sites") {
		t.Fatalf("rc=%d %+v\n%s", rc, rep, text)
	}
	dir = ciFixture(t, "ci_fail_on: none\n")
	if rc, rep, _ := runCI(t, dir); rc != exitOK || len(rep.Notes) != 0 || len(rep.Findings) != 1 {
		t.Fatalf("none: rc=%d %+v", rc, rep)
	}
}

// The base's architecture rules hold for a change that deletes them, in a
// repository's subdirectory too, and one unreadable rule does not switch the
// others off.
func TestCIArchRulesComeFromBase(t *testing.T) {
	for _, sub := range []string{"", "service"} {
		in := func(rel string) string { return filepath.ToSlash(filepath.Join(sub, rel)) }
		dir := ciRepo(t, map[string]string{
			in("go.mod"):     "module example.com/svc\n\ngo 1.22\n",
			in("lib/lib.go"): "package lib\n\nfunc Do() {}\n",
			in("app/app.go"): "package app\n\nfunc Run() {}\n",
			in("prism.yaml"): "arch_deny: \"x => y\"\narch_deny: \"app -> lib\"\n",
		})
		root := filepath.Join(dir, sub)
		writeCLIFile(t, root, "app/app.go", "package app\n\nimport \"example.com/svc/lib\"\n\nfunc Run() { lib.Do() }\n")
		check := func(what string, note bool) {
			t.Helper()
			rc, rep, text := runCI(t, root)
			if rc != exitFinding || rep.Verdict != "fail" || len(rep.Findings) != 1 || rep.Findings[0].Kind != "arch" {
				t.Fatalf("%q, %s: rc=%d %+v", sub, what, rc, rep)
			}
			if !strings.Contains(text, `not verified: architecture rules that could not be read were NOT checked: arch rule "x => y"`) {
				t.Errorf("%q, %s: the unreadable rule is not named:\n%s", sub, what, text)
			}
			if strings.Contains(text, `removes the architecture rule "app -> lib"`) != note {
				t.Errorf("%q, %s: note:\n%s", sub, what, text)
			}
		}
		check("rules kept", false)
		writeCLIFile(t, root, "prism.yaml", "version: 1\n")
		check("rules deleted by the change", true)
	}
}

func TestCIUnknownBaseIsAUsageError(t *testing.T) {
	dir := ciRepo(t, map[string]string{"a.go": "package ci\n"})
	var rc int
	errText := captureStderr(func() { _ = captureStdout(func() { rc = cmdCI([]string{dir, "--base", "nope"}) }) })
	if rc != exitUsage || !strings.Contains(errText, `unknown revision "nope"`) {
		t.Fatalf("rc=%d %s", rc, errText)
	}
}
