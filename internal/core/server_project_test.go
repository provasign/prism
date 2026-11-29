package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyProjectWarning(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{name: "no config"},
		{
			name: "current v2",
			files: map[string]string{
				"prism.yaml":       "version: 2\nmcp_surface: \"compact\"\n",
				".mcp.json":        `{"mcpServers":{"prism":{"command":"prism","args":["mcp","--compact"]}}}`,
				"AGENTS.md":        "## Prism — context delivery\nCall `mcp__prism__prism`.\n<!-- prism:end -->\n",
				"unrelated-config": "prism",
			},
		},
		{
			name:  "old prism yaml",
			files: map[string]string{"prism.yaml": "profile: fast\nagent_mode: both\n"},
			want:  true,
		},
		{
			name:  "old steering",
			files: map[string]string{"CLAUDE.md": "## Prism — context delivery (ALWAYS use these tools)\nStart with prism_query.\n"},
			want:  true,
		},
		{
			name:  "old mcp arguments",
			files: map[string]string{".codex/config.toml": "[mcp_servers.prism]\ncommand = \"prism\"\nargs = [\"mcp\"]\n"},
			want:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for rel, content := range tt.files {
				path := filepath.Join(root, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			got := LegacyProjectWarning(root)
			if (got != "") != tt.want {
				t.Fatalf("LegacyProjectWarning() = %q, want warning=%v", got, tt.want)
			}
		})
	}
}

// A CLI-interface steering block names no MCP tool; it is current, not legacy.
func TestLegacyProjectWarningAcceptsCLISteering(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"prism.yaml": "version: 2\nmcp_surface: \"compact\"\ninterface: \"cli\"\n",
		"CLAUDE.md":  "## Prism — context delivery\n\nPrism is installed as the `prism` command; " + CLISteeringMarker + ".\n<!-- prism:end -->\n",
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(root, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := LegacyProjectWarning(root); got != "" {
		t.Fatalf("CLI steering flagged as legacy: %q", got)
	}
}

// repo is accepted without a schema entry; validating it must not panic.
func TestValidateCompactArgumentsRepo(t *testing.T) {
	for _, op := range []string{"search", "lookup"} {
		args := map[string]any{"repo": "grove"}
		if op == "search" {
			args["terms"] = []any{"x"}
		} else {
			args["name"] = "X"
		}
		if err := validateCompactArguments(op, args); err != nil {
			t.Errorf("%s with repo: %v", op, err)
		}
		args["repo"] = 3.0
		if err := validateCompactArguments(op, args); err == nil {
			t.Errorf("%s with non-string repo: want an error", op)
		}
	}
}
