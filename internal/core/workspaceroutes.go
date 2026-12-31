package core

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkbundle"
	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/textsearch"
)

// Two services often share no code: one serves an HTTP route, the other
// calls it. No compiler connects the two, so change impact on a handler
// used to end at the repository's edge. The link server records routes and
// calls under one key (internal/boundary); this file asks it who calls the
// routes a changed method serves.
//
// A call is matched in one of two ways. By service name: a Feign client
// names the service it calls, and the service's configuration says what it
// registers as; the called path may then carry a prefix the serving code
// does not (a context path, a gateway). Or by method and path alone, when
// the call names a host or a property.
//
// Either way these callers are matched, not resolved: they are listed
// under their own heading, never counted as resolved sites, and never part
// of a completeness claim.

// servedRoute is an HTTP route a changed method serves.
type servedRoute struct {
	Key     string // http:GET /api/accounts/{}
	Name    string // GET /api/accounts/{accountId}
	Handler string // AccountController.get
	Service string // the name the handler's module registers under, "" when not configured
	// gRPC: the route is a method of a contract, and Contract its service
	// as the .proto names it ("" when the .proto is not in the repository).
	GRPC     bool
	Contract string
	// Message: a queue, a topic or a message type, which Handler takes, or
	// sends when Sends is set, or is when it is the type itself.
	Message bool
	Sends   bool
	// Table: a table the changed class Handler is mapped to, in Database
	// when the code says which.
	Table    bool
	Database string
	// Program: a COBOL program, called by its name.
	Program bool
	// Carries is set when the route is listed for a changed data type and
	// not for its handler: "takes OrderRequest", "gives Order".
	Carries string
}

// routeCall is one call to a served route, from another repository.
type routeCall struct {
	site   linkserver.Site
	named  bool   // the call names this service
	prefix string // what the called path has before the served one
	// via is set for a call that goes through a gateway: the called path is
	// the gateway's, and this rule leads to the service.
	via *passage
}

// routeMarker is what a file that declares typed HTTP routes has in it:
// a Spring or JAX-RS mapping, an ASP.NET attribute or Map call, a NestJS
// decorator.
var routeMarker = regexp.MustCompile(`Mapping\s*\(|@Path\s*\(|@(?:GET|POST|PUT|DELETE|PATCH)\b|\[Http(?:Get|Post|Put|Delete|Patch)|\.Map(?:Get|Post|Put|Delete|Patch)\s*\(|@(?:Get|Post|Put|Delete|Patch)\s*\(`)

// carrierFiles lists the files that name a changed data type and declare
// routes: a handler that takes or gives the type is in one of them. A
// handler names the type in its signature, which the callers graph does
// not always hold, so the files are found by their text.
func (h *Handler) carrierFiles(ctx context.Context, types map[string]bool) []string {
	seen := map[string]bool{}
	var out []string
	names := make([]string, 0, len(types))
	for name := range types {
		names = append(names, name)
	}
	sort.Strings(names)
	tree := boundary.OpenCheckout(h.Root)
	for _, name := range names {
		res := textsearch.Search(ctx, h.Root, `(^|[^\w$])`+regexp.QuoteMeta(name)+`($|[^\w$])`,
			textsearch.Options{Regex: true, CaseSensitive: true, MaxHits: 5000, MaxPerFile: 1, Timeout: 5 * time.Second})
		for _, hit := range res.Hits {
			file := filepath.ToSlash(hit.File)
			switch strings.ToLower(path.Ext(file)) {
			case ".java", ".cs", ".ts", ".tsx":
			default:
				continue
			}
			if seen[file] {
				continue
			}
			seen[file] = true
			if data, err := tree.ReadFile(file); err == nil && routeMarker.Match(data) {
				out = append(out, file)
			}
		}
	}
	sort.Strings(out)
	return out
}

// referringFiles lists the JavaScript files that may declare the route of
// a handler among syms. A handler is often named by a route in another
// file: router.get("/x", users.list). That file refers to the handler, so
// it is among the files of the handler's callers. A handler passed by
// reference is no call, so it has no caller: the lines that name it beside
// a route verb are searched for too.
func (h *Handler) referringFiles(ctx context.Context, syms, callers []grove.SymbolRecord) []string {
	var referring []string
	seenFile := map[string]bool{}
	for _, c := range callers {
		if boundary.ReadsNode(c.FilePath) && !seenFile[c.FilePath] {
			seenFile[c.FilePath] = true
			referring = append(referring, c.FilePath)
		}
	}
	names := map[string]bool{}
	for _, s := range syms {
		if (s.Kind == "function" || s.Kind == "method") && boundary.ReadsNode(s.FilePath) && s.Name != "" {
			names[s.Name] = true
		}
	}
	for name := range names {
		// The class is POSIX: grep reads `[^\w$]` as "not a backslash, a w
		// or a $", so "recreate" named a handler called create.
		res := textsearch.Search(ctx, h.Root, `\b(get|post|put|delete|patch|all|handler|route)\b.*[^[:alnum:]_$]`+regexp.QuoteMeta(name)+`\b`,
			textsearch.Options{Regex: true, CaseSensitive: true, MaxHits: 200, MaxPerFile: 20, Timeout: 5 * time.Second})
		for _, hit := range res.Hits {
			file := filepath.ToSlash(hit.File)
			if boundary.ReadsNode(file) && !seenFile[file] && len(referring) < 40 {
				seenFile[file] = true
				referring = append(referring, file)
			}
		}
	}
	sort.Strings(referring)
	return referring
}

// changedTypes is the data types among syms: a class, record, struct or
// interface, and the type of a changed field. carriers are the files whose
// routes may take or give one; typeSyms the symbols of the types' own
// files, which say whether a type holds data.
type changedTypes struct {
	names    map[string]bool
	carriers map[string]bool
	syms     []boundary.Symbol
}

func (h *Handler) changedTypes(ctx context.Context, syms []grove.SymbolRecord) changedTypes {
	ct := changedTypes{names: map[string]bool{}, carriers: map[string]bool{}}
	typeFiles := map[string]bool{}
	for _, s := range syms {
		name := ""
		switch s.Kind {
		case "class", "record", "struct", "interface":
			name = s.Name
		case "field", "property":
			name = s.ParentSymbol
			if i := strings.LastIndexAny(name, ".$"); i >= 0 {
				name = name[i+1:]
			}
		}
		if name != "" {
			ct.names[name] = true
			typeFiles[s.FilePath] = true
		}
	}
	if len(ct.names) == 0 {
		return ct
	}
	for _, f := range h.carrierFiles(ctx, ct.names) {
		ct.carriers[f] = true
	}
	if len(ct.carriers) == 0 {
		return ct
	}
	for f := range typeFiles {
		recs, err := h.Grove.FileSymbols(ctx, f)
		if err != nil {
			continue
		}
		for _, s := range recs {
			ct.syms = append(ct.syms, boundary.Symbol{Kind: s.Kind, Name: s.Name, Qualified: s.QualifiedName, Parent: s.ParentSymbol,
				File: s.FilePath, Line: s.Span.Start, End: s.Span.End})
		}
	}
	return ct
}

// routeLists holds the repository-wide file lists the extractors ask for,
// each read once and only when an extractor needs it.
type routeLists struct {
	root                                string
	specs, protos, projects, packages   []string
	web, raml                           []string
	gotWeb, gotRAML                     bool
	gotSpecs, gotProtos, gotProj, gotPk bool
	// inherited: by symbol, the mappings Java code takes from libraries.
	inherited    map[string][]boundary.Inherited
	gotInherited bool
}

// readInherited reads them from the index. Without them (an index from an
// older engine) a route mapped in a library is not found, as before.
func (l *routeLists) readInherited(ctx context.Context) {
	if l.gotInherited {
		return
	}
	l.gotInherited = true
	r, err := grove.OpenIndexReader(l.root)
	if err != nil {
		return
	}
	defer r.Close()
	all, err := r.InheritedMappings(ctx)
	if err != nil || len(all) == 0 {
		return
	}
	l.inherited = make(map[string][]boundary.Inherited, len(all))
	for id, list := range all {
		l.inherited[id] = linkbundle.BoundaryInherited(list)
	}
}

func (l *routeLists) Specs() []string {
	if !l.gotSpecs {
		l.specs, l.gotSpecs = boundary.SpecFiles(boundary.OpenCheckout(l.root)), true
	}
	return l.specs
}

func (l *routeLists) RAML() []string {
	if !l.gotRAML {
		l.raml, l.gotRAML = boundary.RAMLFiles(boundary.OpenCheckout(l.root)), true
	}
	return l.raml
}

func (l *routeLists) Protos() []string {
	if !l.gotProtos {
		l.protos, l.gotProtos = boundary.ProtoFiles(boundary.OpenCheckout(l.root)), true
	}
	return l.protos
}

func (l *routeLists) Projects() []string {
	if !l.gotProj {
		l.projects, l.gotProj = boundary.ProjectFiles(boundary.OpenCheckout(l.root)), true
	}
	return l.projects
}

func (l *routeLists) Web() []string {
	if !l.gotWeb {
		l.web, l.gotWeb = boundary.WebFiles(boundary.OpenCheckout(l.root)), true
	}
	return l.web
}

func (l *routeLists) Packages() []string {
	if !l.gotPk {
		l.packages, l.gotPk = boundary.PackageFiles(boundary.OpenCheckout(l.root)), true
	}
	return l.packages
}

// routesServed returns the HTTP routes and gRPC methods the methods among
// syms serve, read from each method's file as it is on disk, and the HTTP
// routes that take or give a data type among syms.
func (h *Handler) routesServed(ctx context.Context, syms, callers []grove.SymbolRecord) []servedRoute {
	if h.Grove == nil {
		return nil
	}
	changed := map[string]map[string]bool{} // file -> qualified names
	for _, s := range syms {
		// Which extractor reads the file is up to routesOfFile.
		if (s.Kind == "method" || s.Kind == "function") && (s.Language == "java" || boundary.ReadsGRPC(s.FilePath) || boundary.ReadsRoutes(s.FilePath) || boundary.ReadsMessages(s.FilePath)) {
			if changed[s.FilePath] == nil {
				changed[s.FilePath] = map[string]bool{}
			}
			changed[s.FilePath][s.QualifiedName] = true
		}
	}
	types := h.changedTypes(ctx, syms)
	if len(changed) == 0 && len(types.carriers) == 0 {
		return nil
	}
	files := make([]string, 0, len(changed)+len(types.carriers))
	for f := range changed {
		files = append(files, f)
	}
	for f := range types.carriers {
		if changed[f] == nil {
			files = append(files, f)
		}
	}
	sort.Strings(files)
	referring := h.referringFiles(ctx, syms, callers)
	lists := &routeLists{root: h.Root}
	var out []servedRoute
	seen := map[string]bool{}
	for _, file := range files {
		found := h.routesOfFile(ctx, file, referring, lists, changed[file], types)
		for _, e := range found.Endpoints {
			if boundary.IsMessageKey(e.Key) {
				// Both ends of a message are of interest: what sends it has
				// receivers elsewhere, and what takes it senders.
				if id := e.Role + e.Key + "\x00" + e.From; changed[file][e.From] && !seen[id] {
					seen[id] = true
					out = append(out, servedRoute{Key: e.Key, Name: e.Path, Handler: e.From, Message: true, Sends: e.Role == boundary.Calls})
				}
				continue
			}
			if e.Role != boundary.Serves || seen[e.Key+"\x00"+e.From] {
				continue
			}
			carries := ""
			if !changed[file][e.From] {
				if carries = carried(e.Shape, types.names); carries == "" || strings.HasPrefix(e.Key, "grpc:") {
					continue
				}
			}
			seen[e.Key+"\x00"+e.From] = true
			r := servedRoute{Key: e.Key, Name: e.Method + " " + e.Path, Handler: e.From, Service: e.Service, Carries: carries}
			if strings.HasPrefix(e.Key, "grpc:") {
				r.GRPC, r.Contract, r.Name = true, e.Contract, e.Path
				if e.Contract != "" {
					r.Name = e.Contract + "/" + e.Method
				}
			}
			out = append(out, r)
		}
	}
	return out
}

// routesOfFile reads what one file serves, with each extractor that reads
// its language. changed are the file's changed methods; when the file is
// read for a changed data type every method is offered, and each route's
// contract is read.
func (h *Handler) routesOfFile(ctx context.Context, file string, referring []string, lists *routeLists, changed map[string]bool, types changedTypes) boundary.Result {
	var found boundary.Result
	recs, err := h.Grove.FileSymbols(ctx, file)
	if err != nil {
		return found
	}
	tree := boundary.OpenCheckout(h.Root)
	read := func(file string) []string {
		data, err := tree.ReadFile(file)
		if err != nil {
			return nil
		}
		return strings.Split(string(data), "\n")
	}
	java := languageOfFile(file) == "java"
	if java {
		lists.readInherited(ctx)
	}
	symbol := func(s grove.SymbolRecord) boundary.Symbol {
		return boundary.Symbol{Kind: s.Kind, Name: s.Name, Qualified: s.QualifiedName, Parent: s.ParentSymbol,
			File: s.FilePath, Line: s.Span.Start, End: s.Span.End, Annotations: s.Annotations, Inherited: lists.inherited[s.ID]}
	}
	bsyms := make([]boundary.Symbol, 0, len(recs))
	for _, s := range recs {
		bsyms = append(bsyms, symbol(s))
	}
	if java {
		found = boundary.Java(bsyms, nil, read)
		// A handler of a generated API has no annotation: its route is in
		// the repository's OpenAPI document. Only the changed methods are
		// offered, so the documents are read only when one may be a handler.
		var offered []boundary.Symbol
		for _, s := range bsyms {
			if s.Kind == "class" || (s.Kind == "method" && (changed[s.Qualified] || types.carriers[file])) {
				offered = append(offered, s)
			}
		}
		of := boundary.RAML(lists.RAML, offered, read, read)
		of.OfFile(file)
		found.Merge(of)
		if boundary.MayHandleAPI(offered, read) {
			// Which of an operation's handlers this file has depends on the
			// others: the controllers of an API's other versions.
			offered = append(offered, h.sameNamed(ctx, file, offered, symbol)...)
			of := boundary.OpenAPI(lists.Specs, offered, read)
			of.OfFile(file)
			found.Merge(of)
		}
	}
	if boundary.ReadsNode(file) {
		nodeFiles := []string{file}
		for _, f := range referring {
			if f != file {
				nodeFiles = append(nodeFiles, f)
			}
		}
		found.Merge(boundary.NodePartial(nodeFiles, func() []string { return boundary.NodeFiles(boundary.OpenCheckout(h.Root)) }, lists.Packages, bsyms, read))
	}
	if boundary.ReadsRoutes(file) {
		found.Merge(h.scriptRoutes(ctx, file, bsyms, recs, changed, read))
	}
	if boundary.ReadsDotNet(file) {
		found.Merge(boundary.DotNetPartial([]string{file}, func() []string { return boundary.CSharpFiles(boundary.OpenCheckout(h.Root)) }, lists.Projects, bsyms, read))
	}
	if boundary.ReadsMessages(file) {
		found.Merge(boundary.Messages([]string{file}, bsyms, read))
	}
	found.Merge(boundary.GRPC(lists.Protos, h.withGoPackage(file), bsyms, nil, read, read, true))
	if java {
		found.Merge(boundary.Servlets(lists.Web, bsyms, read))
		found.PlaceServlets(lists.Web, h.applicationPaths(ctx, found, bsyms, symbol), read)
	}
	found.DropTests()
	for i := range found.Endpoints {
		// The name the callers' settings lead to, when it registers none.
		if e := &found.Endpoints[i]; e.Role == boundary.Serves && e.Service == "" && strings.HasPrefix(e.Key, "http:") {
			if e.Service = e.Called; e.Service == "" {
				repo := linkbundle.LocalRepoName(h.Root)
				e.Service = boundary.ServiceName(repo[strings.LastIndexByte(repo, '/')+1:])
			}
		}
	}
	if types.carriers[file] {
		boundary.Shapes(&found, append(append([]boundary.Symbol{}, bsyms...), types.syms...), read)
	}
	return found
}

// applicationPaths adds to a file's symbols the repository's JAX-RS
// application classes, when the file serves JAX-RS routes: their path
// precedes every resource's.
func (h *Handler) applicationPaths(ctx context.Context, found boundary.Result, bsyms []boundary.Symbol, symbol func(grove.SymbolRecord) boundary.Symbol) []boundary.Symbol {
	for _, e := range found.Endpoints {
		if e.Framework != "jax-rs" {
			continue
		}
		recs, err := h.Grove.SearchSymbols(ctx, "ApplicationPath", 50)
		if err != nil {
			return bsyms
		}
		for _, r := range recs {
			if r.Kind == "class" && r.Language == "java" {
				bsyms = append(bsyms, symbol(r))
			}
		}
		return bsyms
	}
	return bsyms
}

// sameNamed are the methods elsewhere in the repository named as one of the
// methods offered from file, with their classes.
func (h *Handler) sameNamed(ctx context.Context, file string, offered []boundary.Symbol, symbol func(grove.SymbolRecord) boundary.Symbol) []boundary.Symbol {
	names, files := map[string]bool{}, map[string]map[string]bool{}
	for _, s := range offered {
		if s.Kind != "method" || names[s.Name] {
			continue
		}
		names[s.Name] = true
		recs, err := h.Grove.SearchSymbols(ctx, s.Name, 200)
		if err != nil {
			continue
		}
		for _, r := range recs {
			if r.Name == s.Name && r.Kind == "method" && r.Language == "java" && r.FilePath != file {
				if files[r.FilePath] == nil {
					files[r.FilePath] = map[string]bool{}
				}
				files[r.FilePath][r.Name] = true
			}
		}
	}
	var out []boundary.Symbol
	for f, methods := range files {
		recs, err := h.Grove.FileSymbols(ctx, f)
		if err != nil {
			continue
		}
		for _, r := range recs {
			if r.Kind == "class" || r.Kind == "method" && methods[r.Name] {
				out = append(out, symbol(r))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out
}

// scriptRoutes reads the routes of a Go, Python or Rust file's functions.
// They are often registered elsewhere, so the files that register routes
// are read too, with every function that shares a changed one's name: a
// route that names handlers.List is not users.List.
func (h *Handler) scriptRoutes(ctx context.Context, file string, bsyms []boundary.Symbol, recs []grove.SymbolRecord, changed map[string]bool, read func(string) []string) boundary.Result {
	may := false
	names := map[string]bool{}
	for _, s := range recs {
		if changed[s.QualifiedName] && boundary.TakesRequest(file, s.Signature) {
			may = true
			names[s.Name] = true
		}
	}
	if !may {
		return boundary.Result{}
	}
	files := []string{file}
	syms := append([]boundary.Symbol{}, bsyms...)
	have := map[string]bool{file: true}
	add := func(recs []grove.SymbolRecord) {
		for _, s := range recs {
			syms = append(syms, boundary.Symbol{Kind: s.Kind, Name: s.Name, Qualified: s.QualifiedName, Parent: s.ParentSymbol, File: s.FilePath, Line: s.Span.Start, End: s.Span.End})
		}
	}
	for _, f := range boundary.RouteFiles(h.Root, file) {
		if have[f] {
			continue
		}
		have[f] = true
		files = append(files, f)
		if recs, err := h.Grove.FileSymbols(ctx, f); err == nil {
			add(recs)
		}
	}
	for name := range names {
		recs, err := h.Grove.SearchSymbols(ctx, name, 500)
		if err != nil {
			continue
		}
		var same []grove.SymbolRecord
		for _, s := range recs {
			if s.Name == name && !have[s.FilePath] && boundary.ReadsRoutes(s.FilePath) {
				same = append(same, s)
			}
		}
		for _, s := range same {
			files = append(files, s.FilePath)
		}
		add(same)
	}
	found := boundary.Scripts(files, func() []string { return boundary.ModuleFiles(boundary.OpenCheckout(h.Root)) }, syms, read)
	repo := linkbundle.LocalRepoName(h.Root)
	for i := range found.Endpoints {
		if e := &found.Endpoints[i]; e.Role == boundary.Serves && e.Service == "" {
			e.Service = boundary.ServiceName(repo[strings.LastIndexByte(repo, '/')+1:])
		}
	}
	return found
}

// carried says how a route's contract names one of the changed types:
// "takes OrderRequest", "gives Order", or "" when it names none.
func carried(s *boundary.Shape, types map[string]bool) string {
	if s == nil {
		return ""
	}
	names := make([]string, 0, len(types))
	for name := range types {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		switch takes, gives := s.Carries(name); {
		case takes && gives:
			return "takes and gives " + name
		case takes:
			return "takes " + name
		case gives:
			return "gives " + name
		}
	}
	return ""
}

// withGoPackage is a Go file with the other files of its package: the
// struct that says which gRPC service a handler's type implements may be
// declared in any of them.
func (h *Handler) withGoPackage(file string) []string {
	files := []string{file}
	if !strings.HasSuffix(file, ".go") {
		return files
	}
	dir := path.Dir(file)
	entries, err := os.ReadDir(filepath.Join(h.Root, filepath.FromSlash(dir)))
	if err != nil {
		return files
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || path.Join(dir, name) == file {
			continue
		}
		if boundary.ReadsGRPC(name) {
			files = append(files, path.Join(dir, name))
		}
	}
	return files
}

// addRouteCallers extends a cross-repository answer with the callers of
// the routes the changed methods serve, or the changed data types travel
// over, as the link server records them. Without a link server, or when
// nothing changed is served, the answer is left as it was.
func (h *Handler) addRouteCallers(ctx context.Context, ans *linkedAnswer, syms, callers []grove.SymbolRecord) (asked bool) {
	if h.Cfg == nil || h.Cfg.WorkspaceServer == "" {
		return false
	}
	routes := append(append(h.routesServed(ctx, syms, callers), messageTypes(syms)...), h.mappedTables(ctx, syms)...)
	routes = append(routes, changedPrograms(syms)...)
	if len(routes) == 0 {
		return false
	}
	// HTTP routes and gRPC methods are asked about apart: each has its own
	// way of matching, and its own sentence about what was covered.
	var lines, scopes []string
	var repos []LinkedRepo
	for _, grpc := range []bool{false, true} {
		var kind []servedRoute
		for _, r := range routes {
			if r.GRPC == grpc && !r.Message && !r.Table && !r.Program {
				kind = append(kind, r)
			}
		}
		if len(kind) == 0 {
			continue
		}
		l, rs, scope := h.routeCallers(ctx, h.Cfg.WorkspaceServer, kind)
		lines, repos, scopes = append(lines, l...), append(repos, rs...), append(scopes, scope)
	}
	l, rs, scope := h.messageEnds(ctx, h.Cfg.WorkspaceServer, routes)
	lines, repos = append(lines, l...), append(repos, rs...)
	if scope != "" {
		scopes = append(scopes, scope)
	}
	l, rs, scope = h.tableUses(ctx, h.Cfg.WorkspaceServer, routes)
	lines, repos = append(lines, l...), append(repos, rs...)
	if scope != "" {
		scopes = append(scopes, scope)
	}
	l, rs, scope = h.programCallers(ctx, h.Cfg.WorkspaceServer, routes)
	lines, repos = append(lines, l...), append(repos, rs...)
	if scope != "" {
		scopes = append(scopes, scope)
	}
	if len(scopes) == 0 {
		return false // a class that is no message, as far as is recorded
	}
	scope = strings.Join(scopes, "; ")
	ans.lines = append(ans.lines, lines...)
	for _, r := range repos {
		merged := false
		for i := range ans.repos {
			if ans.repos[i].Source == "server" && ans.repos[i].ID == r.ID && ans.repos[i].Commit == r.Commit {
				ans.repos[i].Sites = append(ans.repos[i].Sites, r.Sites...)
				merged = true
			}
		}
		if !merged {
			ans.repos = append(ans.repos, r)
		}
	}
	// The server was asked after all.
	ans.scope = strings.TrimSuffix(strings.TrimSuffix(ans.scope, serverNotAsked), "; ")
	if ans.scope != "" {
		ans.scope += "; "
	}
	ans.scope += scope
	return true
}

func routeNames(routes []servedRoute) string {
	var names []string
	seen := map[string]bool{}
	for _, r := range routes {
		if !seen[r.Name] {
			seen[r.Name] = true
			names = append(names, r.Name)
		}
	}
	return strings.Join(names, ", ")
}

// routeCallers asks the server who calls routes.
func (h *Handler) routeCallers(ctx context.Context, server string, routes []servedRoute) (lines []string, repos []LinkedRepo, scope string) {
	names := routeNames(routes)
	what, how, limit := "HTTP callers of ", "matched by service name or by method and path", "only clients of a supported library with a path written in the code are recorded"
	proto, records := "HTTP", "HTTP routes"
	if routes[0].GRPC {
		what, how, limit = "gRPC callers of ", "matched by the contract's service and method name", "only calls on a generated client or stub are recorded"
		proto, records = "gRPC", "gRPC methods"
	}
	req := linkserver.ConsumersRequest{}
	seen := map[string]bool{}
	for _, r := range routes {
		for _, k := range append(keysCalled(r.Key), serviceKeyOf(r)) {
			if k != "" && !seen[k] {
				seen[k] = true
				req.Keys = append(req.Keys, k)
			}
		}
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// The same routes as a gateway's callers ask for them.
	var defErr error
	define := cachedDefine(rctx, server, &defErr)
	settings := newSettingResolver(define)
	if svc := settings.repoService(linkbundle.LocalRepoName(h.Root)); svc != "" {
		routes = slices.Clone(routes)
		for i := range routes {
			if !routes[i].GRPC && !boundary.IsNamedKey(routes[i].Key) {
				routes[i].Service = svc // as the organisation calls it
				if k := serviceKeyOf(routes[i]); !seen[k] {
					seen[k] = true
					req.Keys = append(req.Keys, k)
				}
			}
		}
	}
	ways := newGateways(define)
	public := map[string][]passage{} // served key -> its public ones
	rules := map[string]bool{}
	for _, r := range routes {
		if _, done := public[r.Key]; done || r.GRPC {
			continue
		}
		public[r.Key] = ways.publicRoutes(r.Service, r.Key)
		for _, p := range public[r.Key] {
			rules[p.rule.at()] = true
			if !seen[p.key] {
				seen[p.key] = true
				req.Keys = append(req.Keys, p.key)
			}
		}
	}
	moreSettings := 0
	for _, r := range routes {
		if r.GRPC || boundary.IsNamedKey(r.Key) {
			continue
		}
		keys, more := settings.keysTo(r.Service)
		moreSettings += more
		for _, k := range keys {
			if !seen[k] {
				seen[k] = true
				req.Keys = append(req.Keys, k)
			}
		}
	}
	// Only this repository is left out: a linked checkout's index holds no
	// HTTP calls, so its upload is the record of them.
	for _, pkg := range grove.ManifestPackages(h.Root) {
		req.ExcludePackages = append(req.ExcludePackages, pkg.Ecosystem+":"+pkg.Name)
	}
	resp, err := linkserver.AskConsumers(rctx, server, req)
	if err != nil {
		return nil, nil, fmt.Sprintf("%s%s: server NOT REACHED (%v), not searched", what, names, err)
	}
	if resp.Boundaries == nil {
		return nil, nil, fmt.Sprintf("%s%s: not searched, this link server does not record %s (upgrade it)", what, names, records)
	}
	self := linkbundle.LocalRepoName(h.Root)
	calls, with, elsewhere := 0, 0, 0
	printed := map[string]bool{}
	matched := make([]map[string][]routeCall, len(resp.Repos))
	for i, repo := range resp.Repos {
		if repo.Repo != self {
			sites := settings.settle(repo.Repo, callsOut(repo.Sites))
			matched[i] = matchRouteCalls(sites, routes)
			addGatewayCalls(ways, matched[i], sites, routes, public)
			elsewhere += dropOthers(ways, matched[i], routes, self)
			if len(matched[i]) > 0 {
				with++
			}
		}
	}
	for _, r := range routes {
		if printed[r.Key] {
			continue // a second handler of the same route: listed once
		}
		printed[r.Key] = true
		var body []string
		pathOnly := false
		for i, repo := range resp.Repos {
			found := matched[i][r.Key]
			if len(found) == 0 {
				continue
			}
			l, lr := routeRepoLines(repo, r, found)
			body = append(body, l...)
			repos = append(repos, lr)
			calls += len(found)
			for _, c := range found {
				pathOnly = pathOnly || (!c.named && c.via == nil)
			}
		}
		if len(body) == 0 {
			continue
		}
		served := r.Handler
		if r.Carries != "" {
			served += ", which " + r.Carries
		}
		lines = append(lines, fmt.Sprintf("// %s%s (served by %s), %s, not resolved by a compiler:", what, r.Name, served, how))
		if pathOnly {
			if also := h.alsoServedBy(rctx, server, r.Key, self); also != "" {
				if r.GRPC {
					lines = append(lines, "// a service and method of that name is also served by "+also+": a call below that does not name this contract may be to that one")
				} else {
					lines = append(lines, "// the same method and path is also served by "+also+": a call below that does not name this service may be to that one")
				}
			}
		}
		lines = append(lines, body...)
	}
	scope = fmt.Sprintf("%s%s: %d call(s) in %d of %d uploaded repositories, %s; %s", what, names, calls, with, resp.Searched, how, limit)
	scope += routeScope{defErr, len(rules), moreSettings, elsewhere, resp.Boundaries.Without, proto}.String()
	scope += notSearched(resp.Unreadable, resp.Damaged)
	return lines, repos, scope
}

// routeScope is what a list of a route's callers does not cover, or says
// beside it.
type routeScope struct {
	defErr       error // the server did not say what gateways there are
	rules        int   // gateway rules that lead to the routes
	moreSettings int   // settings that were not asked about
	elsewhere    int   // calls that are to another service
	without      int   // repositories uploaded before calls were recorded
	proto        string
}

func (r routeScope) String() (out string) {
	if r.defErr != nil {
		out += fmt.Sprintf("; gateway rules: server NOT REACHED (%v), so callers through a gateway are not listed", r.defErr)
	}
	if r.rules > 0 {
		out += fmt.Sprintf("; also asked for by the path of %d gateway rule(s) that lead here", r.rules)
	}
	if r.moreSettings > 0 {
		out += fmt.Sprintf("; %d more settings lead to this service, and calls through them were not searched for", r.moreSettings)
	}
	if r.elsewhere > 0 {
		out += fmt.Sprintf("; %d call(s) of the same method and path name another service that serves it, not listed", r.elsewhere)
	}
	if r.without > 0 {
		out += fmt.Sprintf("; %d of them uploaded without %s calls (an older prism), not searched", r.without, r.proto)
	}
	return out
}

// httpVerbs are the methods a call names.
var httpVerbs = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"}

// keysCalled are the keys the calls to a route are under. A route that
// takes any method is called with one.
func keysCalled(key string) []string {
	keys := []string{key}
	if path, any := strings.CutPrefix(key, "http:* "); any {
		for _, v := range httpVerbs {
			keys = append(keys, "http:"+v+" "+path)
		}
	}
	return keys
}

// keysServing are the keys the routes that take a call are under.
func keysServing(key string) []string {
	if _, path, ok := strings.Cut(strings.TrimPrefix(key, "http:"), " "); ok && strings.HasPrefix(key, "http:") && !strings.HasPrefix(key, "http:* ") {
		return []string{key, "http:* " + path}
	}
	return []string{key}
}

func serviceKeyOf(r servedRoute) string {
	if r.Service == "" {
		return ""
	}
	return boundary.ServiceKey(r.Service)
}

// callsOut leaves out a repository's calls to its own routes: to the
// others they are none, though the same method and path is served there.
func callsOut(sites []linkserver.Site) []linkserver.Site {
	out := make([]linkserver.Site, 0, len(sites))
	for _, st := range sites {
		if !st.Own || !strings.HasPrefix(st.Key, "http:") {
			out = append(out, st)
		}
	}
	return out
}

// matchRouteCalls sorts one repository's sites by the served route each
// one calls. A call that names the service arrives twice: under the
// route's key when its path is the served one, and under the service's
// key with its own route, which may be the served route below a prefix.
func matchRouteCalls(sites []linkserver.Site, routes []servedRoute) map[string][]routeCall {
	out := map[string][]routeCall{}
	at := map[string]int{} // route key, file, line -> index in out[route key]
	id := func(key string, st linkserver.Site) string {
		return fmt.Sprintf("%s\x00%s\x00%d", key, st.File, st.Line)
	}
	contracts := map[string]string{} // gRPC key -> the contract this repository serves it under
	under := map[string]string{}     // a called key -> the route that takes any method
	for _, r := range routes {
		if r.GRPC {
			contracts[r.Key] = r.Contract
		}
		for _, k := range keysCalled(r.Key)[1:] {
			under[k] = r.Key
		}
	}
	for _, r := range routes {
		delete(under, r.Key) // served by its own method
	}
	for _, st := range sites {
		switch {
		case strings.HasPrefix(st.Key, "http:"):
			key := st.Key
			if any := under[key]; any != "" {
				key = any
			}
			at[id(key, st)] = len(out[key])
			out[key] = append(out[key], routeCall{site: st})
		case boundary.IsNamedKey(st.Key):
			out[st.Key] = append(out[st.Key], routeCall{site: st})
		case strings.HasPrefix(st.Key, "grpc:"):
			// The key is the service's simple name. A caller that knows
			// the contract names its package: another package is another
			// service, the same one is this contract.
			mine, theirs := contracts[st.Key], linkserver.CleanName(st.Target, 256)
			if mine != "" && theirs != "" && mine != theirs {
				continue
			}
			out[st.Key] = append(out[st.Key], routeCall{site: st, named: mine != "" && mine == theirs})
		}
	}
	done := map[string]bool{}
	for _, st := range sites {
		if !strings.HasPrefix(st.Key, "httpsvc:") {
			continue
		}
		called := linkserver.CleanName(st.Route, 1024)
		for _, r := range routes {
			if serviceKeyOf(r) != st.Key || done[id(r.Key, st)] {
				continue
			}
			prefix, ok := boundary.Under(called, r.Key)
			if !ok {
				continue
			}
			done[id(r.Key, st)] = true
			if i, exact := at[id(r.Key, st)]; exact {
				out[r.Key][i].named = true
				continue
			}
			out[r.Key] = append(out[r.Key], routeCall{site: st, named: true, prefix: prefix})
		}
	}
	for key, calls := range out {
		if boundary.OfEveryService(key) {
			if calls = slices.DeleteFunc(calls, func(c routeCall) bool { return !c.named }); len(calls) == 0 {
				delete(out, key)
				continue
			}
			out[key] = calls
		}
	}
	return out
}

// addGatewayCalls adds to one repository's matched calls those that ask for
// a route by a gateway's path. A call that names a service which serves
// that very path is to that service, not through the gateway.
func addGatewayCalls(ways *gateways, matched map[string][]routeCall, sites []linkserver.Site, routes []servedRoute, public map[string][]passage) {
	// What matched by a gateway's path alone is not a call to that path here.
	asked := map[string]bool{}
	for _, r := range routes {
		asked[r.Key] = true
	}
	for k := range matched {
		if !asked[k] {
			delete(matched, k)
		}
	}
	done := map[string]bool{}
	for _, r := range routes {
		for i := range public[r.Key] {
			p := public[r.Key][i]
			for _, st := range sites {
				id := r.Key + "\x00" + st.File + "\x00" + fmt.Sprint(st.Line)
				if st.Key != p.key || done[id] || !ways.takes(p, st.Target) || servedAs(ways.define, p.key, st.Target, "") {
					continue
				}
				done[id] = true
				matched[r.Key] = append(matched[r.Key], routeCall{site: st, via: &p})
			}
		}
	}
}

// dropOthers takes out the calls that name another service which serves
// the same method and path: they are to that one. A name that no other
// upload serves the route under decides nothing, and the call stays. So do
// all calls when it is not known which upload is this repository (self), or
// what this service is called: the other one may be this one.
func dropOthers(ways *gateways, matched map[string][]routeCall, routes []servedRoute, self string) (dropped int) {
	for key, calls := range matched {
		if !strings.HasPrefix(key, "http:") || !slices.ContainsFunc(ways.define(key).Repos, func(r linkserver.RepoDefs) bool { return r.Repo == self && len(r.Defs) > 0 }) {
			continue
		}
		own := map[string]bool{}
		for _, r := range routes {
			if r.Key == key {
				own[strings.ToLower(r.Service)] = true
			}
		}
		for _, r := range ways.define(key).Repos {
			for _, d := range r.Defs {
				if r.Repo == self {
					own[strings.ToLower(deployedAs(d))] = true
				}
			}
		}
		if own[""] {
			continue
		}
		kept := slices.DeleteFunc(calls, func(c routeCall) bool {
			if c.named || c.via != nil || own[boundary.ServiceName(c.site.Target)] {
				return false
			}
			return hostOfAnother(ways, c.site, own) ||
				slices.ContainsFunc(keysServing(c.site.Key), func(k string) bool { return servedAs(ways.define, k, c.site.Target, self) })
		})
		dropped += len(calls) - len(kept)
		if matched[key] = kept; len(kept) == 0 {
			delete(matched, key)
		}
	}
	return dropped
}

// hostOfAnother reports whether a call names a host for which a gateway has
// rules, and those lead to other services that are uploaded and serve it.
func hostOfAnother(ways *gateways, st linkserver.Site, own map[string]bool) bool {
	through := ways.services(st.Key, st.Target)
	for _, p := range through {
		to := boundary.ServiceName(p.rule.Target)
		if !p.sure || to == "" || own[to] || !servedAs(ways.define, p.key, to, "") {
			return false
		}
	}
	return len(through) > 0
}

// servedAs reports whether an uploaded repository other than except serves
// key under the service name a call names.
func servedAs(define definer, key, target, except string) bool {
	name := boundary.ServiceName(target)
	if name == "" {
		return false
	}
	for _, r := range define(key).Repos {
		if except != "" && r.Repo == except {
			continue
		}
		for _, d := range r.Defs {
			if strings.EqualFold(d.Service, name) {
				return true
			}
		}
	}
	return false
}

// bySetting says which setting a call's address is, and where it is given.
func bySetting(st linkserver.Site) string {
	if st.Setting == "" {
		return ""
	}
	s := " by " + linkserver.CleanName(st.Setting, 256)
	if st.SetIn != "" {
		s += ", set at " + linkserver.CleanName(st.SetIn, 1024)
	}
	return s
}

// routeRepoLines prints one uploaded repository's calls to a route.
func routeRepoLines(repo linkserver.RepoSites, r servedRoute, found []routeCall) (lines []string, lr LinkedRepo) {
	repo.Repo, repo.SHA, repo.Ref = linkserver.CleanName(repo.Repo, 256), linkserver.CleanName(repo.SHA, 128), linkserver.CleanName(repo.Ref, 256)
	repo.Created = linkserver.CleanName(repo.Created, 64)
	sha := repo.SHA
	if len(sha) > 8 {
		sha = sha[:8]
	}
	header := fmt.Sprintf("// repo %s@%s", repo.Repo, sha)
	if repo.Ref != "" {
		header += " (" + repo.Ref + ")"
	}
	header += "  from the server, not checked out"
	lr = LinkedRepo{ID: repo.Repo, Source: "server", Commit: repo.SHA, Ref: repo.Ref, State: "route-matched", Sites: []LinkedSite{}}
	if day, _, ok := strings.Cut(repo.Created, "T"); ok {
		header += "  uploaded " + day
		lr.Note = "uploaded " + day
	}
	lines = append(lines, header)
	for _, c := range found {
		st := c.site
		st.Text = linkserver.CleanLine(st.Text, "")
		st.File, st.From = linkserver.CleanName(st.File, 1024), linkserver.CleanName(st.From, 512)
		st.Target, st.Via = linkserver.CleanName(st.Target, 256), linkserver.CleanName(st.Via, 64)
		detail := r.Name
		tag := "  [HTTP call"
		if r.GRPC {
			tag = "  [gRPC call"
		}
		if r.Message {
			tag = "  [sends the message"
		}
		if r.Program {
			tag = "  [calls the program"
		}
		if st.Via != "" {
			tag += ", " + st.Via
		}
		switch {
		case r.GRPC && c.named:
			tag += ", this contract"
		case r.GRPC:
			tag += ", by service and method name"
		case st.Target != "" && c.named:
			tag += ", to " + st.Target + ", this service" + bySetting(st)
		case st.Target != "":
			tag += ", to " + st.Target + bySetting(st)
		case c.named:
			tag += ", this service"
		}
		if c.prefix != "" {
			tag += ", under " + c.prefix
			detail += " under " + c.prefix
		}
		if c.via != nil {
			_, asked, _ := strings.Cut(c.via.key, " ")
			tag += ", as " + asked + " " + c.via.how()
			detail += " as " + asked + " through a gateway"
			if c.via.rule.Via == boundary.BasePathVia {
				detail = r.Name + " as " + asked + " under the service's base path"
			}
		}
		tag += "]"
		if st.Test {
			tag += "  [test]"
		}
		from := ""
		if st.From != "" {
			from = "  [in " + st.From + "]"
		}
		lr.Sites = append(lr.Sites, LinkedSite{File: st.File, Line: st.Line, Text: st.Text, From: st.From, Evidence: "route-match", Detail: detail, Test: st.Test})
		lines = append(lines, fmt.Sprintf("  %s:%s:%d: %s%s%s", repo.Repo, st.File, st.Line, st.Text, from, tag))
	}
	return lines, lr
}

// alsoServedBy names the other uploaded repositories that serve key. A
// path alone does not say which service a call goes to.
func (h *Handler) alsoServedBy(ctx context.Context, server, key, self string) string {
	ans, err := linkserver.AskDefine(ctx, server, key)
	if err != nil {
		return ""
	}
	var others []string
	for _, r := range ans.Repos {
		if r.Repo == self || len(r.Defs) == 0 {
			continue
		}
		name := linkserver.CleanName(r.Repo, 256)
		if sym := linkserver.CleanName(r.Defs[0].Symbol, 1024); sym != "" {
			name += " (" + linkserver.KeyLeafPath(sym) + ")"
		}
		others = append(others, name)
	}
	sort.Strings(others)
	return strings.Join(others, ", ")
}
