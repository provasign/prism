package boundary

import (
	"path"
	"regexp"
	"sort"
	"strings"
)

// References from one C# repository to the types of another's library,
// from source alone: a shared package is often private, and then its
// assembly is not there to ask.
//
// C# itself makes this exact enough. A simple type name that two imported
// namespaces both declare does not compile. So when a file names Money and
// imports Acme.Shared, and nothing nearer declares Money, then either
// Acme.Shared declares it and that is what is meant, or it does not.
//
// So two things are recorded: each use, by name ("csuse:Money.Add"), and
// for each file with one, the namespaces it can see ("csns:Acme.Shared").
// The library asks for both, and a use counts when its file sees the
// namespace the library declares the type in.
//
// A member is recorded with its type: money.Add() is Money.Add where money
// is declared as one, by a field, a parameter, a local or new. A call on
// something whose type is not written near is recorded only as a possible
// extension method ("~Name").

// CSRef is one reference to a possible library symbol.
type CSRef struct {
	Key  string // CSharpUseKey or CSharpNamespaceKey
	File string
	Line int
	From string
}

// CSharpUseKey is the key of a use: "Money", "Money.Add", or "~Add" for a
// call that may be to an extension method, whose class is not named there.
func CSharpUseKey(name string) string { return "csuse:" + name }

// CSharpNamespaceKey is the key of the files that see a namespace.
func CSharpNamespaceKey(ns string) string { return "csns:" + ns }

// IsCSharpKey reports whether a key is one of the two.
func IsCSharpKey(key string) bool {
	return strings.HasPrefix(key, "csuse:") || strings.HasPrefix(key, "csns:")
}

// CSharpNamespaceOf is the namespace a C# file declares first, "" for none.
func CSharpNamespaceOf(text string) string {
	if m := csNamespace.FindStringSubmatch(strings.TrimPrefix(text, "\xef\xbb\xbf")); m != nil {
		return m[1]
	}
	return ""
}

var (
	csUsing      = regexp.MustCompile(`(?m)^[ \t]*(global\s+)?using\s+(static\s+)?(?:(\w+)\s*=\s*)?(?:global::)?([A-Za-z_][\w.]*)\s*;`)
	csNamespace  = regexp.MustCompile(`(?m)^[ \t]*namespace\s+([A-Za-z_][\w.]*)`)
	csprojUsing  = regexp.MustCompile(`<Using\s+Include\s*=\s*"([\w.]+)"`)
	csDeclared   = regexp.MustCompile(`\b([A-Z]\w*)(?:\s*<[^<>;(){}]*(?:<[^<>;(){}]*>[^<>;(){}]*)?>)?(?:\[\])?\??\s+(@?[A-Za-z_]\w*)\s*(?:[,;=){]|=>|\bin\b)`)
	csVarNew     = regexp.MustCompile(`\bvar\s+(\w+)\s*=\s*(?:await\s+)?new\s+([A-Z]\w*)`)
	csNewType    = regexp.MustCompile(`\bnew\s+([A-Z]\w*)\s*(?:<[^;(){}]*>)?\s*([({])`)
	csMember     = regexp.MustCompile(`(?:\bthis\s*\.\s*)?\b(@?\w+)\s*[?!]?\.\s*([A-Z]\w*)`)
	csDotCall    = regexp.MustCompile(`[)\]\w>"?!]\s*\.\s*([A-Z]\w*)\s*(?:<[^;(){}]*>)?\s*\(`)
	csTypeWord   = regexp.MustCompile(`\b[A-Z]\w*\b`)
	csTypeDecl   = regexp.MustCompile(`\b(?:class|interface|struct|enum|record(?:\s+(?:class|struct))?|delegate\s+[\w<>\[\],.? ]+?)\s+([A-Z]\w*)`)
	csEnumBody   = regexp.MustCompile(`\benum\s+\w+[^{;]*\{([^}]*)\}`)
	csDirective  = regexp.MustCompile(`(?m)^[ \t]*#[^\n]*`)
	csInitMember = regexp.MustCompile(`(?:^|[{,])\s*([A-Z]\w*)\s*=[^=>]`)
)

// csCommonTypes and csCommonMembers are names of .NET's own that every file
// has: they would double an upload, and no library is asked about them.
var csCommonTypes, csCommonMembers = wordSet(`String Object Int32 Int64 Boolean Double Decimal Guid DateTime DateTimeOffset TimeSpan DateOnly TimeOnly Task ValueTask List Dictionary HashSet Queue
Stack IEnumerable ICollection IList IDictionary IReadOnlyList IReadOnlyCollection IReadOnlyDictionary IQueryable IAsyncEnumerable KeyValuePair Tuple
Func Action Predicate Exception ArgumentException ArgumentNullException InvalidOperationException NotImplementedException NotSupportedException
Console Convert Math Enum Array Type Attribute Nullable Lazy Random Uri StringBuilder StringComparison Regex Encoding Stream MemoryStream File Path
Directory Thread CancellationToken CancellationTokenSource Interlocked Environment EventArgs EventHandler IDisposable IAsyncDisposable
IServiceProvider IServiceCollection IConfiguration ILogger ILoggerFactory IOptions IHost IHostBuilder WebApplication HttpClient HttpContext
HttpRequest HttpResponse HttpMethod HttpStatusCode HttpResponseMessage HttpRequestMessage JsonSerializer JsonSerializerOptions JsonPropertyName
JsonIgnore Program Required Obsolete Serializable Fact Theory Assert System Microsoft Windows IHostApplicationBuilder GeneratedCode TypedResults
Results StatusCodes LogLevel Claim ClaimTypes ClaimsPrincipal EntityTypeBuilder ModelBuilder Description DescriptionAttribute TaskCompletionSource
AsParameters AsParametersAttribute CultureInfo Enumerable IActionResult ActionResult ProblemDetails Activity ProducesResponseType
ProducesResponseTypeAttribute IEndpointRouteBuilder RouteGroupBuilder AuthenticationProperties IDbContextTransaction Debug Controller ControllerBase
UserManager SignInManager UriKind Expression JsonSerializable JsonSerializableAttribute Display DisplayAttribute NullReferenceException DataMember
DataMemberAttribute IWebHostEnvironment IHttpContextAccessor DbContext DbSet DbContextOptions HttpGet HttpPost HttpPut HttpDelete HttpPatch
HttpGetAttribute HttpPostAttribute HttpPutAttribute HttpDeleteAttribute Route RouteAttribute FromBody FromQuery FromRoute FromServices ApiController
ApiControllerAttribute Authorize AuthorizeAttribute AllowAnonymous Stopwatch BackgroundService IHostedService NotNull NotNullWhen MaybeNull Volatile
Monitor Semaphore SemaphoreSlim Marshal BitConverter Buffer Span ReadOnlySpan Memory ReadOnlyMemory`), wordSet(`Add AddAsync AddDbContext AddRange AddScoped AddSingleton AddTransient All Any AnyAsync Append AsNoTracking Average BadRequest Build Clear Concat
ConfigureAwait Contains ContainsKey Count CountAsync CreateBuilder Delay DeleteAsync Dispose DisposeAsync Distinct Empty EndsWith Equals First
FirstOrDefault FirstOrDefaultAsync Format FromResult Get GetAsync GetFromJsonAsync GetHashCode GetType GroupBy HasKey HasMaxLength HasValue Id Include
IndexOf Insert Invoke IsEnabled IsNullOrEmpty IsNullOrWhiteSpace IsRequired Join Key Keys Length LogCritical LogDebug LogError LogInformation LogTrace
LogWarning Main MapDelete MapGet MapGroup MapPost MapPut Max Min Name NewGuid NotFound Ok OrderBy OrderByDescending Parse PostAsJsonAsync PostAsync
Property PutAsJsonAsync PutAsync ReadAsStringAsync ReferenceEquals Remove Replace Result Run RunAsync SaveChanges SaveChangesAsync Select SendAsync
Set SetProperty Single SingleOrDefault SingleOrDefaultAsync Skip Split StartsWith Substring Sum Take Test ThenBy ThenInclude ToArray ToDictionary
ToHashSet ToList ToListAsync ToLower ToLowerInvariant ToString ToTable ToUpper ToUpperInvariant Trim TrimEnd TrimStart TryGetValue TryParse Union
UseSqlServer Value Values Wait Where WithDescription WithName WithSummary WithTags`)

func wordSet(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

func csPlatform(ns string) bool {
	root, _, _ := strings.Cut(ns, ".")
	return root == "System" || root == "Windows" || root == "Xunit" || root == "NUnit" || root == "Moq"
}

// isGeneratedCS: code a tool writes again after every change is no place to
// edit, and there is much of it.
func isGeneratedCS(file string, lines []string) bool {
	if strings.HasSuffix(file, ".g.cs") || strings.HasSuffix(file, ".Designer.cs") || strings.HasSuffix(file, ".designer.cs") || strings.HasSuffix(file, "ModelSnapshot.cs") {
		return true
	}
	for _, l := range lines[:min(len(lines), 6)] {
		if strings.Contains(l, "<auto-generated") || strings.Contains(l, "Generated by the protocol buffer compiler") {
			return true
		}
	}
	return false
}

type csSource struct {
	*textFile
	code       string // with strings and comments blanked
	namespaces []string
	seen       []string // imported or enclosing namespaces that may be a library's
	alias      map[string]string
}

// CSharpRefs lists the references of a repository's C# files to types it
// does not declare. projects lists its .csproj files.
func CSharpRefs(files []string, projects func() []string, syms []Symbol, read func(string) []string) []CSRef {
	var sources []*csSource
	own := map[string]map[string]bool{} // namespace -> the types declared in it
	names := map[string]bool{}          // every member name the repository declares
	props := map[string]bool{}          // and every property and field
	segments := map[string]bool{}       // the words of its namespaces
	byFile := map[string][]*Symbol{}
	for i := range syms {
		s := &syms[i]
		if strings.HasSuffix(s.File, ".cs") {
			byFile[s.File] = append(byFile[s.File], s)
			if s.Kind == "property" || s.Kind == "field" {
				props[s.Name] = true
			}
			if s.Kind == "method" || s.Kind == "function" {
				names[s.Name] = true
			}
		}
	}
	global := map[string][]csImport{} // project directory -> its global usings
	var projectDirs []string
	for _, p := range projects() {
		d := path.Dir(p)
		projectDirs = append(projectDirs, d)
		for _, m := range csprojUsing.FindAllStringSubmatch(strings.Join(read(p), "\n"), -1) {
			global[d] = append(global[d], csImport{ns: m[1]})
		}
	}
	sort.Slice(projectDirs, func(i, j int) bool { return len(projectDirs[i]) > len(projectDirs[j]) })
	projectOf := func(file string) string {
		for _, d := range projectDirs {
			if d == "." || strings.HasPrefix(file, d+"/") {
				return d
			}
		}
		return ""
	}
	local := map[string][]csImport{}
	for _, file := range files {
		if !ReadsDotNet(file) {
			continue
		}
		lines := read(file)
		if lines == nil || len(lines) > 30000 {
			continue
		}
		if isGeneratedCS(file, lines) {
			continue
		}
		f := newTextFile(file, lines)
		f.lang = "csharp"
		s := &csSource{textFile: f, code: csCode(f.text), alias: map[string]string{}}
		for _, m := range csNamespace.FindAllStringSubmatch(s.code, -1) {
			s.namespaces = append(s.namespaces, m[1])
		}
		for _, m := range csUsing.FindAllStringSubmatch(s.code, -1) {
			u := csImport{ns: m[4], alias: m[3]}
			if m[2] != "" { // using static Acme.Shared.Money
				if i := strings.LastIndexByte(m[4], '.'); i > 0 {
					u = csImport{ns: m[4][:i]}
				}
			}
			if m[1] != "" {
				d := projectOf(file)
				global[d] = append(global[d], u)
			} else {
				local[file] = append(local[file], u)
			}
		}
		for _, x := range byFile[file] {
			switch x.Kind {
			case "method", "function", "constructor", "property", "field", "variable", "const", "namespace", "event":
			default: // whatever else has members or values: class, record, enum, delegate, …
				if x.Parent != "" && x.Kind != "class" && x.Kind != "enum" && x.Kind != "struct" && x.Kind != "interface" && x.Kind != "record" {
					continue
				}
				for _, ns := range append(s.namespaces, "") {
					if own[ns] == nil {
						own[ns] = map[string]bool{}
					}
					own[ns][x.Name] = true
				}
			}
		}
		// The index has no enums: read the declarations from the text too.
		for _, m := range csTypeDecl.FindAllStringSubmatch(s.code, -1) {
			for _, ns := range append(s.namespaces, "") {
				if own[ns] == nil {
					own[ns] = map[string]bool{}
				}
				own[ns][m[1]] = true
			}
		}
		for _, m := range csEnumBody.FindAllStringSubmatch(s.code, -1) {
			for _, v := range csTypeWord.FindAllString(m[1], -1) {
				props[v] = true
			}
		}
		for _, ns := range s.namespaces {
			for _, part := range strings.Split(ns, ".") {
				segments[part] = true
			}
		}
		sources = append(sources, s)
	}
	// A repository may add a type or two of its own to a library's namespace.
	library := func(ns string) bool { return len(own[ns]) < 3 }
	var out []CSRef
	for _, s := range sources {
		visible, have := s.sees(append(append([]csImport{}, local[s.name]...), global[projectOf(s.name)]...))
		outside := len(s.alias) > 0
		for _, ns := range s.seen {
			outside = outside || library(ns)
		}
		if !outside {
			continue // it sees no namespace that could be a library's
		}
		uses := s.refs(own, csOwnNames{names, props, segments}, visible, byFile[s.name])
		if len(uses) == 0 {
			continue
		}
		out = append(out, uses...)
		for _, ns := range s.seen {
			if library(ns) {
				out = append(out, CSRef{Key: CSharpNamespaceKey(ns), File: s.name, Line: 1})
			}
		}
		aliased := map[string]bool{}
		for _, full := range s.alias {
			if ns := full[:strings.LastIndexByte(full, '.')]; !have[ns] {
				aliased[ns] = true
			}
		}
		for _, ns := range sortedNames(aliased) {
			out = append(out, CSRef{Key: CSharpNamespaceKey(ns), File: s.name, Line: 1})
		}
	}
	return out
}

// csImport is one using directive.
type csImport struct{ ns, alias string }

// sees works out which namespaces a file's simple names may be of: what it
// imports, and its own with those around it. The ones that may be a
// library's are kept in s.seen.
func (s *csSource) sees(imports []csImport) (visible []string, have map[string]bool) {
	have = map[string]bool{}
	add := func(ns string) {
		if ns == "" || have[ns] {
			return
		}
		have[ns] = true
		visible = append(visible, ns)
		if !csPlatform(ns) && len(s.seen) < 60 {
			s.seen = append(s.seen, ns)
		}
	}
	for _, u := range imports {
		if u.alias != "" {
			if strings.Contains(u.ns, ".") && !csPlatform(u.ns) {
				s.alias[u.alias] = u.ns
			}
			continue
		}
		add(u.ns)
	}
	for _, ns := range s.namespaces { // Acme.Orders sees Acme's types too
		for ns != "" {
			add(ns)
			i := strings.LastIndexByte(ns, '.')
			if i < 0 {
				break
			}
			ns = ns[:i]
		}
	}
	return visible, have
}

// csCode blanks the comments and strings of C# text, keeping offsets.
func csCode(text string) string {
	b := []byte(text)
	blank := func(from, to int) {
		for k := from; k < to && k < len(b); k++ {
			if b[k] != '\n' {
				b[k] = ' '
			}
		}
	}
	for i := 0; i < len(text); i++ {
		switch {
		case strings.HasPrefix(text[i:], "//"):
			e := strings.IndexByte(text[i:], '\n')
			if e < 0 {
				e = len(text) - i
			}
			blank(i, i+e)
			i += e
		case strings.HasPrefix(text[i:], "/*"):
			e := strings.Index(text[i+2:], "*/")
			if e < 0 {
				return string(b[:i])
			}
			blank(i, i+e+4)
			i += e + 3
		case text[i] == '\'':
			if i+2 < len(text) && text[i+2] == '\'' {
				blank(i, i+3)
				i += 2
			} else if i+3 < len(text) && text[i+1] == '\\' && text[i+3] == '\'' {
				blank(i, i+4)
				i += 3
			}
		case text[i] == '"':
			at := i
			for at > 0 && (text[at-1] == '$' || text[at-1] == '@') {
				at--
			}
			if strings.HasPrefix(text[i:], `"""`) {
				if e := strings.Index(text[i+3:], `"""`); e >= 0 {
					blank(i, i+e+6)
					i += e + 5
				}
				continue
			}
			if _, _, e, ok := csString(text, at); ok {
				blank(i, e)
				i = e - 1
			}
		}
	}
	return csDirective.ReplaceAllStringFunc(string(b), func(l string) string { return strings.Repeat(" ", len(l)) })
}

// csOwnNames are names a repository declares: methods, properties and
// fields, and the words of its namespaces.
type csOwnNames struct{ methods, props, segments map[string]bool }

func (s *csSource) refs(own map[string]map[string]bool, named csOwnNames, visible []string, syms []*Symbol) []CSRef {
	r := &csReader{csSource: s, own: own, named: named, visible: visible, syms: syms, enclosing: map[int]string{}, seen: map[string]bool{},
		test: csTestFile.MatchString("/" + s.name), vars: map[string][]csHeld{}, known: map[int]bool{}}
	r.types()
	r.members()
	r.made()
	r.extensions()
	return r.out
}

// csReader reads the uses in one file.
type csReader struct {
	*csSource
	own       map[string]map[string]bool
	named     csOwnNames
	visible   []string
	syms      []*Symbol
	enclosing map[int]string // line -> the symbol around it
	seen      map[string]bool
	// test: of a test, that it uses a thing is enough, so the first line of
	// each is kept.
	test  bool
	vars  map[string][]csHeld
	known map[int]bool // the member names whose type was found, by offset
	out   []CSRef
}

// csHeld is what a name is declared as, from an offset on.
type csHeld struct {
	at  int
	typ string
}

func (r *csReader) declared(name string) bool {
	if r.own[""][name] && len(r.namespaces) == 0 {
		return true
	}
	for _, ns := range r.visible {
		if r.own[ns][name] {
			return true
		}
	}
	return false
}

func (r *csReader) from(line int) string {
	if v, ok := r.enclosing[line]; ok {
		return v
	}
	var best *Symbol
	for _, x := range r.syms {
		if x.Line <= line && line <= x.End && x.Kind != "namespace" && (best == nil || x.Line >= best.Line) {
			best = x
		}
	}
	r.enclosing[line] = ""
	if best != nil {
		r.enclosing[line] = best.Qualified
	}
	return r.enclosing[line]
}

func (r *csReader) emit(at int, typ, member string) {
	line, name := r.line(at), typ
	if member != "" {
		name += "." + member
	}
	if full := r.alias[typ]; full != "" {
		name = full[strings.LastIndexByte(full, '.')+1:] + strings.TrimPrefix(name, typ)
	}
	id := name
	if !r.test {
		id += "\x00" + itoa(line)
	}
	if !r.seen[id] {
		r.seen[id] = true
		r.out = append(r.out, CSRef{Key: CSharpUseKey(name), File: r.name, Line: line, From: r.from(line)})
	}
}

// foreign reports whether a name may be a type of a library.
func (r *csReader) foreign(typ string) bool {
	if len(typ) > 1 && typ[0] == 'T' && typ[1] >= 'A' && typ[1] <= 'Z' && !strings.ContainsAny(typ[2:], "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return false // TResult: a type parameter
	}
	return len(typ) > 1 && typ[0] >= 'A' && typ[0] <= 'Z' && !csCommonTypes[typ] && (r.alias[typ] != "" || !r.declared(typ))
}

// imports reports whether a line is a using or a namespace: it names no type.
func (r *csReader) imports(at int) bool {
	l := strings.TrimSpace(strings.TrimPrefix(r.lines[r.line(at)-1], "\xef\xbb\xbf"))
	return strings.HasPrefix(l, "global using ") || strings.HasPrefix(l, "namespace ") ||
		strings.HasPrefix(l, "using ") && strings.HasSuffix(l, ";") && !strings.ContainsAny(l, "(") && !strings.HasPrefix(l, "using var ")
}

// types reads every place a type is named.
func (r *csReader) types() {
	// Types, wherever one is r.named.
	for _, x := range csTypeWord.FindAllStringIndex(r.code, -1) {
		word := r.code[x[0]:x[1]]
		if !r.foreign(word) || r.imports(x[0]) {
			continue
		}
		before := strings.TrimRight(r.code[max(0, x[0]-40):x[0]], " \t\n")
		if strings.HasSuffix(before, ".") || strings.HasSuffix(before, "namespace") || strings.HasSuffix(before, "using") {
			continue // a member, or part of a namespace
		}
		after := strings.TrimLeft(r.code[x[1]:min(len(r.code), x[1]+40)], " \t")
		if strings.HasPrefix(after, "(") && !strings.HasSuffix(before, "new") && !strings.HasSuffix(before, "[") && !strings.HasSuffix(before, ":") {
			continue // a method: a type is not called
		}
		if r.named.segments[word] && strings.HasPrefix(after, ".") {
			continue // the start of a qualified name of the repository's own
		}
		if r.named.props[word] && !(after != "" && (after[0] == '<' || after[0] == '>' || after[0] == '[' || after[0] == '?' || after[0] == '.' || after[0] == '_' || after[0] >= 'A' && after[0] <= 'Z' || after[0] >= 'a' && after[0] <= 'z')) {
			continue // a property, by where it stands
		}
		if strings.HasPrefix(after, "=") && !strings.HasPrefix(after, "==") && !strings.HasPrefix(after, "=>") {
			continue // a property being set
		}
		if strings.HasSuffix(before, "new") && (strings.HasPrefix(after, "(") || strings.HasPrefix(after, "{") || strings.HasPrefix(after, "<")) {
			continue // recorded below, as the constructor
		}
		r.emit(x[0], word, "")
	}
}

// members reads what is called or read on a value, by the type the value
// is declared with.
func (r *csReader) members() {
	// What each name is declared as.
	for _, x := range csDeclared.FindAllStringSubmatchIndex(r.code, -1) {
		typ, name := r.code[x[2]:x[3]], strings.TrimPrefix(r.code[x[4]:x[5]], "@")
		if name == "in" || name == "is" || name == "as" || name == "when" || name == "and" || name == "or" {
			continue
		}
		r.vars[name] = append(r.vars[name], csHeld{x[0], typ})
	}
	for _, x := range csVarNew.FindAllStringSubmatchIndex(r.code, -1) {
		r.vars[r.code[x[2]:x[3]]] = append(r.vars[r.code[x[2]:x[3]]], csHeld{x[0], r.code[x[4]:x[5]]})
	}
	typeOf := func(name string, at int) string {
		best := ""
		pos := -1
		for _, v := range r.vars[strings.TrimPrefix(name, "@")] {
			if (v.at <= at && v.at > pos) || pos < 0 {
				best, pos = v.typ, v.at
			}
		}
		return best
	}
	for _, x := range csMember.FindAllStringSubmatchIndex(r.code, -1) {
		recv, member := r.code[x[2]:x[3]], r.code[x[4]:x[5]]
		if r.imports(x[2]) {
			continue
		}
		if x[2] > 0 && strings.HasSuffix(strings.TrimRight(r.code[max(0, x[2]-6):x[2]], " \n\t"), ".") {
			continue // a.b.C: b is a member of something
		}
		typ := typeOf(recv, x[2])
		if typ == "" && recv[0] >= 'A' && recv[0] <= 'Z' && !r.named.segments[recv] {
			typ = recv // Money.Zero
		}
		if typ == "" {
			continue
		}
		r.known[x[4]] = true
		if r.foreign(typ) {
			r.emit(x[4], typ, member)
		}
	}
}

// made reads new: the constructor, and the members set in its braces.
func (r *csReader) made() {
	for _, x := range csNewType.FindAllStringSubmatchIndex(r.code, -1) {
		typ := r.code[x[2]:x[3]]
		if !r.foreign(typ) {
			continue
		}
		r.emit(x[2], typ, typ)
		open := x[4]
		if r.code[open] == '(' {
			end := blockEnd(r.code, open+1, noString)
			rest := r.code[min(end+1, len(r.code)):]
			trimmed := strings.TrimLeft(rest, " \t\n")
			if !strings.HasPrefix(trimmed, "{") {
				continue
			}
			open = len(r.code) - len(trimmed)
		}
		// new Money { Amount = 1, Currency = "USD" }
		body := r.code[open:min(len(r.code), blockEnd(r.code, open+1, noString))]
		depth := 0
		flat := []byte(body)
		for i := range flat {
			switch flat[i] {
			case '{', '(', '[':
				depth++
				if depth > 1 {
					flat[i] = ' '
				}
			case '}', ')', ']':
				depth--
			default:
				if depth > 1 {
					flat[i] = ' '
				}
			}
		}
		for _, m := range csInitMember.FindAllSubmatchIndex(flat, -1) {
			r.emit(open+m[2], typ, body[m[2]:m[3]])
		}
	}
}

// extensions reads the calls that may be to an extension method of a
// library: those on something else, and those on a value of .NET's.
func (r *csReader) extensions() {
	if r.test {
		return // assertions, most of them
	}
	// A call on something else may be an extension method of a library.
	for _, x := range csDotCall.FindAllStringSubmatchIndex(r.code, -1) {
		name := r.code[x[2]:x[3]]
		if !r.known[x[2]] && !r.named.methods[name] && !csCommonMembers[name] {
			r.emit(x[2], "~"+name, "")
		} else if r.known[x[2]] && !r.named.methods[name] && !csCommonMembers[name] {
			// services.AddShared(): services has a type of .NET's.
			if m := csMember.FindStringSubmatchIndex(r.code[max(0, x[0]-60):x[3]]); m != nil {
				r.emit(x[2], "~"+name, "")
			}
		}
	}
}

var csTestFile = regexp.MustCompile(`(?i)/[\w.\-]*tests?[\w.\-]*/|Tests?\.cs$|/testing/`)

func sortedNames(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func noString(string, int) (string, []string, int, bool) { return "", nil, 0, false }
