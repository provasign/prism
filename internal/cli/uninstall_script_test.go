package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// uninstall.sh takes prism out of the settings of the agents and leaves
// everything else there, the files themselves above all: it once deleted
// ~/.claude.json, with the sign-in in it, when prism was its last server.
func TestUninstallScriptKeepsWhatIsNotPrisms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the shell script is not for Windows")
	}
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	home, project := t.TempDir(), t.TempDir()
	bin := filepath.Join(home, "bin", "prism")
	if out, err := exec.Command("go", "build", "-o", bin, filepath.Join(repo, "cmd", "prism")).CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	env := append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME=", "XDG_CACHE_HOME=", "INSTALL_DIR="+filepath.Dir(bin), "PROJECT="+project, "KILL_MCPS=0")
	claude := filepath.Join(home, ".claude.json")
	write(claude, `{"oauthAccount":{"id":"me"},"numStartups":42,"mcpServers":{"prism":{"command":"prism"}}}`, 0o600)
	write(filepath.Join(home, ".cursor", "mcp.json"), `{"mcpServers":{"prism":{"command":"prism"}},"inputs":[1]}`, 0o644)
	dotfile := filepath.Join(home, "dotfiles", "zshrc")
	write(dotfile, "alias a=b\nexport PATH=\""+filepath.Dir(bin)+":$PATH\"\n", 0o644)
	if err := os.Symlink(dotfile, filepath.Join(home, ".zshrc")); err != nil {
		t.Fatal(err)
	}
	mine := "## Deploy rules (mine)\n\nNever on Friday.\n"
	write(filepath.Join(project, "CLAUDE.md"), "# My project\n", 0o644)
	run := func(name string, args ...string) string {
		cmd := exec.Command(name, args...)
		cmd.Env, cmd.Dir = env, project
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	run(bin, "init", "--harness", "claude", ".")
	f, err := os.OpenFile(filepath.Join(project, "CLAUDE.md"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("\n" + mine)
	_ = f.Close()

	out := run("bash", filepath.Join(repo, "uninstall.sh"))

	var doc map[string]any
	raw, err := os.ReadFile(claude)
	if err != nil {
		t.Fatalf("~/.claude.json is gone: %v\n%s", err, out)
	}
	if json.Unmarshal(raw, &doc) != nil || doc["oauthAccount"] == nil || doc["numStartups"] != float64(42) || strings.Contains(string(raw), "prism") {
		t.Errorf("~/.claude.json: %s", raw)
	}
	if fi, _ := os.Stat(claude); fi.Mode().Perm() != 0o600 {
		t.Errorf("~/.claude.json is now %v", fi.Mode())
	}
	if b, err := os.ReadFile(filepath.Join(home, ".cursor", "mcp.json")); err != nil || !strings.Contains(string(b), "inputs") {
		t.Errorf("cursor's settings: %s %v", b, err)
	}
	if fi, err := os.Lstat(filepath.Join(home, ".zshrc")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf(".zshrc is no longer the link it was: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(dotfile); string(b) != "alias a=b\n" {
		t.Errorf(".zshrc: %q", b)
	}
	b, err := os.ReadFile(filepath.Join(project, "CLAUDE.md"))
	if err != nil || !strings.Contains(string(b), "# My project") || !strings.Contains(string(b), mine) || strings.Contains(string(b), "Prism") {
		t.Errorf("CLAUDE.md: %q %v\n%s", b, err, out)
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Error("the program is still there")
	}
}

// The manifest is a file of the repository: one that came with it does not
// lead prism uninstall to other files.
func TestUninstallFollowsNoManifestOutside(t *testing.T) {
	dir := t.TempDir()
	root, victim := filepath.Join(dir, "repo"), filepath.Join(dir, "victim")
	for _, d := range []string{filepath.Join(root, ".grove"), filepath.Join(root, "src"), victim} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	keep := map[string]string{
		filepath.Join(victim, "settings.json"): `{"permissions":{"deny":["x"]}}`,
		filepath.Join(victim, "rc"):            "# only comments\n",
		filepath.Join(root, "src", "a.json"):   `{"a":1}`,
	}
	for p, body := range keep {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := installManifest{Entries: []manifestEntry{
		{File: "../victim/settings.json", Kind: "json", Keys: []string{"permissions.deny"}},
		{File: "../victim/rc", Kind: "lines", Created: true, Lines: []string{"x"}},
		{File: "src/a.json", Kind: "json", Created: true, Keys: []string{"a"}},
		{File: filepath.ToSlash(filepath.Join(victim, "rc")), Kind: "lines", Created: true},
	}}
	if err := os.Symlink(victim, filepath.Join(root, ".claude")); err == nil {
		m.Entries = append(m.Entries, manifestEntry{File: ".claude/settings.json", Kind: "json", Keys: []string{"permissions.deny"}})
	}
	raw, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(root, manifestPath), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if rc := cmdUninstall([]string{root}); rc != exitFinding {
		t.Errorf("exit %d, want %d", rc, exitFinding)
	}
	for p, body := range keep {
		if b, err := os.ReadFile(p); err != nil || string(b) != body {
			t.Errorf("%s: %q %v", p, b, err)
		}
	}
}

// The token goes into a file of its own, not through a link the repository
// came with, and only its owner may read it.
func TestServeTokenDoesNotFollowALink(t *testing.T) {
	root, victim := t.TempDir(), filepath.Join(t.TempDir(), "rc")
	if err := os.WriteFile(victim, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".grove"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(root, ".grove", "serve.token")); err != nil {
		t.Skip("no links here")
	}
	token, path, err := serveToken(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "mine\n" {
		t.Errorf("the linked file holds %q", b)
	}
	if b, _ := os.ReadFile(path); strings.TrimSpace(string(b)) != token {
		t.Errorf("the token file holds %q", b)
	}
	if fi, _ := os.Lstat(path); runtime.GOOS != "windows" && fi.Mode() != 0o600 {
		t.Errorf("the token file is %v", fi.Mode())
	}
}
