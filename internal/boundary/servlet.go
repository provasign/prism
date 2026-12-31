package boundary

import (
	"encoding/xml"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Java web applications from before Spring MVC say what they serve in XML:
//
//	servlets   web.xml: a <servlet> class and the <url-pattern>s it is
//	           mapped at; or @WebServlet on the class. The HTTP methods are
//	           the class's doGet, doPost, …
//	Struts 1   struts-config.xml: <action path="/list" type="…Action">,
//	           under the pattern web.xml maps the ActionServlet at (*.do)
//	Struts 2   struts.xml: <package namespace="/a"><action name="list">,
//	           with the extension .action unless a constant says otherwise
//
// The same web.xml puts a framework's servlet under a path (Spring's
// DispatcherServlet at /api/*), and every route the framework serves with
// it.

// WebFiles lists a checkout's web.xml and Struts configuration files.
func WebFiles(tree *Checkout) []string {
	var out []string
	for _, f := range tree.Files(".xml") {
		if isWebXML(f) || isStrutsXML(f) {
			out = append(out, f)
		}
	}
	return out
}

func isWebXML(f string) bool {
	base := path.Base(f)
	return (base == "web.xml" || base == "web-fragment.xml") && !IsTestPath(f)
}

func isStrutsXML(f string) bool {
	base := path.Base(f)
	return strings.HasPrefix(base, "struts") && strings.HasSuffix(base, ".xml") && !IsTestPath(f)
}

// xmlNode is an element with the line it starts on.
type xmlNode struct {
	name     string
	attrs    map[string]string
	text     string
	line     int
	children []*xmlNode
}

func parseXML(lines []string) *xmlNode {
	src := strings.Join(lines, "\n")
	d := xml.NewDecoder(strings.NewReader(src))
	d.Strict = false
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	root := &xmlNode{}
	stack := []*xmlNode{root}
	line, at := 1, 0
	for {
		tok, err := d.Token()
		if err != nil {
			return root // what was read before a mistake holds
		}
		top := stack[len(stack)-1]
		switch t := tok.(type) {
		case xml.StartElement:
			if to := min(int(d.InputOffset()), len(src)); to > at {
				line += strings.Count(src[at:to], "\n")
				at = to
			}
			n := &xmlNode{name: t.Name.Local, attrs: map[string]string{}, line: line}
			for _, a := range t.Attr {
				n.attrs[a.Name.Local] = strings.TrimSpace(a.Value)
			}
			top.children = append(top.children, n)
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			top.text += string(t)
		}
	}
}

func (n *xmlNode) all(name string) []*xmlNode {
	var out []*xmlNode
	for _, c := range n.children {
		if c.name == name {
			out = append(out, c)
		}
		out = append(out, c.all(name)...)
	}
	return out
}

func (n *xmlNode) value(name string) string {
	for _, c := range n.children {
		if c.name == name {
			return strings.TrimSpace(c.text)
		}
	}
	return ""
}

type servletMapping struct {
	class, pattern, file string
	line                 int
	init                 map[string]string
}

func servletMappings(file string, lines []string) []servletMapping {
	doc := parseXML(lines)
	classes, inits := map[string]string{}, map[string]map[string]string{}
	for _, s := range doc.all("servlet") {
		name := s.value("servlet-name")
		classes[name] = s.value("servlet-class")
		inits[name] = map[string]string{}
		for _, p := range s.all("init-param") {
			inits[name][p.value("param-name")] = p.value("param-value")
		}
	}
	var out []servletMapping
	for _, m := range doc.all("servlet-mapping") {
		name := m.value("servlet-name")
		for _, p := range m.all("url-pattern") {
			if class := classes[name]; class != "" {
				out = append(out, servletMapping{class: class, pattern: strings.TrimSpace(p.text), file: file, line: p.line, init: inits[name]})
			}
		}
	}
	return out
}

// frameworkServlets are the servlets that serve a framework's routes: the
// framework names of the endpoints under them.
var frameworkServlets = map[string][]string{
	"org.springframework.web.servlet.DispatcherServlet":                 {"spring-mvc", "openapi"},
	"org.glassfish.jersey.servlet.ServletContainer":                     {"jax-rs", "raml"},
	"com.sun.jersey.spi.container.servlet.ServletContainer":             {"jax-rs", "raml"},
	"com.sun.jersey.spi.spring.container.servlet.SpringServlet":         {"jax-rs", "raml"},
	"org.apache.cxf.transport.servlet.CXFServlet":                       {"jax-rs", "raml"},
	"org.apache.cxf.jaxrs.servlet.CXFNonSpringJaxrsServlet":             {"jax-rs", "raml"},
	"org.jboss.resteasy.plugins.server.servlet.HttpServletDispatcher":   {"jax-rs", "raml"},
	"org.jboss.resteasy.plugins.server.servlet.HttpServlet30Dispatcher": {"jax-rs", "raml"},
	"org.apache.wink.server.internal.servlet.RestServlet":               {"jax-rs", "raml"},
	"org.restlet.ext.servlet.ServerServlet":                             nil,
	"org.apache.struts.action.ActionServlet":                            nil,
	"javax.faces.webapp.FacesServlet":                                   nil,
	"jakarta.faces.webapp.FacesServlet":                                 nil,
	"org.apache.jasper.servlet.JspServlet":                              nil,
	"org.apache.catalina.servlets.DefaultServlet":                       nil,
	"org.apache.axis.transport.http.AxisServlet":                        nil,
	"org.apache.axis2.transport.http.AxisServlet":                       nil,
	"com.sun.xml.ws.transport.http.servlet.WSServlet":                   nil,
	"org.springframework.ws.transport.http.MessageDispatcherServlet":    nil,
	"org.springframework.web.context.support.HttpRequestHandlerServlet": nil,
}

var doMethods = map[string]string{"doGet": "GET", "doPost": "POST", "doPut": "PUT", "doDelete": "DELETE", "doPatch": "PATCH", "service": "*"}

// servletScan finds what the XML names among the repository's classes.
type servletScan struct {
	x       *javaFiles
	classes map[string][]*Symbol // simple name
	methods map[[2]string][]*Symbol
	res     Result
}

var javaPackage = regexp.MustCompile(`^\s*package\s+([\w.]+)\s*;`)

func (s *servletScan) class(name string) *Symbol {
	pkg, simple := "", name
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		pkg, simple = name[:i], name[i+1:]
	}
	for _, c := range s.classes[simple] {
		for _, l := range s.x.file(c.File) {
			if m := javaPackage.FindStringSubmatch(l); m != nil {
				if pkg == "" || m[1] == pkg {
					return c
				}
				break
			}
		}
	}
	return nil
}

var javaExtends = regexp.MustCompile(`\bextends\s+([\w.]+)`)

// declares lists a class's methods with the given names, its own first and
// then those of the superclasses the repository has. outside is a
// superclass it does not have.
func (s *servletScan) declares(c *Symbol, names map[string]string) (found []*Symbol, outside string) {
	have := map[string]bool{}
	for depth := 0; c != nil && depth < 6; depth++ {
		for _, m := range s.methods[[2]string{c.File, c.Qualified}] {
			if _, ok := names[m.Name]; ok && !have[m.Name] {
				have[m.Name] = true
				found = append(found, m)
			}
		}
		super := ""
		lines := s.x.file(c.File)
		for n := s.x.declarationLine(c); n >= 1 && n <= len(lines) && n <= c.End; n++ {
			if m := javaExtends.FindStringSubmatch(lines[n-1]); m != nil {
				super = m[1]
			}
			if strings.Contains(lines[n-1], "{") {
				break
			}
		}
		if super == "" {
			return found, ""
		}
		next := s.class(super[strings.LastIndexByte(super, '.')+1:])
		if next == nil || next == c {
			return found, super
		}
		c = next
	}
	return found, ""
}

// servlet records a class mapped at a pattern.
func (s *servletScan) servlet(c *Symbol, pattern, file string, line int) {
	paths := []string{pattern}
	switch {
	case strings.HasPrefix(pattern, "*."):
		s.res.Gaps = append(s.res.Gaps, Gap{file, line, c.Qualified + " serves every path that ends in " + pattern[1:]})
		return
	case pattern == "/" || pattern == "/*" || pattern == "":
		s.res.Gaps = append(s.res.Gaps, Gap{file, line, c.Qualified + " serves every path of the application"})
		return
	case strings.HasSuffix(pattern, "/*"): // the path itself and what is below
		paths = []string{strings.TrimSuffix(pattern, "/*"), pattern}
	}
	found, _ := s.declares(c, doMethods)
	if len(found) == 0 {
		found = []*Symbol{{Name: "service", Qualified: c.Qualified, Key: c.Key}} // from a base class in a library
	}
	for _, m := range found {
		from, key := m.Qualified, m.Key
		for _, p := range paths {
			if !strings.HasPrefix(p, "/") {
				p = "/" + p
			}
			s.res.Endpoints = append(s.res.Endpoints, Endpoint{Role: Serves, Method: doMethods[m.Name], Path: p, Key: Key(doMethods[m.Name], p),
				Framework: "servlet", File: file, Line: line, From: from, Symbol: key, home: c.File})
		}
	}
}

// Servlets finds the routes of a repository's servlets and Struts actions.
// files lists its web.xml and Struts files (WebFiles).
func Servlets(files func() []string, syms []Symbol, read func(string) []string) Result {
	s := &servletScan{x: &javaFiles{read: read, lines: map[string][]string{}, consts: map[string]map[string]string{}},
		classes: map[string][]*Symbol{}, methods: map[[2]string][]*Symbol{}}
	java := false
	for i := range syms {
		sym := &syms[i]
		if !strings.HasSuffix(sym.File, ".java") {
			continue
		}
		java = true
		switch sym.Kind {
		case "class":
			s.classes[sym.Name] = append(s.classes[sym.Name], sym)
		case "method":
			k := [2]string{sym.File, sym.Parent}
			s.methods[k] = append(s.methods[k], sym)
		}
	}
	if !java {
		return s.res
	}
	for i := range syms {
		if syms[i].Kind == "class" && strings.HasSuffix(syms[i].File, ".java") {
			s.annotated(&syms[i])
		}
	}
	list := files()
	var mappings []servletMapping
	for _, f := range list {
		if !isWebXML(f) {
			continue
		}
		for _, m := range servletMappings(f, read(f)) {
			mappings = append(mappings, m)
			if _, framework := frameworkServlets[m.class]; framework {
				continue
			}
			if c := s.class(m.class); c != nil && !s.actionServlet(c) {
				s.servlet(c, m.pattern, m.file, m.line)
			}
		}
	}
	for _, f := range list {
		if isStrutsXML(f) {
			s.struts(f, parseXML(read(f)), mappings)
		}
	}
	placeServices(&s.res, read)
	s.res.sort()
	return s.res
}

// annotated reads @WebServlet.
func (s *servletScan) annotated(c *Symbol) {
	for _, a := range c.Annotations {
		name, args := annotation(a)
		if name != "WebServlet" {
			continue
		}
		at := attributes(args)
		expr := at["urlPatterns"]
		if expr == "" {
			expr = at["value"]
		}
		line := s.x.annotationLine(c, name)
		patterns, ok := s.x.strings(c.File, expr)
		if !ok {
			s.res.Gaps = append(s.res.Gaps, Gap{c.File, line, "the path of " + c.Qualified + " is not a literal or a constant of this file"})
			return
		}
		for _, p := range patterns {
			s.servlet(c, p, c.File, line)
		}
	}
}

// struts reads one Struts file, of either generation.
func (s *servletScan) struts(file string, doc *xmlNode, mappings []servletMapping) {
	if maps := doc.all("action-mappings"); len(maps) > 0 {
		prefix, suffix, module, known := "", "", "", false
		for _, m := range mappings {
			if a, b := webApp(m.file), webApp(file); a != b && b != "" {
				continue // another application of the repository
			}
			c := s.class(m.class)
			if m.class != "org.apache.struts.action.ActionServlet" && !(c != nil && s.actionServlet(c)) {
				continue
			}
			for param, value := range m.init { // config/admin: the module /admin
				rest, ok := strings.CutPrefix(param, "config/")
				for _, v := range strings.Split(value, ",") {
					if v = strings.TrimSpace(v); ok && v != "" && strings.HasSuffix("/"+file, "/"+strings.TrimPrefix(v, "/")) {
						module = "/" + rest
					}
				}
			}
			if ext, ok := strings.CutPrefix(m.pattern, "*"); ok {
				suffix, known = ext, true
			} else if p, ok := strings.CutSuffix(m.pattern, "/*"); ok {
				prefix, known = p, true
			}
		}
		for _, am := range maps {
			for _, a := range am.all("action") {
				p := a.attrs["path"]
				if p == "" {
					continue
				}
				if !known {
					s.res.Gaps = append(s.res.Gaps, Gap{file, a.line, "a Struts action, with no mapping of the ActionServlet in web.xml"})
					continue
				}
				s.action(a.attrs["type"], map[string]string{"execute": "", "perform": ""}, joinPath(prefix, module+"/"+strings.TrimPrefix(p, "/"))+suffix, file, a.line)
			}
		}
		return
	}
	ext := ".action"
	for _, c := range doc.all("constant") {
		if c.attrs["name"] == "struts.action.extension" {
			first, _, _ := strings.Cut(c.attrs["value"], ",")
			if ext = ""; first != "" {
				ext = "." + first
			}
		}
	}
	for _, p := range doc.all("package") {
		for _, a := range p.all("action") {
			name := a.attrs["name"]
			if name == "" || strings.Contains(name, "*") {
				s.res.Gaps = append(s.res.Gaps, Gap{file, a.line, "a Struts action with a wildcard name"})
				continue
			}
			method := a.attrs["method"]
			if method == "" {
				method = "execute"
			}
			s.action(a.attrs["class"], map[string]string{method: ""}, joinPath(p.attrs["namespace"], "/"+name)+ext, file, a.line)
		}
	}
}

// webApp is the directory of the web application a file under WEB-INF
// belongs to, "" for one that is elsewhere.
func webApp(file string) string {
	if i := strings.Index("/"+file, "/WEB-INF/"); i >= 0 {
		return "/" + ("/" + file)[:i]
	}
	return ""
}

func (s *servletScan) actionServlet(c *Symbol) bool {
	_, outside := s.declares(c, nil)
	return strings.HasSuffix(outside, "ActionServlet")
}

// action records a Struts action, which answers any method.
func (s *servletScan) action(class string, methods map[string]string, p, file string, line int) {
	c := s.class(class)
	if class == "" || c == nil {
		return // a forward to a page, or an action of a library or a Spring bean
	}
	e := Endpoint{Role: Serves, Method: "*", Path: p, Key: Key("*", p), Framework: "struts", File: file, Line: line, From: c.Qualified, Symbol: c.Key, home: c.File}
	if found, _ := s.declares(c, methods); len(found) > 0 {
		e.From, e.Symbol = found[0].Qualified, found[0].Key
	}
	s.res.Endpoints = append(s.res.Endpoints, e)
}

// PlaceServlets puts the routes a framework serves under the path web.xml
// maps its servlet at, or, for JAX-RS, under the application's
// @ApplicationPath. It applies to the module the setting is in.
func (r *Result) PlaceServlets(files func() []string, syms []Symbol, read func(string) []string) {
	of := func(e *Endpoint) string {
		file := e.File
		if e.home != "" {
			file = e.home
		}
		dir, _ := moduleOf(file)
		return dir
	}
	contexts := map[string]string{}
	contextPath := func(dir string, read func(string) []string) string {
		if _, ok := contexts[dir]; !ok {
			contexts[dir] = springService(dir, read).BasePath
		}
		return contexts[dir]
	}
	framed := false
	for i := range r.Endpoints {
		f := r.Endpoints[i].Framework
		framed = framed || r.Endpoints[i].Role == Serves && (f == "spring-mvc" || f == "jax-rs" || f == "openapi" || f == "raml")
	}
	if !framed {
		return
	}
	under := map[[2]string][]string{} // module, framework -> paths
	add := func(dir, framework, pattern string) {
		p := strings.TrimSuffix(strings.TrimSuffix(pattern, "*"), "/")
		if strings.HasPrefix(pattern, "*.") {
			p = ""
		}
		if k := [2]string{dir, framework}; !slices.Contains(under[k], p) {
			under[k] = append(under[k], p)
		}
	}
	for _, f := range files() {
		if !isWebXML(f) {
			continue
		}
		dir := ""
		if i := strings.Index("/"+f, "/src/main/"); i > 0 {
			dir = f[:i-1]
		}
		for _, m := range servletMappings(f, read(f)) {
			for _, framework := range frameworkServlets[m.class] {
				add(dir, framework, m.pattern)
			}
		}
	}
	x := &javaFiles{read: read, lines: map[string][]string{}, consts: map[string]map[string]string{}}
	for i := range syms {
		for _, a := range syms[i].Annotations {
			if name, args := annotation(a); name == "ApplicationPath" && syms[i].Kind == "class" && !IsTestPath(syms[i].File) {
				if v, ok := x.strings(syms[i].File, attributes(args)["value"]); ok && len(v) == 1 {
					dir, _ := moduleOf(syms[i].File)
					add(dir, "jax-rs", "/"+strings.Trim(v[0], "/")+"/*")
					add(dir, "raml", "/"+strings.Trim(v[0], "/")+"/*")
				}
			}
		}
	}
	for i := range r.Endpoints {
		e := &r.Endpoints[i]
		paths := under[[2]string{of(e), e.Framework}]
		// Two mappings, or two applications: which one serves the route is
		// not said, and the path stays as the code has it.
		if e.Role != Serves || len(paths) != 1 || paths[0] == "" {
			continue
		}
		// Below the context path, which the route already has.
		context := contextPath(of(e), read)
		rest := e.Path
		if context != "" {
			rest = strings.TrimPrefix(rest, context)
		}
		e.Path = joinPath(context, joinPath(paths[0], rest))
		e.Key = Key(e.Method, e.Path)
	}
}
