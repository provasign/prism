package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// Capability sites: calls into standard-library APIs whose use is a
// capability (cryptography, TLS, randomness, process execution, the
// network, deserialization and dynamic code, reflection, SQL). Grove
// records calls into an allowlist of packages, coarsely; this catalog
// classifies each recorded key by symbol, so syscall.Close is not process
// execution and net/url is not network use. Changing the catalog needs no
// re-index.

// Capability categories.
const (
	CapCrypto     = "crypto"
	CapTLS        = "tls"
	CapRandom     = "random"
	CapExec       = "exec"
	CapNetwork    = "network"
	CapDeserial   = "deserialization"
	CapDynamic    = "dynamic-code"
	CapReflection = "reflection"
	CapSQL        = "sql"
)

// CapabilityCategories lists the categories in report order.
var CapabilityCategories = []string{CapCrypto, CapTLS, CapRandom, CapExec, CapNetwork, CapDeserial, CapDynamic, CapReflection, CapSQL}

// capRule classifies keys: a key matches when it starts with Prefix
// (a package and "#", or a full "pkg#Type.member", or a "pkg#Type."
// prefix). The longest matching prefix wins; an empty Category drops the
// key (recorded, but not a capability: net/url parsing).
type capRule struct {
	Prefix    string
	Category  string
	Algorithm string // a fixed algorithm the API implies (md5)
	Weak      bool   // broken or unsuitable for security use
	// ArgAlgorithm: the algorithm is the call's first string argument
	// (MessageDigest.getInstance("MD5")), read from the source line.
	ArgAlgorithm bool
	Note         string
}

var capCatalog = func() []capRule {
	var r []capRule
	add := func(c capRule) { r = append(r, c) }
	weak := map[string]bool{"md5": true, "sha1": true, "des": true, "rc4": true}
	// Go.
	for _, alg := range []string{"md5", "sha1", "sha256", "sha512", "sha3", "des", "rc4", "aes", "hmac", "rsa", "ecdsa",
		"ed25519", "ecdh", "dsa", "hkdf", "pbkdf2", "mlkem"} {
		add(capRule{Prefix: "go:crypto/" + alg + "#", Category: CapCrypto, Algorithm: alg, Weak: weak[alg]})
	}
	for _, p := range []string{"cipher", "elliptic", "x509", "subtle"} { // no single algorithm
		add(capRule{Prefix: "go:crypto/" + p + "#", Category: CapCrypto})
	}
	add(capRule{Prefix: "go:crypto#", Category: CapCrypto})
	add(capRule{Prefix: "go:crypto/tls#", Category: CapTLS})
	add(capRule{Prefix: "go:crypto/rand#", Category: CapRandom, Note: "cryptographically secure"})
	add(capRule{Prefix: "go:math/rand#", Category: CapRandom, Weak: true, Note: "not for secrets"})
	add(capRule{Prefix: "go:math/rand/v2#", Category: CapRandom, Weak: true, Note: "not for secrets"})
	// The program is named (Command) or run (Run, Output, Start): finding
	// one (LookPath) or reading its state runs nothing.
	add(capRule{Prefix: "go:os/exec#", Category: ""})
	for _, f := range []string{"Command", "CommandContext", "Cmd.Run", "Cmd.Output", "Cmd.CombinedOutput", "Cmd.Start"} {
		add(capRule{Prefix: "go:os/exec#" + f, Category: CapExec})
	}
	add(capRule{Prefix: "go:os#StartProcess", Category: CapExec})
	for _, f := range []string{"Exec", "ForkExec", "StartProcess"} {
		add(capRule{Prefix: "go:syscall#" + f, Category: CapExec})
	}
	add(capRule{Prefix: "go:syscall#", Category: ""})
	// Network use is opening or accepting a connection; reading a header
	// or writing a response is handling one, not a capability.
	add(capRule{Prefix: "go:net#", Category: ""})
	for _, f := range []string{"Dial", "DialTimeout", "DialTCP", "DialUDP", "DialIP", "DialUnix", "Listen", "ListenPacket",
		"ListenTCP", "ListenUDP", "ListenUnix", "ListenIP", "Dialer.", "ListenConfig.", "LookupHost", "LookupIP", "LookupAddr",
		"LookupCNAME", "LookupMX", "LookupTXT", "LookupSRV", "LookupNS", "Resolver."} {
		add(capRule{Prefix: "go:net#" + f, Category: CapNetwork})
	}
	add(capRule{Prefix: "go:net/http#", Category: ""})
	for _, f := range []string{"Get", "Post", "Head", "PostForm", "NewRequest", "NewRequestWithContext", "Client.", "Transport.",
		"ListenAndServe", "ListenAndServeTLS", "Serve", "ServeTLS", "Server.ListenAndServe", "Server.ListenAndServeTLS",
		"Server.Serve", "Server.ServeTLS"} {
		add(capRule{Prefix: "go:net/http#" + f, Category: CapNetwork})
	}
	for _, p := range []string{"smtp", "rpc", "rpc/jsonrpc"} {
		add(capRule{Prefix: "go:net/" + p + "#", Category: CapNetwork})
	}
	add(capRule{Prefix: "go:net/http/httputil#NewSingleHostReverseProxy", Category: CapNetwork})
	for _, p := range []string{"url", "netip", "mail", "textproto", "http/httptrace", "http/pprof", "http/httptest", "http/httputil", "http/cookiejar"} {
		add(capRule{Prefix: "go:net/" + p + "#", Category: ""})
	}
	add(capRule{Prefix: "go:encoding/gob#NewDecoder", Category: CapDeserial})
	add(capRule{Prefix: "go:encoding/gob#Decoder.", Category: CapDeserial})
	add(capRule{Prefix: "go:encoding/gob#", Category: ""})
	add(capRule{Prefix: "go:plugin#", Category: CapDynamic})
	// Reflection as a capability is calling or reaching code by name;
	// comparing values (DeepEqual) or reading a type is not.
	add(capRule{Prefix: "go:reflect#", Category: ""})
	for _, f := range []string{"Value.Call", "Value.CallSlice", "Value.MethodByName", "Type.MethodByName", "MakeFunc"} {
		add(capRule{Prefix: "go:reflect#" + f, Category: CapReflection})
	}
	add(capRule{Prefix: "go:database/sql#", Category: CapSQL})
	// Java.
	add(capRule{Prefix: "jvm:java.security#MessageDigest.getInstance", Category: CapCrypto, ArgAlgorithm: true})
	add(capRule{Prefix: "jvm:java.security#Signature.getInstance", Category: CapCrypto, ArgAlgorithm: true})
	add(capRule{Prefix: "jvm:java.security#KeyPairGenerator.getInstance", Category: CapCrypto, ArgAlgorithm: true})
	add(capRule{Prefix: "jvm:java.security#", Category: CapCrypto})
	add(capRule{Prefix: "jvm:java.security.", Category: CapCrypto})
	add(capRule{Prefix: "jvm:java.security#SecureRandom.", Category: CapRandom, Note: "cryptographically secure"})
	add(capRule{Prefix: "jvm:javax.crypto#Cipher.getInstance", Category: CapCrypto, ArgAlgorithm: true})
	add(capRule{Prefix: "jvm:javax.crypto#Mac.getInstance", Category: CapCrypto, ArgAlgorithm: true})
	add(capRule{Prefix: "jvm:javax.crypto#", Category: CapCrypto})
	add(capRule{Prefix: "jvm:javax.crypto.", Category: CapCrypto})
	add(capRule{Prefix: "jvm:javax.net.ssl#", Category: CapTLS})
	add(capRule{Prefix: "jvm:java.util#Random.", Category: CapRandom, Weak: true, Note: "not for secrets"})
	add(capRule{Prefix: "jvm:java.lang#Runtime.exec", Category: CapExec})
	add(capRule{Prefix: "jvm:java.lang#Runtime.", Category: ""})
	add(capRule{Prefix: "jvm:java.lang#ProcessBuilder.", Category: CapExec})
	add(capRule{Prefix: "jvm:java.net#", Category: ""})
	for _, f := range []string{"Socket.", "ServerSocket.", "DatagramSocket.", "URL.openConnection", "URL.openStream",
		"HttpURLConnection.connect", "URLConnection.connect", "InetAddress.getByName", "InetAddress.getAllByName"} {
		add(capRule{Prefix: "jvm:java.net#" + f, Category: CapNetwork})
	}
	add(capRule{Prefix: "jvm:java.net.http#HttpClient.", Category: CapNetwork})
	add(capRule{Prefix: "jvm:java.net.http#", Category: ""})
	add(capRule{Prefix: "jvm:java.io#ObjectInputStream.", Category: CapDeserial})
	add(capRule{Prefix: "jvm:java.lang.reflect#", Category: CapReflection})
	add(capRule{Prefix: "jvm:java.sql#", Category: CapSQL})
	add(capRule{Prefix: "jvm:javax.sql#", Category: CapSQL})
	// Node.
	add(capRule{Prefix: "npm:node:crypto#createHash", Category: CapCrypto, ArgAlgorithm: true})
	add(capRule{Prefix: "npm:node:crypto#createHmac", Category: CapCrypto, ArgAlgorithm: true})
	add(capRule{Prefix: "npm:node:crypto#createCipheriv", Category: CapCrypto, ArgAlgorithm: true})
	add(capRule{Prefix: "npm:node:crypto#randomBytes", Category: CapRandom, Note: "cryptographically secure"})
	add(capRule{Prefix: "npm:node:crypto#randomInt", Category: CapRandom, Note: "cryptographically secure"})
	add(capRule{Prefix: "npm:node:crypto#randomUUID", Category: CapRandom, Note: "cryptographically secure"})
	add(capRule{Prefix: "npm:node:crypto#", Category: CapCrypto})
	add(capRule{Prefix: "npm:node:tls#", Category: CapTLS})
	add(capRule{Prefix: "npm:node:child_process#", Category: CapExec})
	for _, m := range []string{"http", "https", "http2", "net", "dgram"} {
		add(capRule{Prefix: "npm:node:" + m + "#", Category: CapNetwork})
	}
	add(capRule{Prefix: "npm:node:vm#", Category: CapDynamic})
	add(capRule{Prefix: "npm:node:worker_threads#", Category: ""})
	// Python.
	for _, alg := range []string{"md5", "sha1", "sha224", "sha256", "sha384", "sha512", "sha3_256", "sha3_512", "blake2b", "blake2s"} {
		add(capRule{Prefix: "py:hashlib#" + alg, Category: CapCrypto, Algorithm: alg, Weak: weak[alg]})
	}
	add(capRule{Prefix: "py:hashlib#new", Category: CapCrypto, ArgAlgorithm: true})
	add(capRule{Prefix: "py:hashlib#", Category: CapCrypto})
	add(capRule{Prefix: "py:hmac#", Category: CapCrypto})
	add(capRule{Prefix: "py:ssl#", Category: CapTLS})
	add(capRule{Prefix: "py:secrets#", Category: CapRandom, Note: "cryptographically secure"})
	add(capRule{Prefix: "py:os#urandom", Category: CapRandom, Note: "cryptographically secure"})
	add(capRule{Prefix: "py:random#", Category: CapRandom, Weak: true, Note: "not for secrets"})
	add(capRule{Prefix: "py:subprocess#", Category: CapExec})
	for _, f := range []string{"system", "popen", "execv", "execve", "execvp", "execvpe", "execl", "execle", "execlp", "execlpe",
		"posix_spawn", "posix_spawnp", "spawnv", "spawnve", "spawnl", "spawnle"} {
		add(capRule{Prefix: "py:os#" + f, Category: CapExec})
	}
	for _, m := range []string{"socket", "urllib.request", "http.client", "ftplib", "smtplib"} {
		add(capRule{Prefix: "py:" + m + "#", Category: CapNetwork})
	}
	add(capRule{Prefix: "py:urllib#request.", Category: CapNetwork})
	add(capRule{Prefix: "py:urllib.parse#", Category: ""})
	add(capRule{Prefix: "py:urllib#parse.", Category: ""})
	for _, m := range []string{"pickle", "marshal"} {
		add(capRule{Prefix: "py:" + m + "#load", Category: CapDeserial})
		add(capRule{Prefix: "py:" + m + "#loads", Category: CapDeserial})
		add(capRule{Prefix: "py:" + m + "#Unpickler", Category: CapDeserial})
		add(capRule{Prefix: "py:" + m + "#", Category: ""})
	}
	add(capRule{Prefix: "py:shelve#open", Category: CapDeserial})
	add(capRule{Prefix: "py:sqlite3#", Category: CapSQL})
	return r
}()

// classifyCapability returns the rule for key, or false when the catalog
// does not classify it (or drops it).
func classifyCapability(key string) (capRule, bool) {
	best := -1
	for i, r := range capCatalog {
		if capPrefixMatch(key, r.Prefix) && (best < 0 || len(r.Prefix) > len(capCatalog[best].Prefix)) {
			best = i
		}
	}
	if best < 0 || capCatalog[best].Category == "" {
		return capRule{}, false
	}
	return capCatalog[best], true
}

// capPrefixMatch: key is prefix, or continues it at a name boundary
// ("Head" matches "Head" and "Head.x", not "Header.Set"); a prefix ending
// in "#" or "." matches anything after it.
func capPrefixMatch(key, prefix string) bool {
	if !strings.HasPrefix(key, prefix) {
		return false
	}
	if len(key) == len(prefix) || strings.HasSuffix(prefix, "#") || strings.HasSuffix(prefix, ".") {
		return true
	}
	return key[len(prefix)] == '.'
}

// CapabilitySite is one classified call.
type CapabilitySite struct {
	Key       string `json:"key"`
	Category  string `json:"category"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	Col       int    `json:"col,omitempty"`
	From      string `json:"from"`
	Test      bool   `json:"test,omitempty"`
	Algorithm string `json:"algorithm,omitempty"`
	Weak      bool   `json:"weak,omitempty"`
	Note      string `json:"note,omitempty"`
}

// CapabilityKeyCount is one classified key with its sites.
type CapabilityKeyCount struct {
	Key       string   `json:"key"`
	Sites     int      `json:"sites"`
	TestSites int      `json:"testSites,omitempty"`
	Weak      bool     `json:"weak,omitempty"`
	Algorithm []string `json:"algorithm,omitempty"`
}

// CapabilityCategory is one category's sites, per key.
type CapabilityCategory struct {
	Name      string               `json:"name"`
	Sites     int                  `json:"sites"`
	TestSites int                  `json:"testSites,omitempty"`
	Keys      []CapabilityKeyCount `json:"keys"`
}

// CapabilityReport answers `prism deps --capabilities`.
type CapabilityReport struct {
	Coverage   []DepsCoverage       `json:"coverage"`
	Categories []CapabilityCategory `json:"categories"`
	Sites      []CapabilitySite     `json:"sites,omitempty"`
	// Unclassified: recorded calls the catalog does not classify.
	Unclassified int `json:"unclassified,omitempty"`
}

var firstStringArg = regexp.MustCompile(`^\s*\(\s*["'` + "`" + `]([^"'` + "`" + `]{1,40})["'` + "`" + `]`)

// capabilityArgAlgorithm reads the first string argument of the call at
// line:col of file (the column of the called name), when it is a literal.
func capabilityArgAlgorithm(root, file string, line, col int, key string, cache map[string][]string) string {
	src, ok := cache[file]
	if !ok {
		if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file))); err == nil {
			src = strings.Split(string(data), "\n")
		}
		cache[file] = src
	}
	if line < 1 || line > len(src) {
		return ""
	}
	text := src[line-1]
	name := keyLeafName(key)
	start := 0
	if col > 0 && col-1 < len(text) {
		start = col - 1
	}
	i := strings.Index(text[start:], name)
	if i < 0 {
		return ""
	}
	if m := firstStringArg.FindStringSubmatch(text[start+i+len(name):]); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

func keyLeafName(key string) string {
	_, name, _ := strings.Cut(key, "#")
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	return name
}

// weakAlgorithm: a digest or cipher named by an argument that is broken
// or unsuitable for security use.
func weakAlgorithm(a string) bool {
	a = strings.ReplaceAll(strings.ToLower(a), "-", "")
	for _, w := range []string{"md5", "md4", "md2", "sha1", "des", "rc4", "rc2", "ecb"} {
		if strings.HasPrefix(a, w) || strings.Contains(a, "/"+w) || (w == "ecb" && strings.Contains(a, "/ecb/")) {
			if w == "des" && strings.HasPrefix(a, "desede") {
				continue // triple DES: legacy, not broken
			}
			return true
		}
	}
	return false
}

// Capabilities answers `prism deps --capabilities [category]` from the
// existing index under root; sites lists every site.
func Capabilities(ctx context.Context, root, category string, sites bool) (CapabilityReport, error) {
	var rep CapabilityReport
	refs, err := grove.ReadCapabilityRefs(ctx, root)
	if err != nil {
		return rep, err
	}
	imports, err := grove.ReadFileImports(ctx, root)
	if err != nil {
		return rep, err
	}
	cov, _ := depsCoverageOf(ctx, root, imports)
	rep.Coverage = capabilityCoverage(cov)
	cats := map[string]*CapabilityCategory{}
	keys := map[string]*CapabilityKeyCount{}
	cache := map[string][]string{}
	for _, r := range refs {
		rule, ok := classifyCapability(r.Key)
		if !ok {
			rep.Unclassified++
			continue
		}
		if category != "" && rule.Category != category {
			continue
		}
		s := CapabilitySite{Key: r.Key, Category: rule.Category, File: r.File, Line: r.Line, Col: r.Col, From: r.From,
			Test: isTestFilePath(r.File), Algorithm: rule.Algorithm, Weak: rule.Weak, Note: rule.Note}
		if rule.ArgAlgorithm {
			if a := capabilityArgAlgorithm(root, r.File, r.Line, r.Col, r.Key, cache); a != "" {
				s.Algorithm, s.Weak = a, weakAlgorithm(a)
			}
		}
		c := cats[rule.Category]
		if c == nil {
			c = &CapabilityCategory{Name: rule.Category}
			cats[rule.Category] = c
		}
		k := keys[r.Key]
		if k == nil {
			k = &CapabilityKeyCount{Key: r.Key}
			keys[r.Key] = k
		}
		c.Sites++
		k.Sites++
		if s.Test {
			c.TestSites++
			k.TestSites++
		}
		k.Weak = k.Weak || s.Weak
		if s.Algorithm != "" && !containsString(k.Algorithm, s.Algorithm) {
			k.Algorithm = append(k.Algorithm, s.Algorithm)
		}
		if sites {
			rep.Sites = append(rep.Sites, s)
		}
	}
	for _, name := range CapabilityCategories {
		c := cats[name]
		if c == nil {
			continue
		}
		for _, k := range keys {
			if r, _ := classifyCapability(k.Key); r.Category == name {
				sort.Strings(k.Algorithm)
				c.Keys = append(c.Keys, *k)
			}
		}
		sort.Slice(c.Keys, func(i, j int) bool {
			if c.Keys[i].Sites != c.Keys[j].Sites {
				return c.Keys[i].Sites > c.Keys[j].Sites
			}
			return c.Keys[i].Key < c.Keys[j].Key
		})
		rep.Categories = append(rep.Categories, *c)
	}
	sort.SliceStable(rep.Sites, func(i, j int) bool {
		a, b := rep.Sites[i], rep.Sites[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	return rep, nil
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// capabilityCoverage restates reference-site coverage for capability
// records, which only Go, Java, TypeScript/JavaScript (with @types/node)
// and Python record.
func capabilityCoverage(cov []DepsCoverage) []DepsCoverage {
	var out []DepsCoverage
	for _, c := range cov {
		switch c.Language {
		case "go", "java", "python":
		case "typescript", "javascript":
			if c.State == "complete" {
				c.Detail = strings.TrimPrefix(c.Detail+"; Node's modules only where @types/node is installed", "; ")
			}
		default:
			c.State, c.Detail = "not-recorded", "no capability calls are recorded for this language"
		}
		out = append(out, c)
	}
	return out
}

// FormatCapabilitiesText renders a CapabilityReport.
func FormatCapabilitiesText(rep CapabilityReport, repo string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "// capability sites in %s\n", repo)
	var states []string
	for _, c := range rep.Coverage {
		states = append(states, c.Language+" "+c.State)
	}
	if len(states) > 0 {
		fmt.Fprintf(&b, "// recorded: %s\n", strings.Join(states, "; "))
	}
	if len(rep.Categories) == 0 {
		b.WriteString("no capability calls found\n")
	}
	for _, c := range rep.Categories {
		fmt.Fprintf(&b, "%-16s %d sites", c.Name, c.Sites)
		if c.TestSites > 0 {
			fmt.Fprintf(&b, " (%d in tests)", c.TestSites)
		}
		b.WriteString("\n")
		for _, k := range c.Keys {
			line := fmt.Sprintf("  %-60s %d", k.Key, k.Sites)
			if len(k.Algorithm) > 0 {
				line += "  algorithm " + strings.Join(k.Algorithm, ",")
			}
			if k.Weak {
				line += "  [weak]"
			}
			b.WriteString(line + "\n")
		}
	}
	if len(rep.Sites) > 0 {
		b.WriteString("// sites:\n")
		for _, s := range rep.Sites {
			line := fmt.Sprintf("  %s:%d  %s  %s", s.File, s.Line, s.From, s.Key)
			if s.Algorithm != "" {
				line += "  " + s.Algorithm
			}
			if s.Weak {
				line += "  [weak]"
			}
			b.WriteString(line + "\n")
		}
	}
	if rep.Unclassified > 0 {
		fmt.Fprintf(&b, "// %d recorded standard-library calls are not capabilities by the catalog (syscall.Close, net/url parsing, ...)\n", rep.Unclassified)
	}
	return b.String()
}
