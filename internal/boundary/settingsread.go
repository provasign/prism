package boundary

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// The code says "${ORDERS_URL}/orders"; where that is, a deployment says:
//
//	Kubernetes    a ConfigMap's data, the env of a workload's containers
//	Helm          values.yaml, and the env of the chart's templates
//	Compose       a service's environment
//	.env files, a Dockerfile's ENV
//	Spring        application.yml and .properties, also one per service
//	.NET          appsettings.json
//
// Only addresses are read: the host and the path of a value that is one, of
// a setting that is named like one. The rest of these files, where
// credentials are kept, is never recorded, and a Kubernetes Secret is not
// opened.

// Setting is the address one place gives a setting.
type Setting struct {
	Name string // as written: ORDERS_URL, orders.base-url, Orders:Url
	Host string // "orders", "orders.pay.svc", "orders.example.com"
	Path string // what the address has after the host, "" for nothing
	// Workload is what the setting is given to: a deployment, a Compose
	// service, the directory of a .env file; "" when the file does not say.
	Workload string
	Via      string
	File     string
	Line     int

	alias string // the setting this one takes its value from
}

// settingLine is a line of a file that may give an address, for git grep.
const settingLine = `(url|uri|addr|address|host|hostname|endpoint|baseaddress|server|gateway|service|api)[a-z0-9_]*["']?[[:space:]]*[:=]|name:[[:space:]]*["']?[a-z0-9_]*(url|uri|addr|address|host|endpoint|service|api)|://`

// SettingFiles lists the files of a checkout that may give settings an
// address.
func SettingFiles(root string) []string {
	var out []string
	for _, rel := range trackedFiles(root, ".yml", ".yaml", ".json", ".properties", ".env", "Dockerfile", ".env.*") {
		base := strings.ToLower(path.Base(rel))
		if IsTestPath(rel) || strings.HasSuffix(base, "lock.json") || strings.HasSuffix(base, "lock.yaml") || gatewaySkip.MatchString("/"+rel) {
			continue
		}
		if strings.HasSuffix(base, ".json") && !strings.HasPrefix(base, "appsettings") {
			continue
		}
		if kind := settingKind(rel); (kind == "spring" || kind == "yaml") && strings.Contains("/"+rel, "/.") || kind == "spring" && toolFile.MatchString(base) {
			continue // a tool's own (.mvn, .github), a file of messages
		}
		if settingKind(rel) == "env-file" && (strings.Contains(base, "example") || strings.Contains(base, "sample") || strings.Contains(base, "template")) {
			continue
		}
		st, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || st.Size() > 1<<20 || st.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err == nil && maySet.Match(data) {
			out = append(out, rel)
		}
	}
	return out
}

var maySet = regexp.MustCompile(`(?i)` + strings.ReplaceAll(settingLine, "[[:space:]]", `\s`))

func settingKind(file string) string {
	base := strings.ToLower(path.Base(file))
	switch {
	case base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".env"):
		return "env-file"
	case strings.Contains(base, "dockerfile"):
		return "dockerfile"
	case strings.HasPrefix(base, "appsettings") && strings.HasSuffix(base, ".json"):
		return "appsettings"
	case strings.HasSuffix(base, ".properties"):
		return "spring"
	case strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml"):
		return "yaml"
	}
	return ""
}

var (
	// toolFile matches a .properties file of a tool, or of messages.
	toolFile = regexp.MustCompile(`^(?:gradle|maven|sonar|log4j|logging|logback|commons-logging|jaxb|jasper|serenity|version|build|git|release|pom|checkstyle|project|local|junit|allure|selenium|generator|i18n|label|text|error|validation).*\.properties$|messages?[\w-]*\.properties$|_[a-z]{2}(?:_[a-z]{2})?\.properties$`)
	ownURL   = regexp.MustCompile(`^\s*[\w.-]+\s*[=:]\s*https?://`)
)

// springFile reports whether a .properties file is Spring's: an
// application's own, or one kept for a service in a directory of them.
func springFile(file string) bool {
	base := strings.ToLower(path.Base(file))
	return strings.HasPrefix(base, "application") || strings.HasPrefix(base, "bootstrap") || strings.Contains(strings.ToLower(path.Base(dirOf(file))), "config")
}

type settingScan struct {
	read func(string) []string
	out  []Setting
	// configMaps: name -> its entries; usedBy: name -> the workloads.
	configMaps map[string][]Setting
	usedBy     map[string][]string
	values     map[string]*confNode // chart directory -> its values
}

// Settings reads what the files give settings.
func Settings(files []string, read func(string) []string) []Setting {
	s := &settingScan{read: read, configMaps: map[string][]Setting{}, usedBy: map[string][]string{}, values: map[string]*confNode{}}
	for _, file := range files {
		if base := path.Base(file); base == "values.yaml" || base == "values.yml" {
			if docs := readYAML(read(file)); len(docs) > 0 {
				s.values[dirOf(file)] = docs[0]
			}
		}
	}
	for _, file := range files {
		lines := read(file)
		if lines == nil {
			continue
		}
		dir := path.Base(dirOf(file))
		if dir == "." {
			dir = ""
		}
		switch settingKind(file) {
		case "env-file":
			s.envFile(file, lines, owningDir(file))
		case "dockerfile":
			s.dockerfile(file, lines, owningDir(file))
		case "appsettings":
			if n := readJSON(lines); n != nil {
				s.flat(file, n, "", ":", "appsettings", ProjectName(dir))
			}
		case "spring":
			owner := springOwner(file)
			if !springFile(file) {
				owner = "" // its name is no service's
				// An application's own file: of many things, addresses among
				// them, and those say http.
				own := make([]string, len(lines))
				for i, l := range lines {
					if ownURL.MatchString(l) {
						own[i] = l
					}
				}
				lines = own
			}
			s.flat(file, readProperties(lines), "", ".", "spring", owner)
		case "yaml":
			for _, n := range readYAML(lines) {
				s.document(file, n)
			}
		}
	}
	for name, list := range s.configMaps {
		users := s.usedBy[name]
		for _, x := range list {
			if len(users) == 0 {
				s.out = append(s.out, x)
			}
			for _, u := range users {
				x.Workload = u
				s.out = append(s.out, x)
			}
		}
	}
	sort.SliceStable(s.out, func(i, j int) bool {
		a, b := s.out[i], s.out[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Workload < b.Workload
	})
	return s.out
}

// owningDir is the directory a service's own files are in: past one that
// only holds its container's.
func owningDir(file string) string {
	for d := dirOf(file); d != "" && d != "."; d = dirOf(d) {
		if n := strings.ToLower(path.Base(d)); !plainDir[n] && n != "docker" && n != "deploy" && n != "config" && n != "env" {
			return n
		}
	}
	return ""
}

// springOwner is the service a Spring file is for: the module it is in, or
// the name of a file that is kept for one (a configuration repository's
// orders-service.yml).
func springOwner(file string) string {
	stem := strings.ToLower(strings.TrimSuffix(path.Base(file), path.Ext(file)))
	for _, own := range []string{"application", "bootstrap"} {
		if stem == own || strings.HasPrefix(stem, own+"-") {
			if dir, ok := moduleOf(file); ok {
				return strings.ToLower(path.Base("/" + dir))
			}
			return owningDir(file)
		}
	}
	return stem
}

// add records a setting when its value is an address.
func (s *settingScan) add(name, value, workload, via, file string, line int) {
	if x, ok := address(name, value); ok {
		x.Workload, x.Via, x.File, x.Line = strings.ToLower(workload), via, file, line
		s.out = append(s.out, x)
	}
}

var (
	plainHost   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*(?:\.[A-Za-z0-9-]+)*$`)
	notAnHTTP   = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:db|database|datasource|jdbc|sql|mysql|postgres\w*|pg|mongo\w*|redis|kafka|rabbit\w*|amqp|mq|smtp|mail|ldap|cassandra|elastic\w*|zookeeper|nats|memcached?|broker|otel|otlp|jaeger|zipkin)(?:$|[^a-z])`)
	tokenURL    = regexp.MustCompile(`(?i)token[a-z0-9_-]*(?:url|uri|endpoint)$`)
	notASetting = regexp.MustCompile(`(?i)(?:password|passwd|secret|token|credential|private|apikey|api[_.-]?key|cert)`)
	aliasOnly   = regexp.MustCompile(`^(?:https?://)?\$\{([^{}:]+)(?::-?([^{}]*))?\}(/[^${}]*)?$`)
	envPort     = regexp.MustCompile(`:(?:\$\{[^{}]*\}|\$\([^()]*\)|\$\w+|\{\{[^{}]*\}\})`)
	hostName    = regexp.MustCompile(`(?i)(?:url|uri|addr|address|host|hostname|endpoint|baseaddress|base|server|gateway|service|api)s?$`)
)

// address reads the value of a setting as an address: an http URL of any
// setting, or a bare host of one that is named for holding it.
func address(name, value string) (Setting, bool) {
	x := Setting{Name: name}
	value = strings.TrimSpace(value)
	last := name[strings.LastIndexAny(name, ".:")+1:]
	words := camel.ReplaceAllString(name, "${1}_$2") // databaseUrl is of a database
	if notValue.MatchString(value) || notASetting.MatchString(name[:len(name)-len(last)]) {
		return x, false // "unknown"; keyVault.secretNames.ordersUrl: the name of a secret
	}
	// TOKEN_URL is where tokens come from, and no token.
	secret := notASetting.MatchString(last) && !(tokenURL.MatchString(last) && strings.HasPrefix(value, "http") && !strings.ContainsAny(value, "@?"))
	if value == "" || len(value) > 300 || secret || notAnHTTP.MatchString(words) && !strings.HasPrefix(value, "http") {
		return x, false
	}
	value = envPort.ReplaceAllString(value, "")
	if m := aliasOnly.FindStringSubmatch(value); m != nil {
		if m[2] != "" && !localURL(m[2]) { // "${ORDERS_URL:http://orders:8080}"
			if y, ok := address(name, m[2]); ok {
				y.alias, y.Path = m[1], settingPath(words, y.Host, y.Path+m[3])
				return y, true
			}
		}
		if hostName.MatchString(last) || strings.Contains(value, "://") {
			x.alias, x.Path = m[1], settingPath(words, "", m[3])
			return x, true
		}
		return x, false
	}
	if strings.ContainsAny(value, "{}$<>[]*\" ,") || localURL(value) {
		return x, false
	}
	lower := strings.ToLower(value)
	switch i := strings.Index(lower, "://"); {
	case i >= 0 && !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "https+http://") && !strings.HasPrefix(lower, "lb://"):
		return x, false
	case i >= 0:
		x.Host, x.Path = SplitURL(value)
	default:
		if !hostName.MatchString(last) || strings.HasPrefix(value, "/") {
			return x, false
		}
		host, p, _ := strings.Cut(value, "/")
		x.Host = hostOf(host)
		if p != "" {
			x.Path = "/" + p
		}
		port := strings.Contains(host, ":")
		switch {
		case p != "" && !port && !strings.Contains(x.Host, "."):
			return x, false // "namespace/name", which is no address
		case !port && !strings.Contains(x.Host, ".") && !namesHost.MatchString(last):
			return x, false // "true", "v1", "orders-gateway": a word
		}
	}
	x.Path = settingPath(words, x.Host, x.Path)
	// https://unknown: a placeholder is no less one for being in a URL.
	return x, plainHost.MatchString(x.Host) && !notValue.MatchString(x.Host)
}

// settingPath is the path of an address as it is recorded: without its
// query, and with what may be a secret in it blanked.
func settingPath(words, host, path string) string {
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	if hookNamed.MatchString(words) {
		host = "hooks"
	}
	return MaskPath(host, strings.TrimRight(path, "/"))
}

var (
	camel    = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	notValue = regexp.MustCompile(`(?i)^(?:true|false|unknown|none|null|nil|undefined|n/?a|tbd|todo|default|disabled|enabled|empty|example|placeholder|change[-_]?me|replace[-_]?me|dummy|fake|xxx+|your[-_].*)$`)
)

var namesHost = regexp.MustCompile(`(?i)(?:host|hostname|addr|address|url|uri|endpoint)s?$`)

// blankedValue stands for a secret one setting takes from another
// (URL=https://api.example.com/$API_KEY/v1): MaskPath makes it {}.
const blankedValue = "blanked0000value0000"

func (s *settingScan) envFile(file string, lines []string, workload string) {
	vars := map[string]string{}
	for i, raw := range lines {
		name, value, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(raw), "export "), "=")
		if !ok || strings.HasPrefix(name, "#") {
			continue
		}
		name, value = strings.TrimSpace(name), yamlScalar(strings.TrimSpace(value))
		value = envRef.ReplaceAllStringFunc(value, func(r string) string {
			ref := strings.Trim(r, "${}")
			if v, ok := vars[ref]; ok {
				if notASetting.MatchString(ref) {
					return blankedValue
				}
				return v
			}
			return r
		})
		// Doubled line by line (B=$A$A), a few names fill the memory.
		// No address is as long as this.
		if len(value) > 1000 {
			value = ""
		}
		vars[name] = value
		s.add(name, value, workload, "env-file", file, i+1)
	}
}

var (
	envRef    = regexp.MustCompile(`\$\{\w+\}|\$\w+`)
	dockerEnv = regexp.MustCompile(`([A-Za-z_]\w*)=("[^"]*"|'[^']*'|\S+)`)
)

func (s *settingScan) dockerfile(file string, lines []string, workload string) {
	in := false
	for i, raw := range lines {
		t := strings.TrimSpace(raw)
		if rest, ok := strings.CutPrefix(t, "ENV "); ok {
			in, t = true, strings.TrimSpace(rest)
			if name, value, ok := strings.Cut(t, " "); ok && !strings.Contains(name, "=") {
				s.add(name, yamlScalar(strings.TrimSpace(value)), workload, "dockerfile", file, i+1)
				in = false
			}
		}
		if in {
			for _, m := range dockerEnv.FindAllStringSubmatch(t, -1) {
				s.add(m[1], strings.Trim(m[2], `"'`), workload, "dockerfile", file, i+1)
			}
		}
		if !strings.HasSuffix(t, `\`) {
			in = false
		}
	}
}

// flat reads every scalar of a document, each by its whole name.
func (s *settingScan) flat(file string, n *confNode, prefix, sep, via, workload string) {
	if n == nil {
		return
	}
	for _, k := range n.keys {
		v, name := n.kids[confName(k)], k
		// A chart's generic-service.env.ORDERS_URL is what the container
		// gets as ORDERS_URL.
		if prefix != "" && !(via == "helm" && chartEnvName.MatchString(k)) {
			name = prefix + sep + k
		}
		if v.text != "" {
			s.add(name, v.text, workload, via, file, v.line)
		}
		s.flat(file, v, name, sep, via, workload)
	}
	for _, item := range n.list {
		if name, value := item.str("name"), item.str("value"); name != "" && value != "" {
			s.add(name, value, workload, via, file, item.line)
			continue
		}
		s.flat(file, item, prefix, sep, via, workload)
	}
}

var chartEnvName = regexp.MustCompile(`^[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+$`)

var templated = regexp.MustCompile(`\{\{[^{}]*\}\}`)

// chartOf is the chart a template is of: the directory of its values.yaml.
func (s *settingScan) chartOf(file string) string {
	for d := dirOf(file); ; d = dirOf(d) {
		if s.values[d] != nil {
			return d
		}
		if d == "" || d == "." {
			return ""
		}
	}
}

// chartName is what a chart deploys, by its directory: orders/chart and
// charts/orders are of orders.
func chartName(dir string) string {
	for d := dir; d != "" && d != "."; d = dirOf(d) {
		if n := strings.ToLower(path.Base(d)); n != "chart" && n != "charts" && n != "helm" && n != "deploy" && n != "k8s" {
			return n
		}
	}
	return ""
}

var valueOfChart = regexp.MustCompile(`^\{\{-?\s*(?:tpl\s+)?\.Values\.([\w.]+)[^{}]*\}\}$`)

// text is a scalar of a manifest, with a chart's value filled in.
func (s *settingScan) text(file, v string) string {
	if m := valueOfChart.FindStringSubmatch(strings.TrimSpace(v)); m != nil {
		if got := s.values[s.chartOf(file)].get(strings.Split(m[1], ".")...); got != nil {
			return got.text
		}
	}
	return v
}

func (s *settingScan) document(file string, n *confNode) {
	base := strings.ToLower(path.Base(file))
	kind := n.str("kind")
	switch {
	case kind == "Secret", kind == "SealedSecret", kind == "ExternalSecret":
	case kind == "ConfigMap":
		name := s.name(file, n)
		data := n.get("data")
		if data == nil {
			return
		}
		for _, k := range data.keys {
			v := data.kids[confName(k)]
			if strings.Contains(v.text, "\n") { // a file kept in it
				s.embedded(file, k, v, name)
				continue
			}
			if x, ok := address(k, s.text(file, v.text)); ok {
				x.Via, x.File, x.Line = "configmap", file, v.line
				s.configMaps[name] = append(s.configMaps[name], x)
			}
		}
	case kind != "":
		workload := s.name(file, n)
		s.containers(file, n.get("spec"), workload, 0)
	case n.get("services") != nil && (strings.Contains(base, "compose") || n.get("services").anyHas("image", "build")):
		services := n.get("services")
		for _, svc := range services.keys {
			env := services.kids[confName(svc)].get("environment")
			if env == nil {
				continue
			}
			for _, k := range env.keys {
				v := env.kids[confName(k)]
				s.add(k, v.text, svc, "compose", file, v.line)
			}
			for _, item := range env.list {
				if k, v, ok := strings.Cut(item.text, "="); ok {
					s.add(k, v, svc, "compose", file, item.line)
				}
			}
		}
	case strings.HasPrefix(base, "values"):
		s.flat(file, n, "", ".", "helm", chartName(dirOf(file)))
	case strings.HasPrefix(base, "application"), strings.HasPrefix(base, "bootstrap"), n.get("spring") != nil:
		s.flat(file, n, "", ".", "spring", springOwner(file))
	}
}

// anyHas reports whether a mapping's values have one of the keys.
func (n *confNode) anyHas(keys ...string) bool {
	for _, k := range n.keys {
		for _, want := range keys {
			if n.kids[confName(k)].get(want) != nil {
				return true
			}
		}
	}
	return false
}

// embedded reads a file kept as an entry of a ConfigMap.
func (s *settingScan) embedded(file, entry string, v *confNode, name string) {
	lines := strings.Split(v.text, "\n")
	var n *confNode
	sep := "."
	switch {
	case strings.HasSuffix(entry, ".properties"):
		n = readProperties(lines)
	case strings.HasSuffix(entry, ".json"):
		n, sep = readJSON(lines), ":"
	}
	if n == nil {
		return
	}
	before := len(s.out)
	s.flat(file, n, "", sep, "configmap", "")
	for _, x := range s.out[before:] {
		x.Line = v.line
		s.configMaps[name] = append(s.configMaps[name], x)
	}
	s.out = s.out[:before]
}

// name is a manifest's metadata.name; a templated one is the chart's.
func (s *settingScan) name(file string, n *confNode) string {
	raw := n.str("metadata", "name")
	name := strings.Trim(templated.ReplaceAllString(raw, ""), "-_ ")
	if name == "" {
		return chartName(s.chartOf(file))
	}
	return strings.ToLower(name)
}

// containers reads the env of every container below a workload's spec.
func (s *settingScan) containers(file string, n *confNode, workload string, depth int) {
	if n == nil || depth > 7 {
		return
	}
	for _, k := range n.keys {
		v := n.kids[confName(k)]
		switch confName(k) {
		case "env":
			for _, item := range v.list {
				name := item.str("name")
				if ref := item.str("valueFrom", "configMapKeyRef", "name"); ref != "" {
					s.uses(ref, workload)
					continue
				}
				if value := item.str("value"); name != "" && value != "" {
					s.add(name, s.text(file, value), workload, "deployment", file, item.line)
				}
			}
		case "envfrom":
			for _, item := range v.list {
				if ref := item.str("configMapRef", "name"); ref != "" {
					s.uses(ref, workload)
				}
			}
		default:
			s.containers(file, v, workload, depth+1)
		}
	}
	for _, item := range n.list {
		s.containers(file, item, workload, depth+1)
	}
}

func (s *settingScan) uses(configMap, workload string) {
	name := strings.ToLower(strings.Trim(templated.ReplaceAllString(configMap, ""), "-_ "))
	if !slices.Contains(s.usedBy[name], workload) {
		s.usedBy[name] = append(s.usedBy[name], workload)
	}
}

// --- applying them ------------------------------------------------------

// SettingName is a setting's name as every place that has it spells it:
// ORDERS_BASE_URL in a deployment is orders.base-url in Spring's files and
// Orders:BaseUrl in .NET's.
func SettingName(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}
		return -1
	}, name)
}

// SettingNames are the names a setting read in code may be given a value
// under: its own, without what a bundler makes it start with, and the last
// part of a longer one (config.ordersUrl, Services:Orders:Url).
func SettingNames(name string) []string {
	out := []string{SettingName(name)}
	for _, p := range []string{"VITE_", "NEXT_PUBLIC_", "REACT_APP_", "NUXT_PUBLIC_", "PUBLIC_"} {
		if rest, ok := strings.CutPrefix(name, p); ok {
			out = append(out, SettingName(rest))
		}
	}
	return out
}

// publicEnd are last labels of names on the internet, or of a company's own
// network: "orders.example.com" is a host, "orders.payments" a Kubernetes
// service in a namespace.
var publicEnd = map[string]bool{"com": true, "org": true, "net": true, "io": true, "dev": true, "app": true, "cloud": true, "gov": true, "edu": true,
	"co": true, "us": true, "uk": true, "eu": true, "de": true, "fr": true, "in": true, "au": true, "ca": true, "info": true, "biz": true,
	"internal": true, "corp": true, "lan": true, "intra": true, "local": true, "bank": true, "ai": true, "azure": true, "test": true}

// ServiceOfHost is the service an address given in a deployment is of: the
// first label of a cluster's own name. "" for a host outside it.
func ServiceOfHost(host string) string {
	if s := ServiceName(host); s != "" {
		return s
	}
	labels := strings.Split(strings.ToLower(host), ".")
	if len(labels) == 2 && !publicEnd[labels[1]] {
		return ServiceName(labels[0])
	}
	return ""
}

// Address is where a setting leads.
type Address struct {
	Target string // the service, or the host when it is none
	Path   string // to put before what the code calls
	From   Setting
}

// AddressOf picks where a setting leads for one caller. caller are the
// names the caller goes by: its service, its repository, the directories
// its file is in. A setting has a value in each place it is deployed; when
// they differ, the caller's own is meant, and when that does not decide,
// none is.
func AddressOf(name string, caller []string, find func(name string) []Setting) (Address, bool) {
	return addressOf(name, caller, find, 0)
}

func addressOf(name string, caller []string, find func(name string) []Setting, depth int) (Address, bool) {
	got := addressesOf(name, caller, find, depth)
	if len(got) == 1 {
		return got[0], true
	}
	// A cluster's name in one place and a public one in another are one
	// service, reached from inside and from outside.
	var inside []Address
	for _, a := range got {
		if ServiceName(a.Target) != "" {
			inside = append(inside, a)
		}
	}
	if len(inside) == 1 {
		return inside[0], true
	}
	return Address{}, false
}

// standsIn is the name of something that takes the place of a service in
// development or in tests: orders-stub, wiremock. "mock-exams" may be a
// service as good as any.
var standsIn = regexp.MustCompile(`(?i)[-_](?:stub|mock|fake)s?$|^(?:wiremock|mock-?server)$`)

// withoutStandIns leaves out the places that only stand in for another. all
// has production's first: a stub is one when a place that is none is as near
// to production. When the setting or that place is named so itself
// (MOCK_EXAM_URL), it is no stub.
func withoutStandIns(setting string, all []Address) []Address {
	stub := func(a Address) bool { return standsIn.MatchString(a.Target) }
	real := slices.IndexFunc(all, func(a Address) bool { return !stub(a) })
	if real < 0 || stubWord.MatchString(setting) || stubWord.MatchString(all[real].Target) {
		return all
	}
	return slices.DeleteFunc(all, func(a Address) bool {
		return stub(a) && environment(a.From.File) >= environment(all[real].From.File)
	})
}

var stubWord = regexp.MustCompile(`(?i)stub|mock|fake`)

// AddressesOf are the places a setting leads for one caller, production's
// first: one for each environment, when each has a file of its own.
func AddressesOf(name string, caller []string, find func(name string) []Setting) []Address {
	return addressesOf(name, caller, find, 0)
}

func addressesOf(name string, caller []string, find func(name string) []Setting, depth int) []Address {
	if depth > 3 {
		return nil
	}
	for _, n := range SettingNames(name) {
		list := slices.Clone(find(n))
		var own []Setting
		for _, x := range list {
			if x.Workload != "" && slices.Contains(caller, x.Workload) {
				own = append(own, x)
			}
		}
		if len(own) > 0 {
			list = own
		}
		sort.SliceStable(list, func(i, j int) bool { return environment(list[i].File) < environment(list[j].File) })
		var got []Address
		for _, x := range list {
			a := Address{Target: ServiceOfHost(x.Host), Path: x.Path, From: x}
			if a.Target == "" {
				a.Target = strings.ToLower(x.Host)
			}
			if x.alias != "" {
				if via, ok := addressOf(x.alias, caller, find, depth+1); ok {
					a.Target, a.Path = via.Target, joinPath(via.Path, x.Path)
				}
			}
			if a.Target == "" {
				continue
			}
			if !slices.ContainsFunc(got, func(b Address) bool { return b.Target == a.Target }) {
				got = append(got, a)
			}
		}
		if len(got) > 0 {
			return withoutStandIns(name, got)
		}
	}
	return nil
}

var (
	notProd   = regexp.MustCompile(`(?i)(non|pre)[-_.]prod`)
	nameParts = regexp.MustCompile(`[A-Z]?[a-z]+|[A-Z]+|\d+`)
	// environments are the words for a place software runs, by how much
	// its addresses say of where production's calls go.
	environments = map[string]int{"prod": 0, "production": 0, "prd": 0, "live": 0,
		"dr": 2, "failover": 2, "standby": 2,
		"preprod": 3, "nonprod": 3, "uat": 3, "stage": 3, "staging": 3, "stg": 3, "qa": 3, "sit": 3, "perf": 3, "test": 3, "tst": 3, "int": 3, "integration": 3,
		"sandbox": 3, "demo": 3, "dev": 3, "develop": 3, "development": 3, "local": 3}
)

// environment ranks a file by the environment its name says it is for: 0
// for production, 1 when it says none.
func environment(file string) int {
	rank, marked := 1, false
	for _, w := range nameParts.FindAllString(notProd.ReplaceAllString(file[strings.LastIndexByte(file, ':')+1:], "${1}prod"), -1) {
		if r, ok := environments[strings.ToLower(w)]; ok && (!marked || r > rank) {
			rank, marked = r, true
		}
	}
	return rank
}

// SameButForEnvironment reports whether two hosts differ only in the
// environment they name: orders.example.com, orders-uat.example.com.
func SameButForEnvironment(a, b string) bool {
	p := withoutEnvironment(a)
	return p == withoutEnvironment(b) && differInEnvironment(a, b, p)
}

// differInEnvironment: of a company's own name (uat.example.com) nothing
// would be left, so plain, what two hosts have in common, must be more.
func differInEnvironment(a, b, plain string) bool {
	return plain != "" && (strings.Count(plain, ".") >= 2 || !strings.Contains(a, ".") && !strings.Contains(b, "."))
}

// withoutEnvironment is a host without the words for an environment.
func withoutEnvironment(host string) string {
	var out []string
	for _, label := range strings.Split(notProd.ReplaceAllString(strings.ToLower(host), "${1}prod"), ".") {
		var keep []string
		for _, w := range strings.Split(label, "-") {
			if _, env := environments[strings.TrimRight(w, "0123456789")]; !env {
				keep = append(keep, w)
			}
		}
		if len(keep) > 0 {
			out = append(out, strings.Join(keep, "-"))
		}
	}
	return strings.Join(out, ".")
}

// ApplySettings gives each call whose address is a setting the service the
// repository's own files say it is.
func (r *Result) ApplySettings(settings []Setting) {
	if len(settings) == 0 {
		return
	}
	seen := map[Setting]bool{}
	// Of files that say the same, production's is named.
	settings = slices.Clone(settings)
	sort.SliceStable(settings, func(i, j int) bool { return environment(settings[i].File) < environment(settings[j].File) })
	for _, s := range settings {
		id := Setting{Name: s.Name, Host: strings.ToLower(s.Host), Path: s.Path, Workload: s.Workload}
		if s.Host != "" && !seen[id] {
			seen[id] = true
			r.Settings = append(r.Settings, s)
		}
	}
	byName, byEnd := map[string][]Setting{}, map[string][]Setting{}
	for _, s := range settings {
		n := SettingName(s.Name)
		byName[n] = append(byName[n], s)
		if i := strings.LastIndexAny(s.Name, ".:"); i >= 0 {
			byEnd[SettingName(s.Name[i+1:])] = append(byEnd[SettingName(s.Name[i+1:])], s)
		} else if i := strings.LastIndex(s.Name, "__"); i >= 0 { // Services__Orders__Url
			byEnd[SettingName(s.Name[i+2:])] = append(byEnd[SettingName(s.Name[i+2:])], s)
		}
	}
	for i := range r.Endpoints {
		e := &r.Endpoints[i]
		name, ok := settingName(e.Target)
		if e.Role != Calls || !ok || !strings.HasPrefix(e.Key, "http:") {
			continue
		}
		caller := CallerNames(e.File)
		a, ok := AddressOf(name, caller, func(n string) []Setting { return byName[n] })
		if !ok {
			last := name[strings.LastIndexAny(name, ".:")+1:]
			a, ok = AddressOf(last, caller, func(n string) []Setting { return append(append([]Setting{}, byEnd[n]...), byName[n]...) })
		}
		if !ok {
			// Orders:Url read as Url, with a value for each environment: by its
			// whole name, the places it leads are found where the question is
			// asked.
			last := SettingName(name[strings.LastIndexAny(name, ".:")+1:])
			if ends := byEnd[last]; len(byName[SettingName(name)]) == 0 && len(ends) > 1 &&
				!slices.ContainsFunc(ends, func(x Setting) bool { return SettingName(x.Name) != SettingName(ends[0].Name) || x.alias != "" }) {
				e.Target = "${" + ends[0].Name + "}"
				continue
			}
			// orders.url is "${ORDERS_URL}" here, and the deployment, in
			// another repository, says what that is.
			alias := map[string]string{}
			for _, x := range append(append([]Setting{}, byName[SettingName(name)]...), byEnd[SettingName(name[strings.LastIndexAny(name, ".:")+1:])]...) {
				if x.alias != "" {
					alias[x.alias] = x.Path
				}
			}
			if len(alias) == 1 {
				for n, p := range alias {
					e.Target = "${" + n + "}"
					if p != "" {
						e.Path = NormalDisplay(joinPath(p, e.Path))
						e.Key = Key(e.Method, e.Path)
					}
				}
			}
			continue
		}
		e.Setting, e.SetIn = name, a.From.File+":"+itoa(a.From.Line)
		e.Target = a.Target
		if a.Path != "" {
			e.Path = NormalDisplay(joinPath(a.Path, e.Path))
			e.Key = Key(e.Method, e.Path)
		}
	}
}

// CallerNames are the names of the directories a file is in, one of which
// is the service it is of in a repository of several.
func CallerNames(file string) []string {
	var out []string
	for d := strings.ToLower(dirOf(file)); d != "" && d != "."; d = dirOf(d) {
		if n := path.Base(d); !plainDir[n] {
			out = append(out, n)
		}
	}
	return out
}
