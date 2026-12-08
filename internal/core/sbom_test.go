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
	for _, v := range []string{"GOMODCACHE", "GOPATH", "CARGO_HOME", "NUGET_PACKAGES", "GRADLE_USER_HOME"} {
		t.Setenv(v, "")
	}
	return home
}

func TestSBOM(t *testing.T) {
	isolateCaches(t)
	dir := sbomFixture(t)
	writeClasspath(t, dir)
	rep, err := SBOM(context.Background(), dir)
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
		{ref: "pkg:npm/left-pad@1.1.0", evidence: "locked", license: "(MIT OR BSD-3-Clause)"},
		{ref: "pkg:npm/wrap@1.0.0", evidence: "locked", license: "(MIT OR Apache-2.0)", direct: true},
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
