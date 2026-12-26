package boundary

import (
	"net"
	"regexp"
	"sort"
	"strings"
)

// A path in the code is not always the path on the wire: Spring Boot serves
// everything under server.servlet.context-path, and a gateway may add a
// prefix of its own. What stays the same on both sides is the service's
// name: a Feign client names the service it calls, and the service's
// configuration says what it registers as. So each module's name and base
// path are read from its Spring Boot configuration, and a call records the
// name it is addressed to.

// Service is one deployable of a repository.
type Service struct {
	Name     string // spring.application.name, lower case
	BasePath string // the context path, "" when the module's files do not set it
	Dir      string // the module's directory, "" for the repository root
	File     string // the configuration file that names it
	Line     int
}

// ServiceKey is the boundary key of a service name.
func ServiceKey(name string) string { return "httpsvc:" + strings.ToLower(name) }

var serviceName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ServiceName is the service a call target names, "" when the target is a
// property, an address, or a host outside the cluster. A Kubernetes service
// host (accounts.pay.svc.cluster.local) names its first label.
func ServiceName(target string) string {
	t := strings.ToLower(strings.TrimSpace(target))
	for _, suffix := range []string{".svc.cluster.local", ".svc"} {
		if rest, ok := strings.CutSuffix(t, suffix); ok {
			t, _, _ = strings.Cut(rest, ".")
		}
	}
	if t == "localhost" || net.ParseIP(t) != nil || !serviceName.MatchString(t) {
		return ""
	}
	return t
}

// moduleOf is the directory of the build module that holds a source file:
// what precedes src/main/. ok is false for a file outside that layout.
func moduleOf(file string) (dir string, ok bool) {
	if strings.HasPrefix(file, "src/main/") {
		return "", true
	}
	if i := strings.Index(file, "/src/main/"); i >= 0 {
		return file[:i], true
	}
	return "", false
}

// basePathKeys are the settings that put a service under a path.
var basePathKeys = []string{"server.servlet.context-path", "server.context-path", "server.servlet.contextPath",
	"server.contextPath", "spring.webflux.base-path"}

// springConfigFiles are read in this order; the first to set a key wins.
var springConfigFiles = []string{"bootstrap.yml", "bootstrap.yaml", "bootstrap.properties",
	"application.yml", "application.yaml", "application.properties"}

// springService reads a module's name and base path from its Spring Boot
// configuration. The zero Service means it has none.
func springService(dir string, read func(string) []string) Service {
	svc := Service{Dir: dir}
	prefix := "src/main/resources/"
	if dir != "" {
		prefix = dir + "/" + prefix
	}
	for _, name := range springConfigFiles {
		file := prefix + name
		lines := read(file)
		if lines == nil {
			continue
		}
		var keys map[string]configValue
		if strings.HasSuffix(name, ".properties") {
			keys = propertiesKeys(lines)
		} else {
			keys = yamlKeys(lines)
		}
		if v, ok := keys["spring.application.name"]; ok && svc.Name == "" {
			if n := strings.ToLower(v.text); serviceName.MatchString(n) {
				svc.Name, svc.File, svc.Line = n, file, v.line
			}
		}
		for _, k := range basePathKeys {
			if v, ok := keys[k]; ok && svc.BasePath == "" && strings.HasPrefix(v.text, "/") {
				svc.BasePath = strings.TrimRight(v.text, "/")
			}
		}
	}
	return svc
}

// springSettings are a module's Spring settings by name; the first file to
// set one wins.
func springSettings(dir string, read func(string) []string) map[string]string {
	prefix := "src/main/resources/"
	if dir != "" {
		prefix = dir + "/" + prefix
	}
	out := map[string]string{}
	for _, name := range springConfigFiles {
		lines := read(prefix + name)
		if lines == nil {
			continue
		}
		keys := yamlKeys(lines)
		if strings.HasSuffix(name, ".properties") {
			keys = propertiesKeys(lines)
		}
		for k, v := range keys {
			if _, set := out[k]; !set {
				out[k] = v.text
			}
		}
	}
	return out
}

type configValue struct {
	text string
	line int
}

var placeholder = regexp.MustCompile(`^\$\{[^:}]+(?::([^}]*))?\}$`)

// configScalar cleans a configuration value: quotes and comments off, and
// "${NAME:default}" read as its default. ok is false when nothing is known.
func configScalar(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		v = v[1 : len(v)-1]
	} else if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	if m := placeholder.FindStringSubmatch(v); m != nil {
		v = m[1]
	}
	if v == "" || strings.Contains(v, "${") {
		return "", false
	}
	return v, true
}

// yamlKeys flattens the scalar values of a YAML file to dotted keys. It
// reads block mappings, which is how Spring configuration is written; the
// first document that sets a key wins, so a profile section later in the
// file does not replace the default.
func yamlKeys(lines []string) map[string]configValue {
	out := map[string]configValue{}
	type level struct {
		indent int
		key    string
	}
	var stack []level
	for i, raw := range lines {
		line := strings.TrimRight(raw, " \t\r")
		trimmed := strings.TrimLeft(line, " ")
		if trimmed == "" || trimmed[0] == '#' || trimmed[0] == '-' {
			if strings.HasPrefix(trimmed, "---") {
				stack = stack[:0]
			}
			continue
		}
		colon := strings.Index(trimmed, ":")
		if colon <= 0 || (colon+1 < len(trimmed) && trimmed[colon+1] != ' ') {
			continue
		}
		indent := len(line) - len(trimmed)
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		key := strings.Trim(strings.TrimSpace(trimmed[:colon]), `"'`)
		path := key
		if len(stack) > 0 {
			path = stack[len(stack)-1].key + "." + key
		}
		value := strings.TrimSpace(trimmed[colon+1:])
		if value == "" || value[0] == '#' {
			stack = append(stack, level{indent, path})
			continue
		}
		if v, ok := configScalar(value); ok {
			if _, dup := out[path]; !dup {
				out[path] = configValue{v, i + 1}
			}
		}
	}
	return out
}

func propertiesKeys(lines []string) map[string]configValue {
	out := map[string]configValue{}
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		at := strings.IndexAny(line, "=:")
		if at <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:at])
		if v, ok := configScalar(line[at+1:]); ok {
			if _, dup := out[key]; !dup {
				out[key] = configValue{v, i + 1}
			}
		}
	}
	return out
}

// placeServices puts each served route under its module's base path and
// names the service that serves it.
func placeServices(res *Result, read func(string) []string) {
	modules := map[string]Service{}
	named := map[string]Service{}
	for i := range res.Endpoints {
		e := &res.Endpoints[i]
		if e.Role != Serves {
			continue
		}
		home := e.home
		if home == "" {
			home = e.File
		}
		dir, ok := moduleOf(home)
		if !ok {
			continue
		}
		svc, seen := modules[dir]
		if !seen {
			svc = springService(dir, read)
			modules[dir] = svc
		}
		if svc.BasePath != "" {
			e.Path = joinPath(svc.BasePath, e.Path)
			e.Key = Key(e.Method, e.Path)
		}
		if svc.Name != "" {
			e.Service = svc.Name
			named[dir] = svc
		} else if n := strings.ToLower(dir[strings.LastIndexByte(dir, '/')+1:]); serviceName.MatchString(n) && !plainDir[n] {
			e.Called = n
		}
	}
	for _, svc := range named {
		res.Services = append(res.Services, svc)
	}
	sort.Slice(res.Services, func(i, j int) bool {
		a, b := res.Services[i], res.Services[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Dir < b.Dir
	})
}

// Under reports whether a called route is a served route below a path
// prefix: the same method, and the served path at the end of the called
// one. prefix is what precedes it ("" for the same path). It is meant for
// a call already known to be addressed to the serving service.
func Under(called, served string) (prefix string, ok bool) {
	cm, cp, ok1 := splitKey(called)
	sm, sp, ok2 := splitKey(served)
	if !ok1 || !ok2 || (cm != sm && cm != "*" && sm != "*") {
		return "", false
	}
	if cp == sp {
		return "", true
	}
	if sp == "/" {
		prefix = cp // the service's root, under its base path
	} else if strings.HasSuffix(cp, sp) {
		prefix = cp[:len(cp)-len(sp)]
	} else {
		return "", false
	}
	// A route with no fixed segment ends every path: take it only one
	// segment down, where a context path puts it.
	if !fixedSegment(sp) && strings.Count(prefix, "/") != 1 {
		return "", false
	}
	return prefix, !strings.Contains(prefix, "{}")
}

// everyService are paths that say nothing of whose they are.
var everyService = map[string]bool{"/": true, "/health": true, "/healthz": true, "/healthcheck": true, "/health-check": true, "/health/live": true, "/health/ready": true,
	"/livez": true, "/readyz": true, "/live": true, "/ready": true, "/liveness": true, "/readiness": true, "/ping": true, "/status": true, "/version": true, "/info": true,
	"/metrics": true, "/actuator": true, "/actuator/health": true, "/actuator/info": true, "/actuator/prometheus": true, "/favicon.ico": true, "/robots.txt": true}

// OfEveryService reports whether nearly every service answers to a route:
// its root, a health check. A call to it that names no service could be to
// any of them, and its method and path link it to none.
func OfEveryService(key string) bool {
	_, path, ok := splitKey(key)
	return ok && (everyService[path] || !fixedSegment(path))
}

func fixedSegment(path string) bool {
	for _, seg := range strings.Split(path, "/") {
		if seg != "" && seg != "{}" {
			return true
		}
	}
	return false
}

func splitKey(key string) (method, path string, ok bool) {
	rest, found := strings.CutPrefix(key, "http:")
	if !found {
		return "", "", false
	}
	method, path, ok = strings.Cut(rest, " ")
	return method, path, ok
}
