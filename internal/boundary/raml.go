package boundary

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
)

// A service whose API is written in RAML implements interfaces generated
// from it at build time (raml-for-jax-rs), so its source has no mapping
// annotation either. The generator's names tie the two: the interface is
// named after a top-level resource (/loan-storage: LoanStorage), and a
// method after the HTTP method, the fixed parts of the path and its
// parameters (GET /loan-storage/loans/{loanId}:
// getLoanStorageLoansByLoanId). An operation is recorded as served only
// when a class of the repository implements it.

// RAMLFiles lists the RAML files of a checkout.
func RAMLFiles(tree *Checkout) []string { return tree.Files(".raml") }

// ramlOp is one method of one resource.
type ramlOp struct {
	operation
	top string // the top-level resource it is under
	// maybe: the resource takes a resource type that is not in the checkout
	// and may add this method. The document does not say it; a handler does.
	maybe             bool
	request, response string
}

var ramlMethods = []string{"get", "post", "put", "delete", "patch", "head", "options"}

// ramlLevel is a key above the line being read.
type ramlLevel struct {
	indent   int
	key      string
	resource *ramlResource
	op       int // index of the operation this key is the method of, else -1
}

type ramlResource struct {
	path, top string
	line      int
	typed     bool
	typeName  string // the resource type, "" when it is not plain
	has       map[string]bool
}

// ramlResourceType is a resource type: the methods it gives a resource, the type
// it builds on, or the file it is in.
type ramlResourceType struct {
	methods       []string
	base, include string
}

// methodsOf gives the methods a resource type adds. ok is false when it,
// or one it builds on, is not in the checkout.
func methodsOf(name string, types map[string]*ramlResourceType, include func(file string) *ramlResourceType) (methods []string, ok bool) {
	for depth := 0; depth < 10; depth++ {
		t := types[name]
		if t != nil && t.include != "" {
			t = include(t.include)
		}
		if t == nil {
			return methods, false
		}
		methods = append(methods, t.methods...)
		if t.base == "" {
			return methods, true
		}
		name = t.base
	}
	return methods, false
}

// typeNamed reads the name of a resource type: "collection",
// "{ collection: { ... } }". A name with a parameter in it is not plain.
func typeNamed(value string) string {
	v := strings.Trim(value, "{ ")
	v, _, _ = strings.Cut(v, ":")
	v = strings.Trim(strings.TrimSpace(v), `"'`)
	if strings.ContainsAny(v, "<>{}[]!| ") {
		return ""
	}
	return v
}

// readResourceType reads a file that holds one resource type.
func readResourceType(lines []string) *ramlResourceType {
	if len(lines) == 0 {
		return nil
	}
	t := &ramlResourceType{}
	inType := false
	for _, raw := range lines {
		line := strings.TrimRight(raw, " \t\r")
		trimmed := strings.TrimLeft(line, " ")
		key, value, ok := yamlKey(trimmed)
		if !ok {
			continue
		}
		if len(trimmed) < len(line) {
			if inType && t.base == "" {
				t.base = typeNamed(key)
			}
			inType = false
			continue
		}
		t.add(key, value)
		inType = key == "type" && value == ""
	}
	return t
}

func (t *ramlResourceType) add(key, value string) {
	// "get?" is for a resource that has the method itself.
	if openAPIMethods[key] {
		t.methods = append(t.methods, key)
	} else if key == "type" && value != "" {
		if t.base = typeNamed(value); t.base == "" {
			t.base = "?" // not plain: cannot be found
		}
	}
}

// readRAML reads the operations of a RAML API document and what its types
// are: name -> the file included. ok is false for another file, such as a
// fragment (#%RAML 1.0 Trait).
func readRAML(lines []string, include func(file string) []string) (ops []ramlOp, types map[string]string, ok bool) {
	if len(lines) == 0 {
		return nil, nil, false
	}
	switch strings.TrimSpace(strings.TrimPrefix(lines[0], "\ufeff")) {
	case "#%RAML 1.0", "#%RAML 0.8":
	default:
		return nil, nil, false
	}
	types = map[string]string{}
	var stack []ramlLevel
	var resources []*ramlResource
	kinds := map[string]*ramlResourceType{}
	block := -1 // the indent of a key whose value is a block of text
	for i, raw := range lines {
		line := strings.TrimRight(raw, " \t\r")
		trimmed := strings.TrimLeft(line, " ")
		if trimmed == "" {
			continue
		}
		indent := len(line) - len(trimmed)
		if block >= 0 {
			if indent > block {
				continue
			}
			block = -1
		}
		if rest, item := strings.CutPrefix(trimmed, "- "); item && len(stack) > 0 {
			// RAML 0.8 lists its types: "- collection: !include x.raml".
			switch stack[0].key {
			case "resourceTypes", "types", "schemas":
				trimmed = strings.TrimLeft(rest, " ")
				indent = len(line) - len(trimmed)
			}
		}
		key, value, isKey := yamlKey(trimmed)
		if !isKey || strings.HasPrefix(trimmed, "- ") {
			continue
		}
		if strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">") {
			block = indent
		}
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		l := ramlLevel{indent: indent, key: key, op: -1}
		var up *ramlLevel
		if len(stack) > 0 {
			up = &stack[len(stack)-1]
		}
		switch {
		case strings.HasPrefix(key, "/") && (up == nil || up.resource != nil):
			r := &ramlResource{path: key, top: key, line: i + 1, has: map[string]bool{}}
			if up != nil {
				r.path, r.top = strings.TrimSuffix(up.resource.path, "/")+key, up.resource.top
			}
			l.resource = r
			resources = append(resources, r)
		case up == nil:
		case up.resource != nil && openAPIMethods[key]:
			l.op = len(ops)
			up.resource.has[key] = true
			ops = append(ops, ramlOp{operation: operation{method: strings.ToUpper(key), path: up.resource.path, line: i + 1}, top: up.resource.top})
		case up.resource != nil && key == "type":
			up.resource.typed, up.resource.typeName = true, typeNamed(value)
		case up.key == "type" && len(stack) > 1 && stack[len(stack)-2].resource != nil:
			if r := stack[len(stack)-2].resource; r.typeName == "" {
				r.typeName = typeNamed(key)
			}
		case len(stack) == 1 && up.key == "resourceTypes":
			file, _ := strings.CutPrefix(value, "!include ")
			kinds[key] = &ramlResourceType{include: strings.TrimSpace(file)}
		case len(stack) == 2 && stack[0].key == "resourceTypes" && kinds[up.key] != nil:
			kinds[up.key].add(key, value)
		case len(stack) == 3 && stack[0].key == "resourceTypes" && up.key == "type" && kinds[stack[1].key] != nil:
			if k := kinds[stack[1].key]; k.base == "" {
				k.base = typeNamed(key)
			}
		case len(stack) == 1 && (up.key == "types" || up.key == "schemas"):
			if file, included := strings.CutPrefix(value, "!include "); included {
				types[key] = strings.TrimSpace(file)
			}
		case (key == "type" || key == "schema") && value != "":
			ramlBody(ops, stack, value)
		}
		stack = append(stack, l)
	}
	for _, r := range resources {
		if !r.typed {
			continue
		}
		methods, known := methodsOf(r.typeName, kinds, func(file string) *ramlResourceType { return readResourceType(include(file)) })
		add := func(m string, maybe bool) {
			if !r.has[m] {
				r.has[m] = true
				ops = append(ops, ramlOp{operation: operation{method: strings.ToUpper(m), path: r.path, line: r.line}, top: r.top, maybe: maybe})
			}
		}
		for _, m := range methods {
			add(m, false)
		}
		if !known {
			for _, m := range ramlMethods {
				add(m, true)
			}
		}
	}
	return ops, types, true
}

// ramlBody records the type of an operation's body when stack leads to it:
// [method] body [media type], or [method] responses 2xx body [media type].
func ramlBody(ops []ramlOp, stack []ramlLevel, value string) {
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i].op < 0 {
			continue
		}
		op := &ops[stack[i].op]
		into := &op.request
		at := stack[i+1:]
		if len(at) >= 2 && at[0].key == "responses" && strings.HasPrefix(at[1].key, "2") {
			at, into = at[2:], &op.response
		}
		plain := len(at) == 1 || len(at) == 2 && strings.Contains(at[1].key, "/")
		if plain && at[0].key == "body" && *into == "" && !strings.ContainsAny(value, "!{<|") {
			*into = strings.TrimSpace(value)
		}
		return
	}
}

// ramlHandler is the name the generator gives an operation's method.
func ramlHandler(op operation) string {
	var fixed, params []string
	for _, part := range strings.Split(op.path, "/") {
		for part != "" {
			open := strings.IndexByte(part, '{')
			end := strings.IndexByte(part, '}')
			if open < 0 || end < open {
				fixed = append(fixed, part)
				break
			}
			fixed = append(fixed, part[:open])
			params = append(params, part[open+1:end])
			part = part[end+1:]
		}
	}
	name := op.method + strings.Join(fixed, "")
	if len(params) > 0 {
		name += "By" + strings.Join(params, "And")
	}
	return lettersOf(name)
}

// implemented lists the interfaces a class names in its declaration.
func implemented(s *Symbol, lines []string) []string {
	var decl strings.Builder
	for n := s.Line; n >= 1 && n <= len(lines) && n <= s.End && n < s.Line+40; n++ {
		l := strings.TrimSpace(lines[n-1])
		if strings.HasPrefix(l, "@") || strings.HasPrefix(l, "//") || strings.HasPrefix(l, "*") || strings.HasPrefix(l, "/*") {
			continue
		}
		head, _, open := strings.Cut(l, "{")
		decl.WriteString(" " + head)
		if open {
			break
		}
	}
	_, list, ok := strings.Cut(decl.String(), " implements ")
	if !ok {
		return nil
	}
	var out []string
	for _, t := range splitTypes(list, ',') {
		t, _, _ = strings.Cut(strings.TrimSpace(t), "<")
		if t = strings.TrimSpace(t[strings.LastIndexByte(t, '.')+1:]); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// isPublic reports whether a Java method is declared public and not
// static, as one that implements an interface has to be.
func isPublic(s *Symbol, lines []string) bool {
	text := ""
	for n := s.Line; n >= 1 && n <= len(lines) && n <= s.End && n < s.Line+40; n++ {
		text += lines[n-1] + " "
		for at := 0; ; at += len(s.Name) {
			next := strings.Index(text[at:], s.Name)
			if next < 0 {
				break
			}
			at += next
			if !strings.HasPrefix(strings.TrimLeft(text[at+len(s.Name):], " "), "(") {
				continue
			}
			// Between the member in front of it and its name.
			head := text[:at]
			head = head[strings.LastIndexAny(head, ";{}")+1:]
			words := strings.FieldsFunc(head, func(r rune) bool { return r == ' ' || r == '\t' || r == '(' || r == ')' })
			return slices.Contains(words, "public") && !slices.Contains(words, "static")
		}
	}
	return false
}

// RAML finds the routes the repository's RAML documents declare and the
// Java classes among syms implement. files lists the documents
// (RAMLFiles); it is called only when syms hold a possible handler. text
// reads a file whose text may be shown: the fields of a type come from it
// alone, because the schema of a type is a file of its own.
func RAML(files func() []string, syms []Symbol, read, text func(file string) []string) Result {
	var res Result
	methods := map[[2]string][]*Symbol{} // file, class -> methods named as a generator does
	for i := range syms {
		s := &syms[i]
		if s.Kind != "method" || !strings.HasSuffix(s.File, ".java") || isTestFile(s.File) {
			continue
		}
		for _, m := range ramlMethods {
			if rest, ok := strings.CutPrefix(s.Name, m); ok && rest != "" && rest[0] >= 'A' && rest[0] <= 'Z' {
				methods[[2]string{s.File, s.Parent}] = append(methods[[2]string{s.File, s.Parent}], s)
			}
		}
	}
	if len(methods) == 0 {
		return res
	}
	type doc struct {
		file  string
		ops   []ramlOp
		types map[string]string
	}
	var docs []doc
	for _, file := range files() {
		include := func(name string) []string {
			if at, ok := included(file, name); ok {
				return read(at)
			}
			return nil
		}
		if ops, types, ok := readRAML(read(file), include); ok && len(ops) > 0 {
			docs = append(docs, doc{file, ops, types})
		}
	}
	if len(docs) == 0 {
		return res
	}
	handlers := map[[2]string][]*Symbol{} // interface, method -> handlers
	for i := range syms {
		s := &syms[i]
		ms := methods[[2]string{s.File, s.Qualified}]
		if s.Kind != "class" || len(ms) == 0 {
			continue
		}
		for _, face := range implemented(s, read(s.File)) {
			for _, m := range ms {
				if !isPublic(m, read(m.File)) {
					continue
				}
				k := [2]string{lettersOf(face), lettersOf(m.Name)}
				// An overload is a helper of the handler: one route, once.
				if of := handlers[k]; len(of) > 0 && of[len(of)-1].File == m.File && of[len(of)-1].Qualified == m.Qualified {
					continue
				}
				handlers[k] = append(handlers[k], m)
			}
		}
	}
	// Two modules may each have a document with the same resource; a handler
	// implements the one of its own module.
	inModule := map[[3]string]bool{} // module, method, path
	for _, d := range docs {
		for _, op := range d.ops {
			for dir := path.Dir(d.file); ; dir = path.Dir(dir) {
				if dir == "." || dir == "/" {
					break
				}
				inModule[[3]string{dir, op.method, op.path}] = true
			}
		}
	}
	for _, d := range docs {
		declared, unhandled, guessed := 0, 0, 0
		for _, op := range d.ops {
			var hs []*Symbol
			for _, h := range handlers[[2]string{lettersOf(op.top), ramlHandler(op.operation)}] {
				if m, ok := moduleOf(h.File); !ok || m == "" || strings.HasPrefix(d.file, m+"/") || !inModule[[3]string{m, op.method, op.path}] {
					hs = append(hs, h)
				}
			}
			if op.maybe {
				guessed += len(hs)
			}
			if !op.maybe {
				declared++
				if len(hs) == 0 {
					unhandled++
				}
			}
			for _, h := range hs {
				if isMapping(withInherited(h).Annotations) {
					continue // the code says where it is served
				}
				e := Endpoint{Role: Serves, Method: op.method, Path: op.path, Key: Key(op.method, op.path),
					Framework: "raml", File: d.file, Line: op.line, From: h.Qualified, Symbol: h.Key, home: h.File}
				if op.request != "" || op.response != "" {
					e.Shape = &Shape{Request: op.request, Response: op.response}
					e.Shape.Types = collectTypes([]string{op.request, op.response}, func(name string) ([]string, bool) {
						return ramlType(d.file, d.types[name], text) // a schema is a file of its own
					})
				}
				res.Endpoints = append(res.Endpoints, e)
			}
		}
		if guessed > 0 {
			res.Gaps = append(res.Gaps, Gap{d.file, 1, fmt.Sprintf("%d route(s) are known from their handlers only: the resource type that declares them is not in this checkout", guessed)})
		}
		if unhandled > 0 {
			res.Gaps = append(res.Gaps, Gap{d.file, 1, fmt.Sprintf("%d of %d operation(s) have no handler in this repository that implements the generated interface: an API it calls, or handlers that are registered in code", unhandled, declared)})
		}
	}
	placeServices(&res, read)
	res.sort()
	return res
}

// included is the file an !include of doc names, when it is in the
// repository.
func included(doc, name string) (string, bool) {
	file := path.Join(path.Dir(doc), name)
	return file, name != "" && !path.IsAbs(name) && file != ".." && !strings.HasPrefix(file, "../") && !strings.Contains(name, "://")
}

// ramlType reads the fields of a type a document includes as a JSON
// schema, by name. A file outside the checkout, or one that is not there
// (a submodule), says nothing.
func ramlType(doc, include string, read func(string) []string) ([]string, bool) {
	file, ok := included(doc, include)
	if !ok {
		return nil, false
	}
	type schema struct {
		Type       any             `json:"type"`
		Format     string          `json:"format"`
		Ref        string          `json:"$ref"`
		Items      json.RawMessage `json:"items"`
		Properties map[string]json.RawMessage
	}
	var s schema
	if json.Unmarshal([]byte(strings.Join(read(file), "\n")), &s) != nil || len(s.Properties) == 0 {
		return nil, false
	}
	nameOf := func(f schema) string {
		if f.Ref != "" {
			base := path.Base(f.Ref)
			return strings.TrimSuffix(strings.TrimSuffix(base, ".json"), ".schema")
		}
		t, _ := f.Type.(string)
		if t != "" && f.Format != "" {
			t += "(" + f.Format + ")"
		}
		if t == "" {
			t = "object"
		}
		return t
	}
	out := make([]string, 0, len(s.Properties))
	for name, raw := range s.Properties {
		var f, item schema
		_ = json.Unmarshal(raw, &f)
		typ := nameOf(f)
		if typ == "array" && json.Unmarshal(f.Items, &item) == nil {
			typ = "array of " + nameOf(item)
		}
		out = append(out, name+": "+typ)
	}
	sort.Strings(out)
	return out, true
}
