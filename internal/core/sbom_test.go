package core

import (
	"archive/zip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sbomJar writes a jar holding only Maven metadata: pom.properties when
// group is set, and the POM itself when pom is.
func sbomJar(t *testing.T, path, group, artifact, version, pom string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("META-INF/MANIFEST.MF")
	w.Write([]byte("Manifest-Version: 1.0\n"))
	if group != "" {
		w, _ = zw.Create("META-INF/maven/" + group + "/" + artifact + "/pom.properties")
		w.Write([]byte("groupId=" + group + "\nartifactId=" + artifact + "\nversion=" + version + "\n"))
		if pom != "" {
			w, _ = zw.Create("META-INF/maven/" + group + "/" + artifact + "/pom.xml")
			w.Write([]byte(pom))
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func pomWithLicenses(licenses ...[2]string) string {
	var b strings.Builder
	b.WriteString("<project><modelVersion>4.0.0</modelVersion><licenses>")
	for _, l := range licenses {
		b.WriteString("<license><name>" + l[0] + "</name><url>" + l[1] + "</url></license>")
	}
	b.WriteString("</licenses></project>\n")
	return b.String()
}

// sbomFixture is a repository with a Go module, an npm package with an
// installed lockfile, and a recorded Java classpath, indexed.
func sbomFixture(t *testing.T) string {
	files := map[string]string{
		"go.mod": `module example.com/app

go 1.26

require (
	github.com/a/b v1.2.3
	golang.org/x/text v0.3.0 // indirect
	example.com/local v0.0.0
)

replace example.com/local => ./local
`,
		"go.sum": `github.com/a/b v1.2.3 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
github.com/a/b v1.2.3/go.mod h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
golang.org/x/text v0.3.0 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
golang.org/x/text v0.3.0/go.mod h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
`,
		"main.go":        "package main\n\nfunc main() {}\n",
		"local/go.mod":   "module example.com/local\n\ngo 1.26\n",
		"local/local.go": "package local\n",
		"web/package.json": `{"name":"web","version":"1.0.0","dependencies":{"@scope/pkg":"^1.0.0","left-pad":"1.3.0","wrap":"1.0.0",
"string-width-cjs":"npm:string-width@^4.2.0","legal":"2.0.0"},"devDependencies":{"typescript":"5.0.0"}}`,
		"web/package-lock.json": `{"name":"web","version":"1.0.0","lockfileVersion":3,"packages":{
"":{"name":"web","version":"1.0.0","dependencies":{"@scope/pkg":"^1.0.0","left-pad":"1.3.0","wrap":"1.0.0","string-width-cjs":"npm:string-width@^4.2.0","legal":"2.0.0"},"devDependencies":{"typescript":"5.0.0"}},
"node_modules/@scope/pkg":{"version":"1.0.0","resolved":"https://registry.npmjs.org/@scope/pkg/-/pkg-1.0.0.tgz"},
"node_modules/left-pad":{"version":"1.3.0","resolved":"https://registry.npmjs.org/left-pad/-/left-pad-1.3.0.tgz"},
"node_modules/wrap":{"version":"1.0.0","resolved":"https://registry.npmjs.org/wrap/-/wrap-1.0.0.tgz","dependencies":{"left-pad":"~1.1.0"}},
"node_modules/wrap/node_modules/left-pad":{"version":"1.1.0","resolved":"https://registry.npmjs.org/left-pad/-/left-pad-1.1.0.tgz"},
"node_modules/string-width-cjs":{"name":"string-width","version":"4.2.3","resolved":"https://registry.npmjs.org/string-width/-/string-width-4.2.3.tgz"},
"node_modules/legal":{"version":"2.0.0","resolved":"https://registry.npmjs.org/legal/-/legal-2.0.0.tgz"},
"node_modules/typescript":{"version":"5.0.0","dev":true,"resolved":"https://registry.npmjs.org/typescript/-/typescript-5.0.0.tgz"}}}`,
		"web/node_modules/@scope/pkg/package.json":                 `{"name":"@scope/pkg","version":"1.0.0","license":{"type":"MIT"}}`,
		"web/node_modules/left-pad/package.json":                   `{"name":"left-pad","version":"1.3.0","license":"WTFPL"}`,
		"web/node_modules/wrap/package.json":                       `{"name":"wrap","version":"1.0.0","license":"(MIT OR Apache-2.0)"}`,
		"web/node_modules/wrap/node_modules/left-pad/package.json": `{"name":"left-pad","version":"1.1.0","licenses":[{"type":"MIT"},{"type":"BSD-3-Clause"}]}`,
		"web/node_modules/string-width-cjs/package.json":           `{"name":"string-width","version":"4.2.3","license":"MIT"}`,
		"web/node_modules/legal/package.json":                      `{"name":"legal","version":"2.0.0","license":"SEE LICENSE IN LICENSE.txt"}`,
		"web/node_modules/typescript/package.json":                 `{"name":"typescript","version":"5.0.0","license":"Apache-2.0"}`,
	}
	return cbomFixture(t, files, nil)
}

// writeClasspath records a Java classpath as the Java pass does, with
// jars in a Maven repository layout under m2 and one outside it.
func writeClasspath(t *testing.T, dir string) {
	m2 := t.TempDir()
	inJar := filepath.Join(m2, "org/example/codec/1.0/codec-1.0.jar")
	sbomJar(t, inJar, "org.example", "codec", "1.0",
		pomWithLicenses([2]string{"The Apache Software License, Version 2.0", "https://www.apache.org/licenses/LICENSE-2.0.txt"}))
	beside := filepath.Join(m2, "org/example/util/2.1/util-2.1.jar")
	sbomJar(t, beside, "org.example", "util", "2.1", "")
	if err := os.WriteFile(strings.TrimSuffix(beside, ".jar")+".pom",
		[]byte(pomWithLicenses([2]string{"MIT License", "https://opensource.org/licenses/MIT"}, [2]string{"Some Custom License", ""})), 0o644); err != nil {
		t.Fatal(err)
	}
	loose := filepath.Join(t.TempDir(), "vendored-thing.jar")
	sbomJar(t, loose, "", "", "", "")
	classes := filepath.Join(dir, "target", "classes")
	if err := os.MkdirAll(classes, 0o755); err != nil {
		t.Fatal(err)
	}
	rec, _ := json.Marshal(map[string]any{"classpath": []string{inJar, beside, loose, classes}, "at": "2026-12-08T00:00:00Z"})
	if err := os.WriteFile(filepath.Join(dir, ".grove", "java-classpath-used.json"), rec, 0o644); err != nil {
		t.Fatal(err)
	}
}

// isolateCaches points every package cache the license reader looks in at
// an empty directory, so a test does not depend on this machine's caches.
func isolateCaches(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	for _, v := range []string{"GOMODCACHE", "GOPATH", "CARGO_HOME", "NUGET_PACKAGES", "GRADLE_USER_HOME",
		"npm_config_cache", "npm_config_store_dir", "PNPM_HOME", "YARN_CACHE_FOLDER", "XDG_DATA_HOME", "XDG_CACHE_HOME", "LOCALAPPDATA"} {
		t.Setenv(v, "")
	}
	return home
}

func TestSBOM(t *testing.T) {
	isolateCaches(t)
	dir := sbomFixture(t)
	writeClasspath(t, dir)
	rep, err := SBOM(context.Background(), dir, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		ref, evidence, license string
		direct, dev, local     bool
	}
	got := map[string]row{}
	for _, c := range rep.Components {
		got[c.Ref] = row{c.Ref, c.Evidence, strings.Join(c.Licenses, "|"), c.Direct, c.Dev, c.Local}
	}
	want := []row{
		{ref: "pkg:golang/github.com/a/b@v1.2.3", evidence: "locked", direct: true},
		{ref: "pkg:golang/golang.org/x/text@v0.3.0", evidence: "locked"},
		{ref: "pkg:npm/%40scope/pkg@1.0.0", evidence: "locked", license: "MIT", direct: true},
		{ref: "pkg:npm/left-pad@1.3.0", evidence: "locked", license: "WTFPL", direct: true},
		// npm's outer parentheses are dropped: (MIT OR Apache-2.0) is MIT OR Apache-2.0.
		{ref: "pkg:npm/left-pad@1.1.0", evidence: "locked", license: "MIT OR BSD-3-Clause"},
		{ref: "pkg:npm/wrap@1.0.0", evidence: "locked", license: "MIT OR Apache-2.0", direct: true},
		{ref: "pkg:npm/string-width@4.2.3", evidence: "locked", license: "MIT", direct: true},
		{ref: "pkg:npm/legal@2.0.0", evidence: "locked", license: "SEE LICENSE IN LICENSE.txt", direct: true},
		{ref: "pkg:npm/typescript@5.0.0", evidence: "locked", license: "Apache-2.0", direct: true, dev: true},
		{ref: "pkg:maven/org.example/codec@1.0", evidence: "locked", license: "Apache-2.0"},
		{ref: "pkg:maven/org.example/util@2.1", evidence: "locked", license: "MIT|Some Custom License"},
	}
	for _, w := range want {
		g, ok := got[w.ref]
		if !ok {
			t.Errorf("missing %s", w.ref)
			continue
		}
		if g != w {
			t.Errorf("%s = %+v, want %+v", w.ref, g, w)
		}
		delete(got, w.ref)
	}
	for ref, g := range got {
		switch {
		case strings.Contains(ref, "example.com/local"):
			if !g.local {
				t.Errorf("%s: not marked local", ref)
			}
		case ref == "maven:vendored-thing.jar":
			if g.evidence != "unknown" {
				t.Errorf("%s: evidence %s, want unknown", ref, g.evidence)
			}
		default:
			t.Errorf("unexpected %s %+v", ref, g)
		}
	}
	if rep.Complete {
		t.Error("complete with a jar of unknown version")
	}
	checkCBOMGolden(t, "sbom-fixture", CycloneDXSBOM(rep, "app", "test"))
}

// The licenses CycloneDX takes: an SPDX id, an expression of ids, or a name.
// CycloneDX takes a list of licenses or one expression, not both.
func TestCDXLicensesNeverMixExpressionAndLicense(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{[]string{"MIT OR Apache-2.0"}, `[{"expression":"MIT OR Apache-2.0"}]`},
		{[]string{"EPL-2.0", "GPL-2.0 WITH Classpath-exception-2.0"}, `[{"license":{"id":"EPL-2.0"}},{"license":{"name":"GPL-2.0 WITH Classpath-exception-2.0"}}]`},
		{[]string{"CDDL 1.1", "MIT OR BSD-3-Clause"}, `[{"license":{"name":"CDDL 1.1"}},{"license":{"name":"MIT OR BSD-3-Clause"}}]`},
		{[]string{"MIT", "Apache-2.0"}, `[{"license":{"id":"MIT"}},{"license":{"id":"Apache-2.0"}}]`},
		{nil, `null`},
	} {
		b, _ := json.Marshal(cdxLicenses(c.in))
		if string(b) != c.want {
			t.Errorf("%q: %s, want %s", c.in, b, c.want)
		}
	}
}

func TestCDXLicense(t *testing.T) {
	for in, want := range map[string]string{
		"MIT":                 `[{"license":{"id":"MIT"}}]`,
		"Apache-2.0":          `[{"license":{"id":"Apache-2.0"}}]`,
		"(MIT OR Apache-2.0)": `[{"expression":"(MIT OR Apache-2.0)"}]`,
		"MIT OR BSD-3-Clause": `[{"expression":"MIT OR BSD-3-Clause"}]`,
		"GPL-2.0-only WITH Classpath-exception-2.0": `[{"expression":"GPL-2.0-only WITH Classpath-exception-2.0"}]`,
		"Apache-2.0 AND LicenseRef-Foo":             `[{"expression":"Apache-2.0 AND LicenseRef-Foo"}]`,
		"MIT OR Some Custom License":                `[{"license":{"name":"MIT OR Some Custom License"}}]`,
		"SEE LICENSE IN LICENSE.txt":                `[{"license":{"name":"SEE LICENSE IN LICENSE.txt"}}]`,
		"WTFPL":                                     `[{"license":{"id":"WTFPL"}}]`,
		"BSD":                                       `[{"license":{"name":"BSD"}}]`,
		"(MIT":                                      `[{"license":{"name":"(MIT"}}]`,
		"MIT OR":                                    `[{"license":{"name":"MIT OR"}}]`,
		"UNLICENSED":                                `[{"license":{"name":"UNLICENSED"}}]`,
	} {
		b, _ := json.Marshal(cdxLicense(in))
		if string(b) != want {
			t.Errorf("%q: %s, want %s", in, b, want)
		}
	}
	if cdxLicense("") != nil {
		t.Error("empty license written")
	}
}

func TestPURL(t *testing.T) {
	for _, tc := range []struct {
		c    SBOMComponent
		want string
	}{
		{SBOMComponent{Ecosystem: "go", Name: "github.com/a/b", Version: "v1.2.3"}, "pkg:golang/github.com/a/b@v1.2.3"},
		{SBOMComponent{Ecosystem: "go", Name: "github.com/a/b", Version: "v2.0.0+incompatible"}, "pkg:golang/github.com/a/b@v2.0.0%2Bincompatible"},
		{SBOMComponent{Ecosystem: "npm", Group: "@types", Name: "node", Version: "20.0.0"}, "pkg:npm/%40types/node@20.0.0"},
		{SBOMComponent{Ecosystem: "npm", Name: "left-pad", Version: "1.3.0"}, "pkg:npm/left-pad@1.3.0"},
		{SBOMComponent{Ecosystem: "maven", Group: "org.apache.commons", Name: "commons-lang3", Version: "3.8"}, "pkg:maven/org.apache.commons/commons-lang3@3.8"},
		{SBOMComponent{Ecosystem: "maven", Name: "thing.jar"}, ""},
		{SBOMComponent{Ecosystem: "cargo", Name: "serde", Version: "1.0.0"}, "pkg:cargo/serde@1.0.0"},
		{SBOMComponent{Ecosystem: "composer", Name: "Monolog/Monolog", Version: "3.0.0"}, "pkg:composer/monolog/monolog@3.0.0"},
		{SBOMComponent{Ecosystem: "nuget", Name: "Newtonsoft.Json", Version: "13.0.1"}, "pkg:nuget/Newtonsoft.Json@13.0.1"},
		{SBOMComponent{Ecosystem: "pypi", Name: "Django_REST", Version: "1.0"}, "pkg:pypi/django-rest@1.0"},
		{SBOMComponent{Ecosystem: "npm", Name: "unversioned"}, "pkg:npm/unversioned"},
	} {
		if got := purlOf(tc.c); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.c, got, tc.want)
		}
	}
}

// A platform (BOM) Gradle resolved has no artifact and is on no classpath.
// It is a component of the bill of materials all the same (purl type=pom),
// with the edges that reach it: a BOM chooses versions.
func TestSBOMGradlePlatform(t *testing.T) {
	isolateCaches(t)
	// Indexed without the Gradle files, so no Gradle runs; the resolution
	// is the recorded one written below.
	root := cbomFixture(t, map[string]string{"go.mod": "module example.com/app\n\ngo 1.26\n", "main.go": "package main\n\nfunc main() {}\n"}, nil)
	writeFile(t, filepath.Join(root, "settings.gradle"), "include 'app'\n")
	writeFile(t, filepath.Join(root, "app", "build.gradle"), "plugins { id 'java' }\n")
	writeContexts(t, root, []map[string]any{{
		"dir": "app", "scope": "main", "classpath": []string{},
		"edges": []map[string]string{
			{"config": "compileClasspath", "from": "p:app", "to": "m:g:lib:1"},
			{"config": "compileClasspath", "from": "m:g:lib:1", "to": "m:g:bom:1"},
		},
		"artifacts": []map[string]string{{"config": "compileClasspath", "node": "m:g:lib:1", "file": "/c/lib-1.jar"}},
	}})
	rep, err := SBOM(context.Background(), root, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var bom *SBOMComponent
	for i, c := range rep.Components {
		if c.Name == "bom" {
			bom = &rep.Components[i]
		}
	}
	if bom == nil || bom.PURL != "pkg:maven/g/bom@1?type=pom" || bom.Ref != "pkg:maven/g/bom@1" || !bom.POMOnly {
		t.Fatalf("the platform component: %+v (all %+v)", bom, rep.Components)
	}
	found := false
	for _, e := range rep.Edges {
		found = found || e.From == "pkg:maven/g/lib@1" && e.To == bom.Ref
	}
	if !found {
		t.Errorf("no edge lib -> bom: %+v", rep.Edges)
	}
	if strings.Contains(rep.GraphIncomplete, "not in the package list") {
		t.Errorf("the platform is a listed node: %s", rep.GraphIncomplete)
	}
}

// A Java classpath recorded empty or in part, with the reason (no Gradle
// to ask, a module that did not resolve), makes the SBOM incomplete: the
// packages the build would have named are not in it.
func TestSBOMJavaClasspathNotWhole(t *testing.T) {
	isolateCaches(t)
	dir := cbomFixture(t, map[string]string{
		"build.gradle":              "dependencies { implementation 'com.google.guava:guava:33.0.0-jre' }\n",
		"src/main/java/A.java":      "class A {}\n",
		"src/main/java/B/B.java":    "package B;\nclass B {}\n",
		"gradle/libs.versions.toml": "",
	}, nil)
	const why = "no Gradle wrapper or gradle executable, so the Gradle classpath is unavailable"
	rec, _ := json.Marshal(map[string]any{"classpath": []string{}, "note": why, "at": "2026-12-08T00:00:00Z"})
	if err := os.WriteFile(filepath.Join(dir, ".grove", "java-classpath-used.json"), rec, 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := SBOM(context.Background(), dir, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Complete || !strings.Contains(rep.Incomplete, why) {
		t.Errorf("complete=%v incomplete=%q; want incomplete, naming the reason", rep.Complete, rep.Incomplete)
	}
	bom := CycloneDXSBOM(rep, "x", "test")
	if len(bom.Compositions) == 0 || bom.Compositions[0].Aggregate != "incomplete" {
		t.Errorf("compositions: %+v", bom.Compositions)
	}
}

// Go testdata and the paths bom_exclude names do not make the SBOM
// incomplete; the SBOM says how many files it left out.
func TestSBOMLeavesOutGoTestdataAndExcluded(t *testing.T) {
	isolateCaches(t)
	dir := cbomFixture(t, map[string]string{
		"go.mod":                           "module example.com/m\n\ngo 1.22\n",
		"main.go":                          "package main\n\nfunc main() {}\n",
		"prism.yaml":                       "bom_exclude: __fixtures__, tools/gen\n",
		"internal/x/testdata/a/z.c":        "#include <zlib.h>\nint f(void) { return 0; }\n",
		"internal/x/testdata/j/src/A.java": "import com.google.common.base.Strings;\nclass A {}\n",
		"web/__fixtures__/k.kt":            "import okhttp3.OkHttpClient\nclass K\n",
		"tools/gen/g.cpp":                  "#include <vector>\nint g() { return 0; }\n",
	}, nil)
	rec, _ := json.Marshal(map[string]any{"classpath": []string{}, "note": "no Maven or Gradle build found", "at": "2026-12-08T00:00:00Z"})
	if err := os.WriteFile(filepath.Join(dir, ".grove", "java-classpath-used.json"), rec, 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := SBOM(context.Background(), dir, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Complete || rep.GraphIncomplete != "" {
		t.Errorf("complete=%v incomplete=%q graph=%q; the files left out should not count", rep.Complete, rep.Incomplete, rep.GraphIncomplete)
	}
	for _, want := range []string{"2 file(s) under Go testdata (internal/x/testdata)", "2 file(s) excluded by bom_exclude in prism.yaml (tools/gen, web/__fixtures__)"} {
		if !strings.Contains(rep.NotCounted, want) {
			t.Errorf("not counted %q; want it to contain %q", rep.NotCounted, want)
		}
	}
	if !strings.Contains(FormatSBOMText(rep, "m"), "not counted: ") {
		t.Errorf("the text report does not say what was not counted")
	}
}

// A directory named fixtures is not assumed to be test code: without
// bom_exclude its files count.
func TestSBOMCountsFixturesDirByDefault(t *testing.T) {
	isolateCaches(t)
	dir := cbomFixture(t, map[string]string{
		"go.mod":            "module example.com/m\n\ngo 1.22\n",
		"main.go":           "package main\n\nfunc main() {}\n",
		"fixtures/native.c": "#include <zlib.h>\nint f(void) { return 0; }\n",
	}, nil)
	rep, err := SBOM(context.Background(), dir, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Complete || !strings.Contains(rep.Incomplete, "c (dependencies not verified)") || rep.NotCounted != "" {
		t.Errorf("complete=%v incomplete=%q notCounted=%q; want the C file counted", rep.Complete, rep.Incomplete, rep.NotCounted)
	}
}

// A requirements.txt "==" pin has a version, stated by a build file: it
// is not counted as a package without one.
func TestSBOMDeclaredVersionIsNotCalledUnpinned(t *testing.T) {
	isolateCaches(t)
	dir := cbomFixture(t, map[string]string{
		"app.py":           "import requests\n",
		"requirements.txt": "requests==2.32.3\nflask\n",
	}, nil)
	rep, err := SBOM(context.Background(), dir, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// requests is stated at one version; flask is named with none.
	if !strings.Contains(rep.Incomplete, "1 package(s) at a version a build file states, not one a lockfile pins") ||
		!strings.Contains(rep.Incomplete, "1 package(s) without a pinned version") {
		t.Errorf("incomplete = %q", rep.Incomplete)
	}
	for _, c := range rep.Components {
		if c.Name == "flask" && (c.Evidence != "unknown" || !c.Direct || !strings.Contains(strings.Join(c.Notes, " "), "the build file asks for any version")) {
			t.Errorf("flask: %+v", c)
		}
	}
}

// A Gradle build beside the root pom.xml is not read (the index takes
// Maven's classpath): the SBOM says so and is incomplete.
func TestSBOMGradleBesidePOM(t *testing.T) {
	isolateCaches(t)
	// The classpath record is written below: Maven need not run, and with
	// HOME empty it would fetch its plugins from Maven Central (a CI runner
	// waited out the 15-minute test timeout on it).
	t.Setenv("GROVE_UNTRUSTED", "1")
	dir := cbomFixture(t, map[string]string{
		"pom.xml":              "<project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>a</artifactId><version>1</version></project>\n",
		"build.gradle":         "dependencies { implementation 'com.google.guava:guava:33.0.0-jre' }\n",
		"src/main/java/A.java": "class A {}\n",
	}, nil)
	rec, _ := json.Marshal(map[string]any{"classpath": []string{}, "at": "2026-12-09T00:00:00Z"})
	if err := os.WriteFile(filepath.Join(dir, ".grove", "java-classpath-used.json"), rec, 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := SBOM(context.Background(), dir, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Complete || !strings.Contains(rep.Incomplete, "the Gradle build build.gradle is not read") {
		t.Errorf("complete=%v incomplete=%q", rep.Complete, rep.Incomplete)
	}
}

// A Go module's // indirect requirement is not in the module's dependsOn
// when another package depends on it; one nothing else reaches stays.
func TestCDXIndirectGoEdges(t *testing.T) {
	c := func(n string) SBOMComponent {
		return SBOMComponent{Ref: "pkg:golang/" + n + "@v1", Ecosystem: "go", Name: n, Version: "v1"}
	}
	rep := SBOMReport{
		Components: []SBOMComponent{c("a"), c("b"), c("orphan")},
		Units:      []SBOMUnit{{Ref: "prism:unit:.", Dir: ".", Ecosystems: []string{"go"}}},
		Edges: []SBOMEdge{
			{From: "prism:unit:.", To: "pkg:golang/a@v1"},
			{From: "prism:unit:.", To: "pkg:golang/b@v1", Kind: "indirect"},
			{From: "prism:unit:.", To: "pkg:golang/orphan@v1", Kind: "indirect"},
			{From: "pkg:golang/a@v1", To: "pkg:golang/b@v1"},
		},
	}
	bom := CycloneDXSBOM(rep, "x", "dev")
	for _, d := range bom.Dependencies {
		if d.Ref == "prism:unit:." {
			if got := strings.Join(d.DependsOn, ","); got != "pkg:golang/a@v1,pkg:golang/orphan@v1" {
				t.Errorf("unit dependsOn: %s", got)
			}
			return
		}
	}
	t.Fatal("no unit entry")
}

// What a pom.xml names says which classpath packages are direct; a package
// it names that no classpath holds is listed as named only, and
// gradle.lockfile's modules are listed as locked. With only a
// package.json, its packages are listed with what it asks for and the
// SBOM says the rest is not known.
func TestSBOMNamedOnlyPackages(t *testing.T) {
	isolateCaches(t)
	// The classpath record is written below: Maven need not run, and with
	// HOME empty it would fetch its plugins from Maven Central (a CI runner
	// waited out the 15-minute test timeout on it).
	t.Setenv("GROVE_UNTRUSTED", "1")
	dir := cbomFixture(t, map[string]string{
		"pom.xml": `<project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>a</artifactId><version>1</version><dependencies>
<dependency><groupId>org.example</groupId><artifactId>codec</artifactId><version>1.0</version></dependency>
<dependency><groupId>org.example</groupId><artifactId>absent</artifactId><version>3.0</version></dependency></dependencies></project>
`,
		"jvm/build.gradle":    "plugins { id 'java' }\n",
		"jvm/gradle.lockfile": "com.google.guava:guava:33.2.1-jre=compileClasspath,runtimeClasspath\nempty=\n",
		"web/package.json":    `{"name":"web","version":"1.0.0","dependencies":{"express":"^4.19.0","left-pad":"1.3.0"}}`,
		"web/index.js":        "require('express')\n",
	}, nil)
	writeClasspath(t, dir)
	rep, err := SBOM(context.Background(), dir, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range rep.Components {
		l := c.Evidence
		if c.Direct {
			l += " direct"
		}
		got[c.Ref] = l + " | " + strings.Join(c.Notes, "; ")
	}
	for ref, want := range map[string]string{
		"pkg:maven/org.example/codec@1.0":             "locked direct | ",
		"pkg:maven/org.example/util@2.1":              "locked | ",
		"pkg:maven/org.example/absent@3.0":            "declared direct | the build file asks for this version; no resolved classpath holds it, so the build may select another",
		"pkg:maven/com.google.guava/guava@33.2.1-jre": "locked | ",
		"pkg:npm/express":                             "unknown direct | the build file asks for ^4.19.0; no lockfile or installed copy says which version",
		"pkg:npm/left-pad@1.3.0":                      "declared direct | the build file asks for exactly this version; no lockfile pins it",
	} {
		flags, note, _ := strings.Cut(want, " | ")
		gotFlags, gotNotes, _ := strings.Cut(got[ref], " | ")
		if gotFlags != flags || !strings.Contains(gotNotes, note) || (note == "" && strings.Contains(gotNotes, "asks for")) {
			t.Errorf("%s = %q, want %q", ref, got[ref], want)
		}
	}
	for _, want := range []string{
		"web/package.json (no package-lock.json, npm-shrinkwrap.json, pnpm-lock.yaml, yarn.lock or bun.lock covers it: the 2 packages it names are listed, the packages they bring in are not)",
		// express, and the classpath's jar of unknown coordinates.
		"2 package(s) without a pinned version", "2 package(s) at a version a build file states, not one a lockfile pins",
	} {
		if !strings.Contains(rep.Incomplete, want) {
			t.Errorf("incomplete lacks %q:\n%s", want, rep.Incomplete)
		}
	}
	if rep.Complete {
		t.Error("complete with packages only a build file names")
	}
}
