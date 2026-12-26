package boundary

import (
	"regexp"
	"sort"
	"strings"
)

// ASP.NET, read from the source: attributes and calls say enough, and the
// C# index holds no annotations to read them from.
//
//	serves  controllers       [Route] on the class joined with [HttpGet("…")] on the method;
//	                          a controller with no route attribute is /Controller/Action
//	        minimal APIs      app.MapGet("/x", Handler), under the MapGroup("…") it is declared on
//	calls   HttpClient        GetAsync, GetFromJsonAsync, PostAsJsonAsync, …, and
//	                          new HttpRequestMessage(HttpMethod.Post, url)
//	        Refit             [Get("/x")] on a method of an interface
//
// A call's path is read from a literal, an interpolated string, or a
// variable or field of the same file that holds one. Its target is the
// BaseAddress the repository registers for the class that makes the call
// (AddHttpClient<CatalogService>(o => o.BaseAddress = new("http://catalog-api"))).
//
// ASP.NET has no service name in the code. A project that serves routes
// is named after its .csproj, lower case with every other character a
// dash ("Catalog.API" is "catalog-api"): the name its callers most often
// use for it.

var (
	csVerbAttr    = map[string]string{"HttpGet": "GET", "HttpPost": "POST", "HttpPut": "PUT", "HttpDelete": "DELETE", "HttpPatch": "PATCH", "HttpHead": "HEAD", "HttpOptions": "OPTIONS"}
	refitAttr     = map[string]string{"Get": "GET", "Post": "POST", "Put": "PUT", "Delete": "DELETE", "Patch": "PATCH", "Head": "HEAD", "Options": "OPTIONS"}
	csMap         = regexp.MustCompile(`\.\s*Map(Get|Post|Put|Delete|Patch)\s*\(`)
	csGroupVar    = regexp.MustCompile(`\b(\w+)\s*=\s*(\w+)\s*\.\s*MapGroup\s*\(`)
	csAliasVar    = regexp.MustCompile(`\b(\w+)\s*=\s*(\w+)\s*\.\s*(?:NewVersionedApi|WithTags|RequireAuthorization|WithOpenApi)\s*\(`)
	csHTTPClient  = regexp.MustCompile(`\bHttpClient\s+(\w+)\s*[;=,)]`)
	csCreated     = regexp.MustCompile(`\b(\w+)\s*=\s*[\w.]+\.CreateClient\s*\(`)
	csHTTPCall    = regexp.MustCompile(`\b(\w+)\s*\.\s*(Get|Post|Put|Patch|Delete)(Async|StringAsync|StreamAsync|ByteArrayAsync|FromJsonAsync|AsJsonAsync|FromJsonAsAsyncEnumerable)\s*(?:<[^;(]*>)?\s*\(`)
	csRequest     = regexp.MustCompile(`\bnew\s+HttpRequestMessage\s*\(\s*HttpMethod\.(\w+)\s*,`)
	csNamedClient = regexp.MustCompile(`\bAddHttpClient\s*\(\s*"([^"]+)"\s*,?`)
	csCreatedAs   = regexp.MustCompile(`\b(\w+)\s*=\s*[\w.]+\.CreateClient\s*\(\s*"([^"]+)"`)
	csTypedClient = regexp.MustCompile(`\bAdd(?:Http|Refit)Client\s*<\s*([\w.]+)\s*(?:,\s*([\w.]+)\s*)?>\s*\(`)
	csBaseAddress = regexp.MustCompile(`BaseAddress\s*=\s*new\s*(?:Uri\s*)?\(`)
	csIdent       = regexp.MustCompile(`^(?:this\.)?[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*$`)
	csCalledExt   = regexp.MustCompile(`\.\s*(Map\w+)\s*\(\s*\)`)
	notNameChar   = regexp.MustCompile(`[^a-z0-9]+`)
)

// ProjectFiles lists a checkout's .NET project files.
func ProjectFiles(root string) []string { return trackedFiles(root, ".csproj") }

// ReadsDotNet reports whether the ASP.NET extractor reads a file.
func ReadsDotNet(file string) bool {
	return strings.HasSuffix(file, ".cs") && !strings.HasSuffix(file, ".g.cs") && !strings.HasSuffix(file, ".Designer.cs") &&
		!strings.HasSuffix(file, "Grpc.cs") && !strings.Contains(file, "/obj/") && !strings.Contains(file, "/Migrations/")
}

type csFile struct {
	name  string
	lines []string
	text  string // the file, comment lines blanked
	// starts[i] is the offset of line i+1 in text.
	starts []int
}

func newCSFile(name string, lines []string) *csFile {
	f := &csFile{name: name, lines: lines}
	var b strings.Builder
	for _, l := range lines {
		f.starts = append(f.starts, b.Len())
		if !strings.HasPrefix(strings.TrimSpace(l), "//") {
			b.WriteString(l)
		}
		b.WriteByte('\n')
	}
	f.text = b.String()
	return f
}

func (f *csFile) line(offset int) int {
	return sort.Search(len(f.starts), func(i int) bool { return f.starts[i] > offset })
}

type dotnetScan struct {
	syms   []Symbol
	byFile map[string][]*Symbol
	byName map[string][]*Symbol
	res    Result
	typed  map[string]string // class -> the BaseAddress registered for its HttpClient
	named  map[string]string // the name a client is registered under -> its BaseAddress
	base   string            // of the client of the call being read, when it is one of those
	ext    map[string]string // extension method -> the group prefix it is called under
	// others lists the repository's C# files that were not given, when
	// only some were (one file, on a laptop). They are read, once, only
	// to learn the group a mapping method of the given files is called on.
	others func() []string
	read   func(string) []string
	// helpers are the methods that pass a parameter on as a URL.
	helpers []csHelper
}

// CSharpFiles lists a checkout's C# source files.
func CSharpFiles(root string) []string {
	var out []string
	for _, f := range trackedFiles(root, ".cs") {
		if ReadsDotNet(f) {
			out = append(out, f)
		}
	}
	return out
}

// DotNetPartial is DotNet for some files of a repository. others lists
// the rest of its C# files (CSharpFiles).
func DotNetPartial(files []string, others, projects func() []string, syms []Symbol, read func(file string) []string) Result {
	return dotNet(files, others, projects, syms, read)
}

// DotNet finds the HTTP routes a repository's ASP.NET code serves and the
// HTTP calls its C# code makes. files are its source files; projects
// lists its .csproj files (ProjectFiles).
func DotNet(files []string, projects func() []string, syms []Symbol, read func(file string) []string) Result {
	return dotNet(files, nil, projects, syms, read)
}

func dotNet(files []string, others, projects func() []string, syms []Symbol, read func(file string) []string) Result {
	d := &dotnetScan{syms: syms, byFile: map[string][]*Symbol{}, byName: map[string][]*Symbol{}, typed: map[string]string{}, named: map[string]string{}, ext: map[string]string{},
		others: others, read: read}
	var sources []*csFile
	for _, file := range files {
		if !ReadsDotNet(file) {
			continue
		}
		if lines := read(file); lines != nil {
			sources = append(sources, newCSFile(file, lines))
		}
	}
	if len(sources) == 0 {
		return d.res
	}
	for i := range syms {
		s := &syms[i]
		if strings.HasSuffix(s.File, ".cs") {
			d.byFile[s.File] = append(d.byFile[s.File], s)
			d.byName[s.Name] = append(d.byName[s.Name], s)
		}
	}
	for _, f := range sources {
		d.registrations(f)
	}
	for _, f := range sources {
		d.controllers(f)
		d.minimal(f)
		d.calls(f)
		d.refit(f)
	}
	d.helperCalls(sources)
	d.nameProjects(projects)
	d.res.sort()
	return d.res
}

// --- C# text -----------------------------------------------------------

// csString reads the string literal that starts at s[i] ("…", @"…", $"…",
// $@"…") and returns its value with every interpolation hole given as
// "{<expression>}" (holes is false for a plain literal), and the offset
// after it. ok is false when s[i] does not start a literal.
func csString(s string, i int) (value string, holes []string, end int, ok bool) {
	interpolated, verbatim := false, false
	j := i
	for j < len(s) && (s[j] == '$' || s[j] == '@') {
		if s[j] == '$' {
			interpolated = true
		} else {
			verbatim = true
		}
		j++
	}
	if j >= len(s) || s[j] != '"' {
		return "", nil, i, false
	}
	var b strings.Builder
	for j++; j < len(s); j++ {
		c := s[j]
		switch {
		case c == '"' && verbatim && j+1 < len(s) && s[j+1] == '"':
			b.WriteByte('"')
			j++
		case c == '"':
			return b.String(), holes, j + 1, true
		case c == '\\' && !verbatim && j+1 < len(s):
			b.WriteByte(s[j+1])
			j++
		case c == '{' && interpolated && j+1 < len(s) && s[j+1] == '{':
			b.WriteByte('{')
			j++
		case c == '}' && interpolated && j+1 < len(s) && s[j+1] == '}':
			b.WriteByte('}')
			j++
		case c == '{' && interpolated:
			// A hole: up to its closing brace, past nested strings and brackets.
			depth, k := 0, j+1
			for ; k < len(s); k++ {
				if s[k] == '"' {
					if _, _, e, ok := csString(s, k); ok {
						k = e - 1
						continue
					}
				}
				if s[k] == '(' || s[k] == '[' || s[k] == '{' {
					depth++
				} else if s[k] == ')' || s[k] == ']' {
					depth--
				} else if s[k] == '}' {
					if depth == 0 {
						break
					}
					depth--
				}
			}
			if k >= len(s) {
				return "", nil, i, false
			}
			holes = append(holes, strings.TrimSpace(s[j+1:k]))
			b.WriteString("\x00")
			j = k
		default:
			b.WriteByte(c)
		}
	}
	return "", nil, i, false
}

// csArgs reads the arguments of a call whose opening parenthesis is just
// before s[i]: split at top-level commas, up to the closing parenthesis.
// Only the first max arguments are read in full.
func csArgs(s string, i, max int) (args []string, end int) { return callArgs(s, i, max, csString) }

// stringReader reads the string literal of a language that starts at
// s[i]; see csString.
type stringReader func(s string, i int) (value string, holes []string, end int, ok bool)

func startsString(c byte) bool { return c == '"' || c == '\'' || c == '`' || c == '$' || c == '@' }

// callArgs is csArgs for any language's strings.
func callArgs(s string, i, max int, str stringReader) (args []string, end int) {
	depth, start := 0, i
	for j := i; j < len(s) && j < i+4000; j++ {
		c := s[j]
		if startsString(c) {
			if _, _, e, ok := str(s, j); ok {
				j = e - 1
				continue
			}
		}
		switch c {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth == 0 {
				return append(args, strings.TrimSpace(s[start:j])), j
			}
			depth--
		case ',':
			if depth == 0 {
				args = append(args, strings.TrimSpace(s[start:j]))
				start = j + 1
				if len(args) >= max {
					return args, j
				}
			}
		case ';':
			if depth == 0 {
				return append(args, strings.TrimSpace(s[start:j])), j
			}
		}
	}
	// No end within reach: what was read is the last argument.
	stop := min(len(s), i+4000)
	return append(args, strings.TrimSpace(s[start:stop])), stop
}

// csTerms splits an expression at its top-level "+".
func csTerms(expr string) []string { return plusTerms(expr, csString) }

// plusTerms is csTerms for any language's strings.
func plusTerms(expr string, str stringReader) []string {
	var out []string
	depth, start := 0, 0
	for j := 0; j < len(expr); j++ {
		c := expr[j]
		if startsString(c) {
			if _, _, e, ok := str(expr, j); ok {
				j = e - 1
				continue
			}
		}
		switch c {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '+':
			if depth == 0 {
				out = append(out, strings.TrimSpace(expr[start:j]))
				start = j + 1
			}
		}
	}
	return append(out, strings.TrimSpace(expr[start:]))
}

// value resolves a string expression used at an offset of the file: a
// literal, an interpolated string, a concatenation, or a variable or
// field of the same file that holds one. A part that is not known is
// "{}"; literal says some part was written out.
func (f *csFile) value(expr string, at, depth int) (out string, literal bool) {
	expr = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(expr), "!"))
	for _, wrap := range []string{"new Uri(", "new System.Uri(", "new(", "("} {
		if strings.HasPrefix(expr, wrap) && strings.HasSuffix(expr, ")") {
			if args, end := csArgs(expr, len(wrap), 1); len(args) > 0 && end >= len(expr)-1 {
				expr = args[0]
			}
		}
	}
	// configuration["Orders:Url"] ?? "http://localhost:5001"
	if left, right, ok := strings.Cut(expr, "??"); ok {
		if name, ok := csSettingName(strings.TrimSpace(left)); ok {
			if v, _, _, ok := csString(strings.TrimSpace(right), 0); ok && !localURL(v) {
				return v, true
			}
			return "${" + name + "}", true
		}
	}
	var b strings.Builder
	for i, term := range csTerms(expr) {
		if name, ok := csSettingName(term); ok && i == 0 {
			b.WriteString("${" + name + "}")
			literal = true
			continue
		}
		if v, holes, _, ok := csString(term, 0); ok {
			literal = literal || strings.Trim(v, "\x00") != ""
			for j, h := range holes {
				sub := "{}"
				if name, ok := csSettingName(h); ok && i == 0 && j == 0 && (strings.HasPrefix(v, "\x00") || strings.HasPrefix(v, "http://\x00") || strings.HasPrefix(v, "https://\x00")) {
					sub = "${" + name + "}"
				} else if name, _, _ := strings.Cut(h, ":"); csIdent.MatchString(strings.TrimSpace(name)) && depth < 4 {
					if hv, lit := f.variable(strings.TrimSpace(name), at, depth+1); lit {
						sub = hv
					}
				} else if loc := csCombine.FindStringIndex(h); loc != nil && depth < 4 {
					if hv, lit := f.combined(h, loc[1], at, depth+1); lit {
						sub = hv
					}
				}
				v = strings.Replace(v, "\x00", sub, 1)
			}
			b.WriteString(v)
			continue
		}
		if loc := csCombine.FindStringIndex(term); loc != nil && depth < 4 {
			if v, lit := f.combined(term, loc[1], at, depth+1); lit {
				b.WriteString(v)
				literal = true
				continue
			}
		}
		if csIdent.MatchString(term) && depth < 4 {
			if v, lit := f.variable(term, at, depth+1); lit {
				b.WriteString(v)
				literal = true
				continue
			}
		}
		b.WriteString("{}")
	}
	return b.String(), literal
}

var (
	csConfig  = regexp.MustCompile(`^(?:\w+\.)*_?[cC]onfig(?:uration)?\s*(?:\[\s*"([^"]+)"\s*\]|\.\s*GetValue\s*<[^>]*>\s*\(\s*"([^"]+)")|^Environment\s*\.\s*GetEnvironmentVariable\s*\(\s*"(\w+)"`)
	csOptions = regexp.MustCompile(`^(?:\w+\.)*_?\w*(?:[sS]ettings|[oO]ptions|[cC]onfig)(?:\.(?:Value|CurrentValue))?\.(\w*(?:Url|URL|Uri|Address|Host|Endpoint|Base))$`)
)

// csSettingName is the setting an expression reads: by its key, or as a
// property of the class it is bound to.
func csSettingName(expr string) (string, bool) {
	expr = strings.TrimSuffix(strings.TrimSpace(expr), "!")
	if m := csConfig.FindStringSubmatch(expr); m != nil {
		return m[1] + m[2] + m[3], true
	}
	if m := csOptions.FindStringSubmatch(expr); m != nil {
		return m[1], true
	}
	return "", false
}

// combined reads a call that joins the parts of a URL, by its name:
// UriHelper.CombineUri(baseUrl, "api/orders").
func (f *csFile) combined(call string, args, at, depth int) (string, bool) {
	if l := strings.ToLower(call); strings.HasPrefix(l, "string.") || strings.HasPrefix(l, "path.") {
		return "", false // joins text, or a file's path
	}
	parts, _ := csArgs(call, args, 8)
	out, literal := "", false
	for i, p := range parts {
		v, lit := f.value(p, at, depth)
		literal = literal || lit
		if i == 0 {
			out = v
		} else {
			out = strings.TrimRight(out, "/") + "/" + strings.TrimLeft(v, "/")
		}
	}
	return out, literal && len(parts) > 1
}

// variable is the string a name holds where it is used: the nearest
// assignment above the use, else a declaration anywhere in the file.
func (f *csFile) variable(name string, at, depth int) (string, bool) {
	name = strings.TrimPrefix(name, "this.")
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:] // Routes.Orders: a constant of another class, perhaps of this file
	}
	re := regexp.MustCompile(`\b(?:var|string|String|Uri)\s+` + regexp.QuoteMeta(name) + `\s*=\s*`)
	locs := re.FindAllStringIndex(f.text, -1)
	best := -1
	for i, loc := range locs {
		if loc[1] <= at {
			best = i // the last one above the use
		}
	}
	if best < 0 && len(locs) > 0 {
		best = 0
	}
	if best < 0 {
		return "", false
	}
	args, _ := csArgs(f.text, locs[best][1], 1)
	if len(args) == 0 || args[0] == "" {
		return "", false
	}
	return f.value(args[0], locs[best][0], depth)
}

// --- what a file serves ------------------------------------------------

// csAttributes are the attributes on a symbol: `Route("api/[controller]")`.
// decl is the line its declaration starts on.
func csAttributes(lines []string, s *Symbol) (attrs []string, decl int) {
	start := s.Line
	for start > 1 && strings.HasPrefix(strings.TrimSpace(lines[start-2]), "[") {
		start--
	}
	decl = start
	for ; decl <= len(lines) && decl <= s.End; decl++ {
		t := strings.TrimSpace(lines[decl-1])
		if !strings.HasPrefix(t, "[") {
			break
		}
		for t != "" && t[0] == '[' {
			depth, end := 0, -1
			for j := 0; j < len(t); j++ {
				if t[j] == '"' {
					if _, _, e, ok := csString(t, j); ok {
						j = e - 1
						continue
					}
				}
				if t[j] == '[' || t[j] == '(' {
					depth++
				} else if t[j] == ']' || t[j] == ')' {
					depth--
					if depth == 0 {
						end = j
						break
					}
				}
			}
			if end < 0 {
				break
			}
			for _, a := range splitTop(t[1:end], ',') {
				attrs = append(attrs, strings.TrimSpace(a))
			}
			t = strings.TrimSpace(t[end+1:])
		}
	}
	return attrs, decl
}

// csAttr splits `HttpGet("{id}", Name = "x")` into its name and arguments.
func csAttr(a string) (name string, args []string) {
	name = a
	if i := strings.IndexByte(a, '('); i >= 0 && strings.HasSuffix(a, ")") {
		name = a[:i]
		args, _ = csArgs(a, i+1, 8)
	}
	name = strings.TrimSuffix(lastSegment(strings.TrimSpace(name)), "Attribute")
	return name, args
}

// template is an attribute's route template: its first argument when that
// is a string, "" when it has none. ok is false when it is not readable.
func (f *csFile) template(args []string, at int) (string, bool) {
	if len(args) == 0 || args[0] == "" || strings.Contains(strings.SplitN(args[0], "\"", 2)[0], "=") {
		return "", true // no template: `Name = "x"` only
	}
	v, literal := f.value(args[0], at, 0)
	return v, literal || v == ""
}

func (d *dotnetScan) controllers(f *csFile) {
	for _, class := range d.byFile[f.name] {
		if class.Kind != "class" || class.Line < 1 || class.Line > len(f.lines) {
			continue
		}
		attrs, decl := csAttributes(f.lines, class)
		header := ""
		for n := decl; n <= len(f.lines) && n < decl+6; n++ {
			header += f.lines[n-1] + " "
			if strings.Contains(f.lines[n-1], "{") {
				break
			}
		}
		base := ""
		if i := strings.IndexByte(header, ':'); i >= 0 {
			base = header[i:]
		}
		api, routed := false, false
		var prefixes []string
		for _, a := range attrs {
			name, args := csAttr(a)
			switch name {
			case "ApiController":
				api = true
			case "Route":
				if t, ok := f.template(args, f.starts[class.Line-1]); ok {
					prefixes, routed = append(prefixes, t), true
				} else {
					d.res.Gaps = append(d.res.Gaps, Gap{File: f.name, Line: class.Line, Why: "a route that is not written in this file"})
					routed = true
				}
			}
		}
		if !api && !routed && !(strings.HasSuffix(class.Name, "Controller") && strings.Contains(base, "Controller")) {
			continue
		}
		controller := strings.TrimSuffix(class.Name, "Controller")
		for _, m := range d.byFile[f.name] {
			if m.Kind != "method" || m.Parent != class.Qualified || m.Line < 1 || m.Line > len(f.lines) {
				continue
			}
			mattrs, _ := csAttributes(f.lines, m)
			// Each verb attribute carries its own template; a verb with
			// none applies to the method's [Route] templates, or to the
			// class's route alone.
			type route struct{ verb, template string }
			var routes []route
			var bare, templates []string
			bad, marked := false, false
			for _, a := range mattrs {
				name, args := csAttr(a)
				verb, isVerb := csVerbAttr[name]
				if !isVerb && name != "Route" {
					continue
				}
				marked = true
				t, ok := f.template(args, f.starts[m.Line-1])
				switch {
				case !ok:
					bad = true
				case isVerb && t != "":
					routes = append(routes, route{verb, t})
				case isVerb:
					bare = append(bare, verb)
				default:
					templates = append(templates, t)
				}
			}
			if bad {
				d.res.Gaps = append(d.res.Gaps, Gap{File: f.name, Line: m.Line, Why: "a route that is not written in this file"})
				continue
			}
			if !marked {
				continue // not marked as an action
			}
			if len(bare) == 0 && len(routes) == 0 {
				bare = []string{"*"}
			}
			conventional := len(routes) == 0 && len(templates) == 0 && len(prefixes) == 0
			for _, verb := range bare {
				if len(templates) == 0 {
					routes = append(routes, route{verb, ""})
				}
				for _, t := range templates {
					routes = append(routes, route{verb, t})
				}
			}
			seen := map[string]bool{}
			for _, r := range routes {
				var paths []string
				framework := "aspnet"
				rest, abs := strings.CutPrefix(r.template, "~/")
				switch {
				case conventional:
					// No attribute route anywhere: the conventional one.
					paths, framework = []string{"/" + controller + "/" + m.Name}, "aspnet-mvc"
				case abs:
					paths = []string{"/" + rest}
				case strings.HasPrefix(r.template, "/") || len(prefixes) == 0:
					paths = []string{r.template}
				default:
					for _, p := range prefixes {
						paths = append(paths, joinPath(p, r.template))
					}
				}
				for _, p := range paths {
					p = strings.NewReplacer("[controller]", controller, "[action]", m.Name, "[area]", "{area}").Replace(p)
					if !seen[r.verb+" "+p] {
						seen[r.verb+" "+p] = true
						d.serve(r.verb, p, framework, f.name, m.Line, m, false)
					}
				}
			}
		}
	}
}

func (d *dotnetScan) serve(method, path, framework, file string, line int, handler *Symbol, inline bool) {
	e := Endpoint{Role: Serves, Method: method, Path: NormalDisplay(path), Key: Key(method, path), Framework: framework, File: file, Line: line, Inline: inline}
	if handler != nil {
		e.From, e.Symbol = handler.Qualified, handler.Key
	}
	d.res.Endpoints = append(d.res.Endpoints, e)
}

// NormalDisplay is a path as it is shown: with one leading slash.
func NormalDisplay(path string) string {
	path = manySlash.ReplaceAllString("/"+strings.TrimSpace(path), "/")
	if len(path) > 1 {
		path = strings.TrimRight(path, "/")
	}
	return path
}

// enclosing is the innermost method of a file that holds a line.
func (d *dotnetScan) enclosing(file string, line int, kinds ...string) *Symbol {
	var best *Symbol
	for _, s := range d.byFile[file] {
		ok := false
		for _, k := range kinds {
			ok = ok || s.Kind == k
		}
		if ok && s.Line <= line && line <= s.End && (best == nil || s.Line >= best.Line) {
			best = s
		}
	}
	return best
}

// registrations reads what a file says about other files: the base
// address of each typed HttpClient, and the route group each mapping
// extension method is called under.
func (d *dotnetScan) registrations(f *csFile) {
	for _, loc := range csTypedClient.FindAllStringSubmatchIndex(f.text, -1) {
		v := f.baseIn(loc[1], csStatementEnd(f.text, loc[1]))
		if v == "" {
			continue
		}
		d.typed[lastSegment(f.text[loc[2]:loc[3]])] = v
		if loc[4] >= 0 {
			d.typed[lastSegment(f.text[loc[4]:loc[5]])] = v
		}
	}
	// AddHttpClient("orders", c => { c.BaseAddress = …; })
	for _, loc := range csNamedClient.FindAllStringSubmatchIndex(f.text, -1) {
		if v := f.baseIn(loc[1], csStatementEnd(f.text, loc[1])); v != "" {
			d.named[f.text[loc[2]:loc[3]]] = v
		}
	}
	// A class that sets it on the client it is given.
	for _, loc := range csBaseAddress.FindAllStringIndex(f.text, -1) {
		if class := d.enclosing(f.name, f.line(loc[0]), "class", "record"); class != nil && d.typed[class.Name] == "" {
			if v := f.baseIn(loc[0], loc[1]+400); v != "" {
				d.typed[class.Name] = v
			}
		}
	}
	groups := d.groups(f)
	for _, loc := range csCalledExt.FindAllStringSubmatchIndex(f.text, -1) {
		if p := d.receiverPrefix(f, loc[0], groups); p != "" {
			d.ext[f.text[loc[2]:loc[3]]] = p
		}
	}
}

// baseIn is the BaseAddress set in a part of the file, "" for none.
func (f *csFile) baseIn(from, to int) string {
	to = min(to, len(f.text))
	m := csBaseAddress.FindStringIndex(f.text[from:to])
	if m == nil {
		return ""
	}
	args, _ := csArgs(f.text, from+m[1], 1)
	if len(args) == 0 {
		return ""
	}
	v, literal := f.value(args[0], from+m[1], 0)
	if !literal {
		return ""
	}
	return v
}

// csStatementEnd is where the statement ends that holds an offset inside
// one bracket: past the lambdas in it, each with statements of its own.
func csStatementEnd(s string, i int) int {
	depth := 1
	for j := i; j < len(s) && j < i+4000; j++ {
		if startsString(s[j]) {
			if _, _, e, ok := csString(s, j); ok {
				j = e - 1
				continue
			}
		}
		switch s[j] {
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			depth--
		case ';':
			if depth <= 0 {
				return j
			}
		}
	}
	return min(len(s), i+4000)
}

// groups are a file's route group variables with their prefixes:
// var api = app.MapGroup("api/orders").
func (d *dotnetScan) groups(f *csFile) map[string]string {
	groups := map[string]string{}
	type decl struct {
		at          int
		name, recv  string
		prefix      string
		alias, read bool
	}
	var decls []decl
	for _, loc := range csGroupVar.FindAllStringSubmatchIndex(f.text, -1) {
		args, _ := csArgs(f.text, loc[1], 1)
		x := decl{at: loc[0], name: f.text[loc[2]:loc[3]], recv: f.text[loc[4]:loc[5]]}
		if len(args) > 0 {
			x.prefix, x.read = f.value(args[0], loc[0], 0)
		}
		decls = append(decls, x)
	}
	for _, loc := range csAliasVar.FindAllStringSubmatchIndex(f.text, -1) {
		decls = append(decls, decl{at: loc[0], name: f.text[loc[2]:loc[3]], recv: f.text[loc[4]:loc[5]], alias: true})
	}
	sort.Slice(decls, func(i, j int) bool { return decls[i].at < decls[j].at })
	for _, x := range decls {
		switch {
		case x.alias:
			if p, ok := groups[x.recv]; ok {
				groups[x.name] = p
			}
		case x.read:
			groups[x.name] = joinPath(groups[x.recv], x.prefix)
		default:
			groups[x.name] = "\x00" // a prefix that is not written out
		}
	}
	return groups
}

var (
	csRecvName  = regexp.MustCompile(`(\w+)\s*$`)
	csRecvGroup = regexp.MustCompile(`(?:(\w+)\s*)?\.\s*MapGroup\s*\(\s*(\$?@?"(?:[^"\\]|\\.)*")\s*\)(?:\s*\.\s*\w+\s*\([^()]*\))*\s*$`)
)

// receiverPrefix is the route prefix of whatever a ".Map…(" at an offset
// is called on: a group variable, or a MapGroup("…") written in place.
func (d *dotnetScan) receiverPrefix(f *csFile, at int, groups map[string]string) string {
	before := f.text[:at]
	if len(before) > 400 {
		before = before[len(before)-400:]
	}
	before = strings.TrimRight(before, " \t\r\n")
	if m := csRecvGroup.FindStringSubmatch(before); m != nil {
		v, _, _, _ := csString(m[2], 0)
		return joinPath(groups[m[1]], v)
	}
	if m := csRecvName.FindStringSubmatch(before); m != nil {
		return groups[m[1]]
	}
	return ""
}

func (d *dotnetScan) minimal(f *csFile) {
	if !strings.Contains(f.text, ".Map") {
		return
	}
	groups := d.groups(f)
	for _, loc := range csMap.FindAllStringSubmatchIndex(f.text, -1) {
		method := strings.ToUpper(f.text[loc[2]:loc[3]])
		line := f.line(loc[0])
		args, _ := csArgs(f.text, loc[1], 2)
		if len(args) == 0 {
			continue
		}
		path, literal := f.value(args[0], loc[0], 0)
		if !literal && path != "" {
			d.res.Gaps = append(d.res.Gaps, Gap{File: f.name, Line: line, Why: "a route that is not written in this file"})
			continue
		}
		prefix := d.receiverPrefix(f, loc[0], groups)
		in := d.enclosing(f.name, line, "method", "function")
		if prefix == "" && in != nil {
			// The group this mapping method is called on, elsewhere.
			if _, known := d.ext[in.Name]; !known && d.others != nil && in.Line >= 1 && in.Line <= len(f.lines) &&
				strings.Contains(strings.Join(f.lines[in.Line-1:min(in.Line+3, len(f.lines))], " "), "(this ") {
				for _, other := range d.others() {
					if lines := d.read(other); lines != nil && other != f.name {
						d.registrations(newCSFile(other, lines))
					}
				}
				d.others = nil
			}
			prefix = d.ext[in.Name]
		}
		if strings.Contains(prefix, "\x00") {
			d.res.Gaps = append(d.res.Gaps, Gap{File: f.name, Line: line, Why: "a route under a group whose prefix is not written in this file"})
			continue
		}
		// The handler: a method named in place, else the method that maps it.
		handler := in
		if len(args) > 1 && csIdent.MatchString(args[1]) {
			if h := d.method(f.name, lastSegment(args[1])); h != nil {
				handler = h
			}
		}
		d.serve(method, joinPath(prefix, path), "aspnet-minimal", f.name, line, handler, handler == in)
	}
}

// method is the one method of that name: in the file, else in the repository.
func (d *dotnetScan) method(file, name string) *Symbol {
	var found []*Symbol
	for _, s := range d.byFile[file] {
		if (s.Kind == "method" || s.Kind == "function") && s.Name == name {
			found = append(found, s)
		}
	}
	if len(found) == 0 {
		for _, s := range d.byName[name] {
			if s.Kind == "method" || s.Kind == "function" {
				found = append(found, s)
			}
		}
	}
	if len(found) == 1 {
		return found[0]
	}
	return nil
}

// --- what a file calls -------------------------------------------------

func (d *dotnetScan) call(f *csFile, method, url string, literal bool, framework string, line int, owner *Symbol) {
	if !literal {
		d.res.Gaps = append(d.res.Gaps, Gap{File: f.name, Line: line, Why: "a URL built at run time"})
		return
	}
	// What follows "?" is the query, and so is what follows "&" when the
	// "?" itself is in a part that is not written out.
	if i := strings.IndexAny(url, "?&"); i >= 0 {
		url = url[:i]
	}
	// An address that is not known, then a path: `{_settings.Url}/api/orders`.
	if rest, ok := strings.CutPrefix(url, "{}/"); ok && fixedSegment(NormalPath(rest)) {
		url = "/" + rest
	}
	target, path := SplitURL(url)
	class := owner
	if class == nil {
		class = d.enclosing(f.name, line, "class", "interface", "record", "struct")
	}
	if class != nil && target == "" {
		base, ok := d.typed[class.Name]
		if d.base != "" {
			base, ok = d.base, true
		}
		if ok {
			var basePath string
			target, basePath = SplitURL(base)
			// A path with no leading slash goes under the base address's.
			if !strings.HasPrefix(strings.TrimSpace(path), "/") {
				path = joinPath(basePath, path)
			}
		}
	}
	if path == "" {
		path = "/"
	}
	_, setting := settingName(target)
	if normal := NormalPath(path); !fixedSegment(normal) && !(normal == "/" && target != "" && !setting) {
		d.res.Gaps = append(d.res.Gaps, Gap{File: f.name, Line: line, Why: "a URL built at run time"})
		return
	}
	e := Endpoint{Role: Calls, Method: method, Path: NormalDisplay(path), Key: Key(method, path), Target: target,
		Framework: framework, File: f.name, Line: line}
	if in := d.enclosing(f.name, line, "method", "function", "constructor"); in != nil {
		e.From, e.Symbol = in.Qualified, in.Key
	}
	d.res.Endpoints = append(d.res.Endpoints, e)
}

func (d *dotnetScan) calls(f *csFile) {
	if !strings.Contains(f.text, "Http") {
		return
	}
	clients := map[string]bool{}
	for _, m := range csHTTPClient.FindAllStringSubmatch(f.text, -1) {
		clients[m[1]] = true
	}
	for _, m := range csCreated.FindAllStringSubmatch(f.text, -1) {
		clients[m[1]] = true
	}
	created := map[string]string{} // a client's variable -> the name it is registered under
	for _, m := range csCreatedAs.FindAllStringSubmatch(f.text, -1) {
		created[m[1]] = m[2]
	}
	for _, loc := range csHTTPCall.FindAllStringSubmatchIndex(f.text, -1) {
		recv, verb, form := f.text[loc[2]:loc[3]], f.text[loc[4]:loc[5]], f.text[loc[6]:loc[7]]
		// GetAsync is what a repository or a cache also has: the receiver
		// must be an HttpClient of this file. The JSON forms are its own.
		if !clients[recv] && !strings.Contains(form, "Json") {
			continue
		}
		args, _ := csArgs(f.text, loc[1], 1)
		if len(args) == 0 || args[0] == "" {
			continue
		}
		expr, at := args[0], loc[0]
		asIs := func() {
			url, literal := f.value(expr, at, 0)
			d.base = d.named[created[recv]]
			d.call(f, strings.ToUpper(verb), url, literal, "httpclient", f.line(at), nil)
			d.base = ""
		}
		if !d.helper(f, expr, strings.ToUpper(verb), at, asIs) {
			asIs()
		}
	}
	for _, loc := range csRequest.FindAllStringSubmatchIndex(f.text, -1) {
		args, _ := csArgs(f.text, loc[1], 1)
		if len(args) == 0 || args[0] == "" {
			continue
		}
		url, literal := f.value(args[0], loc[0], 0)
		d.call(f, strings.ToUpper(f.text[loc[2]:loc[3]]), url, literal, "httpclient", f.line(loc[0]), nil)
	}
}

// refit: [Get("/users/{id}")] on a method of an interface is a call.
func (d *dotnetScan) refit(f *csFile) {
	for _, iface := range d.byFile[f.name] {
		if iface.Kind != "interface" {
			continue
		}
		for _, m := range d.byFile[f.name] {
			if m.Kind != "method" || m.Parent != iface.Qualified || m.Line < 1 || m.Line > len(f.lines) {
				continue
			}
			attrs, _ := csAttributes(f.lines, m)
			for _, a := range attrs {
				name, args := csAttr(a)
				verb, ok := refitAttr[name]
				if !ok || len(args) == 0 {
					continue
				}
				if url, literal := f.value(args[0], f.starts[m.Line-1], 0); literal {
					d.call(f, verb, url, true, "refit", m.Line, iface)
				}
			}
		}
	}
}

// --- the project's name -------------------------------------------------

// ProjectName is the service name a .NET project is known by: its file
// name, lower case, with each run of other characters a dash.
func ProjectName(csproj string) string {
	base := csproj
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	base = strings.TrimSuffix(base, ".csproj")
	return strings.Trim(notNameChar.ReplaceAllString(strings.ToLower(base), "-"), "-")
}

// nameProjects gives each served route the name of the project it is in.
func (d *dotnetScan) nameProjects(projects func() []string) {
	serves := false
	for _, e := range d.res.Endpoints {
		serves = serves || e.Role == Serves
	}
	if !serves || projects == nil {
		return
	}
	byDir := map[string]string{}
	for _, p := range projects() {
		byDir[dirOf(p)] = p
	}
	named := map[string]Service{}
	for i := range d.res.Endpoints {
		e := &d.res.Endpoints[i]
		if e.Role != Serves {
			continue
		}
		for dir := dirOf(e.File); ; dir = dirOf(dir) {
			if p, ok := byDir[dir]; ok {
				if name := ProjectName(p); serviceName.MatchString(name) {
					e.Service = name
					named[dir] = Service{Name: name, Dir: dir, File: p, Line: 1}
				}
				break
			}
			if dir == "" {
				break
			}
		}
	}
	for _, svc := range named {
		d.res.Services = append(d.res.Services, svc)
	}
	sort.Slice(d.res.Services, func(i, j int) bool { return d.res.Services[i].Name < d.res.Services[j].Name })
}
