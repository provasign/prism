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

// Folders beside the repository are not the user's project. Build files in
// them that refer to themselves or to each other (v2.0.2 overflowed the
// stack on a neighbour's requirements.txt "-e .") must not fail discovery.
func TestDiscoverSurvivesSelfReferringNeighbours(t *testing.T) {
	t.Setenv("PRISM_STATE_DIR", t.TempDir())
	root := t.TempDir()
	app := filepath.Join(root, "app")
	writeFile(t, filepath.Join(app, "go.mod"), "module example.com/app\n\ngo 1.22\n\nrequire github.com/x/lib v1.0.0\n")
	writeFile(t, filepath.Join(root, "lib", "go.mod"), "module github.com/x/lib\n\ngo 1.22\n")

	writeFile(t, filepath.Join(root, "py", "requirements.txt"), "-e .\n-e ../py2\n")
	writeFile(t, filepath.Join(root, "py2", "requirements.txt"), "-e ../py\n")
	writeFile(t, filepath.Join(root, "g1", "settings.gradle"), "includeBuild('.')\nincludeBuild('../g2')\n")
	writeFile(t, filepath.Join(root, "g1", "build.gradle"), "group = 'org.x'\n")
	writeFile(t, filepath.Join(root, "g2", "settings.gradle"), "includeBuild('../g1')\n")
	writeFile(t, filepath.Join(root, "g2", "build.gradle"), "group = 'org.x'\n")

	got := Discover(app, &Workspace{})
	if len(got) != 1 || resolve(got[0].Path) != resolve(filepath.Join(root, "lib")) {
		t.Fatalf("Discover(app) = %+v; want only lib", got)
	}
}
