package boundary

import (
	"sort"
	"strings"
	"testing"
	"time"
)

// routesIn reads one file as an upload does and lists the paths found, by
// role.
func routesIn(t *testing.T, name, src string) string {
	t.Helper()
	read := func(string) []string { return strings.Split(src, "\n") }
	none := func() []string { return nil }
	n := strings.Count(src, "\n") + 1
	syms := []Symbol{{Kind: "function", Name: "h", Qualified: "h", File: name, Line: n, End: n}}
	var res Result
	switch {
	case ReadsNode(name):
		res = Node([]string{name}, none, syms, read)
	case ReadsDotNet(name):
		res = DotNet([]string{name}, none, syms, read)
	default:
		res = Scripts([]string{name}, none, syms, read)
	}
	var out []string
	for _, e := range res.Endpoints {
		out = append(out, e.Path)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// What is only written about is no route and no call.
func TestRoutesInCommentsAndStrings(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"a.go", `package a

import "net/http"

/*
http.HandleFunc("/no1", h)
*/
func f() {
	http.HandleFunc("/yes1", h) // http.HandleFunc("/no2", h)
	doc := ` + "`" + `
http.HandleFunc("/no3", h)
` + "`" + `
	_ = "http.HandleFunc(\"/no4\", h)" + doc
	x := "http://h/x"; http.HandleFunc("/yes2", h)
	q := '"'; http.HandleFunc("/yes3", h) /* http.HandleFunc("/no5", h) */
	_, _ = x, q
}`, "/yes1 /yes2 /yes3"},
		{"b.py", `from fastapi import FastAPI
import requests
app = FastAPI()

def f():
    """Example:

    @app.get("/no1")
    def x(): pass
    """
    requests.get("http://orders/yes1")  # requests.get("http://orders/no2")
    '''requests.get("http://orders/no3")'''

@app.get("/yes2")  # @app.get("/no4")
def h():
    pass

s = '''
@app.get("/no5")
def y(): pass
'''
u = "#"; requests.get("http://orders/yes3")
`, "/yes1 /yes2 /yes3"},
		{"c.js", `const express = require('express')
const app = express()
/*
app.get('/no1', h)
*/
/** app.get('/no2', h) */
app.get('/yes1', h) // app.get('/no3', h)
const d = ` + "`" + `
app.get('/no4', h)
${fetch('/yes2')} fetch('/no5')
` + "`" + `
fetch('/yes3') // fetch('/no6')
/* fetch('/no7') */
const r = /[/*'"]/; app.get('/yes4', h)
const s = "fetch('/no8')"
const half = a / 2; fetch('/yes5') /* / */
const u = 'http://x'; fetch('/yes6')
`, "/yes1 /yes2 /yes3 /yes4 /yes5 /yes6"},
		{"d.vue", `<template>
  <p>don't // it's</p> <a @click="x">it's</a>
</template>
<script>
/* fetch('/no1') */
fetch('/yes1')
</script>
<style>a { background: url(/*) }</style>
`, "/yes1"},
		{"e.jsx", `const A = () => <div>don't <a href="/x">it's</a> http://x {fetch('/yes1')}<br /></div>
const B = <p>{/* fetch('/no1') */}</p>; fetch('/yes2')
`, "/yes1 /yes2"},
		{"f.rs", `/*
#[get("/no1")]
fn a() {}
/* nested */
#[get("/no2")]
fn c() {}
*/
#[get("/yes1")]
fn h<'a>(x: &'a str) {} // .route("/no3", get(h))

const D: &str = r#"
#[get("/no4")] "
fn c() {}
"#;
const C: char = '"';
#[get("/yes2")]
fn h2() {}
`, "/yes1 /yes2"},
		{"G.cs", `/* app.MapGet("/no1", h); */
var a = @"c:\"; app.MapGet("/yes1", h); // app.MapGet("/no2", h);
var b = """
app.MapGet("/no3", h);
""";
app.MapGet("/yes2", h);
`, "/yes1 /yes2"},
		// Each of these lost what is on its line, or all up to the next mark.
		{"g.js", "const t = s => /\\/*$/.test(s)\nfetch('/yes1')\n/** doc */\nfetch('/yes2')", "/yes1 /yes2"},
		{"g.js", "const t = s => /`/.test(s)\nfetch('/yes1')\nconst u = `x`; fetch('/yes2')", "/yes1 /yes2"},
		{"g.js", "function f(s) { if (s) /[`]/.test(s) }\nfetch('/yes1')\nconst u = `x`", "/yes1"},
		{"g.js", "const abs = u => /^https?:\\/\\//.test(u) ? fetch('/yes1') : fetch('/yes2')", "/yes1 /yes2"},
		{"g.vue", "<script>\nconst abs = u => /^https?:\\/\\//.test(u) ? fetch('/yes1') : fetch('/yes2')\n</script>", "/yes1 /yes2"},
		{"g.js", "const q = x => /\"/.test(x); fetch('/yes1'); const z = \"a\"", "/yes1"},
		{"g.js", "function f(s) { return /[\"']/.test(s) } fetch('/yes1'); g('it')", "/yes1"},
		{"g.js", "const n = i++ / 2; fetch('/yes1'); const m = (a + b) / 2 + 'x/y'; fetch('/yes2')", "/yes1 /yes2"},
		{"g.jsx", "const A = () => <p>Can't load. <button onClick={() => fetch('/yes1')}>Retry</button></p>\nfetch('/yes2')", "/yes1 /yes2"},
		{"g.jsx", "const A = () => (\n <ul>\n <li>Use /api/* for everything</li>\n </ul>)\nfetch('/yes1')\n/** doc */", "/yes1"},
		{"g.jsx", "const A = () => <p>a ` b</p>\nfetch('/yes1')\nconst u = `x`; fetch('/yes2')", "/yes1 /yes2"},
		{"g.jsx", "const A = () => <p>{proto}//{host} <a onClick={() => fetch('/yes1')}>x</a></p>", "/yes1"},
		{"g.tsx", "const id = <T,>(x: T) => x\nconst b = <T extends object>(x: T) => x\nconst c = f<User>(1) // fetch('/no1')\nconst A = () => <><Tab<Row> a={1} b='it' />don't</>\nfetch('/yes1')", "/yes1"},
		{"g.jsx", "const less = a < b && c > d; fetch('/yes1') // it's\nconst B = <br/>; fetch('/yes2')", "/yes1 /yes2"},
		{"g.jsx", "const A = <p>{ok ? <b>it's</b> : 'no'} {/* fetch('/no1') */} fetch('/text')</p>\nfetch('/yes1')", "/text /yes1"},
		{"h.py", "import requests\nQ = {\n  \"orders\":\n    \"\"\"select 1\"\"\"\n}\nx = {\"#\": 1}; requests.get(\"http://orders/yes1\")", "/yes1"},
		{"h.py", "import requests\ndef f(id):\n    requests.get(f\"http://orders/{id['a#b']}/yes1\")\n    requests.get(f\"http://orders/{{x}}/yes2\")", "/{x}/yes2 /{}/yes1"},
		{"h.py", "from flask import Flask, Blueprint\napp = Flask(__name__)\ns = \"\\n@app.get('/no1')\"\nt = \\\n\"\"\"\n@app.get('/no2')\n\"\"\"\n@app.route('/yes1')\ndef h(): pass", "/yes1"},
		{"h.rs", "fn main() { let d = r#\"x.route(\"/no1\", get(h))\"#; let e = \".route(\\\"/no2\\\", get(h))\"; Router::new().route(\"/yes1\", get(h)); }", "/yes1"},
		{"h.go", "package a\nimport \"github.com/go-chi/chi/v5\"\nfunc f(r chi.Router) {\n _ = `r.Route(\"/no1\", func(r chi.Router) { r.Get(\"/no2\", h) })`\n r.Route(\"/yes1\", func(r chi.Router) { r.Get(\"/in\", h) })\n}", "/yes1/in"},
		{"h.js", "import axios from 'axios'\nconst s = \"axios.get('/no1')\"; axios.get('/yes1')", "/yes1"},
		{"H.cs", "class A { async Task F(HttpClient c, bool p) {\n await c.GetAsync($\"{(p ? \"https://a\" : \"https://b\")}/yes1\");\n var s = \"c.GetAsync(\\\"/no1\\\")\"; } }", "/yes1"},
		{"H.cs", "class A { async Task F(HttpClient c) {\n await c.GetAsync($\"https://orders/yes1/{string.Join(\"//\", ids)}\"); await c.GetAsync(\"https://orders/yes2\");\n await c.GetAsync($\"https://orders/yes3/{p.TrimEnd(\"/*\")}\");\n await c.GetAsync(@$\"https://orders/yes4\"); /* x */ } }", "/yes1/{} /yes2 /yes3/{} /yes4"},
		{"H.cs", "app.MapGet($\"/{(v ? \"a//b\" : \"c\")}/yes1\", h); app.MapGet(\"/yes2\", h);", "/yes2 /{}/yes1"},
		{"H.cs", "#region Don't use /api/* here\napp.MapGet(\"/yes1\", h);\n#endregion\n/* x */", "/yes1"},
		{"i.py", "import requests\nm = f\"\"\"{n:#x}\"\"\"\nrequests.get(\"http://orders/yes1\")\ns = \"\"\"x\"\"\"", "/yes1"},
		{"i.py", "import requests\nprint(f\"{n:#x}\"); requests.get(\"http://orders/yes1\")\nprint(f\"{n!r:>{w}}\", f\"{(lambda x: '#')(1)}\"); requests.get(\"http://orders/yes2\")", "/yes1 /yes2"},
		{"i.py", "import requests\nx = f\"{ # broken\nrequests.get(\"http://orders/yes1\") # requests.get(\"http://orders/no1\")", "/yes1"},
		{"I.cs", "class A { async Task F(HttpClient c) { log($\"{d:dd//MM}\"); await c.GetAsync(\"https://orders/yes1\"); log($\"{global::A.B}//\"); await c.GetAsync(\"https://orders/yes2\"); } }", "/yes1 /yes2"},
		{"j.rs", "fn f(x: Foo<'_, '_>, y: &'a str, z: &'a str) { let c = '\\''; let d = '\\u{1F600}'; let e = 'é'; let q = '\"'; Router::new().route(\"/yes1\", get(h)); }", "/yes1"},
		{"J.cs", "class A { async Task F(HttpClient c) { var s = @\"\"\"Price\"\" / 10\"; await c.GetAsync(\"https://orders/yes1\"); var t = @\"\"\"\"; await c.GetAsync(\"https://orders/yes2\"); } }", "/yes1 /yes2"},
		{"i.vue", "<script lang=\"tsx\">\nconst A = () => <p>Can't <a onClick={() => fetch('/yes1')}>x</a></p>\n</script>", "/yes1"},
	} {
		if got := routesIn(t, tc.name, tc.src); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The text keeps its lines, also where one is left empty.
func TestCodeTextLines(t *testing.T) {
	lines := []string{"\xef\xbb\xbfvar a = 'x' // c\r", "var b = '" + strings.Repeat("y", 100) + "'", "/* z", "*/ var c = 'q'"}
	f := readCode("a.js", "js", lines, 50)
	got := strings.Split(f.text, "\n")
	if len(got) != 5 || strings.TrimSpace(got[0]) != "var a = 'x'" || got[1] != "" || strings.TrimSpace(got[2]) != "" || got[3] != "   var c = 'q'" {
		t.Errorf("%q", got)
	}
	for i, at := range f.starts {
		if at > 0 && f.text[at-1] != '\n' {
			t.Errorf("line %d starts at %d", i+1, at)
		}
	}
	if q := strings.Index(f.text, "q"); !f.inString(q) || f.inString(q-1) || f.inString(q+1) || !f.inString(strings.Index(f.text, "x")) {
		t.Errorf("strings at %v of %q", f.strs, f.text)
	}
}

// Strings that end on another line than they should were read again at each
// depth: 170 bytes took seconds.
func TestCodeTextDepth(t *testing.T) {
	for lang, open := range map[string]string{"python": "f\"{", "csharp": "$\"{", "js": "`${"} {
		text := strings.Repeat(strings.Repeat(open, 60)+strings.Repeat("}\n", 60), 50)
		start := time.Now()
		readCode("a.x", lang, strings.Split(text, "\n"), 0)
		if d := time.Since(start); d > 20*time.Second {
			t.Errorf("%s: %s", lang, d)
		} else {
			t.Logf("%s: %s", lang, d)
		}
	}
}

// No file makes the reading of it take more than its size asks for.
func TestCodeTextInTime(t *testing.T) {
	const n = 1 << 19
	for name, unit := range map[string]string{"template": "`${", "templates in one": "`${`a`", "comment": "/*", "quote": `"`, "single": "'", "class": "/[", "pattern": "=/", "docstring": "\"\"\"a\"\"\"\n",
		"backslash": `\`, "script": "<script>", "spaces": " ", "at": `@"`, "hash": `r#"`, "brace": "{", "closing": "}", "element": "=<a>", "attribute": "=<a b={", "hole": "$\"{", "formatted": "f\"{", "nested": "=<a>{`${"} {
		for _, lang := range []string{"go", "python", "rust", "js", "csharp", "java", "kotlin", ""} {
			for _, file := range []string{"a.x", "a.vue"} {
				start := time.Now()
				readCode(file, lang, strings.Split(strings.Repeat(unit, n/len(unit)), "\n"), 4000)
				if d := time.Since(start); d > 40*time.Second {
					t.Errorf("%s in %s %s: %s for half a MB", name, lang, file, d)
				} else if d > 2*time.Second {
					t.Logf("%s in %s %s: %s", name, lang, file, d)
				}
			}
		}
	}
}
