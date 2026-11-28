package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Copilot CLI and Kiro (MKT-05 step 5, 2026-11-28). Both read AGENTS.md;
// Copilot CLI also reads .github/copilot-instructions.md. With the MCP
// interface each gets its own project MCP file, in its documented shape;
// uninstall removes exactly what init wrote.
func TestCmdInitCopilotAndKiro(t *testing.T) {
	setHome(t, t.TempDir())
	project := t.TempDir()
	if rc := cmdInit([]string{"--harness", "copilot,kiro", "--interface", "mcp", project}); rc != 0 {
		t.Fatalf("cmdInit rc = %d", rc)
	}
	for _, want := range []string{"AGENTS.md", filepath.Join(".github", "copilot-instructions.md"), filepath.Join(".github", "mcp.json"), filepath.Join(".kiro", "settings", "mcp.json")} {
		if _, err := os.Stat(filepath.Join(project, want)); err != nil {
			t.Errorf("%s missing: %v", want, err)
		}
	}
	for _, unwanted := range []string{"CLAUDE.md", ".mcp.json", "GEMINI.md", filepath.Join(".vscode", "mcp.json")} {
		if _, err := os.Stat(filepath.Join(project, unwanted)); err == nil {
			t.Errorf("unselected harness file %s was written", unwanted)
		}
	}
	var cfg struct {
		MCPServers map[string]struct {
			Type    string   `json:"type"`
			Command string   `json:"command"`
			Args    []string `json:"args"`
			Tools   []string `json:"tools"`
		} `json:"mcpServers"`
	}
	raw, _ := os.ReadFile(filepath.Join(project, ".github", "mcp.json"))
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf(".github/mcp.json: %v\n%s", err, raw)
	}
	if p := cfg.MCPServers["prism"]; p.Type != "local" || len(p.Tools) != 1 || p.Tools[0] != "*" || !strings.Contains(strings.Join(p.Args, " "), "mcp") {
		t.Errorf("copilot entry = %+v", p)
	}
	raw, _ = os.ReadFile(filepath.Join(project, ".kiro", "settings", "mcp.json"))
	if !strings.Contains(string(raw), `"prism"`) || !strings.Contains(string(raw), `"mcpServers"`) {
		t.Errorf("kiro mcp.json = %s", raw)
	}
	if rc := cmdUninstall([]string{project}); rc != 0 {
		t.Fatalf("cmdUninstall rc = %d", rc)
	}
	for _, rel := range []string{filepath.Join(".github", "mcp.json"), filepath.Join(".kiro", "settings", "mcp.json")} {
		if raw, err := os.ReadFile(filepath.Join(project, rel)); err == nil && strings.Contains(string(raw), "prism") {
			t.Errorf("uninstall left Prism in %s: %s", rel, raw)
		}
	}
}

// The CLI interface (the default) writes steering only.
func TestCmdInitCopilotKiroCLIInterface(t *testing.T) {
	setHome(t, t.TempDir())
	project := t.TempDir()
	if rc := cmdInit([]string{"--harness", "copilot,kiro", "--interface", "cli", project}); rc != 0 {
		t.Fatalf("cmdInit rc = %d", rc)
	}
	agents, err := os.ReadFile(filepath.Join(project, "AGENTS.md"))
	if err != nil || !strings.Contains(string(agents), "prism") {
		t.Fatalf("AGENTS.md steering missing: %v", err)
	}
	for _, unwanted := range []string{filepath.Join(".github", "mcp.json"), filepath.Join(".kiro", "settings", "mcp.json")} {
		if raw, err := os.ReadFile(filepath.Join(project, unwanted)); err == nil && strings.Contains(string(raw), "prism") {
			t.Errorf("CLI interface registered an MCP server in %s", unwanted)
		}
	}
}
