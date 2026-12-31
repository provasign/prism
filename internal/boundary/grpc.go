package boundary

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// gRPC is the easy boundary: the contract is a .proto file, the name on
// the wire is the service and method it declares, and every language's
// generated code keeps those names. So a served method and a call to it
// meet on "grpc:<Service>/<Method>" whatever the two languages are.
//
// The key uses the service's simple name, because a caller that gets its
// generated client from a library has no .proto to read the package from.
// Each side records the full name ("shop.CartService") when it knows it,
// so two services that share a simple name are told apart where they can
// be.
//
// What is found:
//
//	serves  Go        a method named as an rpc that takes the rpc's request type
//	        Java      methods of a class that extends <Service>Grpc.<Service>ImplBase
//	        C#        methods of a class that extends <Service>.<Service>Base
//	        Python    methods of a class that extends <Service>Servicer
//	        Node      the handlers passed to addService(<Service>.service, {...})
//	calls   a method called on a generated client or stub of the service
//
// The contract is read from the repository's .proto files, or from the
// generated code checked in beside them. A repository that has neither
// (its generated code is a library) is still read where the code itself
// names the service: a Java stub or base class, a C# Service.ServiceBase
// or Service.ServiceClient, a Python Servicer or Stub from a _pb2_grpc
// module, a Node addService, and in Go a struct that embeds
// UnimplementedServiceServer or a compiler reference to ServiceClient.

type rpc struct {
	name, req, resp string
	line            int
}

type protoService struct {
	pkg, name, file string
	line            int
	rpcs            []rpc
}

func (s *protoService) contract() string {
	if s.pkg == "" {
		return s.name
	}
	return s.pkg + "." + s.name
}

func (s *protoService) rpc(name string) *rpc {
	for i := range s.rpcs {
		if s.rpcs[i].name == name || lowerFirst(s.rpcs[i].name) == name {
			return &s.rpcs[i]
		}
	}
	return nil
}

// GRPCKey is the boundary key of a gRPC method.
func GRPCKey(service, method string) string { return "grpc:" + service + "/" + upperFirst(method) }

// ProtoFiles lists a checkout's contracts: its .proto files, and the gRPC
// code generated from them where that is checked in.
func ProtoFiles(tree *Checkout) []string {
	return tree.Files(".proto", ".pb.go", "_pb2_grpc.py", "Grpc.java", "Grpc.cs", "_grpc_pb.js")
}

var (
	genFullMethod = regexp.MustCompile("[\"'`]/((?:\\w+\\.)*)(\\w+)/(\\w+)[\"'`]")
	genService    = regexp.MustCompile(`\b(?:SERVICE_NAME|__ServiceName)\s*=\s*"((?:\w+\.)*)(\w+)"`)
	genMethod     = regexp.MustCompile(`\b(?:SERVICE_NAME|__ServiceName)\s*,\s*"(\w+)"`)
)

// readGenerated reads the services a generated gRPC file names: the full
// method names ("/shop.v1.CartService/AddItem") Go, Python and Node code
// carries, or the service name and method names of Java and C# code. The
// message types are not read.
func readGenerated(file string, lines []string) []protoService {
	var out []protoService
	at := map[string]int{}
	add := func(pkg, service, method string, line int) {
		id := pkg + service
		i, ok := at[id]
		if !ok {
			i = len(out)
			at[id] = i
			out = append(out, protoService{pkg: strings.TrimSuffix(pkg, "."), name: service, file: file, line: line})
		}
		if method != "" && out[i].rpc(method) == nil {
			out[i].rpcs = append(out[i].rpcs, rpc{name: method, line: line})
		}
	}
	pkg, service := "", ""
	for i, line := range lines {
		for _, m := range genFullMethod.FindAllStringSubmatch(line, -1) {
			add(m[1], m[2], m[3], i+1)
		}
		if m := genService.FindStringSubmatch(line); m != nil {
			pkg, service = m[1], m[2]
			add(pkg, service, "", i+1)
		}
		if service != "" {
			for _, m := range genMethod.FindAllStringSubmatch(line, -1) {
				add(pkg, service, m[1], i+1)
			}
		}
	}
	return out
}

// infraService: the same services, where only the simple name is known.
func infraService(name string) bool {
	return name == "Health" || name == "ServerReflection" || name == "Channelz"
}

var (
	protoPackage = regexp.MustCompile(`^\s*package\s+([\w.]+)\s*;`)
	protoSvc     = regexp.MustCompile(`^\s*service\s+(\w+)`)
	protoRPC     = regexp.MustCompile(`\brpc\s+(\w+)\s*\(\s*(?:stream\s+)?([\w.]+)\s*\)\s*returns\s*\(\s*(?:stream\s+)?([\w.]+)\s*\)`)
)

// readProto reads the services of one .proto file.
func readProto(file string, lines []string) []protoService {
	var out []protoService
	pkg := ""
	depth, inSvc, inComment := 0, false, false
	for i := 0; i < len(lines); i++ {
		line := lines[i]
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
		if m := protoPackage.FindStringSubmatch(line); m != nil && depth == 0 {
			pkg = m[1]
		}
		if m := protoSvc.FindStringSubmatch(line); m != nil && depth == 0 {
			out = append(out, protoService{pkg: pkg, name: m[1], file: file, line: i + 1})
			inSvc = true
		}
		if inSvc && strings.Contains(line, "rpc") {
			text := line
			for j := i + 1; j < len(lines) && j < i+4 && !protoRPC.MatchString(text); j++ {
				text += " " + lines[j] // a declaration split over lines
			}
			if m := protoRPC.FindStringSubmatch(text); m != nil {
				s := &out[len(out)-1]
				s.rpcs = append(s.rpcs, rpc{name: m[1], req: lastSegment(m[2]), resp: lastSegment(m[3]), line: i + 1})
			}
		}
		depth += strings.Count(line, "{") - strings.Count(line, "}")
		if depth <= 0 {
			depth, inSvc = 0, false
		}
	}
	return out
}

func lastSegment(s string) string {
	if i := strings.LastIndexByte(s, '.'); i >= 0 {
		return s[i+1:]
	}
	return s
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToLower(r[0])
	return string(r)
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// infrastructure services every gRPC server registers: not a link between
// two repositories.
func infraProto(pkg string) bool {
	return pkg == "grpc.health.v1" || strings.HasPrefix(pkg, "grpc.reflection") || strings.HasPrefix(pkg, "grpc.channelz")
}

// ReadsGRPC reports whether the gRPC extractor reads a file.
func ReadsGRPC(file string) bool { return grpcLang(file) != "" }

// grpcLang is the language a file is scanned as, "" for a file that is
// not scanned: another language, or generated code.
func grpcLang(file string) string {
	base := file
	if i := strings.LastIndexByte(file, '/'); i >= 0 {
		base = file[i+1:]
	}
	switch {
	case strings.HasSuffix(base, ".pb.go"), strings.HasSuffix(base, "_pb2.py"), strings.HasSuffix(base, "_pb2_grpc.py"),
		strings.HasSuffix(base, "Grpc.java"), strings.HasSuffix(base, "Grpc.cs"), strings.HasSuffix(base, "_pb.js"),
		strings.HasSuffix(base, "_grpc_pb.js"), strings.HasSuffix(base, ".d.ts"):
		return ""
	case strings.HasSuffix(base, ".go"):
		return "go"
	case strings.HasSuffix(base, ".java"), strings.HasSuffix(base, ".kt"):
		return "java"
	case strings.HasSuffix(base, ".cs"):
		return "csharp"
	case strings.HasSuffix(base, ".py"):
		return "python"
	case strings.HasSuffix(base, ".js"), strings.HasSuffix(base, ".ts"), strings.HasSuffix(base, ".mjs"), strings.HasSuffix(base, ".cjs"),
		strings.HasSuffix(base, ".tsx"), strings.HasSuffix(base, ".jsx"):
		return "node"
	}
	return ""
}

var (
	javaImplBase = regexp.MustCompile(`\bclass\s+(\w+)\b[^{;]*?\bextends\s+(?:[\w.]+\.)?(\w+)Grpc\.(\w+)ImplBase\b`)
	javaStubType = regexp.MustCompile(`\b(\w+)Grpc\.(\w+?)(?:BlockingStub|FutureStub|Stub)\s+(\w+)\s*[;=,)]`)
	javaStubNew  = regexp.MustCompile(`\b(\w+)\s*=\s*(?:[\w.]+\.)?(\w+)Grpc\.new\w*Stub\s*\(`)
	javaStubRef  = regexp.MustCompile(`\b(\w+)Grpc[.#](\w+?)(?:BlockingStub|FutureStub|Stub)\.(\w+)$`)
	goClientRef  = regexp.MustCompile(`^(go:[^#]+)#(\w+)Client\.([A-Z]\w*)$`)
	goStruct     = regexp.MustCompile(`^type\s+(\w+)\s+struct\s*\{`)
	goEmbedded   = regexp.MustCompile(`^\s*(?:\w+\.)?Unimplemented(\w+)Server\s*(?://.*)?$`)
	goStream     = regexp.MustCompile(`\b\w+_\w+Server\b`)
	csNewDoubled = regexp.MustCompile(`\b(\w+)\s*=\s*new\s+(?:[\w.]+\.)?(\w+)\.(\w+)Client\s*\(`)
	csVarDoubled = regexp.MustCompile(`\b(\w+)\.(\w+)Client\s+(\w+)\s*[;=,)]`)
	pyStubAny    = regexp.MustCompile(`\b(\w+)\s*=\s*(?:[\w.]+\.)?(\w+)Stub\s*\(`)
	csBase       = regexp.MustCompile(`\bclass\s+(\w+)\b[^{;:]*:\s*[^{]*?\b(\w+)\.(\w+)Base\b`)
	csAlias      = regexp.MustCompile(`\busing\s+(\w+)\s*=\s*(?:[\w.]+\.)?(\w+)\.(\w+)Client\s*;`)
	csReturns    = regexp.MustCompile(`\b(\w+)\.(\w+)Client\s+(\w+)\s*\(`)
	nextMethod   = regexp.MustCompile(`^\s*\.\s*(\w+)\s*[.(]`)
	pyServicer   = regexp.MustCompile(`^\s*class\s+(\w+)\s*\(([^)]*)\)`)
	goNewClient  = regexp.MustCompile(`\bNew([A-Z]\w*)Client\s*\(`)
	goField      = regexp.MustCompile(`^\s*(\w+)\s+(?:\w+\.)?([A-Z]\w*)Client\s*(?://.*)?$`)
	nodeAdd      = regexp.MustCompile(`addService\s*\(\s*[\w.]*?\b(\w+)\.service\s*,\s*\{([^}]*)\}`)
	goRegister   = regexp.MustCompile(`\bRegister([A-Z]\w*)Server\s*\(`)
	assignedTo   = regexp.MustCompile(`(\w+)\s*(?::=|=)\s*$`)
	identCall    = regexp.MustCompile(`^\s*\.\s*(\w+)\s*\(`)
)

// javaStubOwn are the stub's own methods, not rpcs.
func javaStubOwn(name string) bool {
	return strings.HasPrefix(name, "with") || name == "getChannel" || name == "getCallOptions" || name == "build"
}

// grpcScan is one run of the extractor.
type grpcScan struct {
	services map[string]*protoService // by simple name
	said     map[string]*protoService // the same, as far as the text may be shown: for what an rpc takes and gives
	syms     []Symbol
	byFile   map[string][]*Symbol
	read     func(string) []string
	partial  bool
	res      Result
	seen     map[string]bool
	names    string // the services' names, as a regular expression alternation
	clients  map[string]*regexp.Regexp
	goImpl   map[string]map[string]string // directory -> Go type -> the service it embeds the base of
	messages map[string][]string          // the fields of each message of the .proto files, by simple name
}

// clientRE is a pattern with %s standing for any of the services' names,
// compiled once.
func (g *grpcScan) clientRE(pattern string) *regexp.Regexp {
	if re := g.clients[pattern]; re != nil {
		return re
	}
	if g.names == "" {
		names := []string{"\\b\\B"} // matches nothing, when no contract is known
		for n := range g.services {
			names = append(names, regexp.QuoteMeta(n))
		}
		sort.Strings(names)
		g.names = "(" + strings.Join(names, "|") + ")"
	}
	re := regexp.MustCompile(strings.ReplaceAll(pattern, "%s", g.names))
	if g.clients == nil {
		g.clients = map[string]*regexp.Regexp{}
	}
	g.clients[pattern] = re
	return re
}

// GRPC finds the gRPC methods a repository serves and calls. protos lists
// its .proto files (ProtoFiles); files are the source files to read.
// partial says files is not the whole repository (one file, on a laptop):
// a Go handler is then taken without looking for the line that registers
// its service. text reads a file whose text may be shown: what an rpc takes
// and gives comes from it alone, so that a contract which is kept back
// still says which methods there are, and no more.
func GRPC(protos func() []string, files []string, syms []Symbol, refs []Ref, read, text func(file string) []string, partial bool) Result {
	g := &grpcScan{services: map[string]*protoService{}, said: map[string]*protoService{}, syms: syms, byFile: map[string][]*Symbol{}, read: read, partial: partial, seen: map[string]bool{}}
	for i := range syms {
		g.byFile[syms[i].File] = append(g.byFile[syms[i].File], &syms[i])
	}
	g.javaRefs(refs)
	g.goRefs(refs)
	langs := map[string]bool{}
	for _, f := range files {
		langs[grpcLang(f)] = true
	}
	delete(langs, "")
	if len(langs) == 0 {
		g.res.sort()
		return g.res
	}
	contracts := protos()
	declare := func(services map[string]*protoService, found []protoService) {
		for _, s := range found {
			if infraProto(s.pkg) {
				continue
			}
			s := s
			if have := services[s.name]; have == nil {
				services[s.name] = &s
			} else if have.contract() == s.contract() {
				for _, r := range s.rpcs { // a second copy of the contract
					if have.rpc(r.name) == nil {
						have.rpcs = append(have.rpcs, r)
					}
				}
			}
		}
	}
	g.messages = map[string][]string{}
	for _, file := range contracts {
		if strings.HasSuffix(file, ".proto") {
			declare(g.services, readProto(file, read(file)))
			// What an rpc takes and gives, and the fields of the messages,
			// are read a second time, from the text alone.
			lines := text(file)
			declare(g.said, readProto(file, lines))
			for name, fields := range protoMessages(lines) {
				if len(g.messages[name]) == 0 {
					g.messages[name] = fields
				}
			}
		}
	}
	// Generated code says the same with less (no message types), so the
	// .proto files go first. For one file on a laptop it is read only
	// when the repository has no .proto: it can be large.
	if !partial || len(g.services) == 0 {
		for _, file := range contracts {
			if !strings.HasSuffix(file, ".proto") {
				declare(g.services, readGenerated(file, read(file)))
			}
		}
	}
	registered := map[string]bool{} // Go services some file registers
	goFields := map[string]map[string]string{}
	g.goImpl = map[string]map[string]string{}
	for _, file := range files {
		if grpcLang(file) != "go" {
			continue
		}
		dir, inStruct := dirOf(file), ""
		for _, line := range read(file) {
			for _, m := range goRegister.FindAllStringSubmatch(line, -1) {
				registered[m[1]] = true
			}
			if m := goField.FindStringSubmatch(line); m != nil && g.services[m[2]] != nil {
				if goFields[dir] == nil {
					goFields[dir] = map[string]string{}
				}
				goFields[dir][m[1]] = m[2]
			}
			// type cart struct { pb.UnimplementedCartServiceServer }: cart
			// implements the service, whatever else the repository holds.
			switch m := goStruct.FindStringSubmatch(line); {
			case m != nil:
				inStruct = m[1]
				if strings.Contains(line, "}") {
					inStruct = ""
				}
			case strings.HasPrefix(line, "}"):
				inStruct = ""
			case inStruct != "":
				if m := goEmbedded.FindStringSubmatch(line); m != nil && !infraService(m[1]) {
					if g.goImpl[dir] == nil {
						g.goImpl[dir] = map[string]string{}
					}
					g.goImpl[dir][inStruct] = m[1]
				}
			}
		}
	}
	for _, file := range files {
		lines := read(file)
		if lines == nil {
			continue
		}
		switch grpcLang(file) {
		case "java":
			g.java(file, lines)
		case "go":
			if len(g.services) > 0 || len(g.goImpl) > 0 {
				g.golang(file, lines, registered, goFields[dirOf(file)])
			}
		case "csharp":
			g.csharp(file, lines)
		case "python":
			g.python(file, lines)
		case "node":
			g.node(file, lines)
		}
	}
	g.res.sort()
	return g.res
}

func dirOf(file string) string {
	if i := strings.LastIndexByte(file, '/'); i >= 0 {
		return file[:i]
	}
	return ""
}

// enclosing is the innermost function or method that holds a line.
func (g *grpcScan) enclosing(file string, line int) *Symbol {
	var best *Symbol
	for _, s := range g.byFile[file] {
		switch s.Kind {
		case "method", "function", "constructor":
			if s.Line <= line && line <= s.End && (best == nil || s.Line >= best.Line) {
				best = s
			}
		}
	}
	return best
}

func (g *grpcScan) contract(service string) string {
	if s := g.services[service]; s != nil {
		return s.contract()
	}
	return ""
}

func (g *grpcScan) serve(service, method, framework, file string, line int, h *Symbol) {
	e := Endpoint{Role: Serves, Method: upperFirst(method), Path: service + "/" + upperFirst(method), Key: GRPCKey(service, method),
		Framework: framework, File: file, Line: line, Contract: g.contract(service)}
	if svc := g.said[service]; svc != nil && g.contract(service) == svc.contract() {
		e.Shape = protoShape(svc.rpc(method), g.messages)
	}
	if h != nil {
		e.File, e.Line, e.From, e.Symbol = h.File, h.Line, h.Qualified, h.Key
	} else {
		e.Inline = true
		if in := g.enclosing(file, line); in != nil {
			e.From = in.Qualified
		}
	}
	if id := e.Role + e.Key + e.File + e.From; !g.seen[id] {
		g.seen[id] = true
		g.res.Endpoints = append(g.res.Endpoints, e)
	}
}

func (g *grpcScan) call(service, method, framework, file string, line int) {
	e := Endpoint{Role: Calls, Method: upperFirst(method), Path: service + "/" + upperFirst(method), Key: GRPCKey(service, method),
		Framework: framework, File: file, Line: line, Contract: g.contract(service), Target: g.contract(service)}
	if in := g.enclosing(file, line); in != nil {
		e.From, e.Symbol = in.Qualified, in.Key
	}
	id := e.Role + e.Key + e.File + "\x00" + itoa(line)
	if !g.seen[id] {
		g.seen[id] = true
		g.res.Endpoints = append(g.res.Endpoints, e)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// methodsOf are the methods declared in a class of a file.
func (g *grpcScan) methodsOf(file, class string) []*Symbol {
	var out []*Symbol
	for _, s := range g.byFile[file] {
		if (s.Kind == "method" || s.Kind == "function") && (s.Parent == class || strings.HasSuffix(s.Parent, "."+class)) {
			out = append(out, s)
		}
	}
	return out
}

// serveClass records the methods of a class that implements a service's
// generated base: with the contract, the rpcs it overrides; without it,
// the methods accept tells apart.
func (g *grpcScan) serveClass(service, class, framework, file string, line int, accept func(*Symbol) bool) {
	svc := g.services[service]
	for _, m := range g.methodsOf(file, class) {
		switch {
		case svc != nil && svc.rpc(m.Name) != nil:
			g.serve(service, svc.rpc(m.Name).name, framework, file, line, m)
		case svc == nil && accept != nil && accept(m):
			g.serve(service, m.Name, framework, file, line, m)
		}
	}
}

// callsOn records the rpc calls made on a client variable in the lines of
// a file: v.Method(...), with the generated name forms of each language.
func (g *grpcScan) callsOn(file string, lines []string, vars map[string]string, framework string, own func(string) bool, suffix string) {
	if len(vars) == 0 {
		return
	}
	names := make([]string, 0, len(vars))
	for v := range vars {
		names = append(names, regexp.QuoteMeta(v))
	}
	sort.Strings(names)
	// The client is a variable, a field, or a method that returns it:
	// carts.GetCart(...), this.carts.GetCart(...), Carts().GetCart(...).
	client := `(?:^|[^\w.])(?:\w+\.)*?(` + strings.Join(names, "|") + `)\s*(?:\(\s*\)\s*)?`
	re := regexp.MustCompile(client + `(?:\.\s*with\w+\s*\([^()]*\)\s*)*\.\s*(\w+)\s*[.(]`)
	atEnd := regexp.MustCompile(client + `$`) // the method is on the next line
	record := func(v, name string, line int) {
		service, method := vars[v], strings.TrimSuffix(name, suffix)
		if own != nil && own(name) {
			return
		}
		if svc := g.services[service]; svc != nil {
			r := svc.rpc(method)
			if r == nil {
				return
			}
			method = r.name
		}
		g.call(service, method, framework, file, line)
	}
	for i, line := range lines {
		for _, m := range re.FindAllStringSubmatch(line, -1) {
			record(m[1], m[2], i+1)
		}
		if i+1 < len(lines) {
			if m := atEnd.FindStringSubmatch(strings.TrimRight(line, " \t\r")); m != nil {
				if next := nextMethod.FindStringSubmatch(lines[i+1]); next != nil {
					record(m[1], next[1], i+2)
				}
			}
		}
	}
}

// javaRefs records the calls the Java compiler resolved to a generated
// stub: exact, and found with no .proto in the repository.
func (g *grpcScan) javaRefs(refs []Ref) {
	for _, r := range refs {
		m := javaStubRef.FindStringSubmatch(r.Key)
		if m == nil || m[1] != m[2] || javaStubOwn(m[3]) || !strings.HasPrefix(r.Key, "jvm:") {
			continue
		}
		g.call(m[1], m[3], "grpc-java", r.File, r.Line)
	}
}

// goRefs records the calls the Go compiler resolved to a generated client
// of another module: pkg#CartServiceClient.GetCart, where the repository
// also uses pkg#NewCartServiceClient, the constructor generated code has.
func (g *grpcScan) goRefs(refs []Ref) {
	made := map[string]bool{}
	for _, r := range refs {
		if i := strings.Index(r.Key, "#New"); i > 0 && strings.HasPrefix(r.Key, "go:") && strings.HasSuffix(r.Key, "Client") {
			made[r.Key[:i]+"#"+strings.TrimSuffix(r.Key[i+4:], "Client")] = true
		}
	}
	for _, r := range refs {
		m := goClientRef.FindStringSubmatch(r.Key)
		if m == nil || !made[m[1]+"#"+m[2]] || infraService(m[2]) {
			continue
		}
		g.call(m[2], m[3], "grpc-go", r.File, r.Line)
	}
}

func (g *grpcScan) java(file string, lines []string) {
	text := strings.Join(lines, "\n")
	if !strings.Contains(text, "Grpc.") {
		return
	}
	for _, loc := range javaImplBase.FindAllStringSubmatchIndex(text, -1) {
		class, a, b := text[loc[2]:loc[3]], text[loc[4]:loc[5]], text[loc[6]:loc[7]]
		if a != b {
			continue
		}
		line := 1 + strings.Count(text[:loc[0]], "\n")
		g.serveClass(a, class, "grpc-java", file, line, func(m *Symbol) bool {
			return hasAnnotation(m, "Override") // the base's rpc methods, overridden
		})
	}
	vars := map[string]string{}
	for _, m := range javaStubType.FindAllStringSubmatch(text, -1) {
		if m[1] == m[2] {
			vars[m[3]] = m[1]
		}
	}
	for _, m := range javaStubNew.FindAllStringSubmatch(text, -1) {
		vars[m[1]] = m[2]
	}
	g.callsOn(file, lines, vars, "grpc-java", javaStubOwn, "")
}

func hasAnnotation(s *Symbol, name string) bool {
	for _, a := range s.Annotations {
		if n, _ := annotation(a); n == name {
			return true
		}
	}
	return false
}

// golang: a handler is a method named as an rpc that takes the rpc's
// request message, in a repository that registers the service. A call is
// a method on NewXClient(conn): chained, on the variable it was assigned
// to, or on a struct field of the client's type.
func (g *grpcScan) golang(file string, lines []string, registered map[string]bool, fields map[string]string) {
	if strings.HasSuffix(file, "_test.go") {
		return
	}
	impl := g.goImpl[dirOf(file)]
	for _, s := range g.byFile[file] {
		if s.Kind != "method" {
			continue
		}
		// A method of a type that embeds the service's generated base.
		if service := impl[strings.TrimPrefix(strings.TrimSuffix(s.Qualified, "."+s.Name), "*")]; service != "" {
			decl := g.declaration(s, lines)
			switch svc := g.services[service]; {
			case svc != nil && svc.rpc(s.Name) != nil && svc.rpc(s.Name).name == s.Name:
				g.serve(service, s.Name, "grpc-go", file, s.Line, s)
			case svc == nil && s.Name != "" && unicode.IsUpper(rune(s.Name[0])) &&
				(strings.Contains(decl, "context.Context") || goStream.MatchString(decl)):
				// No contract here: an exported method with the shape of an rpc.
				g.serve(service, s.Name, "grpc-go", file, s.Line, s)
			}
			continue
		}
		for name, svc := range g.services {
			r := svc.rpc(s.Name)
			if r == nil || r.name != s.Name || (!g.partial && !registered[name]) {
				continue
			}
			decl := g.declaration(s, lines)
			// A method with a receiver, not an interface's; and not a
			// client or its mock, whose methods take call options.
			if !strings.HasPrefix(strings.TrimSpace(decl), "func (") || strings.Contains(decl, "CallOption") {
				continue
			}
			takes := strings.Contains(decl, "."+r.req) || strings.Contains(decl, "*"+r.req) || strings.Contains(decl, " "+r.req)
			if r.req == "" { // the contract came from generated code: the shape of an rpc
				takes = strings.Contains(decl, "context.Context") || goStream.MatchString(decl)
			}
			if takes {
				g.serve(name, r.name, "grpc-go", file, s.Line, s)
			}
		}
	}
	vars := map[string]string{}
	for k, v := range fields {
		vars[k] = v
	}
	for i, line := range lines {
		for _, loc := range goNewClient.FindAllStringSubmatchIndex(line, -1) {
			service := line[loc[2]:loc[3]]
			svc := g.services[service]
			if svc == nil {
				continue
			}
			// Chained: NewXClient(conn).Method(ctx, ...), the method perhaps on the next line.
			rest, at := afterCall(lines, i, loc[1])
			if m := identCall.FindStringSubmatch(rest); m != nil {
				if r := svc.rpc(m[1]); r != nil && r.name == m[1] {
					g.call(service, r.name, "grpc-go", file, at)
				}
				continue
			}
			// Kept: client := NewXClient(conn), and called later.
			if m := assignedTo.FindStringSubmatch(strings.TrimRight(line[:beforeQualifier(line, loc[0])], " ")); m != nil {
				vars[m[1]] = service
			}
		}
	}
	g.callsOn(file, lines, vars, "grpc-go", nil, "")
}

// declaration is the text of a symbol's first lines, up to its body.
func (g *grpcScan) declaration(s *Symbol, lines []string) string {
	var b strings.Builder
	for n := s.Line; n >= 1 && n <= len(lines) && n <= s.End && n < s.Line+8; n++ {
		b.WriteString(lines[n-1])
		b.WriteByte(' ')
		if strings.Contains(lines[n-1], "{") {
			break
		}
	}
	return b.String()
}

// beforeQualifier steps back over the "pkg." that precedes a call.
func beforeQualifier(line string, at int) int {
	i := at
	for i > 0 && (line[i-1] == '.' || line[i-1] == '_' || unicode.IsLetter(rune(line[i-1])) || unicode.IsDigit(rune(line[i-1]))) {
		i--
	}
	return i
}

// afterCall returns what follows the closing parenthesis of a call whose
// arguments start at column from of line i, and the line that text is on.
func afterCall(lines []string, i, from int) (rest string, line int) {
	depth := 1
	for n := i; n < len(lines) && n < i+6; n++ {
		text := lines[n]
		start := 0
		if n == i {
			start = from
		}
		for c := start; c < len(text); c++ {
			switch text[c] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					rest = text[c+1:]
					if strings.TrimSpace(rest) == "" && n+1 < len(lines) {
						return lines[n+1], n + 2
					}
					if strings.TrimSpace(rest) == "." && n+1 < len(lines) {
						return "." + lines[n+1], n + 2
					}
					return rest, n + 1
				}
			}
		}
	}
	return "", i + 1
}

func (g *grpcScan) csharp(file string, lines []string) {
	text := strings.Join(lines, "\n")
	for _, loc := range csBase.FindAllStringSubmatchIndex(text, -1) {
		class, a, b := text[loc[2]:loc[3]], text[loc[4]:loc[5]], text[loc[6]:loc[7]]
		if a == b && !infraService(a) {
			g.serveClass(a, class, "grpc-dotnet", file, 1+strings.Count(text[:loc[0]], "\n"), func(m *Symbol) bool {
				// No contract here: an override that takes the call's context.
				decl := g.declaration(m, lines)
				return strings.Contains(decl, "override") && strings.Contains(decl, "ServerCallContext")
			})
		}
	}
	vars := map[string]string{}
	// CartService.CartServiceClient: the generated client, named in full.
	for _, m := range csNewDoubled.FindAllStringSubmatch(text, -1) {
		if m[2] == m[3] && !infraService(m[2]) {
			vars[m[1]] = m[2]
		}
	}
	for _, m := range csVarDoubled.FindAllStringSubmatch(text, -1) {
		if m[1] == m[2] && !infraService(m[1]) {
			vars[m[3]] = m[1]
		}
	}
	for _, m := range g.clientRE(`\b(\w+)\s*=\s*new\s+(?:[\w.]+\.)?%sClient\s*\(`).FindAllStringSubmatch(text, -1) {
		vars[m[1]] = m[2]
	}
	for _, m := range g.clientRE(`\b(?:[\w.]+\.)?%sClient\s+(\w+)\s*[;=,)(]`).FindAllStringSubmatch(text, -1) {
		vars[m[2]] = m[1]
	}
	// A method that returns the client: Basket.BasketClient Client() { ... }.
	for _, m := range csReturns.FindAllStringSubmatch(text, -1) {
		if m[1] == m[2] && !infraService(m[1]) {
			vars[m[3]] = m[1]
		}
	}
	// using CartClient = Shop.CartService.CartServiceClient; then
	// whatever is declared with that name.
	for _, m := range csAlias.FindAllStringSubmatch(text, -1) {
		if m[2] != m[3] || infraService(m[2]) {
			continue
		}
		for _, v := range regexp.MustCompile(`\b`+regexp.QuoteMeta(m[1])+`\s+(\w+)\s*[;=,)(]`).FindAllStringSubmatch(text, -1) {
			vars[v[1]] = m[2]
		}
	}
	g.callsOn(file, lines, vars, "grpc-dotnet", nil, "Async")
}

func (g *grpcScan) python(file string, lines []string) {
	vars := map[string]string{}
	serves := map[string]string{} // class -> the service it implements, its subclasses too
	// A file that uses a generated module names its services itself.
	generated := false
	for _, line := range lines {
		if strings.Contains(line, "_pb2_grpc") {
			generated = true
			break
		}
	}
	if !generated && len(g.services) == 0 {
		return
	}
	for i, line := range lines {
		if m := pyServicer.FindStringSubmatch(line); m != nil {
			for _, base := range strings.Split(m[2], ",") {
				base = lastSegment(strings.TrimSpace(base))
				name, ok := strings.CutSuffix(base, "Servicer")
				if !ok || name == "" || infraService(name) || (g.services[name] == nil && !generated) {
					if name = serves[base]; name == "" {
						continue
					}
				}
				serves[m[1]] = name
				g.serveClass(name, m[1], "grpc-python", file, i+1, func(m *Symbol) bool {
					return !strings.HasPrefix(m.Name, "_") // no contract here: its public methods
				})
			}
		}
		if m := g.clientRE(`\b(\w+)\s*=\s*(?:[\w.]+\.)?%sStub\s*\(`).FindStringSubmatch(line); m != nil {
			vars[m[1]] = m[2]
		} else if m := pyStubAny.FindStringSubmatch(line); m != nil && generated && m[2] != "" && !infraService(m[2]) {
			vars[m[1]] = m[2]
		}
	}
	g.callsOn(file, lines, vars, "grpc-python", nil, "")
}

var nodeEntry = regexp.MustCompile(`^\s*(\w+)\s*(?::\s*(.+?))?\s*$`)

func (g *grpcScan) node(file string, lines []string) {
	text := strings.Join(lines, "\n")
	for _, loc := range nodeAdd.FindAllStringSubmatchIndex(text, -1) {
		service := text[loc[2]:loc[3]]
		svc := g.services[service]
		if infraService(service) {
			continue
		}
		line := 1 + strings.Count(text[:loc[0]], "\n")
		for _, entry := range splitTop(text[loc[4]:loc[5]], ',') {
			m := nodeEntry.FindStringSubmatch(strings.ReplaceAll(entry, "\n", " "))
			if m == nil {
				continue
			}
			method := m[1] // no contract here: the handler's key is the rpc
			if svc != nil {
				r := svc.rpc(m[1])
				if r == nil {
					continue
				}
				method = r.name
			}
			g.serve(service, method, "grpc-node", file, line, g.nodeHandler(file, m[1], m[2]))
		}
	}
	vars := map[string]string{}
	for _, m := range g.clientRE(`\b(\w+)\s*=\s*new\s+(?:[\w.]+\.)?%s(?:Client)?\s*\(`).FindAllStringSubmatch(text, -1) {
		vars[m[1]] = m[2]
	}
	g.callsOn(file, lines, vars, "grpc-node", nil, "")
}

var nodeIdent = regexp.MustCompile(`[A-Za-z_$][\w$]*`)

// nodeHandler finds the function an addService entry names: `convert`
// (shorthand), `charge: Server.ChargeHandler.bind(this)`.
func (g *grpcScan) nodeHandler(file, key, expr string) *Symbol {
	name := key
	if expr != "" {
		ids := nodeIdent.FindAllString(expr, -1)
		for len(ids) > 0 && (ids[len(ids)-1] == "bind" || ids[len(ids)-1] == "this") {
			ids = ids[:len(ids)-1]
		}
		if len(ids) == 0 {
			return nil
		}
		name = ids[len(ids)-1]
	}
	for _, s := range g.byFile[file] {
		if (s.Kind == "function" || s.Kind == "method") && s.Name == name {
			return s
		}
	}
	return nil
}
