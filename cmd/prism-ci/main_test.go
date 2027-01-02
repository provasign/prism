package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func command(t *testing.T, args ...string) map[string]any {
	t.Helper()
	path := filepath.Join(t.TempDir(), "out.json")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	prev := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = prev }()
	err = run(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err = json.Unmarshal(data, &response); err != nil {
		t.Fatal(err)
	}
	return response
}

// The repository is the operator's own, as on a laptop, unless the job says
// it is not.
func TestAnalyzersTrustTheRepositoryUnlessTold(t *testing.T) {
	for _, c := range []struct {
		env, args string
		want      bool
	}{
		{"", "-analyzers all", true},
		{"0", "-analyzers all", true},
		{"", "-analyzers all -untrusted", false},
		{"1", "-analyzers all", false},
		{" On ", "-analyzers go", false},
		{"", "", false}, // no compiler pass, nothing to trust
	} {
		t.Setenv("GROVE_UNTRUSTED", c.env)
		for _, cmd := range []string{"index", "ci", "verify"} {
			var w workerCommand
			if err := w.parse(cmd, strings.Fields(c.args)); err != nil {
				t.Fatal(err)
			}
			if w.opt.TrustBuild != c.want {
				t.Errorf("GROVE_UNTRUSTED=%q %s %s: trusted %v", c.env, cmd, c.args, w.opt.TrustBuild)
			}
		}
	}
}

func TestLocalCLI(t *testing.T) {
	work := t.TempDir()
	repo := filepath.Join(work, "tree")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "route.py"), []byte("def target():\n    return 42\n\ndef route():\n    return target()\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store, copyDir := filepath.Join(work, "objects"), filepath.Join(work, "copy")
	r := command(t, "index", "-repo", repo, "-store", store, "-check")
	id := r["Snapshot"].(string)
	if !r["Checked"].(bool) {
		t.Fatal("missing check")
	}
	for _, op := range []string{"callers", "refs", "lookup"} {
		res := command(t, op, "-snapshot", id, "-store", store, "target")
		if len(res["Declarations"].([]any)) != 1 {
			t.Fatal(res)
		}
		if op != "lookup" && len(res["References"].([]any)) < 1 {
			t.Fatal("no caller")
		}
	}
	if command(t, "sync", "-store", store, "-to", copyDir)["Snapshot"] != id {
		t.Fatal("copy mismatch")
	}
	if command(t, "status", "-store", copyDir)["Snapshot"] != id {
		t.Fatal("head mismatch")
	}
	search := command(t, "search", "-store", copyDir, "-snapshot", id, "-path", "route.py", "-limit", "1", "return")
	if len(search["Matches"].([]any)) != 1 || search["Truncated"] != true || search["Snapshot"] != id {
		t.Fatal(search)
	}
	if !command(t, "verify", "-store", copyDir, "-repo", repo)["ComparedToSource"].(bool) {
		t.Fatal("missing source check")
	}
	for _, args := range [][]string{{"index", "-store", store}, {"lookup", "-store", store}, {"status"}, {"sync", "-store", store}, {"unknown", "-store", store}} {
		if run(t.Context(), args) == nil {
			t.Fatal(args)
		}
	}
}
