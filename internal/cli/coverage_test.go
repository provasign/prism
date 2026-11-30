package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/core"
)

func writeCLIFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func setupCLIProject(t *testing.T) string {
	dir := t.TempDir()
	// A project marker, as prism init leaves: queries refuse to index a
	// directory that is no project (CON-11).
	_ = writeCLIFile(t, dir, "prism.yaml", "version: 2\n")
	_ = writeCLIFile(t, dir, "main.go", "package main\n\n"+strings.Repeat("// fixture padding for cache pointer savings\n", 20)+"func Main() {}\n")
	_ = writeCLIFile(t, dir, "main_test.go", "package main\n\nimport \"testing\"\n\nfunc TestMain(t *testing.T) { Main() }\n")
	return dir
}

func TestCmdIndexAndStatus_Smoke(t *testing.T) {
	dir := setupCLIProject(t)
	if got := cmdIndex([]string{dir}); got != 0 {
		t.Fatalf("cmdIndex=%d", got)
	}
	if got := cmdStatus([]string{dir}); got != 0 {
		t.Fatalf("cmdStatus=%d", got)
	}
	out := captureStdout(func() {
		if got := cmdDoctor([]string{dir, "--format", "json"}); got != 0 {
			t.Fatalf("cmdDoctor=%d", got)
		}
	})
	// `prism doctor` must surface Grove's per-language capability manifest so
	// "does prism support X" has an answer without a separate `grove doctor`
	// run (2026-09-22 handoff gap).
	for _, want := range []string{`"languages"`, `"schemaVersion"`, `"resolution"`} {
		if !strings.Contains(out, want) {
			t.Errorf("cmdDoctor output missing %s: %s", want, out)
		}
	}
	if got := cmdMap([]string{dir}); got != 0 {
		t.Fatalf("cmdMap=%d", got)
	}
	if got := cmdMap([]string{dir, "--json", "--depth", "1"}); got != 0 {
		t.Fatalf("cmdMap json=%d", got)
	}
	if got := cmdCycles([]string{dir}); got != 0 {
		t.Fatalf("cmdCycles=%d", got)
	}
}

func TestCmdQueryAndSearchAndLookup_Smoke(t *testing.T) {
	dir := setupCLIProject(t)
	if got := cmdIndex([]string{dir}); got != 0 {
		t.Fatalf("cmdIndex=%d", got)
	}
	// No terms must fail closed with guidance, not silently guess.
	if got := cmdQuery([]string{"--limit", "10", "--profile", "default", dir}); got == 0 {
		t.Fatal("cmdQuery with no terms should fail closed, got exit 0")
	}
	if got := cmdQuery([]string{"--terms", "Main,init", dir}); got != 0 {
		t.Fatalf("cmdQuery --terms=%d", got)
	}
	if got := cmdSearch([]string{"Main", "--limit", "5", "--dir", dir}); got != 0 {
		t.Fatalf("cmdSearch=%d", got)
	}
	// Query one known symbol from search path.
	if got := cmdLookup([]string{"Main", dir}); got != 2 {
		t.Fatalf("cmdLookup=%d", got)
	}
	if got := cmdLookup([]string{"Main", "--dir", dir}); got != 0 {
		t.Fatalf("cmdLookup --dir after symbol=%d", got)
	}
	if got := cmdLookup([]string{"--dir", dir, "Main"}); got != 0 {
		t.Fatalf("cmdLookup --dir before symbol=%d", got)
	}
	batch := captureStdout(func() {
		if got := cmdLookup([]string{"Main", "TestMain", "--dir", dir}); got != 0 {
			t.Fatalf("cmdLookup batch with --dir=%d", got)
		}
	})
	if !strings.Contains(batch, "// lookup Main") || !strings.Contains(batch, "// lookup TestMain") || strings.Contains(batch, `"results"`) {
		t.Fatalf("cmdLookup batch not rendered as text per name: %s", batch)
	}
	t.Chdir(dir)
	twoNames := captureStdout(func() {
		if got := cmdLookup([]string{"Main", "TestMain"}); got != 0 {
			t.Fatalf("cmdLookup two bare names=%d", got)
		}
	})
	if !strings.Contains(twoNames, "// lookup Main") || !strings.Contains(twoNames, "// lookup TestMain") {
		t.Fatalf("cmdLookup treated a second name as a directory: %s", twoNames)
	}
	bareBatch := captureStdout(func() {
		if got := cmdLookup([]string{"Main", "TestMain", "MissingName"}); got != 0 {
			t.Fatalf("cmdLookup bare batch=%d", got)
		}
	})
	if !strings.Contains(bareBatch, "// lookup Main") || !strings.Contains(bareBatch, "// lookup TestMain") ||
		!strings.Contains(bareBatch, "// lookup MissingName") || !strings.Contains(bareBatch, "NO EXACT MATCH") ||
		strings.Contains(bareBatch, `"results"`) {
		t.Fatalf("cmdLookup bare batch omitted source or miss: %s", bareBatch)
	}
	if got := cmdReferences([]string{"Main", dir}); got != 0 {
		t.Fatalf("cmdReferences=%d", got)
	}
	if got := cmdReferences([]string{"Main", "--format", "json", dir}); got != 0 {
		t.Fatalf("cmdReferences --format json=%d", got)
	}
}

func TestCmdRead_Smoke(t *testing.T) {
	dir := setupCLIProject(t)
	if got := cmdRead([]string{"main.go", "--dir", dir}); got != 0 {
		t.Fatalf("cmdRead=%d", got)
	}
}

func TestCmdReadTextUsesCompactMCPWindow(t *testing.T) {
	dir := setupCLIProject(t)
	writeCLIFile(t, dir, "large.go", "package main\n"+strings.Repeat("// source line\n", 799))
	for _, args := range [][]string{
		{"large.go", "--dir", dir},
		{"large.go", "--from", "1", "--to", "560", "--dir", dir},
	} {
		out := captureStdout(func() {
			if got := cmdRead(args); got != 0 {
				t.Fatalf("cmdRead %v = %d", args, got)
			}
		})
		if !strings.Contains(out, "lines 1-240 of 800") || !strings.Contains(out, "clamped to 1-240") || strings.Contains(out, "241→") {
			t.Fatalf("cmdRead %v did not use compact MCP read window:\n%s", args, out)
		}
	}
}

// The MCP read's field names work on the CLI too: an agent moving from the
// tool to the shell wrote `prism read f --from 114 --to 147 --dir D` and got
// "unknown flag".
func TestCmdReadAcceptsFromToAndDir(t *testing.T) {
	dir := setupCLIProject(t)
	for _, args := range [][]string{
		{"main.go", "--from", "21", "--to", "22", "--dir", dir},
		{"main.go", "--from=21", "--to=22", "--dir=" + dir},
	} {
		out := captureStdout(func() {
			if got := cmdRead(args); got != 0 {
				t.Fatalf("cmdRead %v = %d", args, got)
			}
		})
		if !strings.Contains(out, "21→") || !strings.Contains(out, "22→") || strings.Contains(out, "23→") || strings.Contains(out, "20→") {
			t.Fatalf("cmdRead %v did not return lines 21-22:\n%s", args, out)
		}
	}
}

func TestCmdUsageErrors(t *testing.T) {
	if got := cmdQuery([]string{}); got != 2 {
		t.Fatalf("cmdQuery usage=%d", got)
	}
	if got := cmdRead([]string{}); got != 2 {
		t.Fatalf("cmdRead usage=%d", got)
	}
	if got := cmdSearch([]string{}); got != 2 {
		t.Fatalf("cmdSearch usage=%d", got)
	}
	if got := cmdLookup([]string{}); got != 2 {
		t.Fatalf("cmdLookup usage=%d", got)
	}
	if got := cmdLookup([]string{"Main", "./no-such-dir"}); got != exitUsage {
		t.Fatalf("cmdLookup mistyped directory path=%d, want the directory error", got)
	}
	if got := cmdLookup([]string{"Main", "--dir"}); got != 2 {
		t.Fatalf("cmdLookup missing --dir path=%d", got)
	}
	if got := cmdLookup(append([]string{"Main", "Other", "Third", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten"}, "Eleven")); got != 2 {
		t.Fatalf("cmdLookup more than ten names=%d", got)
	}
	if got := cmdReferences([]string{}); got != 2 {
		t.Fatalf("cmdReferences usage=%d", got)
	}
}

func TestCmdCompact_BadAndGoodStdin(t *testing.T) {
	dir := setupCLIProject(t)

	r1, w1, _ := os.Pipe()
	_, _ = w1.WriteString("not-json")
	_ = w1.Close()
	old := os.Stdin
	os.Stdin = r1
	if got := cmdCompact([]string{dir}); got != 2 {
		t.Fatalf("cmdCompact bad stdin=%d", got)
	}
	os.Stdin = old

	r2, w2, _ := os.Pipe()
	_, _ = w2.WriteString(`[{"role":"user","content":"hello"}]`)
	_ = w2.Close()
	os.Stdin = r2
	if got := cmdCompact([]string{dir}); got != 0 {
		t.Fatalf("cmdCompact good stdin=%d", got)
	}
	os.Stdin = old
}

func TestCmdFeedback_Smoke(t *testing.T) {
	dir := setupCLIProject(t)

	if got := cmdFeedback([]string{}); got != 2 {
		t.Fatalf("cmdFeedback usage=%d", got)
	}
	if got := cmdFeedback([]string{"--rating", "10", dir}); got != 2 {
		t.Fatalf("cmdFeedback invalid rating=%d", got)
	}
	if got := cmdFeedback([]string{"--rating", "4", "--tool", "prism_query", "--notes", "ok", dir}); got != 0 {
		t.Fatalf("cmdFeedback=%d", got)
	}
}

func TestInvokeTool_Smoke(t *testing.T) {
	dir := setupCLIProject(t)
	out, err := invokeTool(dir, rawRequest{"prism_drift", nil})
	if err != nil {
		t.Fatalf("invokeTool: %v", err)
	}
	if out == nil {
		t.Fatal("expected output")
	}
}

func TestInvokeTool_DoesNotReuseConversationCache(t *testing.T) {
	dir := setupCLIProject(t)
	if _, err := invokeTool(dir, core.ReadRequest{File: "main.go"}); err != nil {
		t.Fatalf("first prism_read: %v", err)
	}
	out, err := invokeTool(dir, core.ReadRequest{File: "main.go"})
	if err != nil {
		t.Fatalf("second prism_read: %v", err)
	}
	got, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("unexpected output type %T", out)
	}
	if got["strategy"] == "sha-pointer" {
		t.Fatal("standalone CLI read returned a conversation-only SHA pointer")
	}
}

func TestRun_DispatchSmoke(t *testing.T) {
	if got := Run([]string{}); got != 0 {
		t.Fatalf("Run empty=%d", got)
	}
	if got := Run([]string{"help"}); got != 0 {
		t.Fatalf("Run help=%d", got)
	}
	if got := Run([]string{"version"}); got != 0 {
		t.Fatalf("Run version=%d", got)
	}
	if got := Run([]string{"--version"}); got != 0 {
		t.Fatalf("Run --version=%d", got)
	}
	if got := Run([]string{"unknown-subcmd"}); got != 2 {
		t.Fatalf("Run unknown=%d", got)
	}
}

func TestRunRejectsRemovedLedgerCommands(t *testing.T) {
	for _, command := range []string{"savings", "stats"} {
		if got := Run([]string{command}); got != 2 {
			t.Errorf("Run(%q)=%d, want unknown-command exit 2", command, got)
		}
	}
	if strings.Contains(helpText, "prism savings") || strings.Contains(helpText, "prism stats") {
		t.Fatal("help still advertises a removed persistent-ledger command")
	}
}

func TestCmdMCP_ErrorPath(t *testing.T) {
	dir := t.TempDir()
	fileRoot := writeCLIFile(t, dir, "not-a-dir.txt", "x")
	if got := cmdMCP([]string{fileRoot}); got != 1 {
		t.Fatalf("cmdMCP error path=%d", got)
	}
}

func TestCmdMCP_EOFReturnsZero(t *testing.T) {
	dir := setupCLIProject(t)

	r, w, _ := os.Pipe()
	_ = w.Close() // immediate EOF
	oldIn := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = oldIn }()

	if got := cmdMCP([]string{dir}); got != 0 {
		t.Fatalf("cmdMCP eof=%d", got)
	}
}

func TestCmdMCPCompact_EOFReturnsZero(t *testing.T) {
	dir := setupCLIProject(t)

	r, w, _ := os.Pipe()
	_ = w.Close()
	oldIn := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = oldIn }()

	if got := cmdMCP([]string{"--compact", dir}); got != 0 {
		t.Fatalf("cmdMCP --compact eof=%d", got)
	}
}

func TestCmdMCPCompactRejectsUnknownFlag(t *testing.T) {
	if got := cmdMCP([]string{"--compcat"}); got != 2 {
		t.Fatalf("cmdMCP unknown flag=%d, want 2", got)
	}
}

func TestRun_SubcommandUsagePaths(t *testing.T) {
	if got := Run([]string{"query"}); got != 2 {
		t.Fatalf("Run query usage=%d", got)
	}
	if got := Run([]string{"read"}); got != 2 {
		t.Fatalf("Run read usage=%d", got)
	}
	if got := Run([]string{"search"}); got != 2 {
		t.Fatalf("Run search usage=%d", got)
	}
	if got := Run([]string{"lookup"}); got != 2 {
		t.Fatalf("Run lookup usage=%d", got)
	}
	if got := Run([]string{"feedback"}); got != 2 {
		t.Fatalf("Run feedback usage=%d", got)
	}
}

func TestCLIHelpersAndConfigPaths(t *testing.T) {
	dir := setupCLIProject(t)

	if got := cmdConfig([]string{dir}); got != 0 {
		t.Fatalf("cmdConfig=%d", got)
	}

	if p := detectSelfPath(); p == "" {
		t.Fatal("detectSelfPath returned empty path")
	}

	// newClient should reject a file path used as a repo root.
	badRoot := writeCLIFile(t, t.TempDir(), "not-dir.txt", "x")
	if _, _, err := newClient(badRoot); err == nil {
		t.Fatal("expected newClient to fail for non-directory root")
	}

}

// TestCmdErrorPaths_FileAsDir exercises the error-return branches of several
// cmd functions. Using a regular file as the project root causes
// config.LoadFromDir to return ENOTDIR (not IsNotExist), which propagates as
// a non-nil error through newClient and invokeTool.
// On Windows, ERROR_PATH_NOT_FOUND is treated as IsNotExist, so the function
// returns success instead of an error — skip there.
func TestCmdErrorPaths_FileAsDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ENOTDIR treated as IsNotExist on Windows")
	}
	f, err := os.CreateTemp("", "prism_not_a_dir*.txt")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	defer os.Remove(f.Name())
	notADir := f.Name()

	if rc := cmdConfig([]string{notADir}); rc != 1 {
		t.Errorf("cmdConfig file-as-dir: want rc=1, got %d", rc)
	}
	if rc := cmdStatus([]string{notADir}); rc != 1 {
		t.Errorf("cmdStatus file-as-dir: want rc=1, got %d", rc)
	}
	if rc := cmdIndex([]string{notADir}); rc != 1 {
		t.Errorf("cmdIndex file-as-dir: want rc=1, got %d", rc)
	}
	if rc := cmdServe([]string{notADir}); rc != 1 {
		t.Errorf("cmdServe file-as-dir: want rc=1, got %d", rc)
	}
}

// rawRequest is a tool call with no typed request (tests only).
type rawRequest struct {
	tool string
	args map[string]any
}

func (r rawRequest) Tool() string         { return r.tool }
func (r rawRequest) Args() map[string]any { return r.args }
