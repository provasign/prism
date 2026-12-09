package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func pomXML(g, a, v, body string) string {
	return `<?xml version="1.0"?><project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion>` +
		"<groupId>" + g + "</groupId><artifactId>" + a + "</artifactId><version>" + v + "</version>" + body + "</project>"
}

func dep(g, a, v, extra string) string {
	return "<dependency><groupId>" + g + "</groupId><artifactId>" + a + "</artifactId><version>" + v + "</version>" + extra + "</dependency>"
}

// m2Jar puts a jar and its POM in a Maven repository layout.
func m2Jar(t *testing.T, m2, g, a, v, pom string) string {
	t.Helper()
	d := filepath.Join(m2, strings.ReplaceAll(g, ".", "/"), a, v)
	jar := filepath.Join(d, a+"-"+v+".jar")
	sbomJar(t, jar, g, a, v, "")
	if pom != "" {
		writeFile(t, filepath.Join(d, a+"-"+v+".pom"), pom)
	}
	return jar
}

func writeContexts(t *testing.T, root string, contexts []map[string]any) {
	t.Helper()
	var cp []string
	for _, c := range contexts {
		if l, ok := c["classpath"].([]string); ok {
			cp = append(cp, l...)
		}
	}
	rec, _ := json.Marshal(map[string]any{"classpath": cp, "contexts": contexts, "at": "2026-12-08T00:00:00Z"})
	writeFile(t, filepath.Join(root, ".grove", "java-classpath-used.json"), string(rec))
}

func graphEdges(g DepGraph, eco ...string) []string {
	want := map[string]bool{}
	for _, e := range eco {
		want[e] = true
	}
	var out []string
	for _, e := range g.Edges {
		if !want[e.From.Ecosystem] {
			continue
		}
		s := NodeLabel(e.From) + " -> " + NodeLabel(e.To)
		if e.Kind != "" {
			s += " [" + e.Kind + "]"
		}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func wantGraph(t *testing.T, got, want []string) {
	t.Helper()
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("edges:\n got:\n  %s\n want:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// Maven: versions from the classpath, edges from the POMs, with the scope
// a parent's dependencyManagement gives, an exclusion holding only below
// the dependency that declares it, and a published version of the
// project's own artifact being a package, not the project.
func TestDependencyGraphMaven(t *testing.T) {
	home := isolateCaches(t)
	m2 := filepath.Join(home, ".m2", "repository")
	writeFile(t, filepath.Join(m2, "org/p/parent/1/parent-1.pom"), pomXML("org.p", "parent", "1",
		`<packaging>pom</packaging><dependencyManagement><dependencies>`+dep("org.y", "y", "1.0", "<scope>provided</scope>")+`</dependencies></dependencyManagement>`))
	x := m2Jar(t, m2, "org.x", "x", "1.0", `<?xml version="1.0"?><project><modelVersion>4.0.0</modelVersion>
<parent><groupId>org.p</groupId><artifactId>parent</artifactId><version>1</version></parent>
<artifactId>x</artifactId><version>1.0</version><properties><z.version>1.0</z.version></properties><dependencies>`+
		`<dependency><groupId>org.y</groupId><artifactId>y</artifactId></dependency>`+
		dep("org.z", "z", "${z.version}", `<exclusions><exclusion><groupId>org.w</groupId><artifactId>w</artifactId></exclusion></exclusions>`)+
		dep("org.self", "self", "1.0", "")+
		dep("org.t", "t", "1.0", "<scope>test</scope>")+
		`</dependencies></project>`)
	z := m2Jar(t, m2, "org.z", "z", "1.0", pomXML("org.z", "z", "1.0", `<dependencies>`+dep("org.w", "w", "1.0", "")+`</dependencies>`))
	w := m2Jar(t, m2, "org.w", "w", "1.0", pomXML("org.w", "w", "1.0", ""))
	y := m2Jar(t, m2, "org.y", "y", "1.0", pomXML("org.y", "y", "1.0", ""))
	self := m2Jar(t, m2, "org.self", "self", "1.0", pomXML("org.self", "self", "1.0", ""))

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "pom.xml"), pomXML("org.self", "self", "2.0-SNAPSHOT", `<dependencies>`+
		dep("org.x", "x", "1.0", "")+dep("org.y", "y", "1.0", "")+dep("org.w", "w", "1.0", "<scope>test</scope>")+`</dependencies>`))
	writeContexts(t, root, []map[string]any{
		{"dir": "", "scope": "main", "classpath": []string{x, z, y, self}},
		{"dir": "", "scope": "test", "classpath": []string{x, z, y, self, w}},
	})
	g := DependencyGraph(root)
	if len(g.Gaps) != 0 {
		t.Errorf("gaps: %+v", g.Gaps)
	}
	wantGraph(t, graphEdges(g, "maven"), []string{
		". (maven build unit) -> org.x:x@1.0",
		". (maven build unit) -> org.y:y@1.0",
		". (maven build unit) -> org.w:w@1.0 [dev]",
		"org.x:x@1.0 -> org.z:z@1.0",       // ${z.version} from the POM's properties
		"org.x:x@1.0 -> org.self:self@1.0", // the published 1.0 is a package, not this 2.0-SNAPSHOT project
		// not x -> y: its parent's dependencyManagement makes it provided;
		// not z -> w: x excludes w below z; not x -> t: test scope.
	})
}

// Maven reactor: a sibling module on the classpath (its class directory)
// is an edge to its build unit.
func TestDependencyGraphMavenReactor(t *testing.T) {
	home := isolateCaches(t)
	m2 := filepath.Join(home, ".m2", "repository")
	lib := m2Jar(t, m2, "org.l", "lib", "3.0", pomXML("org.l", "lib", "3.0", ""))
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "pom.xml"), pomXML("org.r", "parent", "1", `<packaging>pom</packaging><modules><module>a</module><module>b</module></modules>`))
	writeFile(t, filepath.Join(root, "a/pom.xml"), `<project><modelVersion>4.0.0</modelVersion><parent><groupId>org.r</groupId><artifactId>parent</artifactId><version>1</version></parent><artifactId>a</artifactId><dependencies>`+dep("org.l", "lib", "3.0", "")+`</dependencies></project>`)
	writeFile(t, filepath.Join(root, "b/pom.xml"), `<project><modelVersion>4.0.0</modelVersion><parent><groupId>org.r</groupId><artifactId>parent</artifactId><version>1</version></parent><artifactId>b</artifactId><dependencies>`+dep("${project.groupId}", "a", "${project.version}", "")+`</dependencies></project>`)
	aClasses := filepath.Join(root, "a", "target", "classes")
	if err := os.MkdirAll(aClasses, 0o755); err != nil {
		t.Fatal(err)
	}
	writeContexts(t, root, []map[string]any{
		{"dir": "", "scope": "all"},
		{"dir": "a", "scope": "main", "classpath": []string{lib}},
		{"dir": "b", "scope": "main", "classpath": []string{aClasses, lib}},
	})
	g := DependencyGraph(root)
	if len(g.Gaps) != 0 {
		t.Errorf("gaps: %+v", g.Gaps)
	}
	wantGraph(t, graphEdges(g, "maven"), []string{
		"a (maven build unit) -> org.l:lib@3.0",
		"b (maven build unit) -> a (maven build unit)",
	})
}

// Gradle: the recorded resolution as is, a component with no file (a
// BOM) routed through, a runtime-only jar kept with its file, and an
// edge only in test classpaths a dev one.
func TestDependencyGraphGradle(t *testing.T) {
	isolateCaches(t)
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "settings.gradle"), "include 'app'\n")
	edges := []map[string]string{
		{"config": "compileClasspath", "from": "p:app", "to": "m:g:lib:1"},
		{"config": "compileClasspath", "from": "m:g:lib:1", "to": "m:g:bom:1"},
		{"config": "compileClasspath", "from": "m:g:bom:1", "to": "m:g:inner:2"},
		{"config": "runtimeClasspath", "from": "p:app", "to": "m:g:driver:5"},
		{"config": "testCompileClasspath", "from": "p:app", "to": "m:g:junit:4"},
		{"config": "testRuntimeClasspath", "from": "p:app", "to": "m:g:lib:1"},
		{"config": "runtimeClasspath", "from": "p:app", "failed": "g:gone:1"},
	}
	files := []map[string]string{
		{"config": "compileClasspath", "node": "m:g:lib:1", "file": "/c/lib-1.jar"},
		{"config": "compileClasspath", "node": "m:g:inner:2", "file": "/c/inner-2.jar"},
		{"config": "runtimeClasspath", "node": "m:g:driver:5", "file": "/c/driver-5.jar"},
		{"config": "testCompileClasspath", "node": "m:g:junit:4", "file": "/c/junit-4.jar"},
	}
	writeContexts(t, root, []map[string]any{
		// The root project only groups app: nothing to record, no gap.
		{"dir": "", "scope": "main"},
		{"dir": "app", "scope": "main", "classpath": []string{"/c/lib-1.jar", "/c/inner-2.jar"}, "edges": edges, "artifacts": files},
	})
	g := DependencyGraph(root)
	wantGraph(t, graphEdges(g, "gradle", "maven"), []string{
		"app (gradle build unit) -> g:lib@1",
		"app (gradle build unit) -> g:driver@5",
		"app (gradle build unit) -> g:junit@4 [dev]",
		"g:lib@1 -> g:bom@1", // a platform is a node of the resolution
		"g:bom@1 -> g:inner@2",
	})
	if !g.POMOnly[mavenRef(javaPackage("g", "bom", "1"))] || g.POMOnly[mavenRef(javaPackage("g", "lib", "1"))] {
		t.Errorf("the component without an artifact is marked: %v", g.POMOnly)
	}
	if g.Files[mavenRef(javaPackage("g", "driver", "5"))] != "/c/driver-5.jar" {
		t.Errorf("a runtime-only jar keeps its file: %v", g.Files)
	}
	if len(g.Gaps) != 1 || !strings.Contains(g.Gaps[0].Reason, "g:gone:1") {
		t.Errorf("a dependency Gradle could not resolve is a gap naming it: %+v", g.Gaps)
	}
}

// A classpath recorded without edges, by a pass that recorded no Gradle
// edges anywhere, is an older index: a gap that says to index again.
func TestDependencyGraphGradleOlderIndex(t *testing.T) {
	isolateCaches(t)
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "settings.gradle"), "include 'app'\n")
	writeContexts(t, root, []map[string]any{
		{"dir": "", "scope": "main"},
		{"dir": "app", "scope": "main", "classpath": []string{"/c/lib-1.jar"}},
	})
	g := DependencyGraph(root)
	if len(g.Gaps) != 1 || g.Gaps[0].File != "app/build.gradle" || !strings.Contains(g.Gaps[0].Reason, "run prism index") {
		t.Errorf("gaps: %+v", g.Gaps)
	}
}

func TestDependencyWhyAndTree(t *testing.T) {
	isolateCaches(t)
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "package.json"), `{"dependencies":{"a":"1","b":"1"}}`)
	writeFile(t, filepath.Join(root, "package-lock.json"), `{"lockfileVersion":3,"packages":{
	  "": {"dependencies":{"a":"1","b":"1"}},
	  "node_modules/a": {"version":"1.0.0","dependencies":{"c":"1"}},
	  "node_modules/b": {"version":"1.0.0","dependencies":{"a":"1"}},
	  "node_modules/c": {"version":"1.0.0"}
	}}`)
	why := DependencyWhy(root, "c")
	if len(why.Paths) != 1 || strings.Join(why.Paths[0], " -> ") != ". (npm build unit) -> a@1.0.0 -> c@1.0.0" {
		t.Errorf("the shortest chain from the unit: %+v", why.Paths)
	}
	tree := FormatDependencyTree(DependencyTree(root, ""))
	want := ". (npm build unit)\n├── a@1.0.0\n│   └── c@1.0.0\n└── b@1.0.0\n    └── a@1.0.0 (*)\n(*) shown above\n"
	if tree != want {
		t.Errorf("tree:\n%s\nwant:\n%s", tree, want)
	}
	sub := DependencyTree(root, "a")
	if len(sub.Edges) != 1 || sub.Edges[0].To.Name != "c" {
		t.Errorf("--tree a is the part below a: %+v", sub.Edges)
	}
	if r := DependencyWhy(root, "nope"); len(r.Matches) != 0 || !strings.Contains(FormatDependencyWhy(r), "no package of that name") {
		t.Errorf("an unknown package says so: %+v", r)
	}
}

// The SBOM's CycloneDX dependencies are the graph: units, packages, and
// a workspace member the list holds as a local component is that unit.
func TestSBOMDependencyGraph(t *testing.T) {
	isolateCaches(t)
	root := cbomFixture(t, map[string]string{
		"package.json":   `{"name":"top","workspaces":["w"],"dependencies":{"w":"*","a":"1"}}`,
		"w/package.json": `{"name":"w","dependencies":{"c":"1"}}`,
		"package-lock.json": `{"lockfileVersion":3,"packages":{
	  "": {"name":"top","dependencies":{"w":"*","a":"1"}},
	  "w": {"name":"w","version":"0.1.0","dependencies":{"c":"1"}},
	  "node_modules/w": {"resolved":"w","link":true},
	  "node_modules/a": {"version":"1.0.0","dependencies":{"c":"1"}},
	  "node_modules/c": {"version":"1.0.0"}
	}}`,
		"index.js": "require('a')\n",
	}, nil)
	rep, err := SBOM(t.Context(), root, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	bom := CycloneDXSBOM(rep, "top", "test")
	deps := map[string][]string{}
	for _, d := range bom.Dependencies {
		deps[d.Ref] = d.DependsOn
	}
	var wRef string
	for _, c := range rep.Components {
		if c.Name == "w" && c.Local {
			wRef = c.Ref
		}
	}
	if wRef == "" {
		t.Fatalf("the workspace member is a local component: %+v", rep.Components)
	}
	check := func(ref string, want ...string) {
		t.Helper()
		if strings.Join(deps[ref], ",") != strings.Join(want, ",") {
			t.Errorf("%s depends on %v, want %v", ref, deps[ref], want)
		}
	}
	check(cdxRootRef, "prism:unit:.")
	check("prism:unit:.", "pkg:npm/a@1.0.0", wRef)
	check(wRef, "pkg:npm/c@1.0.0")
	check("pkg:npm/a@1.0.0", "pkg:npm/c@1.0.0")
	if _, ok := deps["pkg:npm/c@1.0.0"]; !ok {
		t.Errorf("a complete graph states a package with no dependencies: %v", deps)
	}
	if got := bom.Compositions[len(bom.Compositions)-1].Aggregate; got != "complete" {
		t.Errorf("dependencies composition %q", got)
	}
}
