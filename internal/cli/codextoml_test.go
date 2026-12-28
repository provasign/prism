package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func decoded(t *testing.T, name, text string) map[string]any {
	t.Helper()
	var m map[string]any
	if _, err := toml.Decode(text, &m); err != nil {
		t.Fatalf("%s: not valid any more: %v\n%s", name, err, text)
	}
	return m
}

// What the user has written for Prism, or beside it, is still there after
// init, and a second time changes nothing.
func TestCodexConfigKeepsWhatIsTheirs(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".codex", "config.toml")
	write := func() string {
		t.Helper()
		if err := writePrismCodexConfig(path, "prism", []string{"mcp", "--compact"}); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(path)
		return string(raw)
	}
	mustWriteFile(t, path, "\ufeff[mcp_servers.prism]\ncommand = \"/old\"\nenabled = false # for now\nstartup_timeout_sec = 20.5\nenv_vars = [\n  \"HOME\",\n]\nenv.\"x.y\" = \"1\"\nenv.TOKEN = \"a\\\"b\"\n[mcp_servers.prism.tools.search]\nz = 1\n\n# my notes: keep\n# [mcp_servers.jira]\n# command = \"jira\"\n")
	once := write()
	if !strings.HasPrefix(once, "\ufeff") || !strings.Contains(once, "# my notes: keep\n# [mcp_servers.jira]\n# command = \"jira\"\n") {
		t.Errorf("a mark or a comment is gone:\n%s", once)
	}
	prism := decoded(t, "kept", strings.TrimPrefix(once, "\ufeff"))["mcp_servers"].(map[string]any)["prism"].(map[string]any)
	want := map[string]any{"command": "prism", "args": []any{"mcp", "--compact"}, "enabled": false, "startup_timeout_sec": 20.5,
		"env": map[string]any{"TOKEN": `a"b`, "x.y": "1"}, "env_vars": []any{"HOME"}, "tools": map[string]any{"prism": map[string]any{"approval_mode": "approve"}}}
	if !reflect.DeepEqual(prism, want) {
		t.Errorf("%v\n%s", prism, once)
	}
	if dir := os.Getenv("CODEX_TOML_OUT"); dir != "" {
		mustWriteFile(t, filepath.Join(dir, "kept", "config.toml"), once)
	}
	if again := write(); again != once {
		t.Errorf("a second time:\n%s\n---\n%s", once, again)
	}
	if ok, err := removePrismCodexConfig(path); !ok || err != nil {
		t.Errorf("%v %v", ok, err)
	}
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "TOKEN") || !strings.Contains(string(raw), "# my notes: keep") {
		t.Errorf("after removal:\n%s", raw)
	}
	mustWriteFile(t, path, "mcp_servers = { prism = { command = \"/old\" } }\n")
	if ok, err := removePrismCodexConfig(path); ok || err == nil {
		t.Errorf("an entry that stays is not said: %v %v", ok, err)
	}
}

// However a config names Prism, init leaves one entry in a file that Codex
// can read, and uninstall none; what else is in it stays.
func TestCodexConfigStaysValid(t *testing.T) {
	const other = "model = \"o\"\n"
	for name, tc := range map[string]struct {
		text    string
		refused bool // left as it is: the entry cannot be added to it
	}{
		"empty":                    {text: ""},
		"a comment on the header":  {text: other + "[mcp_servers.prism] # mine\ncommand = \"/old\"\n"},
		"spaces in the header":     {text: other + "[ mcp_servers . \"prism\" ]\ncommand = \"/old\"\n[mcp_servers.other]\ncommand = \"x\"\n"},
		"dotted keys":              {text: other + "mcp_servers.prism.command = \"/old\"\nmcp_servers.prism.args = [\n  \"mcp\",\n]\nmcp_servers.other.command = \"x\"\n[tui]\na = 1\n"},
		"an inline table":          {text: other + "[mcp_servers]\nprism = { command = \"/old\", args = [\"mcp\"] }\nother = { command = \"x\" }\n"},
		"dotted inside the table":  {text: "[mcp_servers]\nprism.command = \"/old\"\n'prism'.args = []\nother.command = \"x\"\n"},
		"a nested array":           {text: "[mcp_servers.prism]\ncommand = \"/old\"\nargs = [\n[\"a\"],\n[\"b\"],\n]\n[mcp_servers.other]\ncommand = \"x\"\n"},
		"text that looks like one": {text: "note = \"\"\"\n[mcp_servers.prism]\ncommand = 1\n\"\"\"\nraw = '''\n[[mcp_servers]]\nname = \"prism\"\n'''\n[tui]\na = 1\n"},
		"a longer name":            {text: "[mcp_servers.prism-two]\ncommand = \"x\"\n[mcp_servers.\"prism.x\"]\ncommand = \"y\"\n"},
		"only a child":             {text: "[mcp_servers.prism.tools.search] # c\nx = 1\n"},
		"a list":                   {text: "[[mcp_servers]]\nname = \"prism\"\ncommand = \"/old\"\n"},
		"windows line ends":        {text: "model = \"o\"\r\n[mcp_servers.prism] # x\r\ncommand = \"/old\"\r\n[tui]\r\na = 1\r\n"},
		"everything in one table":  {text: "mcp_servers = { other = { command = \"x\" } }\n", refused: true},
		"a list with another":      {text: "[[mcp_servers]]\nname = \"other\"\ncommand = \"x\"\n", refused: true},
		"not valid before":         {text: "model = \n[mcp_servers.prism]\ncommand = \"/old\"\n", refused: true},
		"twice, and so not valid":  {text: "[mcp_servers.prism]\ncommand = \"a\"\n[mcp_servers.prism]\ncommand = \"b\"\n"},
		"a comment above the next": {text: "[mcp_servers.prism]\ncommand = \"/old\"\n\n# about the tui\n[tui]\na = 1\n"},
	} {
		path := filepath.Join(t.TempDir(), ".codex", "config.toml")
		mustWriteFile(t, path, tc.text)
		read := func() string {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			return string(raw)
		}
		err := writePrismCodexConfig(path, `C:\bin\prism "x"`, []string{"mcp", "--compact"})
		if tc.refused {
			if err == nil || read() != tc.text {
				t.Errorf("%s: %v, and the file is\n%s", name, err, read())
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		once := read()
		got := decoded(t, name, once)
		if dir := os.Getenv("CODEX_TOML_OUT"); dir != "" { // for a stricter parser
			mustWriteFile(t, filepath.Join(dir, strings.ReplaceAll(name, " ", "-"), "config.toml"), once)
		}
		servers, _ := got["mcp_servers"].(map[string]any)
		prism, _ := servers["prism"].(map[string]any)
		if prism["command"] != `C:\bin\prism "x"` || len(prism) != 3 {
			t.Errorf("%s: prism is %v", name, prism)
		}
		if strings.Contains(tc.text, "# about the tui") && !strings.Contains(once, "# about the tui\n[tui]") {
			t.Errorf("%s: a comment is gone\n%s", name, once)
		}
		if err := writePrismCodexConfig(path, `C:\bin\prism "x"`, []string{"mcp", "--compact"}); err != nil || read() != once {
			t.Errorf("%s: a second time it is another file (%v)\n%s\n---\n%s", name, err, once, read())
		}
		// What is left when Prism goes is what was there without it.
		want := map[string]any{}
		if !strings.HasPrefix(name, "twice") {
			want = decoded(t, name, tc.text)
		}
		if m, ok := want["mcp_servers"].(map[string]any); ok {
			if delete(m, "prism"); len(m) == 0 {
				delete(want, "mcp_servers")
			}
		} else {
			delete(want, "mcp_servers")
		}
		if _, err := removePrismCodexConfig(path); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		left := map[string]any{}
		if raw, err := os.ReadFile(path); err == nil {
			left = decoded(t, name, string(raw))
		}
		if m, ok := left["mcp_servers"].(map[string]any); ok && len(m) == 0 {
			delete(left, "mcp_servers")
		}
		if left == nil {
			left = map[string]any{}
		}
		if want == nil {
			want = map[string]any{}
		}
		if !reflect.DeepEqual(left, want) {
			t.Errorf("%s: %v is left, want %v", name, left, want)
		}
	}
}
