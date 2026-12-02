package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A folder that only contains repositories is not a repository. Its nested
// manifests must not make it a related checkout, and a repository whose
// requirement is declared only inside a nested checkout must not be matched
// to the folder that holds it.
func TestDiscoverIgnoresNestedManifestsOfAContainer(t *testing.T) {
	state := t.TempDir()
	t.Setenv("PRISM_STATE_DIR", state)

	root := t.TempDir()
	app := filepath.Join(root, "app")
	lib := filepath.Join(root, "lib")
	container := filepath.Join(root, "container")
	nested := filepath.Join(container, "research", "repos", "tool")

	writeFile(t, filepath.Join(app, "go.mod"),
		"module example.com/app\n\ngo 1.22\n\nrequire (\n\tgithub.com/x/lib v1.0.0\n\tgithub.com/y/tool v1.0.0\n)\n")
	// A real sibling repository: declares the package at its root.
	writeFile(t, filepath.Join(lib, "go.mod"), "module github.com/x/lib\n\ngo 1.22\n")
	// A copy nested under a folder that is not a repository itself.
	writeFile(t, filepath.Join(nested, "go.mod"), "module github.com/y/tool\n\ngo 1.22\n")

	// The folder was registered, as prism init does for the directory it runs in.
	reg, _ := json.Marshal([]RegistryEntry{{Path: container, Packages: []string{"go:github.com/y/tool"}}})
	writeFile(t, filepath.Join(state, "repos.json"), string(reg))

	got := Discover(app, &Workspace{})

	var paths []string
	for _, c := range got {
		paths = append(paths, c.Path)
	}
	if len(got) != 1 || resolve(got[0].Path) != resolve(lib) {
		t.Fatalf("Discover(app) = %v; want only %s", paths, lib)
	}
}
