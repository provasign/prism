package boundary

import (
	"encoding/json"
	"path"
	"regexp"
	"sort"
	"strings"
)

// A caller in another repository has no checkout of the service it calls.
// What it needs of a route is what the route takes and gives: the type of
// the body in each direction, and the fields of those types. This file
// reads that, from the handler's signature and the classes it names, from
// the messages of a .proto, or from the schemas of an OpenAPI document.
// Names and fields only: never a body.

// Shape is what a served route or method takes and gives.
type Shape struct {
	Request  string // the type of the body it takes, as written: "OrderRequest"
	Response string // the type it gives: "List<Order>"
	Types    []Type // those types and the ones their fields name, when declared in the repository
}

// Type is a data type of a contract, with its fields as written.
type Type struct {
	Name   string
	Fields []string // "String customerId", "repeated CartItem items", "id: integer(int64)"
	// How many more fields it has, and on the last type of a shape how many
	// more types belong to that.
	MoreFields, MoreTypes int
}

const (
	maxShapeTypes = 6
	maxTypeFields = 40
	maxFieldLen   = 120
)

var word = regexp.MustCompile(`[A-Za-z_$][\w$]*`)

// Carries reports whether the route takes or gives the named type, alone
// or inside another (List<Order>).
func (s *Shape) Carries(name string) (takes, gives bool) {
	if s == nil || name == "" {
		return false, false
	}
	in := func(expr string) bool {
		for _, w := range word.FindAllString(expr, -1) {
			if w == name {
				return true
			}
		}
		return false
	}
	return in(s.Request), in(s.Response)
}

// collectTypes lists the named types and, one level down, the types their
// fields name, each with the fields fieldsOf knows.
func collectTypes(roots []string, fieldsOf func(name string) ([]string, bool)) []Type {
	var out []Type
	more := 0
	seen := map[string]bool{}
	add := func(expr string) {
		for _, name := range word.FindAllString(expr, -1) {
			if seen[name] {
				continue
			}
			fields, ok := fieldsOf(name)
			if !ok {
				continue
			}
			seen[name] = true
			if len(out) == maxShapeTypes {
				more++
				continue
			}
			left := 0
			if n := len(fields) - maxTypeFields; n > 0 {
				fields, left = fields[:maxTypeFields], n
			}
			for i, f := range fields {
				if len(f) > maxFieldLen {
					fields[i] = f[:maxFieldLen]
				}
			}
			out = append(out, Type{Name: name, Fields: fields, MoreFields: left})
		}
	}
	for _, r := range roots {
		add(r)
	}
	for _, t := range out[:len(out):len(out)] {
		for _, f := range t.Fields {
			add(fieldType(f))
		}
	}
	if len(out) > 0 {
		out[len(out)-1].MoreTypes = more
	}
	return out
}

// fieldType is the type of a field as written, without its name: a field
// called Buyer is not the class Buyer. "name: type" in TypeScript and in a
// schema, "type name" elsewhere.
func fieldType(f string) string {
	if _, typ, ok := strings.Cut(f, ": "); ok {
		return typ
	}
	if i := strings.LastIndexByte(f, ' '); i >= 0 {
		return f[:i]
	}
	return ""
}

// --- from a handler's signature ---

// Shapes fills in what each served HTTP route takes and gives, from the
// signature of its handler: the parameter the framework binds the body to,
// and the return type. syms are the symbols the types may be declared
// among; a type that is not among them keeps its name and has no fields.
func Shapes(res *Result, syms []Symbol, read func(file string) []string) {
	var x *shaper
	for i := range res.Endpoints {
		e := &res.Endpoints[i]
		if e.Role != Serves || e.Shape != nil || !strings.HasPrefix(e.Key, "http:") || e.From == "" {
			continue
		}
		if x == nil {
			x = newShaper(syms, read)
		}
		h := x.handler(e)
		if h == nil {
			continue
		}
		if s := x.shape(e, h); s != nil {
			e.Shape = s
		}
	}
}

type shaper struct {
	read   func(string) []string
	byKey  map[string]*Symbol
	byName map[string]*Symbol   // file + "\x00" + qualified name
	types  map[string][]*Symbol // simple name -> declarations
	fields map[*Symbol][]string
}

func newShaper(syms []Symbol, read func(string) []string) *shaper {
	x := &shaper{read: read, byKey: map[string]*Symbol{}, byName: map[string]*Symbol{}, types: map[string][]*Symbol{},
		fields: map[*Symbol][]string{}}
	for i := range syms {
		s := &syms[i]
		switch s.Kind {
		case "method", "function":
			if s.Key != "" {
				x.byKey[s.Key] = s
			}
			if _, dup := x.byName[s.File+"\x00"+s.Qualified]; !dup {
				x.byName[s.File+"\x00"+s.Qualified] = s
			}
		case "class", "record", "struct", "interface":
			x.types[s.Name] = append(x.types[s.Name], s)
		}
	}
	return x
}

func (x *shaper) handler(e *Endpoint) *Symbol {
	if e.Symbol != "" {
		if h := x.byKey[e.Symbol]; h != nil {
			return h
		}
	}
	return x.byName[e.File+"\x00"+e.From]
}

var (
	bodyVerbs    = map[string]bool{"POST": true, "PUT": true, "PATCH": true}
	sigModifiers = map[string]bool{"public": true, "private": true, "protected": true, "internal": true, "static": true, "final": true,
		"abstract": true, "virtual": true, "override": true, "async": true, "sealed": true, "default": true, "synchronized": true,
		"new": true, "extern": true, "unsafe": true, "partial": true, "export": true, "function": true}
	paramModifiers = map[string]bool{"final": true, "this": true, "in": true, "ref": true, "out": true, "params": true,
		"public": true, "private": true, "protected": true, "readonly": true}
	// Wrappers a framework puts around what a handler gives.
	wrappers = map[string]bool{"ResponseEntity": true, "HttpEntity": true, "Mono": true, "Flux": true, "CompletableFuture": true,
		"CompletionStage": true, "Future": true, "Callable": true, "DeferredResult": true, "Optional": true, "Uni": true, "Multi": true,
		"Task": true, "ValueTask": true, "ActionResult": true, "Ok": true, "Created": true, "CreatedAtRoute": true, "Accepted": true,
		"AcceptedAtRoute": true, "JsonHttpResult": true, "Promise": true, "Observable": true}
	// What a handler returns when the type says nothing of the body.
	noBody = map[string]bool{"": true, "void": true, "Void": true, "?": true, "Task": true, "ValueTask": true, "IActionResult": true,
		"ActionResult": true, "IResult": true, "Response": true, "ResponseEntity": true, "HttpResponseMessage": true, "Object": true,
		"object": true, "any": true, "unknown": true, "never": true, "Promise": true, "Observable": true, "Mono": true, "Flux": true,
		"IHttpActionResult": true, "Results": true, "Unit": true, "Ok": true, "Created": true, "Accepted": true, "NoContent": true,
		"NotFound": true, "BadRequest": true, "EmptyResult": true, "StatusCodeResult": true, "RedirectHttpResult": true}
	csPlain = regexp.MustCompile(`^(?:string|int|long|short|byte|bool|decimal|double|float|char|object|Guid|DateTime|DateTimeOffset|TimeSpan|Uri|` +
		`CancellationToken|HttpContext|HttpRequest|HttpResponse|ClaimsPrincipal|IFormFile|IFormFileCollection|Stream|PipeReader|I[A-Z]\w*)\b`)
	// What a C# type that is injected, not sent, is usually named.
	csService = regexp.MustCompile(`(?:Context|Services?|Repository|Client|Manager|Factory|Provider|Handler|Mediator|Logger|Options|Settings|` +
		`Accessor|Queries|Store|Bus|Publisher|Sender|Dispatcher|Cache|Validator|Generator|Hub)$`)
)

// shape reads a handler's signature. A route declared inside a function
// (a handler written in place) has the function as its place, not as its
// handler: nothing is read from that function's signature.
func (x *shaper) shape(e *Endpoint, h *Symbol) *Shape {
	lang := strings.TrimPrefix(path.Ext(h.File), ".")
	switch lang {
	case "java", "cs", "ts", "tsx":
	default:
		return nil
	}
	sig, ok := readSignature(x.read(h.File), h.Line, h.Name)
	if !ok || (h.File == e.File && e.Line > sig.open) {
		return nil
	}
	s := &Shape{}
	var unmarked []string
	for _, p := range sig.params {
		marks, rest := leadMarks(p)
		typ := paramType(rest, lang)
		if typ == "" {
			continue
		}
		switch {
		case lang == "java" && marks["RequestBody"] != nil,
			lang == "cs" && marks["FromBody"] != nil,
			lang != "java" && lang != "cs" && marks["Body"] != nil && *marks["Body"] == "":
			if s.Request == "" {
				s.Request = typ
			}
		case len(marks) == 0:
			unmarked = append(unmarked, typ)
		}
	}
	if s.Request == "" && bodyVerbs[e.Method] {
		switch {
		case lang == "java" && e.Framework == "jax-rs" && len(unmarked) == 1:
			// JAX-RS: the one parameter with no annotation is the entity.
			s.Request = unmarked[0]
		case lang == "cs":
			// ASP.NET binds a complex type to the body. A service or a
			// database context is injected the same way, and only the
			// application's start-up code says which is which: a type of
			// the repository is taken for data unless it is named as a
			// service is.
			for _, typ := range unmarked {
				if !csPlain.MatchString(typ) && !csService.MatchString(typ) && x.declared(typ, h.File) != nil {
					s.Request = typ
					break
				}
			}
		}
	}
	s.Response = unwrap(sig.ret)
	if s.Request == "" && s.Response == "" {
		return nil
	}
	s.Types = collectTypes([]string{s.Request, s.Response}, func(name string) ([]string, bool) {
		t := x.declared(name, h.File)
		if t == nil {
			return nil, false
		}
		f, done := x.fields[t]
		if !done {
			f = typeFields(x.read(t.File), t)
			x.fields[t] = f
		}
		return append([]string{}, f...), len(f) > 0
	})
	return s
}

// declared is the declaration of a named type in the repository: a class,
// a record, a struct, a TypeScript interface. Of several declarations
// with one name, the one nearest the handler's file: two projects of one
// repository often declare a type of the same name each.
func (x *shaper) declared(expr, near string) *Symbol {
	name := strings.TrimSuffix(strings.TrimSpace(expr), "?")
	if !word.MatchString(name) || word.FindString(name) != name {
		return nil
	}
	var best *Symbol
	bestShared := -1
	for _, t := range x.types[name] {
		ext := path.Ext(t.File)
		if ext != path.Ext(near) && !(strings.HasPrefix(ext, ".ts") && strings.HasPrefix(path.Ext(near), ".ts")) {
			continue
		}
		if t.Kind == "interface" && !strings.HasPrefix(ext, ".ts") {
			continue
		}
		shared := 0
		for shared < len(t.File) && shared < len(near) && t.File[shared] == near[shared] {
			shared++
		}
		if shared > bestShared {
			best, bestShared = t, shared
		}
	}
	return best
}

type signature struct {
	ret    string
	params []string
	open   int // the line the declaration ends on, 1-based
}

// readSignature reads the declaration of a method that starts at a line:
// its annotations, what it returns, its parameters.
func readSignature(lines []string, line int, name string) (signature, bool) {
	text := ""
	for i := line - 1; i >= 0 && i < len(lines) && i < line+24; i++ {
		l := lines[i]
		if c := strings.Index(l, " //"); c >= 0 {
			l = l[:c]
		}
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "//") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "/*") {
			continue
		}
		text += " " + strings.TrimSpace(l)
		decl, ok := stripMarks(text)
		if !ok {
			continue
		}
		open := strings.IndexByte(decl, '(')
		if open < 0 {
			if strings.ContainsAny(decl, "{;=") {
				return signature{}, false // not a method
			}
			continue
		}
		end := matching(decl, open)
		if end < 0 {
			continue
		}
		head, tail := strings.TrimSpace(decl[:open]), strings.TrimSpace(decl[end+1:])
		words := strings.Fields(head)
		if len(words) == 0 || (name != "" && !strings.HasSuffix(words[len(words)-1], name)) {
			return signature{}, false
		}
		sig := signature{open: i + 1}
		for _, p := range splitTypes(decl[open+1:end], ',') {
			if p = strings.TrimSpace(p); p != "" {
				sig.params = append(sig.params, p)
			}
		}
		if rest, ok := strings.CutPrefix(tail, ":"); ok {
			// TypeScript: what it gives follows the parameters.
			if cut := strings.IndexAny(rest, "{="); cut >= 0 {
				rest = rest[:cut]
			}
			sig.ret = strings.TrimSpace(rest)
		} else {
			words = words[:len(words)-1]
			// An annotation may stand between the modifiers and the type
			// (`public @ResponseBody Order create(`): it is not the type.
			for len(words) > 0 && (sigModifiers[words[0]] || strings.HasPrefix(words[0], "@")) {
				words = words[1:]
			}
			ret := strings.Join(words, " ")
			if strings.HasPrefix(ret, "<") { // a Java method's own type parameters
				if close := matchingAngle(ret, 0); close > 0 {
					ret = strings.TrimSpace(ret[close+1:])
				}
			}
			sig.ret = ret
		}
		return sig, true
	}
	return signature{}, false
}

// stripMarks drops the annotations, attributes or decorators a declaration
// starts with. ok is false while one of them is still open.
func stripMarks(s string) (rest string, ok bool) {
	for {
		s = strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(s, "@"):
			m := regexp.MustCompile(`^@[\w.]+\s*`).FindString(s)
			s = s[len(m):]
			if strings.HasPrefix(s, "(") {
				end := matching(s, 0)
				if end < 0 {
					return "", false
				}
				s = s[end+1:]
			}
		case strings.HasPrefix(s, "["):
			depth, end := 0, -1
			for i := 0; i < len(s) && end < 0; i++ {
				switch s[i] {
				case '"':
					if j := strings.IndexByte(s[i+1:], '"'); j >= 0 {
						i += j + 1
					}
				case '[':
					depth++
				case ']':
					if depth--; depth == 0 {
						end = i
					}
				}
			}
			if end < 0 {
				return "", false
			}
			s = s[end+1:]
		default:
			return s, true
		}
	}
}

// leadMarks splits a parameter into the annotations, attributes or
// decorators before it, by name with their arguments, and the rest.
func leadMarks(p string) (marks map[string]*string, rest string) {
	marks = map[string]*string{}
	for {
		p = strings.TrimSpace(p)
		switch {
		case strings.HasPrefix(p, "@"):
			name := regexp.MustCompile(`^@[\w.]+`).FindString(p)
			p = strings.TrimSpace(p[len(name):])
			args := ""
			if strings.HasPrefix(p, "(") {
				end := matching(p, 0)
				if end < 0 {
					return marks, ""
				}
				args, p = strings.TrimSpace(p[1:end]), p[end+1:]
			}
			marks[lastSegment(name[1:])] = &args
		case strings.HasPrefix(p, "["):
			end := strings.IndexByte(p, ']')
			if end < 0 {
				return marks, ""
			}
			for _, a := range splitTypes(p[1:end], ',') {
				name := word.FindString(a)
				args := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(a), name))
				marks[name] = &args
			}
			p = p[end+1:]
		default:
			return marks, p
		}
	}
}

// paramType is the type of a parameter written without its annotations.
func paramType(p, lang string) string {
	if i := indexTop(p, '='); i >= 0 {
		p = p[:i]
	}
	p = strings.TrimSpace(p)
	if lang != "java" && lang != "cs" {
		_, typ, ok := strings.Cut(p, ":")
		if !ok {
			return ""
		}
		return strings.TrimSpace(typ)
	}
	words := strings.Fields(p)
	for len(words) > 0 && paramModifiers[words[0]] {
		words = words[1:]
	}
	if len(words) < 2 {
		return ""
	}
	return strings.Join(words[:len(words)-1], " ")
}

// unwrap takes the wrappers of a framework off a return type.
func unwrap(t string) string {
	for range 6 {
		t = strings.TrimSpace(t)
		open := strings.IndexByte(t, '<')
		if open < 0 || !strings.HasSuffix(t, ">") {
			break
		}
		outer, inner := lastSegment(strings.TrimSpace(t[:open])), t[open+1:len(t)-1]
		if outer == "Results" {
			// ASP.NET: Results<Ok<Order>, NotFound> gives the first that carries a type.
			t = ""
			for _, alt := range splitTypes(inner, ',') {
				if open := strings.IndexByte(alt, '<'); open > 0 && wrappers[lastSegment(strings.TrimSpace(alt[:open]))] {
					t = alt
					break
				}
			}
			continue
		}
		if !wrappers[outer] {
			break
		}
		t = inner
	}
	t = strings.TrimSpace(t)
	if noBody[t] {
		return ""
	}
	return t
}

// matching is the index of the parenthesis that closes the one at open,
// with string literals skipped.
func matching(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '"', '\'', '`':
			q := s[i]
			for i++; i < len(s) && s[i] != q; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

func matchingAngle(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '<':
			depth++
		case '>':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// splitTypes splits at a separator that is inside no bracket, angle
// brackets included: Map<String, Order> is one parameter type.
func splitTypes(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' || c == '\'' || c == '`':
			for i++; i < len(s) && s[i] != c; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case c == '(' || c == '[' || c == '{' || c == '<':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		case c == '>':
			if i == 0 || s[i-1] != '=' {
				depth--
			}
		case c == sep && depth <= 0:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func indexTop(s string, sep byte) int {
	if parts := splitTypes(s, sep); len(parts) > 1 {
		return len(parts[0])
	}
	return -1
}

// --- the fields of a declared type ---

var (
	recordHeader = regexp.MustCompile(`\brecord\s+(?:class\s+|struct\s+)?\w+\s*(?:<[^>()]*>)?\s*\(`)
	javaField    = regexp.MustCompile(`^((?:(?:private|protected|public|final|transient|volatile)\s+)*)([\w.<>\[\]?,\s]+?)\s+(\w+)\s*(?:=.*)?;$`)
	csField      = regexp.MustCompile(`^public\s+((?:(?:required|virtual|override|new|readonly)\s+)*)([\w.<>\[\]?,\s]+?)\s+(\w+)\s*(?:\{\s*(?:get|init|set)\b.*|;|=.*;)$`)
	tsField      = regexp.MustCompile(`^(?:(?:public|readonly|declare)\s+)*([\w$]+)(\??)\s*:\s*([^=;]+?)\s*(?:=.*)?[;,]?$`)
	notAField    = regexp.MustCompile(`^(?:return|throw|package|import|break|continue|static|const|private|protected|using|namespace|case|goto|yield|await|var|let)\b`)
)

// typeFields reads the fields of a class, record, struct or interface from
// its own lines: the components of a record, then each field or property
// declared directly in its body.
func typeFields(lines []string, t *Symbol) []string {
	if t.Line < 1 || t.Line > len(lines) {
		return nil
	}
	end := min(max(t.End, t.Line), len(lines))
	ext := path.Ext(t.File)
	var out []string
	header := ""
	for i := t.Line - 1; i < end && i < t.Line+11; i++ {
		header += " " + lines[i]
		if strings.ContainsAny(lines[i], "{;") {
			break
		}
	}
	if loc := recordHeader.FindStringIndex(header); loc != nil && (ext == ".java" || ext == ".cs") {
		if close := matching(header, loc[1]-1); close > 0 {
			for _, p := range splitTypes(header[loc[1]:close], ',') {
				_, rest := leadMarks(p)
				if i := indexTop(rest, '='); i >= 0 {
					rest = rest[:i]
				}
				if rest = strings.Join(strings.Fields(rest), " "); rest != "" {
					out = append(out, rest)
				}
			}
		}
	}
	depth := 0
	for i := t.Line - 1; i < end; i++ {
		line := lines[i]
		if c := strings.Index(line, "//"); c >= 0 && (c == 0 || line[c-1] != ':') {
			line = line[:c]
		}
		line = strings.TrimSpace(line)
		if depth == 1 && line != "" {
			if decl, ok := stripMarks(line); ok {
				if f := fieldOf(ext, decl); f != "" {
					out = append(out, f)
				}
			}
		}
		depth += strings.Count(line, "{") - strings.Count(line, "}")
	}
	return out
}

func fieldOf(ext, line string) string {
	switch {
	case ext == ".java":
		if notAField.MatchString(line) && !strings.HasPrefix(line, "private") && !strings.HasPrefix(line, "protected") {
			return ""
		}
		m := javaField.FindStringSubmatch(line)
		if m == nil || strings.Contains(m[1]+m[2], "static") || strings.ContainsAny(m[2], "()") || sigModifiers[strings.TrimSpace(m[2])] {
			return ""
		}
		return strings.Join(strings.Fields(m[2]), " ") + " " + m[3]
	case ext == ".cs":
		m := csField.FindStringSubmatch(line)
		if m == nil || strings.Contains(m[2], "static ") || strings.Contains(m[2], "const ") {
			return ""
		}
		return strings.Join(strings.Fields(m[2]), " ") + " " + m[3]
	case strings.HasPrefix(ext, ".ts"):
		if notAField.MatchString(line) {
			return ""
		}
		m := tsField.FindStringSubmatch(line)
		if m == nil || strings.Contains(m[3], "=>") && strings.Contains(line, "{") {
			return ""
		}
		return m[1] + m[2] + ": " + strings.TrimSpace(m[3])
	}
	return ""
}

// --- from a .proto ---

var (
	protoMessage = regexp.MustCompile(`^message\s+(\w+)$`)
	protoField   = regexp.MustCompile(`^((?:repeated\s+|optional\s+|required\s+)?(?:map\s*<[^>]+>|[\w.]+))\s+(\w+)\s*=\s*\d+`)
)

// protoMessages reads the messages of a .proto with their fields, by
// simple name. A field of a oneof is a field of its message.
func protoMessages(lines []string) map[string][]string {
	var b strings.Builder
	inComment := false
	for _, line := range lines {
		if inComment {
			end := strings.Index(line, "*/")
			if end < 0 {
				continue
			}
			line, inComment = line[end+2:], false
		}
		if c := strings.Index(line, "/*"); c >= 0 {
			if end := strings.Index(line[c:], "*/"); end >= 0 {
				line = line[:c] + line[c+end+2:]
			} else {
				line, inComment = line[:c], true
			}
		}
		if c := strings.Index(line, "//"); c >= 0 {
			line = line[:c]
		}
		b.WriteString(line)
		b.WriteByte(' ')
	}
	text := b.String()
	out := map[string][]string{}
	var stack []string // the message each open block belongs to, "" for none
	start := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '"':
			if j := strings.IndexByte(text[i+1:], '"'); j >= 0 {
				i += j + 1
			}
		case '{':
			head := strings.Join(strings.Fields(text[start:i]), " ")
			owner := ""
			if m := protoMessage.FindStringSubmatch(head); m != nil {
				owner = m[1]
				if _, known := out[owner]; !known {
					out[owner] = []string{}
				}
			} else if strings.HasPrefix(head, "oneof ") && len(stack) > 0 {
				owner = stack[len(stack)-1]
			}
			stack = append(stack, owner)
			start = i + 1
		case '}':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			start = i + 1
		case ';':
			stmt := strings.Join(strings.Fields(text[start:i]), " ")
			start = i + 1
			if len(stack) == 0 || stack[len(stack)-1] == "" {
				continue
			}
			if m := protoField.FindStringSubmatch(stmt); m != nil {
				owner := stack[len(stack)-1]
				out[owner] = append(out[owner], m[1]+" "+m[2])
			}
		}
	}
	return out
}

// protoShape is what an rpc takes and gives, with the messages' fields.
func protoShape(r *rpc, messages map[string][]string) *Shape {
	if r == nil || (r.req == "" && r.resp == "") {
		return nil
	}
	s := &Shape{Request: r.req, Response: r.resp}
	s.Types = collectTypes([]string{r.req, r.resp}, func(name string) ([]string, bool) {
		f, ok := messages[name]
		return append([]string{}, f...), ok && len(f) > 0
	})
	return s
}

// --- from an OpenAPI document ---

// specShapes reads, from an OpenAPI or Swagger document, the schema each
// operation takes and gives (by method and path) and the properties of
// each named schema.
func specShapes(lines []string) (ops map[[2]string][2]string, schemas map[string][]string) {
	ops, schemas = map[[2]string][2]string{}, map[string][]string{}
	props := map[string]map[string]*specProp{}
	var order []string
	visit := func(p []string, value string) {
		n := len(p)
		switch {
		case n >= 5 && p[0] == "paths" && p[n-1] == "$ref" && openAPIMethods[strings.ToLower(p[2])]:
			name := refName(value)
			if name == "" {
				return
			}
			id := [2]string{strings.ToUpper(p[2]), p[1]}
			cur := ops[id]
			switch {
			case (p[3] == "requestBody" || p[3] == "parameters") && cur[0] == "":
				cur[0] = name
			case p[3] == "responses" && strings.HasPrefix(p[4], "2") && cur[1] == "":
				cur[1] = name
				if contains(p, "items") {
					cur[1] = "array of " + name
				}
			}
			ops[id] = cur
		default:
			at := -1
			if n >= 5 && p[0] == "components" && p[1] == "schemas" && p[3] == "properties" {
				at = 2
			} else if n >= 4 && p[0] == "definitions" && p[2] == "properties" {
				at = 1
			}
			if at < 0 {
				return
			}
			schema, prop, rest := p[at], p[at+2], p[at+3:]
			if props[schema] == nil {
				props[schema] = map[string]*specProp{}
				order = append(order, schema)
			}
			f := props[schema][prop]
			if f == nil {
				f = &specProp{at: len(props[schema])}
				props[schema][prop] = f
			}
			switch strings.Join(rest, ".") {
			case "type":
				f.typ = value
			case "format":
				f.format = value
			case "$ref":
				f.typ = refName(value)
			case "items.type", "items.$ref":
				if name := refName(value); name != "" {
					value = name
				}
				f.items = value
			}
		}
	}
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	if strings.HasPrefix(text, "{") {
		var doc any
		if json.Unmarshal([]byte(text), &doc) != nil {
			return ops, schemas
		}
		walkJSON(doc, nil, visit)
	} else {
		walkYAML(lines, visit)
	}
	for _, schema := range order {
		names := make([]string, 0, len(props[schema]))
		for name := range props[schema] {
			names = append(names, name)
		}
		sort.Slice(names, func(i, j int) bool { return props[schema][names[i]].at < props[schema][names[j]].at })
		for _, name := range names {
			f := props[schema][name]
			typ := f.typ
			switch {
			case f.items != "":
				typ = "array of " + f.items
			case f.format != "" && typ != "":
				typ += "(" + f.format + ")"
			}
			if typ == "" {
				typ = "object"
			}
			schemas[schema] = append(schemas[schema], name+": "+typ)
		}
	}
	return ops, schemas
}

type specProp struct {
	typ, format, items string
	at                 int
}

func refName(value string) string {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	for _, prefix := range []string{"#/components/schemas/", "#/definitions/"} {
		if name, ok := strings.CutPrefix(value, prefix); ok {
			return name
		}
	}
	return ""
}

func contains(list []string, x string) bool {
	for _, v := range list {
		if v == x {
			return true
		}
	}
	return false
}

// walkYAML visits each key of a block-style YAML document that has a
// scalar value, with the keys above it.
func walkYAML(lines []string, visit func(path []string, value string)) {
	type level struct {
		indent int
		key    string
	}
	var stack []level
	for _, raw := range lines {
		line := strings.TrimRight(raw, " \t\r")
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)
		// A list item opens a level of its own: "- in: body".
		if rest, item := strings.CutPrefix(trimmed, "- "); item {
			for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
				stack = stack[:len(stack)-1]
			}
			stack = append(stack, level{indent, "-"})
			indent += 2
			trimmed = strings.TrimLeft(rest, " ")
		}
		key, value, isKey := yamlKey(trimmed)
		if !isKey {
			continue
		}
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		stack = append(stack, level{indent, key})
		if value == "" {
			continue
		}
		p := make([]string, 0, len(stack))
		for _, l := range stack {
			if l.key != "-" {
				p = append(p, l.key)
			}
		}
		visit(p, value)
	}
}

func walkJSON(v any, p []string, visit func(path []string, value string)) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		// "properties" in the order the document has them is lost to the
		// decoder: a JSON document's fields are listed by name.
		for _, k := range keys {
			walkJSON(x[k], append(p[:len(p):len(p)], k), visit)
		}
	case []any:
		for _, item := range x {
			walkJSON(item, p, visit)
		}
	case string:
		visit(p, x)
	}
}
