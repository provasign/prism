package core

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/provasign/prism/v2/internal/grove"
)

// Code that imports packages no build file names makes the SBOM say it is
// not whole. The standard library, the repository's own modules, test data
// and code with a build file do not.
func TestSBOMNamesImportsWithNoBuildFile(t *testing.T) {
	for _, c := range []struct {
		name    string
		files   map[string]string
		imports map[string][]string
		want    []string
	}{
		{"python", nil, map[string][]string{"a.py": {"os", "requests", "yaml#load", "helper", ".sibling", "xml.etree"}, "helper.py": {}},
			[]string{"python (no build file names the 2 package(s) its code imports: requests, yaml)"}},
		{"javascript", nil, map[string][]string{"a.js": {"express#default", "fs", "node:path", "./b", "@scope/pkg/sub", "@/alias", "lodash/get"}},
			[]string{"javascript (no build file names the 3 package(s) its code imports: @scope/pkg, express, lodash)"}},
		{"rust", nil, map[string][]string{"main.rs": {"serde::Serialize", "std::fs", "m::a"}, "m.rs": {}},
			[]string{"rust (no build file names the 1 package(s) its code imports: serde)"}},
		{"standard library only", nil, map[string][]string{"a.py": {"os", "json"}, "b.js": {"fs"}}, nil},
		{"with a build file", map[string]string{"package.json": `{"name":"x","dependencies":{}}`, "setup.py": "setup(install_requires=['requests'])\n"},
			map[string][]string{"a.py": {"requests"}, "a.js": {"express"}}, nil},
		{"test data", map[string]string{"go.mod": "module x\n"}, map[string][]string{"testdata/a.py": {"requests"}, "tests/test_a.py": {"pytest"}}, nil},
		{"not indexed", nil, map[string][]string{"a.py": nil}, []string{"python (1 file(s) and no build file: what they import was not read; prism index reads it)"}},
	} {
		root := t.TempDir()
		for rel, content := range c.files {
			writeIn(t, root, rel, content)
		}
		got := unnamedImportGaps(root, c.imports, newBOMScope(root), nil, grove.UnlockedManifests(root))
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// --resolve asks uv about pyproject.toml; what only requirements.txt names is
// still listed afterwards, and the graph is not called whole.
func TestResolveKeepsPackagesItDidNotAskAbout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake package manager is a shell script")
	}
	root := t.TempDir()
	writeIn(t, root, "pyproject.toml", "[project]\nname = \"app\"\nversion = \"1\"\ndependencies = [\"a>=1\"]\n")
	writeIn(t, root, "requirements.txt", "a\nb==2.0\nc\n")
	bin := t.TempDir()
	fakeTool(t, bin, "uv", `printf 'version = 1\n[[package]]\nname = "a"\nversion = "1.5"\nsource = { registry = "https://pypi.org/simple" }\n' > uv.lock`)
	t.Setenv("PATH", bin)
	res := resolveUnpinned(context.Background(), root, grove.RepositoryDependencies(root), grove.UnlockedManifests(root), time.Unix(0, 0), false)
	var got []string
	for _, d := range res.deps {
		got = append(got, d.Name+" "+d.Version+" "+d.Evidence)
	}
	if want := "b 2.0 declared|c  declared|a 1.5 resolved"; strings.Join(got, "|") != want {
		t.Fatalf("packages %q, want %q (failed: %v)", strings.Join(got, "|"), want, res.failed)
	}
	if len(res.gaps) == 0 || res.gaps[0].File != "requirements.txt" || !strings.Contains(res.gaps[0].Reason, "names 2 package(s) that uv was not asked about (b, c)") {
		t.Fatalf("graph gaps: %+v", res.gaps)
	}
}
