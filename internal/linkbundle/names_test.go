package linkbundle

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/provasign/grove/pkg/grove"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/testtool"
)

// The package a file belongs to is the one its tracked build files name.
func TestNamesComeFromTrackedBuildFiles(t *testing.T) {
	testtool.Require(t, "git")
	root := t.TempDir()
	write := func(rel, text string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	write("package.json", `{"name":"shelf","version":"1.0.0","dependencies":{"left":"1.0.0"}}`)
	write("web/app.js", "")
	write("svc/main.go", "")
	write("svc/go.mod", "module example.org/shelf/svc\n")
	write("lib/src/lib.rs", "")
	write("lib/Cargo.toml", "[package]\nname = \"shelf-lib\"\nversion = \"0.1.0\"\n")
	write("off/a.js", "")
	write("off/package.json", `{"name":"shelf-off"}`)
	git("init", "-q")
	git("add", ".")
	git("update-index", "--skip-worktree", "off/package.json")
	write("web/package.json", `{"name":"mine","version":"9.9.9","dependencies":{"minedep":"1.0.0"}}`)
	write("web/deep/er/and/deep/er/a.js", "")
	write("web/deep/er/and/deep/er/package.json", `{"name":"mine-deep"}`)
	write("svc/in/go.mod", "module example.org/mine\n")
	write("svc/in/b.go", "")

	read := func() *names {
		t.Helper()
		tree, published, err := publishedTree(root)
		if err != nil || !published {
			t.Fatal(published, err)
		}
		n, err := namesOf(root, tree, published)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	n := read()
	said, err := json.Marshal(n.Manifests)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(said), "mine") || strings.Contains(string(said), "shelf-off") || strings.Contains(string(said), n.dir) {
		t.Errorf("names: %s", said)
	}
	for file, want := range map[string]string{"web/app.js": "npm:shelf#x", "svc/main.go": "go:example.org/shelf/svc#x", "svc/in/b.go": "go:example.org/shelf/svc/in#x", "lib/src/lib.rs": "rs:shelf_lib#x", "off/a.js": "npm:shelf#x"} {
		lang := map[string]string{".js": "javascript", ".go": "go", ".rs": "rust"}[filepath.Ext(file)]
		if got, _ := n.key(grove.Symbol{Language: lang, Kind: "function", FilePath: file, Name: "x", QualifiedName: "x"}); got != want {
			t.Errorf("%s: %s, want %s", file, got, want)
		}
		n.see(file)
	}
	n.see("web/deep/er/and/deep/er/a.js")
	kept := n.drop([]grove.ExternalRef{{Key: "npm:mine#x"}, {Key: "npm:mine-deep#x"}, {Key: "go:example.org/mine#x"}, {Key: "npm:shelf-off#x"}, {Key: "npm:left#x"}, {Key: "npm:minedep#x"}, {Key: "go:example.org/mine2#x"}})
	if len(kept) != 3 || kept[0].Key != "npm:left#x" || len(n.gap()) != 1 {
		t.Errorf("kept: %v, private %v", kept, n.private)
	}
	dir := n.dir
	n.close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the copy is still there")
	}
	// A tracked file that requires the package makes its name public.
	write("package.json", `{"name":"shelf","dependencies":{"mine":"1.0.0"}}`)
	n = read()
	defer n.close()
	if n.see("web/app.js"); len(n.private) != 0 || n.gap() != nil {
		t.Errorf("private: %v", n.private)
	}
	// Outside git the files are read where they are.
	plain := t.TempDir()
	m, err := namesOf(plain, boundary.OpenCheckout(plain), false)
	if err != nil || m.dir != plain {
		t.Fatal(m, err)
	}
	m.close()
	if _, err := os.Stat(plain); err != nil {
		t.Error("the checkout is gone")
	}
}

func TestDependenciesOfUntrackedFiles(t *testing.T) {
	list := []linkserver.Dependency{
		{Name: "a", Source: "go.mod"}, {Name: "private", Source: "mine/package-lock.json"}, {Name: "b", Version: "2", Source: "package-lock.json", Note: "about private"},
		{Name: "c"}, {Name: "d"}}
	got, at := publishedDependencies(list, map[int]bool{3: true, 4: true}, func(f string) bool { return f == "go.mod" })
	if len(got) != 3 || got[1] != (linkserver.Dependency{Name: "b", Version: "2"}) || got[2].Name != "c" {
		t.Errorf("%+v", got)
	}
	for i, want := range []int{0, 1, 0, 2, 3, 0} {
		if at[i] != want {
			t.Errorf("place of %d: %d, want %d", i, at[i], want)
		}
	}
}

// A build file can point to any directory of this machine. What is said
// there is not said by the repository.
func TestNamesStayInTheRepository(t *testing.T) {
	testtool.Require(t, "git")
	base := t.TempDir()
	out := filepath.Join(base, "outside")
	write := func(p, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(out, "build.gradle"), "group = 'org.mine'\n")
	write(filepath.Join(out, "composer.json"), `{"name":"mine/lib"}`)
	write(filepath.Join(out, "pyproject.toml"), "[project]\nname = \"mine-py\"\n")
	write(filepath.Join(out, "more.txt"), "mine-req==1\n")
	write(filepath.Join(out, "go.mod"), "module b.org/b\n")
	abs := filepath.ToSlash(out)
	wide := func(s string) string { // as PowerShell writes a file
		b := []byte("\xff\xfe")
		for _, u := range utf16.Encode([]rune(s)) {
			b = append(b, byte(u), byte(u>>8))
		}
		return string(b)
	}
	for name, c := range map[string]struct {
		files    map[string]string
		packages string
		requires string // with * for one that is built from a directory
		outside  int
	}{
		"gradle":          {map[string]string{"settings.gradle": "includeBuild('" + abs + "')\n", "build.gradle": "group = 'org.a'\nversion = '1'\n"}, "org.a:gradle", "", 1},
		"gradle-up":       {map[string]string{"settings.gradle": "includeBuild('../outside')\n", "build.gradle": "dependencies { implementation 'org.mine:outside:1' }\n"}, "", "org.mine:outside", 1},
		"gradle-up-alone": {map[string]string{"settings.gradle": "includeBuild('../outside')\n"}, "", "", 1},
		"gradle-named":    {map[string]string{"settings.gradle": "rootProject.name = 'other'\nincludeBuild('part')\n", "build.gradle": "group = 'org.a'\n", "part/build.gradle": "group = 'org.part'\n"}, "org.a:other org.part:part", "", 0},
		// One neighbour or another: what is in the upload stays the same.
		"gradle-words": {map[string]string{"settings.gradle": "rootProject.name = 'org.mine.tools'\nincludeBuild('" + abs + "') // org.mine:outside\n"}, "", "", 1},
		"gradle-below": {map[string]string{"settings.gradle": "includeBuild '" + abs + "'\n", "part/build.gradle": "dependencies {\n implementation 'org.mine:outside'\n}\n"}, "", "org.mine:outside", 1},
		"gradle-deep":  {map[string]string{"settings.gradle": "includeBuild('" + strings.Repeat("../", 40) + strings.TrimPrefix(abs, "/") + "')\n"}, "", "", 1},
		"pip-16":       {map[string]string{"requirements.txt": wide("-e " + abs + "\ncommon==1\n")}, "", "common", 1},
		"pip-joined":   {map[string]string{"requirements.txt": "-e \\\n" + abs + "\n./../outside\nmine-py\n-e ./part\nshelf @ file://" + abs + "\n", "part/pyproject.toml": "[project]\nname = \"part-py\"\n"}, "part-py", "mine-py shelf*", 2},
		"go-work":      {map[string]string{"go.mod": "module a.org/w\n\nrequire b.org/b v1.0.0\n", "go.work": "go 1.21\nuse (\n .\n ../outside\n)\n"}, "a.org/w", "b.org/b", 0},
		"composer":     {map[string]string{"composer.json": `{"name":"a/b","repositories":[{"type":"path","url":"../outside"}],"require":{"mine/lib":"1"}}`}, "a/b", "mine/lib", 0},
		"pip":          {map[string]string{"requirements.txt": "-e " + abs + "\n-r requirements/base.txt\ncommon==1\n", "requirements/base.txt": "-r more.in\n--requirement=../requirements.txt\nnested==2\n", "requirements/more.in": "deep==3\n-c lim\n"}, "", "common deep nested", 2},
		"pip-up":       {map[string]string{"requirements.txt": "-r ../outside/more.txt\n-r " + abs + "/more.txt\n-r gone.txt\ncommon==1\n"}, "", "common", 3},
		// A file of two kinds: what pip includes is the settings of a build.
		"both-r":      {map[string]string{"settings.gradle": "rootProject.name = 'other'\nincludeBuild('" + abs + "')\n", "requirements.txt": "-r settings.gradle\n"}, "", "rootproject-name", 1},
		"both-c":      {map[string]string{"settings.gradle.kts": "includeBuild(\"" + abs + "\")\nincludeBuild(\"part\")\n", "requirements.txt": "-c settings.gradle.kts\n", "part/build.gradle.kts": "group = \"org.part\"\n"}, "org.part:part", "", 1},
		"both-nested": {map[string]string{"settings.gradle": "includeBuild('../outside')\n", "requirements.txt": "-r deps/a.in\n", "deps/a.in": "-c ../settings.gradle\n-e ../../outside\ncommon==1\n"}, "", "common", 2},
		"both-joined": {map[string]string{"settings.gradle": "includeBuild(\\\n'" + abs + "')\n-e " + abs + "\n", "requirements.txt": "-r settings.gradle\n"}, "", "", 2},
		"both-below":  {map[string]string{"part/settings.gradle": "includeBuild('../../outside')\n", "part/build.gradle": "dependencies {\n implementation 'org.mine:outside'\n}\n", "requirements.txt": "--constraint=part/settings.gradle\n"}, "", "org.mine:outside", 1},
		"go":          {map[string]string{"go.mod": "module a.org/a\n\nrequire b.org/b v1.0.0\n\nreplace b.org/b => ../outside\n"}, "a.org/a", "b.org/b*", 0},
	} {
		root := filepath.Join(base, name)
		for f, text := range c.files {
			write(filepath.Join(root, filepath.FromSlash(f)), text)
		}
		for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
			if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
		}
		for range 2 { // the same each time, wherever the copy is
			tree, published, err := publishedTree(root)
			if err != nil {
				t.Fatal(err)
			}
			n, err := namesOf(root, tree, published)
			if err != nil {
				t.Fatal(err)
			}
			n.close()
			var packages, requires []string
			for _, p := range n.Packages {
				packages = append(packages, p.Name)
			}
			for _, r := range uploadRequires(n.Requires) {
				if r.Local {
					r.Name += "*"
				}
				requires = append(requires, r.Name)
			}
			if p, r := strings.Join(packages, " "), strings.Join(requires, " "); p != c.packages || r != c.requires || n.outside != c.outside {
				t.Errorf("%s: packages %q requires %q, %d outside", name, p, r, n.outside)
			}
			if _, err := os.Stat(n.tmp); !os.IsNotExist(err) {
				t.Errorf("%s: the copy is still there", name)
			}
		}
	}
}

// The go command also reads the go.mod of a neighbour and a go.work above.
func TestGoModulesAsSaid(t *testing.T) {
	testtool.Require(t, "git")
	root := t.TempDir()
	for f, text := range map[string]string{
		"go.mod": "module a.org/a\n\nrequire b.org/b v1.0.0\nrequire (\n\tc.org/c v1.2.0 // indirect\n\te.org/e v0.1.0\n\tf.org/f v0.1.0\n)\n\nreplace b.org/b => ../b\nreplace (\n\tf.org/f => g.org/fork v0.4.0\n)\n",
		"go.sum": "d.org/d v0.3.0 h1:x=\nd.org/d v0.3.0/go.mod h1:x=\nc.org/c v1.1.0/go.mod h1:x=\n",
	} {
		if err := os.WriteFile(filepath.Join(root, f), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	tree, _, err := publishedTree(root)
	if err != nil {
		t.Fatal(err)
	}
	away := "replaced by a local directory outside the repository"
	list := []linkserver.Dependency{
		{Ecosystem: "go", Name: "b.org/b", Version: "v1.0.0", Source: "../go.work", Local: true, Note: "a go.work member"},
		{Ecosystem: "go", Name: "c.org/c", Version: "v1.9.0", Source: "go.mod", Note: "selected by the go command"},
		{Ecosystem: "go", Name: "d.org/d", Version: "v0.3.0", Source: "go.mod", Note: "selected by the go command"},
		{Ecosystem: "go", Name: "e.org/e", Version: "v0.1.0", Source: "../go.work", Local: true, Note: "a go.work member"},
		{Ecosystem: "go", Name: "private.org/p", Version: "v0.3.0", Source: "go.mod", Note: "selected by the go command"},
		{Ecosystem: "go", Name: "f.org/f", Version: "v0.4.0", Source: "go.mod", Note: "replaced by g.org/fork"},
		{Ecosystem: "npm", Name: "left", Version: "1.0.0", Source: "package-lock.json"},
	}
	goModulesAsSaid(list, tree)
	want := []linkserver.Dependency{
		{Ecosystem: "go", Name: "b.org/b", Version: "v1.0.0", Source: "go.mod", Local: true, Note: away},
		{Ecosystem: "go", Name: "c.org/c", Version: "v1.2.0", Source: "go.mod"},
		{Ecosystem: "go", Name: "d.org/d", Version: "v0.3.0", Source: "go.mod", Note: "selected by the go command"},
		{Ecosystem: "go", Name: "e.org/e", Version: "v0.1.0", Source: "go.mod"},
		{Ecosystem: "go", Name: "private.org/p"},
		{Ecosystem: "go", Name: "f.org/f", Version: "v0.4.0", Source: "go.mod", Note: "replaced by g.org/fork"},
		{Ecosystem: "npm", Name: "left", Version: "1.0.0", Source: "package-lock.json"},
	}
	for i := range want {
		if list[i] != want[i] {
			t.Errorf("%+v, want %+v", list[i], want[i])
		}
	}
}
