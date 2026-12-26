package boundary

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// An API-first service has no mapping annotations in its source: the
// annotated interface is generated at build time from an OpenAPI document,
// and the handler only overrides its methods. The document is then the one
// place in the repository that says what is served, and the generated
// method's name (the operationId) is what ties a route to its handler.
//
// A repository may also hold the document of an API it calls. So an
// operation is recorded as served only when the repository has a handler
// for it; the rest are reported per document, as a gap.

// operation is one method of one path in an OpenAPI document.
type operation struct {
	method, path, id string
	line             int
	tags             []string
}

var openAPIMethods = map[string]bool{"get": true, "put": true, "post": true, "delete": true, "patch": true, "head": true, "options": true}

// SpecFiles lists the OpenAPI documents of a checkout: the tracked YAML
// and JSON files that open as one. Build output is not tracked, so a copy
// under target/ is not read; a directory that is not a git checkout is
// walked, without its build directories.
func SpecFiles(root string) []string {
	candidates := trackedFiles(root, ".yaml", ".yml", ".json")
	var out []string
	head := make([]byte, 4096)
	for _, rel := range candidates {
		f, err := os.Open(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		n, _ := f.Read(head)
		f.Close()
		if looksLikeSpec(head[:n]) {
			out = append(out, rel)
		}
	}
	return out
}

// trackedFiles lists a checkout's files with one of the extensions,
// sorted: the tracked ones, or for a directory that is not a git checkout,
// every one outside its build directories.
func trackedFiles(root string, exts ...string) []string {
	var candidates []string
	args := []string{"-C", root, "ls-files", "-z", "--"}
	want := map[string]bool{}
	for _, e := range exts {
		args = append(args, "*"+e)
		want[e] = true
	}
	if out, err := exec.Command("git", args...).Output(); err == nil {
		for _, f := range bytes.Split(out, []byte{0}) {
			if len(f) > 0 {
				candidates = append(candidates, string(f))
			}
		}
	} else {
		skip := map[string]bool{".git": true, "node_modules": true, "target": true, "build": true, "dist": true, "out": true,
			"vendor": true, ".grove": true, ".prism": true, ".gradle": true, ".idea": true}
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if skip[d.Name()] && p != root {
					return filepath.SkipDir
				}
				return nil
			}
			match := want[strings.ToLower(filepath.Ext(p))]
			for _, e := range exts { // a longer ending: "_pb2_grpc.py"
				match = match || strings.HasSuffix(p, e)
			}
			if match {
				if rel, err := filepath.Rel(root, p); err == nil {
					candidates = append(candidates, filepath.ToSlash(rel))
				}
			}
			return nil
		})
	}
	sort.Strings(candidates)
	return candidates
}

// looksLikeSpec reports whether a file's start declares an OpenAPI (or
// Swagger 2) document.
func looksLikeSpec(head []byte) bool {
	for _, line := range strings.Split(string(head), "\n") {
		t := strings.TrimSpace(line)
		t = strings.TrimLeft(t, "{ ")
		for _, k := range []string{"openapi", "swagger"} {
			for _, q := range []string{k + ":", `"` + k + `":`, `"` + k + `" :`, `'` + k + `':`} {
				if strings.HasPrefix(t, q) {
					return true
				}
			}
		}
	}
	return false
}

// readSpec reads a document's operations and the path its server serves
// them under ("" when none, or when it holds a variable).
func readSpec(file string, lines []string) (base string, ops []operation, ok bool) {
	if strings.HasSuffix(strings.ToLower(file), ".json") {
		return readSpecJSON(lines)
	}
	return readSpecYAML(lines)
}

func basePathOf(url string) string {
	_, p := SplitURL(url)
	if p == "/" || strings.ContainsAny(p, "{$") {
		return ""
	}
	return p
}

func yamlKey(trimmed string) (key, value string, ok bool) {
	if trimmed == "" || trimmed[0] == '#' {
		return "", "", false
	}
	item := strings.TrimPrefix(trimmed, "- ")
	i := 0
	if item != "" && (item[0] == '"' || item[0] == '\'') {
		if j := strings.IndexByte(item[1:], item[0]); j >= 0 {
			i = j + 2
		}
	}
	colon := strings.Index(item[i:], ":")
	if colon < 0 {
		return "", "", false
	}
	colon += i
	if colon+1 < len(item) && item[colon+1] != ' ' {
		return "", "", false
	}
	key = strings.Trim(strings.TrimSpace(item[:colon]), `"'`)
	value, _ = configScalar(item[colon+1:])
	return key, value, key != ""
}

// readSpecYAML reads the block-style YAML an OpenAPI document is written
// in: paths, then methods, then operationId, by indentation.
func readSpecYAML(lines []string) (base string, ops []operation, ok bool) {
	section := ""
	pathIndent, methodIndent := -1, -1
	path := ""
	inTags := false
	for i, raw := range lines {
		line := strings.TrimRight(raw, " \t\r")
		trimmed := strings.TrimLeft(line, " ")
		key, value, isKey := yamlKey(trimmed)
		if !isKey {
			if tag, item := strings.CutPrefix(trimmed, "- "); item && inTags {
				ops[len(ops)-1].tags = append(ops[len(ops)-1].tags, strings.Trim(strings.TrimSpace(tag), `"'`))
			}
			continue
		}
		inTags = false
		indent := len(line) - len(trimmed)
		if indent == 0 && !strings.HasPrefix(trimmed, "- ") {
			section, pathIndent, methodIndent, path = key, -1, -1, ""
			switch key {
			case "openapi", "swagger":
				ok = true
			case "basePath":
				base = basePathOf(value)
			}
			continue
		}
		switch section {
		case "servers":
			if key == "url" && base == "" && value != "" {
				base = basePathOf(value)
				section = "" // the first server
			}
		case "paths":
			switch {
			case pathIndent < 0 || indent <= pathIndent:
				pathIndent, methodIndent, path = indent, -1, ""
				if strings.HasPrefix(key, "/") {
					path = key
				}
			case path != "" && (methodIndent < 0 || indent == methodIndent):
				methodIndent = indent
				if openAPIMethods[strings.ToLower(key)] {
					ops = append(ops, operation{method: strings.ToUpper(key), path: path, line: i + 1})
				}
			case path != "" && key == "operationId" && len(ops) > 0 && ops[len(ops)-1].path == path && ops[len(ops)-1].id == "":
				ops[len(ops)-1].id = value
			case path != "" && key == "tags" && len(ops) > 0 && ops[len(ops)-1].path == path && len(ops[len(ops)-1].tags) == 0:
				inTags = value == ""
				if list, inline := strings.CutPrefix(value, "["); inline {
					for _, t := range strings.Split(strings.TrimSuffix(list, "]"), ",") {
						ops[len(ops)-1].tags = append(ops[len(ops)-1].tags, strings.Trim(strings.TrimSpace(t), `"'`))
					}
				}
			}
		}
	}
	return base, ops, ok
}

func readSpecJSON(lines []string) (base string, ops []operation, ok bool) {
	var doc struct {
		OpenAPI  string `json:"openapi"`
		Swagger  string `json:"swagger"`
		BasePath string `json:"basePath"`
		Servers  []struct {
			URL string `json:"url"`
		} `json:"servers"`
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if json.Unmarshal([]byte(strings.Join(lines, "\n")), &doc) != nil || (doc.OpenAPI == "" && doc.Swagger == "") {
		return "", nil, false
	}
	base = basePathOf(doc.BasePath)
	if base == "" && len(doc.Servers) > 0 {
		base = basePathOf(doc.Servers[0].URL)
	}
	lineOf := func(quoted string, from int) int {
		for i := from; i < len(lines); i++ {
			if strings.Contains(lines[i], quoted) {
				return i + 1
			}
		}
		return 0
	}
	paths := make([]string, 0, len(doc.Paths))
	for p := range doc.Paths {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if !strings.HasPrefix(p, "/") {
			continue
		}
		at := lineOf(`"`+p+`"`, 0)
		methods := make([]string, 0, len(doc.Paths[p]))
		for m := range doc.Paths[p] {
			methods = append(methods, m)
		}
		sort.Strings(methods)
		for _, m := range methods {
			if !openAPIMethods[strings.ToLower(m)] {
				continue
			}
			var op struct {
				ID   string   `json:"operationId"`
				Tags []string `json:"tags"`
			}
			_ = json.Unmarshal(doc.Paths[p][m], &op)
			line := at
			if at > 0 {
				if l := lineOf(`"`+m+`"`, at-1); l > 0 {
					line = l
				}
			}
			ops = append(ops, operation{method: strings.ToUpper(m), path: p, id: op.ID, line: line, tags: op.Tags})
		}
	}
	return base, ops, true
}

// handlerName is the method a code generator names an operation's handler:
// the operationId, or one made from the path and method when it has none.
// Compared without case or punctuation, as generators rewrite both.
func handlerName(op operation) string {
	id := op.id
	if id == "" {
		id = op.path + " " + op.method // /accounts/{id} GET -> accountsIdGet
	}
	return lettersOf(id)
}

// lettersOf is a name without case or punctuation.
func lettersOf(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// apiClass is a class that can hold a generated API's handlers.
type apiClass struct {
	sym *Symbol
	// api is the generated interface it implements without "Api" or
	// "ApiDelegate" ("Orders"), "" for a controller that names none.
	api string
	// version is the API version it is for ("2"), "" when nothing says.
	version string
}

var versionMark = regexp.MustCompile(`(?:^|[^A-Za-z0-9])[vV](\d+)(?:[^A-Za-z0-9]|$)|[a-z0-9]V(\d+)(?:[^0-9a-z]|$)`)

var nameVersion = regexp.MustCompile(`V\d+$`)

// versionIn is the API version a name or a path carries: "2" of
// OrdersControllerV2, com.acme.v2.orders and /orders/v2.
func versionIn(s string) string {
	if m := versionMark.FindStringSubmatch(s); m != nil {
		return m[1] + m[2]
	}
	return ""
}

// handlerClasses are the classes that can hold a generated API's handlers:
// a controller, or an implementation of a generated Api or ApiDelegate
// interface.
func handlerClasses(syms []Symbol, read func(string) []string) map[[2]string]*apiClass {
	out := map[[2]string]*apiClass{}
	for i := range syms {
		s := &syms[i]
		if s.Kind != "class" || isTestFile(s.File) {
			continue
		}
		c := &apiClass{sym: s}
		is := false
		for _, a := range s.Annotations {
			if name, _ := annotation(a); name == "RestController" || name == "Controller" || name == "Path" {
				is = true
			}
		}
		lines := read(s.File)
		face := ""
		for n := s.Line; n >= 1 && n <= len(lines) && n <= s.End && n < s.Line+40; n++ {
			if strings.HasPrefix(strings.TrimSpace(lines[n-1]), "@") {
				continue // an annotation may hold a brace of its own
			}
			if i := strings.Index(" "+lines[n-1], " implements "); i >= 0 {
				for _, t := range strings.FieldsFunc((" " + lines[n-1])[i+12:], func(r rune) bool { return r == ',' || r == ' ' || r == '{' || r == '<' || r == '\t' || r == '\r' }) {
					for _, end := range []string{"ApiDelegate", "Api"} {
						if name, ok := strings.CutSuffix(t, end); ok && face == "" {
							face, is = t, true
							c.api = nameVersion.ReplaceAllString(name[strings.LastIndexByte(name, '.')+1:], "")
						}
					}
				}
			}
			if strings.Contains(lines[n-1], "{") {
				break
			}
		}
		if !is {
			continue
		}
		// Its version: in its own name, in the package of the interface it
		// implements, or in its own.
		c.version = versionIn(s.Name)
		if c.version == "" && face != "" {
			for _, l := range lines {
				if t := strings.TrimSpace(l); strings.HasPrefix(t, "import ") && strings.HasSuffix(t, "."+face+";") {
					c.version = versionIn(t)
				}
			}
		}
		if c.version == "" {
			c.version = versionIn(s.File)
		}
		out[[2]string{s.File, s.Qualified}] = c
	}
	return out
}

func isTestFile(file string) bool {
	return strings.Contains("/"+file, "/src/test/") || strings.HasSuffix(file, "Test.java") || strings.HasSuffix(file, "Tests.java") || strings.HasSuffix(file, "IT.java")
}

// apiHandler is a method that may handle an operation.
type apiHandler struct {
	*Symbol
	class *apiClass
}

// specDoc is one OpenAPI document, read.
type specDoc struct {
	file, base, version string
	ops                 []operation
}

// OpenAPI finds the routes the repository's OpenAPI documents declare and
// the Java methods among syms handle. specs lists the documents
// (SpecFiles); it is called only when syms hold a possible handler.
func OpenAPI(specs func() []string, syms []Symbol, read func(file string) []string) Result {
	var res Result
	classes := handlerClasses(syms, read)
	if len(classes) == 0 {
		return res
	}
	handlers := map[string][]apiHandler{} // normalized method name
	for i := range syms {
		s := &syms[i]
		if s.Kind != "method" {
			continue
		}
		if c := classes[[2]string{s.File, s.Parent}]; c != nil {
			n := handlerName(operation{id: s.Name})
			handlers[n] = append(handlers[n], apiHandler{s, c})
		}
	}
	if len(handlers) == 0 {
		return res
	}
	var docs []specDoc
	versions := map[string]map[string]bool{} // operation -> the versions its documents are of
	for _, file := range specs() {
		base, ops, ok := readSpec(file, read(file))
		if !ok {
			continue
		}
		d := specDoc{file: file, base: base, ops: ops, version: versionIn(file)}
		if d.version == "" {
			d.version = versionIn(base)
		}
		docs = append(docs, d)
		for _, op := range ops {
			n := handlerName(op)
			if versions[n] == nil {
				versions[n] = map[string]bool{}
			}
			v := d.version
			if v == "" {
				v = versionIn(op.path)
			}
			versions[n][v] = true
		}
	}
	x := &javaFiles{read: read, lines: map[string][]string{}, consts: map[string]map[string]string{}}
	for _, d := range docs {
		unhandled := 0
		var shapes map[[2]string][2]string
		var schemas map[string][]string
		for _, op := range d.ops {
			hs := handlersOf(op, d, handlers[handlerName(op)], versions[handlerName(op)])
			if len(hs) == 0 {
				unhandled++
				continue
			}
			for _, h := range hs {
				if isMapping(withInherited(h.Symbol).Annotations) {
					continue // the code says where it is served
				}
				prefixes, mapped, ok := x.apiPrefixes(h, hs, d.base)
				if v := versionIn(joinPath(d.base, op.path)); ok && !mapped && v != "" && h.class.version != "" && v != h.class.version {
					res.Gaps = append(res.Gaps, Gap{h.File, h.Line, h.Qualified + " is for version " + h.class.version + " of an operation whose document is served as version " + v})
					continue
				}
				if !ok {
					res.Gaps = append(res.Gaps, Gap{h.File, h.Line, "the path of " + h.class.sym.Qualified + " is not a literal or a constant of this file"})
					continue
				}
				// The document says what the operation takes and gives; the
				// handler's own types are generated from it.
				if shapes == nil {
					shapes, schemas = specShapes(read(d.file))
				}
				for _, prefix := range prefixes {
					full := joinPath(prefix, op.path)
					e := Endpoint{Role: Serves, Method: op.method, Path: full, Key: Key(op.method, full),
						Framework: "openapi", File: d.file, Line: op.line, From: h.Qualified, Symbol: h.Key, home: h.File}
					if io := shapes[[2]string{op.method, op.path}]; io[0] != "" || io[1] != "" {
						e.Shape = &Shape{Request: io[0], Response: io[1]}
						e.Shape.Types = collectTypes(io[:], func(name string) ([]string, bool) {
							f, ok := schemas[name]
							return append([]string{}, f...), ok && name != "array" && name != "of"
						})
					}
					res.Endpoints = append(res.Endpoints, e)
				}
			}
		}
		if unhandled > 0 {
			res.Gaps = append(res.Gaps, Gap{d.file, 1, fmt.Sprintf("%d of %d operation(s) have no single handler in this repository: an API it calls, or handlers that are generated or named differently", unhandled, len(d.ops))})
		}
	}
	placeServices(&res, read)
	res.sort()
	return res
}

// handlersOf picks, among the methods named as an operation, those that
// handle it. One is it. Several are all it when they implement the same
// generated interface: the controllers of two versions of an API, or a
// controller and the delegate it hands on to. Methods of unrelated classes
// that share a name are not told apart, unless one's interface is named
// after the operation's tag or path.
func handlersOf(op operation, d specDoc, all []apiHandler, versions map[string]bool) []apiHandler {
	if len(all) > 1 {
		apis := map[string]bool{}
		var implementing []apiHandler
		for _, h := range all {
			if h.class.api != "" {
				apis[lettersOf(h.class.api)] = true
				implementing = append(implementing, h)
			}
		}
		if len(apis) > 1 {
			named := map[string]bool{}
			for _, t := range op.tags {
				named[lettersOf(t)] = true
			}
			if len(op.tags) == 0 {
				first, _, _ := strings.Cut(strings.TrimPrefix(op.path, "/"), "/")
				named[lettersOf(first)] = true
			}
			var of []apiHandler
			for _, h := range implementing {
				if named[lettersOf(h.class.api)] {
					of = append(of, h)
				}
			}
			implementing = of
		}
		if len(implementing) == 0 {
			return nil
		}
		all = implementing
	}
	// Several documents declare the operation, one for each version: a
	// handler that says its version belongs to that one's, and one that
	// does not say, to those nobody else says he is for.
	version := d.version
	if version == "" {
		version = versionIn(op.path)
	}
	if len(versions) < 2 || version == "" {
		return all
	}
	var exact, silent []apiHandler
	for _, h := range all {
		switch {
		case h.class.version == version:
			exact = append(exact, h)
		case !versions[h.class.version] || h.class.version == "":
			silent = append(silent, h)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return silent
}

// apiPrefixes are the paths a handler's operations are served under: what
// its class is mapped at, else what the controller that hands on to it is,
// else what the document's server says. mapped is whether the code said it.
func (x *javaFiles) apiPrefixes(h apiHandler, group []apiHandler, base string) (prefixes []string, mapped, ok bool) {
	order := []apiHandler{h}
	for _, g := range group {
		if g.class != h.class && g.class.version == h.class.version {
			order = append(order, g)
		}
	}
	for _, g := range order {
		m, found := x.springMapping(g.File, withInherited(g.class.sym).Annotations)
		if !found {
			continue
		}
		if !m.ok {
			return nil, true, false
		}
		if len(m.paths) > 1 || m.paths[0] != "" {
			return m.paths, true, true
		}
	}
	return []string{base}, false, true
}

// OfFile keeps the routes whose handler is in one file.
func (r *Result) OfFile(file string) {
	keep := r.Endpoints[:0]
	for _, e := range r.Endpoints {
		if e.home == file || e.home == "" && e.File == file {
			keep = append(keep, e)
		}
	}
	r.Endpoints = keep
}

// MayHandleAPI reports whether syms hold a class that can handle an
// operation of an OpenAPI document.
func MayHandleAPI(syms []Symbol, read func(string) []string) bool {
	return len(handlerClasses(syms, read)) > 0
}

// Merge adds the routes of other that r does not already have for the
// same handler: an annotation in the code says more than a document.
func (r *Result) Merge(other Result) {
	have := map[string]bool{}
	for _, e := range r.Endpoints {
		have[e.Role+"\x00"+e.Key+"\x00"+e.From] = true
	}
	for _, e := range other.Endpoints {
		if !have[e.Role+"\x00"+e.Key+"\x00"+e.From] {
			r.Endpoints = append(r.Endpoints, e)
		}
	}
	r.Gaps = append(r.Gaps, other.Gaps...)
	r.Forwards = append(r.Forwards, other.Forwards...)
	names := map[string]bool{}
	for _, s := range r.Services {
		names[s.Name+"\x00"+s.Dir] = true
	}
	for _, s := range other.Services {
		if !names[s.Name+"\x00"+s.Dir] {
			r.Services = append(r.Services, s)
		}
	}
	r.sort()
	sort.Slice(r.Services, func(i, j int) bool {
		if r.Services[i].Name != r.Services[j].Name {
			return r.Services[i].Name < r.Services[j].Name
		}
		return r.Services[i].Dir < r.Services[j].Dir
	})
}
