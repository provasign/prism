package core

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

// A module replaced by another is listed as the one the build fetches: the
// imported path at the fork's version is no module, and a vulnerability
// lookup for it finds nothing.
func TestSBOMReplacedModule(t *testing.T) {
	isolateCaches(t)
	root := cbomFixture(t, map[string]string{
		"go.mod":  "module example.com/app\n\ngo 1.22\n\nrequire (\n\ta.example/old v1.0.0\n\ta.example/plain v1.1.0\n)\n\nreplace a.example/old => b.example/fork v1.2.3\n",
		"main.go": "package main\n\nfunc main() {}\n",
	}, nil)
	rep, err := SBOM(context.Background(), root, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range rep.Components {
		got = append(got, c.PURL)
		if c.Name == "b.example/fork" && !strings.Contains(strings.Join(c.Notes, " "), "in place of a.example/old") {
			t.Errorf("the note: %v", c.Notes)
		}
	}
	if s := strings.Join(got, " "); s != "pkg:golang/a.example/plain@v1.1.0 pkg:golang/b.example/fork@v1.2.3" {
		t.Errorf("%s", s)
	}
	edge := false
	for _, e := range rep.Edges {
		edge = edge || e.To == "pkg:golang/b.example/fork@v1.2.3"
	}
	if !edge {
		t.Errorf("no edge to the fork: %+v", rep.Edges)
	}
	// What the code imports keeps its name where the code is asked about.
	for _, d := range grove.ResolvedDependencies(root) {
		if d.Fetched != "" && d.Name != "a.example/old" {
			t.Errorf("%+v", d)
		}
	}
}

// Two versions of one package with as many uses keep their order.
func TestDepsOrderOfVersions(t *testing.T) {
	inst := map[instKey]*DepsDependency{}
	for _, v := range []string{"3.0.0", "1.0.0", "2.0.0", "5.0.0", "4.0.0"} {
		inst[instKey{eco: "npm", name: "a", version: v}] = &DepsDependency{Ecosystem: "npm", Name: "a", Version: v, Sites: 1}
	}
	for range 20 {
		var got []string
		for _, d := range depsListed(inst, nil, DepsOptions{}) {
			got = append(got, d.Version)
		}
		if s := strings.Join(got, " "); s != "1.0.0 2.0.0 3.0.0 4.0.0 5.0.0" {
			t.Fatalf("%s", s)
		}
	}
}

// The algorithm is the last argument of a key's constructor, whichever of
// the two it is: (key, "AES") or (key, offset, length, "DES").
func TestCBOMSecretKeySpec(t *testing.T) {
	javac := fixtureJavac(t)
	t.Setenv("JAVA_HOME", filepath.Dir(filepath.Dir(javac)))
	dir := cbomFixture(t, map[string]string{"K.java": `import javax.crypto.spec.SecretKeySpec;
class K {
    Object a(byte[] k) { return new SecretKeySpec(k, "AES"); }
    Object b(byte[] k) { return new SecretKeySpec(k, 0, 8, "DES"); }
    Object c(byte[] k, String name) { return new SecretKeySpec(k, 0, 8, name); }
}
`}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range rep.Assets {
		got = append(got, a.Asset.Name)
	}
	if s := " " + strings.Join(got, " ") + " "; !strings.Contains(s, " AES ") || !strings.Contains(s, " DES ") || strings.Contains(s, " 0 ") || strings.Contains(s, " 8 ") {
		t.Errorf("%s", s)
	}
}

// Two build units of one repository: the root builds a fork in place of a
// module that the other uses itself.
func TestSBOMReplacedInOneUnit(t *testing.T) {
	isolateCaches(t)
	root := cbomFixture(t, map[string]string{
		"go.mod":      "module example.com/app\n\ngo 1.22\n\nrequire a.example/x v1.0.0\n\nreplace a.example/x v1.0.0 => b.example/fork v1.0.0\n",
		"main.go":     "package main\n\nfunc main() {}\n",
		"sub/go.mod":  "module example.com/sub\n\ngo 1.22\n\nrequire a.example/x v1.0.0\n",
		"sub/main.go": "package main\n\nfunc main() {}\n",
	}, nil)
	rep, err := SBOM(context.Background(), root, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	to := map[string]string{}
	for _, e := range rep.Edges {
		to[e.From] += e.To + " "
	}
	if to["prism:unit:."] != "pkg:golang/b.example/fork@v1.0.0 " || to["prism:unit:sub"] != "pkg:golang/a.example/x@v1.0.0 " {
		t.Errorf("%v", to)
	}
	for _, c := range rep.Components {
		if want := c.Name == "b.example/fork"; (len(c.Replaces) == 1) != want {
			t.Errorf("%s replaces %v", c.Name, c.Replaces)
		}
	}
}

// The cryptography that the code reaches through a replaced module is that
// module's in the bill of materials.
func TestCBOMThroughAReplacedModule(t *testing.T) {
	c := SBOMComponent{Ecosystem: "go", Name: "b.example/crypto", Version: "v0.2.0", Ref: "pkg:golang/b.example/crypto@v0.2.0", Scopes: []string{"."}, Replaces: []string{"golang.org/x/crypto"}}
	pk, ok := cbomProviderOf("go:golang.org/x/crypto/bcrypt#GenerateFromPassword")
	if !ok {
		t.Fatal("no provider")
	}
	if got, ok := sbomProviderComponent([]SBOMComponent{c}, pk, "main.go"); !ok || got.Ref != c.Ref {
		t.Errorf("%+v %v", got, ok)
	}
}
