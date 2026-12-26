package boundary

import (
	"regexp"
	"slices"
	"strings"
)

// Where a Java application's requests go is seldom beside the request:
//
//	@Bean RestTemplate orders(@Value("${orders.url}") String url, RestTemplateBuilder b) { return b.rootUri(url).build(); }
//	new OrdersClient(http, props.getOrdersUrl())
//	AppConfig.get("orders.url")
//
// and older code sends them with java.net, Apache's client or OkHttp, whose
// calls are read from the source.

var (
	javaBean      = regexp.MustCompile(`@Bean\b(?:\s*\(\s*(?:(?:name|value)\s*=\s*)?\{?\s*"([\w.-]+)"[^)]*\))?`)
	javaBeanOf    = regexp.MustCompile(`\b(RestTemplate|WebClient|RestClient)\s+(\w+)\s*\(`)
	javaRoot      = regexp.MustCompile(`(?:\.\s*(?:rootUri|baseUrl)|\bnew\s+(?:Default)?Uri(?:Builder|Template)\w*|(?:WebClient|RestClient)\s*\.\s*create)\s*\(`)
	javaQualified = regexp.MustCompile(`@Qualifier\s*\(\s*"([\w.-]+)"\s*\)\s*(?:(?:private|protected|public|final)\s+)*(?:RestTemplate|WebClient|RestClient)\s+(\w+)`)
	javaReceiver  = regexp.MustCompile(`(\w+)\s*\.\s*(?:get|post|put|delete|patch|head|options|method)\s*\(`)
	// AppConfig.get("orders.url"), Config.getInstance().getProperty(Keys.URL, "")
	javaGetter = regexp.MustCompile(`^(?:\w+\s*(?:\(\s*\))?\s*\.\s*)*(?:get\w*|value|property|lookup|read\w*|resolve\w*)\s*\(\s*([^(),]+?)\s*(?:,\s*([^()]*?)\s*)?\)$`)
	// props.getOrdersUrl(), props.ordersUrl(), config.orders().url()
	javaTyped = regexp.MustCompile(`^(?:\w+\s*(?:\(\s*\))?\s*\.\s*)+(?:get)?(\w+)\s*\(\s*\)$`)
)

// javaAddr is what the Java reader knows of the repository's other files.
type javaAddr struct {
	files   []string
	classes map[string][]string // simple name -> the files that declare it
	beans   map[string]string   // bean name -> its base address
	plain   map[string]bool     // client type -> a bean of it has no base
	handed  map[string]string
	asking  int
}

func (x *javaFiles) learn(syms []Symbol) {
	a := &javaAddr{classes: map[string][]string{}, handed: map[string]string{}}
	seen := map[string]bool{}
	for i := range syms {
		s := &syms[i]
		if !strings.HasSuffix(s.File, ".java") {
			continue
		}
		if !seen[s.File] {
			seen[s.File] = true
			if !IsTestPath(s.File) {
				a.files = append(a.files, s.File)
			}
		}
		if s.Kind == "method" || s.Kind == "constructor" {
			if x.inFile == nil {
				x.inFile = map[string][]*Symbol{}
			}
			x.inFile[s.File] = append(x.inFile[s.File], s)
		}
		if s.Kind == "class" || s.Kind == "interface" || s.Kind == "enum" || s.Kind == "record" {
			if !slices.Contains(a.classes[s.Name], s.File) {
				a.classes[s.Name] = append(a.classes[s.Name], s.File)
			}
		}
	}
	slices.Sort(a.files)
	x.addr = a
}

func (x *javaFiles) text(file string) string {
	if t, ok := x.texts[file]; ok {
		return t
	}
	if x.texts == nil {
		x.texts = map[string]string{}
	}
	lines := x.file(file)
	out := make([]string, len(lines))
	for i, l := range lines {
		if t := strings.TrimSpace(l); !strings.HasPrefix(t, "//") && !strings.HasPrefix(t, "*") {
			out[i] = l
		}
	}
	x.texts[file] = strings.Join(out, "\n")
	return x.texts[file]
}

// elsewhere resolves a constant of another class: Routes.ORDERS, or one
// that is imported.
func (x *javaFiles) elsewhere(file, name string) (string, bool) {
	if x.addr == nil {
		return "", false
	}
	owner, last := "", name
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		owner, last = name[:i], name[i+1:]
		owner = owner[strings.LastIndexByte(owner, '.')+1:]
	} else if m := regexp.MustCompile(`import\s+static\s+[\w.]*?(\w+)\.(?:\*|` + regexp.QuoteMeta(name) + `)\s*;`).FindStringSubmatch(x.text(file)); m != nil {
		owner = m[1]
	}
	files := x.addr.classes[owner]
	if owner == "" || len(files) != 1 || files[0] == file {
		return "", false
	}
	return x.constant(files[0], last)
}

// args splits the arguments of a call whose "(" is just before i.
func javaArgs(s string, i int) ([]string, int) {
	depth, inStr := 0, false
	for j := i; j < len(s); j++ {
		switch c := s[j]; {
		case inStr:
			if c == '\\' {
				j++
			} else if c == '"' {
				inStr = false
			}
		case c == '"':
			inStr = true
		case c == '(' || c == '{' || c == '[':
			depth++
		case c == ')' || c == '}' || c == ']':
			if depth == 0 {
				return splitTop(strings.Join(strings.Fields(s[i:j]), " "), ','), j
			}
			depth--
		}
	}
	return nil, len(s)
}

// setting reads an expression that asks the application's configuration
// for an address.
func (x *javaFiles) setting(file, expr string) (string, bool) {
	if m := javaGetter.FindStringSubmatch(expr); m != nil {
		v, ok := x.strings(file, m[1])
		if !ok || len(v) != 1 || !javaKey.MatchString(v[0]) || !strings.Contains(v[0], ".") && !x.ofSettings(file, expr) {
			return "", false // data.get("url"): a map's, or a message's
		}
		if d, ok := x.strings(file, m[2]); ok && len(d) == 1 && strings.Contains(d[0], "://") {
			if localURL(d[0]) {
				return settingAt(v[0], d[0]), true
			}
			return d[0], true
		}
		return "${" + v[0] + "}", true
	}
	if m := javaTyped.FindStringSubmatch(expr); m != nil && addressName.MatchString(m[1]) && len(m[1]) > 4 && x.ofSettings(file, expr) {
		return "${" + strings.ToLower(m[1][:1]) + m[1][1:] + "}", true
	}
	return "", false
}

var javaSettings = regexp.MustCompile(`(?i)config|propert|\bprops|setting|param|environment|\benv|options`)

// ofSettings reports whether a getter is of the application's settings,
// by the name of what it is called on or of that one's class: not
// event.getCallbackUrl(), which is data.
func (x *javaFiles) ofSettings(file, expr string) bool {
	recv, _, _ := strings.Cut(expr, ".")
	recv = strings.TrimRight(recv, "() ")
	if regexp.MustCompile(`\bMap\s*<[^;=()]*>\s+` + regexp.QuoteMeta(recv) + `\b`).MatchString(x.text(file)) {
		return false
	}
	if recv == "this" || javaSettings.MatchString(recv) {
		return true
	}
	m := regexp.MustCompile(`\b([A-Z]\w*)\s+` + regexp.QuoteMeta(recv) + `\s*[;=,)]`).FindStringSubmatch(x.text(file))
	return m != nil && javaSettings.MatchString(m[1])
}

var javaKey = regexp.MustCompile(`^[A-Za-z][\w-]*(?:[._:-][\w-]+)*$`)

// base reads an expression as an address: a setting or a URL, with the
// path after it. "" when it is neither.
func (x *javaFiles) base(file, expr string, line int) string {
	target, p, ok := x.address(file, expr, line)
	switch {
	case !ok || target == "":
		return ""
	case strings.HasPrefix(target, "${"):
		return target + strings.TrimRight(p, "/")
	}
	return "http://" + target + strings.TrimRight(p, "/")
}

// handed is the address a field is given: by the constructor that fills it,
// from each place that makes the class, when they agree.
func (x *javaFiles) handed(file, name string) (string, bool) {
	a := x.addr
	if a == nil || a.asking > 2 {
		return "", false
	}
	name = name[strings.LastIndexByte(name, '.')+1:]
	id := file + "\x00" + name
	if v, ok := a.handed[id]; ok {
		return v, v != ""
	}
	a.handed[id] = ""
	a.asking++
	defer func() { a.asking-- }()
	text := x.text(file)
	val := ""
	for class, files := range a.classes {
		if !slices.Contains(files, file) {
			continue
		}
		ctor := regexp.MustCompile(`(?:public|protected|private|\n)\s*` + class + `\s*\(`)
		for _, loc := range ctor.FindAllStringIndex(text, -1) {
			params, end := javaParams(text, loc[1])
			body := text[min(end, len(text)):min(len(text), end+1500)]
			set := regexp.MustCompile(`\b(?:this\s*\.\s*)?` + regexp.QuoteMeta(name) + `\s*=\s*(\w+)\s*;`).FindStringSubmatch(body)
			if set == nil {
				continue
			}
			arg := slices.IndexFunc(params, func(p string) bool { return strings.HasSuffix(p, " "+set[1]) })
			if arg < 0 {
				continue
			}
			made := regexp.MustCompile(`\bnew\s+` + class + `\s*(?:<[^()]*>)?\s*\(`)
			for _, g := range a.files {
				if !strings.Contains(x.text(g), class) {
					continue
				}
				for _, at := range made.FindAllStringIndex(x.text(g), -1) {
					args, _ := javaArgs(x.text(g), at[1])
					if len(args) != len(params) {
						continue
					}
					v := x.base(g, args[arg], 1+strings.Count(x.text(g)[:at[0]], "\n"))
					if v == "" {
						continue
					}
					if val != "" && v != val {
						return "", false
					}
					val = v
				}
			}
		}
	}
	a.handed[id] = val
	return val, val != ""
}

// readBeans finds the base address of each client the configuration makes.
func (x *javaFiles) readBeans() {
	a := x.addr
	a.beans, a.plain = map[string]string{}, map[string]bool{}
	for _, f := range a.files {
		text := x.text(f)
		if !strings.Contains(text, "@Bean") {
			continue
		}
		for _, loc := range javaBean.FindAllStringSubmatchIndex(text, -1) {
			head := text[loc[1]:min(len(text), loc[1]+600)]
			m := javaBeanOf.FindStringSubmatchIndex(head)
			if m == nil || strings.Contains(head[:m[0]], "{") || strings.Contains(head[:m[0]], ";") {
				continue
			}
			name := head[m[4]:m[5]]
			if loc[2] >= 0 {
				name = text[loc[2]:loc[3]]
			}
			_, end := javaArgs(text, loc[1]+m[1])
			open := strings.IndexByte(text[min(end, len(text)):], '{')
			if open < 0 {
				continue
			}
			_, stop := javaArgs(text, end+open+1)
			body := text[end+open : min(stop, len(text))]
			base := ""
			for _, r := range javaRoot.FindAllStringIndex(body, -1) {
				if args, _ := javaArgs(body, r[1]); len(args) > 0 {
					line := 1 + strings.Count(text[:end+open+r[0]], "\n")
					if v := x.base(f, args[0], line); v != "" {
						base = v
					}
				}
			}
			if base == "" {
				a.plain[head[m[2]:m[3]]] = true
				continue
			}
			a.beans[name] = base
			a.beans["\x00"+head[m[2]:m[3]]+"\x00"+name] = base
		}
	}
}

// receiverBase is the base address of the client a call is made on.
func (x *javaFiles) receiverBase(file, receiver, kind string) string {
	if base := x.clientBase(file); base != "" {
		return base
	}
	if x.addr == nil {
		return ""
	}
	if x.addr.beans == nil {
		x.readBeans()
	}
	for _, m := range javaQualified.FindAllStringSubmatch(x.text(file), -1) {
		if m[2] == receiver && x.addr.beans[m[1]] != "" {
			return x.addr.beans[m[1]]
		}
	}
	if base := x.addr.beans[receiver]; base != "" {
		return base
	}
	// The one client of its kind the application has.
	only := map[string]bool{}
	for name, base := range x.addr.beans {
		if strings.HasPrefix(name, "\x00"+kind+"\x00") {
			only[base] = true
		}
	}
	if len(only) == 1 && !x.addr.plain[kind] {
		for base := range only {
			return base
		}
	}
	return ""
}

// --- clients that are read from the source ------------------------------

var (
	javaApache   = regexp.MustCompile(`\bnew\s+(?:Http(Get|Post|Put|Delete|Patch|Head)|(Get|Post|Put|Delete|Head)Method)\s*\(`)
	javaNetURL   = regexp.MustCompile(`\bnew\s+URL\s*\(`)
	javaSetVerb  = regexp.MustCompile(`\bsetRequestMethod\s*\(\s*(?:"(\w+)"|([A-Za-z_][\w.]*)\s*\))`)
	javaNetReq   = regexp.MustCompile(`\bHttpRequest\s*\.\s*newBuilder\s*\(`)
	javaURICall  = regexp.MustCompile(`\.\s*(?:uri|url)\s*\(`)
	javaNetVerb  = regexp.MustCompile(`\.\s*(GET|POST|PUT|DELETE|HEAD)\s*\(|\.\s*method\s*\(\s*(?:"(\w+)"|([A-Za-z_][\w.]*)\s*[,)])`)
	javaOkHTTP   = regexp.MustCompile(`\bnew\s+Request\s*\.\s*Builder\s*\(\s*\)`)
	javaOkVerb   = regexp.MustCompile(`\.\s*(get|post|put|delete|patch|head)\s*\(`)
	javaOkMethod = regexp.MustCompile(`\.\s*method\s*\(\s*(?:"(\w+)"|([A-Za-z_][\w.]*)\s*[,)])`)
	javaTarget   = regexp.MustCompile(`\.\s*(?:target|resource)\s*\(`)
	javaSubPath  = regexp.MustCompile(`\.\s*path\s*\(`)
	javaOldMarks = []string{"org.apache.http", "org.apache.hc", "org.apache.commons.httpclient", "HttpURLConnection", "HttpsURLConnection", "URLConnection", "java.net.http", "okhttp", ".ws.rs.client", "com.sun.jersey.api.client"}
)

// sourceCalls finds the requests of a file's older clients.
func (x *javaFiles) sourceCalls(file string, enclosing func(file string, line int) *Symbol, res *Result) {
	text := x.text(file)
	has := func(mark string) bool { return strings.Contains(text, mark) }
	if !slices.ContainsFunc(javaOldMarks, has) {
		return
	}
	add := func(method, expr, more, framework string, at int) {
		x.sourceCall(Endpoint{Role: Calls, Method: method, Framework: framework, File: file, Line: 1 + strings.Count(text[:at], "\n")}, expr, more, enclosing, res)
	}
	whole := func(at, made int, again string) string { return javaBuilding(text, at, made, again) }
	// rest is the code from an offset to the end of its statement.
	rest := func(at int) string {
		end := strings.IndexByte(text[at:], ';')
		if end < 0 || end > 1500 {
			end = min(1500, len(text)-at)
		}
		return text[at : at+end]
	}
	firstArg := func(at int) string {
		if args, _ := javaArgs(text, at); len(args) > 0 {
			return args[0]
		}
		return ""
	}
	if has("org.apache.http") || has("org.apache.hc") || has("org.apache.commons.httpclient") {
		for _, loc := range javaApache.FindAllStringSubmatchIndex(text, -1) {
			verb := ""
			for _, i := range []int{2, 4} {
				if loc[i] >= 0 {
					verb = strings.ToUpper(text[loc[i]:loc[i+1]])
				}
			}
			if arg := firstArg(loc[1]); arg != "" {
				add(verb, arg, "", "apache-httpclient", loc[0])
			}
		}
	}
	if has("URLConnection") {
		for _, loc := range javaNetURL.FindAllStringIndex(text, -1) {
			after := text[loc[1]:min(len(text), loc[1]+2500)]
			if i := strings.Index(after, "new URL"); i > 0 {
				after = after[:i]
			}
			if !strings.Contains(after, "openConnection") {
				continue
			}
			verb := "GET"
			if m := javaSetVerb.FindStringSubmatch(after); m != nil {
				verb = strings.ToUpper(m[1]) + m[2]
			} else if strings.Contains(after, "setDoOutput(true)") {
				verb = "POST"
			}
			if arg := firstArg(loc[1]); arg != "" {
				add(verb, arg, "", "java-net", loc[0])
			}
		}
	}
	if has("java.net.http") {
		for _, loc := range javaNetReq.FindAllStringIndex(text, -1) {
			stmt, arg := rest(loc[0]), firstArg(loc[1])
			if arg == "" {
				if u := javaURICall.FindStringIndex(stmt); u != nil {
					if args, _ := javaArgs(stmt, u[1]); len(args) > 0 {
						arg = args[0]
					}
				}
			}
			verb := "GET"
			if m := javaNetVerb.FindStringSubmatch(whole(loc[0], loc[1], "newBuilder")); m != nil {
				verb = strings.ToUpper(m[1]+m[2]) + m[3]
			}
			if arg != "" {
				add(verb, arg, "", "java-net", loc[0])
			}
		}
	}
	if has("okhttp") {
		for _, loc := range javaOkHTTP.FindAllStringIndex(text, -1) {
			stmt := rest(loc[0])
			u := javaURICall.FindStringIndex(stmt)
			if u == nil {
				continue
			}
			verb := "GET"
			if m := javaOkMethod.FindStringSubmatch(whole(loc[0], loc[1], "new Request")); m != nil {
				verb = strings.ToUpper(m[1]) + m[2]
			} else if m := javaOkVerb.FindStringSubmatch(whole(loc[0], loc[1], "new Request")); m != nil {
				verb = strings.ToUpper(m[1])
			}
			if args, _ := javaArgs(stmt, u[1]); len(args) > 0 {
				add(verb, args[0], "", "okhttp", loc[0])
			}
		}
	}
	if has(".ws.rs.client") || has("com.sun.jersey.api.client") {
		for _, loc := range javaTarget.FindAllStringIndex(text, -1) {
			stmt := rest(loc[0])
			m := javaOkVerb.FindStringSubmatch(stmt)
			if m == nil {
				continue // a target kept for later
			}
			more := ""
			for _, p := range javaSubPath.FindAllStringIndex(stmt, -1) {
				args, _ := javaArgs(stmt, p[1])
				if len(args) == 0 {
					continue
				}
				if v, ok := x.strings(file, args[0]); ok && len(v) == 1 {
					more = joinPath(more, v[0])
				} else {
					more = joinPath(more, "{}")
				}
			}
			if arg := firstArg(loc[1]); arg != "" {
				add(strings.ToUpper(m[1]), arg, more, "jax-rs-client", loc[0])
			}
		}
	}
}

// sourceCall records a request to the URL an expression is, with more of a
// path after it. e has its method; one that is not written there is a word,
// the parameter it is.
func (x *javaFiles) sourceCall(e Endpoint, expr, more string, enclosing func(file string, line int) *Symbol, res *Result) {
	target, p, ok := x.address(e.File, expr, e.Line)
	verb := ""
	if !httpVerb(e.Method) {
		if v, known := x.verb(e.File, e.Method); known {
			e.Method = v
		} else {
			e.Method, verb = "*", e.Method
		}
	}
	// "/api" + path: what follows is no segment of its own.
	whole := NormalPath(p)
	ends := strings.HasSuffix(whole, "{}") && !strings.HasSuffix(whole, "/{}")
	if more == "" && (!ok || ends || !fixedSegment(whole)) {
		if calls, found := x.viaHelper(e, expr, verb, enclosing, 0); found {
			res.Endpoints = append(res.Endpoints, calls...)
			return
		}
	}
	if !ok {
		res.Gaps = append(res.Gaps, Gap{e.File, e.Line, "the URL of the " + e.Framework + " call is built at run time"})
		return
	}
	if more != "" {
		p = joinPath(p, more)
	}
	if target == "{}" {
		target = "" // "https://" + host
	}
	e.Path, e.Target = p, target
	if s := enclosing(e.File, e.Line); s != nil {
		e.From, e.Symbol = s.Qualified, s.Key
	}
	verbs := []string{e.Method}
	if verb != "" {
		if given := x.verbsGiven(e, verb, enclosing); len(given) > 0 {
			verbs = given
		}
	}
	for _, v := range verbs {
		e.Method, e.Key = v, Key(v, p)
		res.Endpoints = append(res.Endpoints, e)
	}
}

// javaBuilding is the code from an offset that a request's builder, kept in
// a variable, is finished in: b.method("POST", body) on a line of its own.
// It ends where the next is made.
func javaBuilding(text string, at, made int, again string) string {
	stmt := text[at:min(len(text), at+2500)]
	if end := strings.IndexByte(stmt, ';'); end >= 0 && strings.Contains(stmt[:end], ".build(") {
		return stmt[:end]
	}
	if i := strings.Index(stmt[min(made-at, len(stmt)):], again); i >= 0 {
		stmt = stmt[:made-at+i]
	}
	for _, close := range []string{"\n    }\n", "\n\t}\n"} {
		if i := strings.Index(stmt, close); i >= 0 {
			stmt = stmt[:i]
		}
	}
	return stmt
}
