package core

import (
	"archive/zip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

const mitText = `MIT License

Copyright (c) 2020 Example

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
`

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, c := range files {
		f := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func writeJar(t *testing.T, path string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for n, c := range files {
		w, _ := zw.Create(n)
		_, _ = w.Write([]byte(c))
	}
	zw.Close()
	f.Close()
}

func pom(parent, licenses string) string {
	p := "<project>"
	if parent != "" {
		g, rest, _ := strings.Cut(parent, ":")
		a, v, _ := strings.Cut(rest, ":")
		p += "<parent><groupId>" + g + "</groupId><artifactId>" + a + "</artifactId><version>" + v + "</version></parent>"
	}
	if licenses != "" {
		p += "<licenses>"
		for _, l := range strings.Split(licenses, "|") {
			name, url, _ := strings.Cut(l, "@")
			p += "<license><name>" + name + "</name><url>" + url + "</url></license>"
		}
		p += "</licenses>"
	}
	return p + "</project>"
}

func TestJarLicensesParentChain(t *testing.T) {
	home := isolateCaches(t)
	m2 := filepath.Join(home, ".m2", "repository")
	gradle := filepath.Join(home, ".gradle", "caches", "modules-2", "files-2.1")
	writeFiles(t, m2, map[string]string{
		// commons-io's chain: the license is two parents up.
		"org/apache/commons/commons-parent/52/commons-parent-52.pom": pom("org.apache:apache:23", ""),
		"org/apache/apache/23/apache-23.pom": "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?>\n<!-- G\xfcnter -->" +
			pom("", "Apache License, Version 2.0@https://www.apache.org/licenses/LICENSE-2.0.txt"),
		"org/ex/loop-a/1/loop-a-1.pom": pom("org.ex:loop-b:1", ""),
		"org/ex/loop-b/1/loop-b-1.pom": pom("org.ex:loop-a:1", ""),
	})
	writeFiles(t, gradle, map[string]string{
		"net.ex/ex-parent/3/0123abcd/ex-parent-3.pom": pom("", "The MIT License@"),
		// A jar built without its POM inside: Gradle keeps the POM in
		// another hash directory.
		"net.ex/bare/2/aa11/bare-2.pom": pom("", "Apache License, Version 2.0@"),
	})
	bare := func(dir, a, v string) string {
		p := filepath.Join(dir, a+"-"+v+".jar")
		writeJar(t, p, map[string]string{"x/X.class": "\xca\xfe"})
		return p
	}
	jar := func(dir, g, a, v, pomXML string) string {
		p := filepath.Join(dir, a+"-"+v+".jar")
		writeJar(t, p, map[string]string{"META-INF/maven/" + g + "/" + a + "/pom.xml": pomXML})
		return p
	}
	cases := []struct {
		name, g, a, v, jar string
		want               []string
		note               string
	}{
		{name: "two parents up", g: "commons-io", a: "commons-io", v: "2.11.0",
			jar:  jar(filepath.Join(m2, "commons-io/commons-io/2.11.0"), "commons-io", "commons-io", "2.11.0", pom("org.apache.commons:commons-parent:52", "")),
			want: []string{"Apache-2.0"}},
		{name: "child overrides parent", g: "org.ex", a: "own", v: "1",
			jar:  jar(filepath.Join(m2, "org/ex/own/1"), "org.ex", "own", "1", pom("org.apache:apache:23", "Eclipse Public License - v 2.0@")),
			want: []string{"EPL-2.0"}},
		{name: "parent in Gradle's cache", g: "net.ex", a: "lib", v: "3",
			jar:  jar(filepath.Join(gradle, "net.ex/lib/3/ffee0011"), "net.ex", "lib", "3", pom("net.ex:ex-parent:3", "")),
			want: []string{"MIT"}},
		{name: "parent not cached", g: "org.ex", a: "orphan", v: "1",
			jar:  jar(filepath.Join(m2, "org/ex/orphan/1"), "org.ex", "orphan", "1", pom("org.ex:gone:9", "")),
			note: "license: parent POM org.ex:gone:9 is not in the local Maven repository or Gradle cache"},
		{name: "parent version a property", g: "org.ex", a: "prop", v: "1",
			jar:  jar(filepath.Join(m2, "org/ex/prop/1"), "org.ex", "prop", "1", pom("org.ex:p:${revision}", "")),
			note: "license: the parent POM's coordinates are not literal, org.ex:p:${revision}"},
		{name: "cycle", g: "org.ex", a: "cyc", v: "1",
			jar:  jar(filepath.Join(m2, "org/ex/cyc/1"), "org.ex", "cyc", "1", pom("org.ex:loop-a:1", "")),
			note: "license: the parent POMs form a cycle at org.ex:loop-a:1"},
		{name: "POM beside the jar in Gradle's cache", g: "net.ex", a: "bare", v: "2",
			jar: bare(filepath.Join(gradle, "net.ex/bare/2/bb22"), "bare", "2"), want: []string{"Apache-2.0"}},
		{name: "no POM anywhere", g: "net.ex", a: "none", v: "1",
			jar: bare(filepath.Join(gradle, "net.ex/none/1/cc33"), "none", "1"), note: "license: the jar has no POM"},
		{name: "two licenses, relation unstated", g: "org.ex", a: "dual", v: "1",
			jar:  jar(filepath.Join(m2, "org/ex/dual/1"), "org.ex", "dual", "1", pom("", "MIT@|GNU General Public License, version 2@https://www.gnu.org/licenses/gpl-2.0.html")),
			want: []string{"GPL-2.0", "MIT"}},
	}
	lr := newLicenseReader(t.TempDir())
	for _, c := range cases {
		got, note := lr.jarLicenses(c.jar, c.g, c.a, c.v)
		if !reflect.DeepEqual(got, c.want) || note != c.note {
			t.Errorf("%s: got %q note %q, want %q note %q", c.name, got, note, c.want, c.note)
		}
	}
}

func TestLicensesOfEcosystems(t *testing.T) {
	home := isolateCaches(t)
	root := t.TempDir()
	writeFiles(t, home, map[string]string{
		"go/pkg/mod/github.com/!burnt!sushi/toml@v1.3.2/LICENSE":       mitText,
		"go/pkg/mod/example.com/nolicense@v1.0.0/go.mod":               "module example.com/nolicense\n",
		"go/pkg/mod/example.com/odd@v1.0.0/LICENSE":                    "All rights reserved. Ask us.\n",
		"go/pkg/mod/example.com/two@v1.0.0/LICENSE":                    mitText,
		"go/pkg/mod/example.com/two@v1.0.0/LICENSE-VENDORED":           "Portions: see the vendor's terms.\n",
		"go/pkg/mod/example.com/sub@v1.0.0/internal/LICENSE":           mitText,
		"go/pkg/mod/example.com/sub@v1.0.0/testdata/LICENSE":           "Apache License\nVersion 2.0, January 2004\n",
		".cargo/registry/src/index.crates.io-x/serde-1.0.0/Cargo.toml": "[package]\nname = \"serde\"\nlicense = \"MIT/Apache-2.0\"\n\n[dependencies]\nlicense = \"no\"\n",
		".cargo/registry/src/index.crates.io-x/lf-0.1.0/Cargo.toml":    "[package]\nname = \"lf\"\nlicense-file = \"LICENSE.txt\"\n",
		".cargo/registry/src/index.crates.io-x/lf-0.1.0/LICENSE.txt":   mitText,
		".nuget/packages/newtonsoft.json/13.0.3/newtonsoft.json.nuspec": `<?xml version="1.0"?><package><metadata><id>Newtonsoft.Json</id>` +
			`<license type="expression">MIT</license><licenseUrl>https://licenses.nuget.org/MIT</licenseUrl></metadata></package>`,
		".nuget/packages/old.pkg/1.0.0/old.pkg.nuspec": `<package><metadata><licenseUrl>https://example.com/eula</licenseUrl></metadata></package>`,
		".nuget/packages/url.pkg/2.0.0/url.pkg.nuspec": `<package><metadata><licenseUrl>http://www.apache.org/licenses/LICENSE-2.0</licenseUrl></metadata></package>`,
	})
	t.Setenv("GOMODCACHE", filepath.Join(home, "go", "pkg", "mod"))
	writeFiles(t, root, map[string]string{
		"package-lock.json": `{"lockfileVersion":3,"packages":{"":{},"node_modules/a":{"version":"1.0.0","license":"ISC"},` +
			`"node_modules/b":{"version":"2.0.0"}}}`,
		"web/node_modules/.pnpm/@s+p@3.0.0/node_modules/@s/p/package.json": `{"name":"@s/p","version":"3.0.0","license":"BSD-2-Clause"}`,
		"web/node_modules/old/package.json":                                `{"version":"0.1.0","licenses":[{"type":"MIT"},{"type":"Apache-2.0"}]}`,
		"php/composer.lock": `{"packages":[{"name":"monolog/monolog","version":"3.5.0","license":["MIT"]}],` +
			`"packages-dev":[{"name":"x/dual","version":"v1.0.0","license":["GPL-2.0-only","GPL-3.0-or-later"]}]}`,
		"py/.venv/lib/python3.12/site-packages/requests-2.31.0.dist-info/METADATA":  "Metadata-Version: 2.1\nName: requests\nVersion: 2.31.0\nLicense: Apache 2.0\nClassifier: License :: OSI Approved :: Apache Software License\n\nbody\n",
		"py/.venv/lib/python3.12/site-packages/attrs-24.1.0.dist-info/METADATA":     "Metadata-Version: 2.4\nName: attrs\nVersion: 24.1.0\nLicense-Expression: MIT\n\nLicense: not this\n",
		"py/.venv/lib/python3.12/site-packages/Typing_Ext-4.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: typing-ext\nVersion: 4.0.0\n\n",
		"py/.venv/lib/python3.12/site-packages/Typing_Ext-4.0.0.dist-info/LICENSE":  mitText,
		"py/.venv/lib/python3.12/site-packages/classy-1.0.dist-info/METADATA":       "Name: classy\nVersion: 1.0\nClassifier: License :: OSI Approved :: BSD License\nClassifier: License :: OSI Approved :: MIT License\n\n",
		"py/.venv/lib/python3.12/site-packages/named-2.0.dist-info/METADATA":        "Name: named\nVersion: 2.0\nLicense: The MIT License (MIT)\n\n",
		"py/.venv/lib/python3.12/site-packages/odd-3.0.dist-info/METADATA":          "Name: odd\nVersion: 3.0\nClassifier: License :: Public Domain\n\n",
		"py/.venv/lib/python3.12/site-packages/odd-3.0.dist-info/COPYING.txt":       "Do what you like, mostly.\n",
	})
	// web: a pnpm unit, so the copy comes from pnpm's store.
	writeFiles(t, root, map[string]string{"node_modules/.pnpm/@s+p@3.0.0/node_modules/@s/p/package.json": `{"name":"@s/p","version":"3.0.0","license":"BSD-2-Clause"}`})
	lr := newLicenseReader(root)
	cases := []struct {
		d    grove.ResolvedDependency
		want []string
		note string
	}{
		{grove.ResolvedDependency{Ecosystem: "npm", Name: "a", Version: "1.0.0", Source: "package-lock.json", Path: "node_modules/a"}, []string{"ISC"}, ""},
		{grove.ResolvedDependency{Ecosystem: "npm", Name: "b", Version: "2.0.0", Source: "package-lock.json", Path: "node_modules/b"}, nil,
			"license: not recorded in the lockfile, and the package is neither installed nor in a package manager's cache here"},
		{grove.ResolvedDependency{Ecosystem: "npm", Scope: "web", Name: "@s/p", Version: "3.0.0", Source: "pnpm-lock.yaml"}, []string{"BSD-2-Clause"}, ""},
		{grove.ResolvedDependency{Ecosystem: "npm", Scope: "web", Name: "old", Version: "0.1.0", Source: "yarn.lock"}, []string{"MIT OR Apache-2.0"}, ""},
		{grove.ResolvedDependency{Ecosystem: "npm", Scope: "web", Name: "old", Version: "0.2.0", Source: "yarn.lock"}, nil,
			"license: not recorded in the lockfile, and the package is neither installed nor in a package manager's cache here"},
		{grove.ResolvedDependency{Ecosystem: "go", Name: "github.com/BurntSushi/toml", Version: "v1.3.2"}, []string{"MIT"}, ""},
		{grove.ResolvedDependency{Ecosystem: "go", Name: "example.com/nolicense", Version: "v1.0.0"}, nil, "license: the package has no license file"},
		{grove.ResolvedDependency{Ecosystem: "go", Name: "example.com/odd", Version: "v1.0.0"}, nil, "license: not recognized by licensecheck: LICENSE"},
		{grove.ResolvedDependency{Ecosystem: "go", Name: "example.com/two", Version: "v1.0.0"}, []string{"MIT"}, "license: not recognized by licensecheck: LICENSE-VENDORED"},
		{grove.ResolvedDependency{Ecosystem: "go", Name: "example.com/sub", Version: "v1.0.0"}, []string{"MIT"}, "license: in subdirectories: internal/LICENSE MIT; license: in test data, not counted: testdata/LICENSE not recognized"},
		{grove.ResolvedDependency{Ecosystem: "go", Name: "example.com/absent", Version: "v1.0.0"}, nil, "license: the module is not in the Go module cache"},
		{grove.ResolvedDependency{Ecosystem: "go", Name: "example.com/mine", Local: true}, nil, ""},
		{grove.ResolvedDependency{Ecosystem: "cargo", Name: "serde", Version: "1.0.0"}, []string{"MIT OR Apache-2.0"}, ""},
		{grove.ResolvedDependency{Ecosystem: "cargo", Name: "lf", Version: "0.1.0"}, []string{"MIT"}, ""},
		{grove.ResolvedDependency{Ecosystem: "cargo", Name: "gone", Version: "1.0.0"}, nil, "license: the crate is not in Cargo's registry cache"},
		{grove.ResolvedDependency{Ecosystem: "composer", Name: "monolog/monolog", Version: "3.5.0", Source: "php/composer.lock"}, []string{"MIT"}, ""},
		{grove.ResolvedDependency{Ecosystem: "composer", Name: "x/dual", Version: "1.0.0", Source: "php/composer.lock"}, []string{"GPL-2.0-only OR GPL-3.0-or-later"}, ""},
		{grove.ResolvedDependency{Ecosystem: "nuget", Name: "Newtonsoft.Json", Version: "13.0.3"}, []string{"MIT"}, ""},
		{grove.ResolvedDependency{Ecosystem: "nuget", Name: "Old.Pkg", Version: "1.0.0"}, nil, "license: stated only as a link, https://example.com/eula"},
		{grove.ResolvedDependency{Ecosystem: "nuget", Name: "Url.Pkg", Version: "2.0.0"}, []string{"Apache-2.0"}, ""},
		{grove.ResolvedDependency{Ecosystem: "pypi", Scope: "py", Name: "attrs", Version: "24.1.0"}, []string{"MIT"}, ""},
		{grove.ResolvedDependency{Ecosystem: "pypi", Scope: "py", Name: "requests", Version: "2.31.0"}, []string{"Apache-2.0"}, ""},
		{grove.ResolvedDependency{Ecosystem: "pypi", Scope: "py", Name: "typing-ext", Version: "4.0.0"}, []string{"MIT"}, ""},
		{grove.ResolvedDependency{Ecosystem: "pypi", Scope: "py", Name: "classy", Version: "1.0"}, []string{"BSD License", "MIT"}, ""},
		{grove.ResolvedDependency{Ecosystem: "pypi", Scope: "py", Name: "named", Version: "2.0"}, []string{"MIT"}, ""},
		{grove.ResolvedDependency{Ecosystem: "pypi", Scope: "py", Name: "odd", Version: "3.0"}, []string{"Public Domain"}, "license: not recognized by licensecheck: COPYING.txt"},
		{grove.ResolvedDependency{Ecosystem: "pypi", Scope: "py", Name: "absent", Version: "1.0"}, nil,
			"license: the package is not installed in the repository's virtual environment"},
	}
	for _, c := range cases {
		got, note := lr.licensesOf(c.d)
		if !reflect.DeepEqual(got, c.want) || note != c.note {
			t.Errorf("%s %s@%s: got %q note %q, want %q note %q", c.d.Ecosystem, c.d.Name, c.d.Version, got, note, c.want, c.note)
		}
	}
}

func TestSPDXTrimOuter(t *testing.T) {
	for in, want := range map[string]string{
		"(MIT OR CC0-1.0)":       "MIT OR CC0-1.0",
		"((MIT))":                "MIT",
		"(MIT) OR (Apache-2.0)":  "(MIT) OR (Apache-2.0)",
		"MIT AND (BSD-2-Clause)": "MIT AND (BSD-2-Clause)",
	} {
		if got := spdxTrimOuter(in); got != want {
			t.Errorf("spdxTrimOuter(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSPDXFromName(t *testing.T) {
	for _, c := range []struct{ name, url, want string }{
		{"Apache Software License 2.0", "", "Apache-2.0"},
		{"whatever", "https://www.apache.org/licenses/LICENSE-2.0.txt", "Apache-2.0"},
		{"", "https://opensource.org/licenses/BSD-3-Clause", "BSD-3-Clause"},
		{"", "http://www.opensource.org/licenses/mit-license.php", "MIT"},
		{"", "https://licenses.nuget.org/Apache-2.0", "Apache-2.0"},
		{"mit", "", "MIT"},
		{"Eclipse Distribution License - v 1.0", "http://www.eclipse.org/org/documents/edl-v10.php", "BSD-3-Clause"},
		// A GPL-family name that does not say "only" or "or later" is the
		// version's deprecated id, which says no more.
		{"GNU Lesser General Public License, version 2.1", "https://www.gnu.org/licenses/old-licenses/lgpl-2.1.html", "LGPL-2.1"},
		{"LGPL 2.1", "", "LGPL-2.1"},
		{"GNU Lesser General Public License Version 3", "", "LGPL-3.0"},
		{"GNU General Public License v2.0 or later", "", "GPL-2.0-or-later"},
		{"GPL-3.0 only", "", "GPL-3.0-only"},
		{"GPL2 w/ CPE", "", "GPL-2.0 WITH Classpath-exception-2.0"},
		{"GPL v2 with Universal FOSS Exception", "", "GPL-2.0 WITH Universal-FOSS-exception-1.0"},
		{"GPL v2 with some other exception", "", ""},
		{"AGPL v3", "", "AGPL-3.0"},
		{"MPL 1.1", "", "MPL-1.1"},
		{"Openfont-1.1", "", "OFL-1.1"},
		{"Some Custom License", "", ""},
	} {
		if got := spdxFromName(c.name, c.url); got != c.want {
			t.Errorf("spdxFromName(%q, %q) = %q, want %q", c.name, c.url, got, c.want)
		}
	}
}
