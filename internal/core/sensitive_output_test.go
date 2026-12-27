package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/session"
)

// No operation prints a line of a secret file unless asked, however it came
// upon it: the matched line, the window around it, the mentions beside a
// change, what is left of a removed name, or a prose file's own record.
// sensitive_paths holds for every way a handler is made (the MCP server's
// and pkg/kit's did not read it).
func TestSecretFilesAreInNoAnswer(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"go.mod":                  "module example.com/s\n\ngo 1.26\n",
		"src/a.go":                "package src\n\n// ApiToken reads DB_PASSWORD.\nfunc ApiToken() string { return \"\" }\n\nfunc Use() string { return ApiToken() }\n",
		".env.production":         "DB_PASSWORD=PLANTED1\nApiToken=PLANTED2\n",
		"config/secrets.yaml":     "db:\n  ApiToken: PLANTED3\n  DB_PASSWORD: PLANTED4\n",
		"config/credentials.json": "{\"ApiToken\":\"PLANTED5\"}\n",
		"private/notes.txt":       "ApiToken PLANTED6\n",
	}, nil)
	gc := grove.NewClient().WithTokenFromDir(dir)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gc.Shutdown)
	cfg := config.Default()
	cfg.SensitivePaths = []string{"private/*.txt"}
	h := NewHandlerWithLedger(cfg, dir, gc, session.NewLedger("test"))
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"prism_search", map[string]any{"query": "DB_PASSWORD"}},
		{"prism_search", map[string]any{"query": "DB_PASSWORD", "scope": "text", "context": 2}},
		{"prism_search", map[string]any{"query": []any{"ApiToken", "DB_PASSWORD"}}},
		{"prism_search", map[string]any{"query": "PLANTED6"}},
		{"prism_query", map[string]any{"terms": []any{"DB_PASSWORD"}}},
		{"prism_query", map[string]any{"terms": []any{"ApiToken"}, "include": []any{"graph", "docs"}}},
		{"prism_change_impact", map[string]any{"query": "ApiToken"}},
		{"prism_verify", map[string]any{"removed_symbols": []any{"DB_PASSWORD", "ApiToken"}}},
		{"prism_read", map[string]any{"file": "private/notes.txt"}},
		{"prism_read", map[string]any{"file": ".env.production"}},
	} {
		out, err := h.Invoke(c.tool, c.args)
		if err != nil {
			t.Errorf("%s %v: %v", c.tool, c.args, err)
			continue
		}
		b, _ := json.Marshal(out)
		text := strings.ReplaceAll(string(b), `"PLANTED6"`, "") // the question itself
		if i := strings.Index(text, "PLANTED"); i >= 0 {
			t.Errorf("%s %v: ...%s", c.tool, c.args, text[max(0, i-80):min(len(text), i+10)])
		}
	}
	out, err := h.Invoke("prism_search", map[string]any{"query": "DB_PASSWORD", "scope": "text", "include_sensitive": true})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(out); !strings.Contains(string(b), "PLANTED1") {
		t.Errorf("asked for, and still withheld: %s", b)
	}
}
