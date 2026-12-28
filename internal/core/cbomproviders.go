package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// The CBOM tied to the SBOM: each site is tied to the runtime or package
// that does its cryptography, at the version the build files state, and a
// table says from which version that provider offers post-quantum
// algorithms. These are facts about versions: a version that offers ML-KEM
// does not mean the code uses it, and the runtime a program runs on can be
// newer than the one its build states.

// CBOMProvider is a runtime or package the repository's cryptography goes
// through, at one version.
type CBOMProvider struct {
	Ref  string `json:"ref"`
	Name string `json:"name"`
	// Kind: runtime (Go, the JDK, Node.js, the OpenSSL Python links) or
	// package (an SBOM component).
	Kind string `json:"kind"`
	// Ecosystem: a package's, when the SBOM lists it (go, npm, maven, pypi).
	Ecosystem string `json:"ecosystem,omitempty"`
	Group     string `json:"group,omitempty"`
	Version   string `json:"version,omitempty"`
	// VersionFrom: the file and statement the version was read from; for a
	// package, the SBOM's sources.
	VersionFrom string `json:"versionFrom,omitempty"`
	// Oldest: Version is the oldest the build allows (a range's lower
	// bound, a Java compile target), not the version it runs on.
	Oldest bool   `json:"oldest,omitempty"`
	PURL   string `json:"purl,omitempty"`
	// Sites: the asset sites that go through it; QuantumVulnerable: those
	// of a quantum-vulnerable algorithm.
	Sites             int `json:"sites"`
	QuantumVulnerable int `json:"quantumVulnerable"`
	// PostQuantum: what the table says the provider offers, and whether the
	// stated version does. Empty with Note when the table has no entry.
	PostQuantum []CBOMPostQuantum `json:"postQuantum,omitempty"`
	Note        string            `json:"note,omitempty"`
	// Assets: the bom-refs of the assets its sites name.
	Assets []string `json:"assets,omitempty"`
}

// CBOMPostQuantum is one post-quantum capability of a provider.
type CBOMPostQuantum struct {
	Offers string `json:"offers"`
	Since  string `json:"since"`
	// "offered" describes the release under the conditions in Offers.
	// "later" means it predates Since. "unknown" covers an unclear version
	// or a declared build minimum below a required runtime version.
	Status string `json:"status"`
	Source string `json:"source"`
}

const (
	pqOffered = "offered"
	pqLater   = "later"
	pqUnknown = "unknown"
)

type pqOffer struct{ offers, since, source string }

// pqTable: from which version each provider offers post-quantum
// algorithms, each line checked against the provider's release notes.
var pqTable = map[string][]pqOffer{
	"go": {
		{"ML-KEM (crypto/mlkem)", "1.24", "Go 1.24 release notes"},
		{"X25519MLKEM768 key exchange, on by default in crypto/tls", "1.24", "Go 1.24 release notes"},
		{"SecP256r1MLKEM768 and SecP384r1MLKEM1024 key exchanges, on by default", "1.26", "Go 1.26 release notes"},
		{"ML-DSA (crypto/mldsa)", "1.27", "Go 1.27 release notes"},
	},
	"jdk": {
		{"ML-KEM (KEM and KeyPairGenerator)", "24", "JEP 496"},
		{"ML-DSA (Signature and KeyPairGenerator)", "24", "JEP 497"},
		{"X25519MLKEM768 key exchange in TLS 1.3, preferred by default", "27", "JEP 527"},
	},
	"node": {
		{"ML-KEM and ML-DSA in node:crypto and Web Crypto, with OpenSSL 3.5 or later", "24.7.0", "Node.js 24.7.0 release notes"},
	},
	"openssl": {
		{"ML-KEM, ML-DSA and SLH-DSA; X25519MLKEM768 a default TLS key share", "3.5.0", "OpenSSL 3.5 release notes"},
	},
	"maven:org.bouncycastle": {
		{"ML-KEM, ML-DSA and SLH-DSA in the BC provider", "1.79", "Bouncy Castle Java 1.79 release notes"},
	},
	"pypi:cryptography": {
		{"ML-KEM and ML-DSA, in wheels built with OpenSSL 3.5 or later", "48.0.0", "pyca/cryptography 48.0.0 changelog"},
	},
	"go:golang.org/x/crypto": {
		{"mlkem768x25519-sha256 key exchange in x/crypto/ssh, on by default, with Go 1.24 or later", "0.38.0", "golang.org/x/crypto v0.38.0, ssh/mlkem.go"},
	},
	"go:github.com/cloudflare/circl": {
		{"ML-KEM (kem/mlkem)", "1.4.0", "circl v1.4.0 release notes"},
		{"ML-DSA (sign/mldsa) and the X25519MLKEM768 hybrid KEM", "1.5.0", "circl v1.5.0 release notes"},
		{"SLH-DSA (sign/slhdsa)", "1.6.2", "circl v1.6.2 release notes"},
	},
	"go:github.com/lestrrat-go/jwx/v4": {
		{"ML-DSA and ML-KEM, through the companion modules jwx-go/mldsa and jwx-go/mlkem", "4.0.0", "jwx v4.0.0 release notes"},
	},
	"go:github.com/go-jose/go-jose/v4": {
		{"ML-DSA-44, ML-DSA-65 and ML-DSA-87 signatures, with Go 1.27 or later", "4.1.8", "go-jose v4.1.8 release notes"},
	},
	"maven:com.github.mwiede/jsch": {
		{"sntrup761x25519-sha512@openssh.com key exchange", "0.2.16", "mwiede/jsch 0.2.16 release notes"},
		{"mlkem768x25519-sha256, mlkem768nistp256-sha256 and mlkem1024nistp384-sha384 key exchanges, with Bouncy Castle", "0.2.22", "mwiede/jsch 0.2.22 release notes"},
		{"the ML-KEM key exchanges with JDK 24 or later (JEP 496)", "0.2.25", "mwiede/jsch 0.2.25 release notes"},
	},
	"npm:jose": {
		{"ML-DSA-44, ML-DSA-65 and ML-DSA-87 signatures, where the runtime offers ML-DSA", "6.1.0", "jose 6.1.0 changelog"},
	},
	"pypi:jwcrypto": {
		{"ML-DSA signatures (RFC 9964)", "1.5.9", "jwcrypto 1.5.9 release notes"},
	},
	"pypi:paramiko": {
		{"mlkem768x25519-sha256 key exchange, where cryptography offers ML-KEM", "5.1.0", "paramiko 5.1.0 changelog"},
	},
	"pypi:pycryptodome": {
		{"ML-DSA (Crypto.PublicKey.MLDSA)", "4.1.0", "PyCryptodome 4.1.0 changelog"},
		{"ML-KEM (Crypto.PublicKey.MLKEM)", "4.2.0", "PyCryptodome 4.2.0 changelog"},
		{"SLH-DSA", "4.6.0", "PyCryptodome 4.6.0 changelog"},
	},
}

// pqNotInTable is said of a package the table has no entry for.
const pqNotInTable = "not in Prism's post-quantum table: see the package's own release notes"

// cbomProviderOf is the provider a site's key goes through: a runtime
// ("go", "jdk", "node", "python-openssl") or a package to find in the SBOM
// (eco, group, names: any of them, the first found wins). ok is false for
// a key no provider is named for (Python's secrets, os.urandom).
type providerKey struct {
	runtime string
	eco     string
	group   string
	names   []string
}

func cbomProviderOf(key string) (providerKey, bool) {
	switch {
	case strings.HasPrefix(key, "go:"):
		pkg, _, _ := strings.Cut(key[3:], "#")
		if pkg == "crypto" || strings.HasPrefix(pkg, "crypto/") {
			return providerKey{runtime: "go"}, true
		}
		// A module path: the SBOM's Go module whose path is the longest
		// prefix of the package (golang.org/x/crypto for .../ssh).
		var names []string
		for p := pkg; p != "." && p != "/" && p != ""; p = path.Dir(p) {
			names = append(names, p)
		}
		return providerKey{eco: "go", names: names}, true
	case strings.HasPrefix(key, bcPrefix):
		return providerKey{eco: "maven", group: "org.bouncycastle"}, true
	case strings.HasPrefix(key, "jvm:"):
		pkg, _, _ := strings.Cut(key[4:], "#")
		for _, p := range []string{"java.security", "javax.crypto", "javax.net.ssl"} {
			if pkg == p || strings.HasPrefix(pkg, p+".") {
				return providerKey{runtime: "jdk"}, true
			}
		}
		switch {
		case strings.HasPrefix(pkg, "com.auth0.jwt"):
			return providerKey{eco: "maven", group: "com.auth0", names: []string{"java-jwt"}}, true
		case strings.HasPrefix(pkg, "io.jsonwebtoken"):
			return providerKey{eco: "maven", group: "io.jsonwebtoken", names: []string{"jjwt-api", "jjwt-impl", "jjwt"}}, true
		case strings.HasPrefix(pkg, "com.nimbusds"):
			return providerKey{eco: "maven", group: "com.nimbusds", names: []string{"nimbus-jose-jwt"}}, true
		case strings.HasPrefix(pkg, "com.jcraft.jsch"):
			// com.jcraft:jsch and its maintained fork com.github.mwiede:jsch.
			return providerKey{eco: "maven", group: "com", names: []string{"jsch"}}, true
		case strings.HasPrefix(pkg, "org.springframework.security.crypto"):
			return providerKey{eco: "maven", group: "org.springframework.security", names: []string{"spring-security-crypto", "spring-security-core"}}, true
		case strings.HasPrefix(pkg, "org.apache.commons.codec"):
			return providerKey{eco: "maven", group: "commons-codec", names: []string{"commons-codec"}}, true
		case strings.HasPrefix(pkg, "com.google.common.hash"):
			return providerKey{eco: "maven", group: "com.google.guava", names: []string{"guava"}}, true
		case strings.HasPrefix(pkg, "org.mindrot.jbcrypt"):
			return providerKey{eco: "maven", group: "org.mindrot", names: []string{"jbcrypt"}}, true
		case strings.HasPrefix(pkg, "org.jasypt"):
			return providerKey{eco: "maven", group: "org.jasypt", names: []string{"jasypt"}}, true
		}
	case strings.HasPrefix(key, "npm:node:"):
		return providerKey{runtime: "node"}, true
	case strings.HasPrefix(key, "npm:"):
		mod, _, _ := strings.Cut(key[4:], "#")
		name := mod
		if strings.HasPrefix(mod, "@") {
			// A scoped package: the SBOM holds the scope as the group
			// (@noble) and the rest as the name (curves).
			if i := strings.Index(mod, "/"); i > 0 {
				rest := mod[i+1:]
				if j := strings.Index(rest, "/"); j >= 0 {
					rest = rest[:j]
				}
				return providerKey{eco: "npm", group: mod[:i], names: []string{rest}}, true
			}
		} else if i := strings.Index(mod, "/"); i >= 0 {
			name = mod[:i]
		}
		return providerKey{eco: "npm", names: []string{name}}, true
	case strings.HasPrefix(key, "py:"):
		top, _, _ := strings.Cut(strings.Replace(key[3:], "#", ".", 1), ".")
		switch top {
		case "hashlib", "hmac", "ssl":
			return providerKey{runtime: "python-openssl"}, true
		}
		if names, ok := pyDistributions[top]; ok {
			return providerKey{eco: "pypi", names: names}, true
		}
	}
	return providerKey{}, false
}

// pyDistributions: the PyPI distributions that install each module the
// CBOM reads.
var pyDistributions = map[string][]string{
	"cryptography": {"cryptography"}, "Crypto": {"pycryptodome"}, "Cryptodome": {"pycryptodomex"},
	"nacl": {"pynacl"}, "OpenSSL": {"pyopenssl"}, "bcrypt": {"bcrypt"}, "argon2": {"argon2-cffi"},
	"scrypt": {"scrypt"}, "ecdsa": {"ecdsa"}, "rsa": {"rsa"}, "jwt": {"pyjwt"}, "jose": {"python-jose"},
	"jwcrypto": {"jwcrypto"}, "paramiko": {"paramiko"}, "passlib": {"passlib"}, "itsdangerous": {"itsdangerous"},
	"pyotp": {"pyotp"}, "werkzeug": {"werkzeug"}, "django": {"django"},
}

// pqStatus says whether version offers what since names.
func pqStatus(version, since string) string {
	if !releaseNumber.MatchString(version) {
		return pqUnknown
	}
	if versionAtLeast(version, since) {
		return pqOffered
	}
	return pqLater
}

// versionAtLeast compares dotted numeric versions ("1.22.3", "v5.2.1",
// "go1.24", "17"). Only release numbers can establish availability.
func versionAtLeast(v, min string) bool {
	if !releaseNumber.MatchString(v) || !releaseNumber.MatchString(min) {
		return false
	}
	a, b := versionParts(v), versionParts(min)
	for i := 0; i < len(a) || i < len(b); i++ {
		x, y := 0, 0
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return true
}

var reVersionNumbers = regexp.MustCompile(`\d+(?:\.\d+)*`)
var releaseNumber = regexp.MustCompile(`^(?:go|v)?[0-9]+(?:\.[0-9]+)*(?:\+[a-zA-Z0-9.-]+)?$`)
var nodeMinimum = regexp.MustCompile(`^(>=|\^|~|=)?\s*v?([0-9]+(?:\.[0-9]+){0,2})$`)

func versionParts(v string) []int {
	m := reVersionNumbers.FindString(v)
	var out []int
	for _, p := range strings.Split(m, ".") {
		n, _ := strconv.Atoi(p)
		out = append(out, n)
	}
	return out
}

// runtimeVersion is the version a build file states for a runtime, and
// where it says so.
type runtimeVersion struct {
	version, from string
	oldest        bool
}

// runtimeVersions reads, per directory, the version the nearest build file
// states: go.mod's go line; the Java release a pom.xml or Gradle build
// targets; .nvmrc, .node-version or package.json's engines.node.
type runtimeVersions struct {
	root  string
	cache map[string]runtimeVersion
}

func newRuntimeVersions(root string) *runtimeVersions {
	return &runtimeVersions{root: root, cache: map[string]runtimeVersion{}}
}

func (r *runtimeVersions) of(runtime, file string) runtimeVersion {
	dir := path.Dir(filepath.ToSlash(file))
	k := runtime + "\x00" + dir
	if v, ok := r.cache[k]; ok {
		return v
	}
	var v runtimeVersion
	for d := dir; ; d = path.Dir(d) {
		if v = r.read(runtime, d); v.from != "" {
			break
		}
		if d == "." || d == "/" || d == "" {
			break
		}
	}
	r.cache[k] = v
	return v
}

// read is the runtime version a file in dir states; from is empty when no
// file there states one.
func (r *runtimeVersions) read(runtime, dir string) runtimeVersion {
	at := func(name string) (string, []byte) {
		rel := path.Join(dir, name)
		data, err := os.ReadFile(filepath.Join(r.root, filepath.FromSlash(rel)))
		if err != nil {
			return "", nil
		}
		return rel, data
	}
	switch runtime {
	case "go":
		if rel, data := at("go.mod"); data != nil {
			if m := reGoModGo.FindSubmatch(data); m != nil {
				return runtimeVersion{version: string(m[1]), from: rel + ": go " + string(m[1]), oldest: true}
			}
			return runtimeVersion{from: rel + ": no go line"}
		}
	case "jdk":
		if rel, data := at("pom.xml"); data != nil {
			if v, how := pomJavaRelease(data); v != "" {
				return runtimeVersion{version: v, from: rel + ": " + how, oldest: true}
			}
		}
		for _, name := range []string{"build.gradle.kts", "build.gradle"} {
			if rel, data := at(name); data != nil {
				if v, how := gradleJavaRelease(data); v != "" {
					return runtimeVersion{version: v, from: rel + ": " + how, oldest: true}
				}
			}
		}
	case "node":
		for _, name := range []string{".nvmrc", ".node-version"} {
			if rel, data := at(name); data != nil {
				s := strings.TrimSpace(string(data))
				if releaseNumber.MatchString(s) {
					// "20" or "v20.11" picks the newest release of that line.
					v := strings.TrimPrefix(s, "v")
					return runtimeVersion{version: v, from: rel + ": " + s, oldest: strings.Count(v, ".") < 2}
				}
			}
		}
		if rel, data := at("package.json"); data != nil {
			var pkg struct {
				Engines map[string]string `json:"engines"`
			}
			if json.Unmarshal(data, &pkg) == nil && pkg.Engines["node"] != "" {
				rng := strings.TrimSpace(pkg.Engines["node"])
				from := rel + ": engines.node " + rng
				m := nodeMinimum.FindStringSubmatch(rng)
				if m == nil {
					return runtimeVersion{from: from}
				}
				return runtimeVersion{version: m[2], from: from, oldest: (m[1] != "" && m[1] != "=") || strings.Count(m[2], ".") < 2}
			}
		}
	}
	return runtimeVersion{}
}

var (
	reGoModGo   = regexp.MustCompile(`(?m)^go\s+(\d+(?:\.\d+)*)`)
	rePOMProp   = regexp.MustCompile(`<(maven\.compiler\.release|maven\.compiler\.target|java\.version|maven\.compiler\.source|release|target|source)>\s*([^<\s]+)\s*</`)
	rePOMPropRe = regexp.MustCompile(`^\$\{([^}]+)\}$`)
	reGradleJV  = regexp.MustCompile(`JavaLanguageVersion\.of\(\s*(\d+)\s*\)|jvmToolchain\(\s*(\d+)\s*\)|options\.release(?:\.set\(|\s*=)\s*(\d+)|(?:target|source)Compatibility\s*=\s*(?:JavaVersion\.VERSION_)?['"]?(\d+(?:[._]\d+)?)`)
)

// pomJavaRelease is the Java release a pom.xml builds for: the compiler's
// release, else its target, else java.version (Spring Boot), else its
// source; a ${property} is read from the same file.
func pomJavaRelease(data []byte) (string, string) {
	props := map[string]string{}
	for _, m := range rePOMProp.FindAllSubmatch(data, -1) {
		if _, ok := props[string(m[1])]; !ok {
			props[string(m[1])] = string(m[2])
		}
	}
	// A plugin's <target> or <source> counts only as a Java release number.
	for _, name := range []string{"maven.compiler.release", "release", "maven.compiler.target", "target", "java.version", "maven.compiler.source", "source"} {
		v := props[name]
		if m := rePOMPropRe.FindStringSubmatch(v); m != nil {
			v = props[m[1]]
		}
		if v = javaRelease(v); v != "" {
			return v, name + " " + v
		}
	}
	return "", ""
}

// gradleJavaRelease is the Java release a Gradle build targets: the first
// of its toolchain, the compiler's release option, or its target or
// source compatibility.
func gradleJavaRelease(data []byte) (string, string) {
	m := reGradleJV.FindSubmatch(data)
	if m == nil {
		return "", ""
	}
	for i, how := range []string{"toolchain", "jvmToolchain", "options.release", "compatibility"} {
		if v := javaRelease(string(m[i+1])); v != "" {
			return v, how + " " + v
		}
	}
	return "", ""
}

// javaRelease writes "1.8" and "1_8" as 8.
func javaRelease(v string) string {
	v = strings.ReplaceAll(strings.TrimSpace(v), "_", ".")
	if !reVersionNumbers.MatchString(v) || reVersionNumbers.FindString(v) != v {
		return ""
	}
	if strings.HasPrefix(v, "1.") {
		return strings.TrimPrefix(v, "1.")
	}
	return v
}

var runtimeNames = map[string]string{"go": "Go", "jdk": "JDK", "node": "Node.js", "python-openssl": "OpenSSL (as Python links it)"}

// cbomProviders ties each asset site to its provider and lists the
// providers. sbom is called once, and only when a site goes through a
// package; it returns the SBOM's components (nil when there is no SBOM).
func cbomProviders(rep *CBOMReport, root string, sbom func() []SBOMComponent) {
	rv := newRuntimeVersions(root)
	var comps []SBOMComponent
	read := false
	byRef := map[string]*CBOMProvider{}
	quantum := map[string]bool{}
	for _, a := range rep.Assets {
		if a.Quantum != nil && a.Quantum.Class == QuantumVulnerable {
			quantum[a.Ref] = true
		}
	}
	// of is the provider a site's key goes through, for the file it is in.
	of := func(s *CBOMSite) (CBOMProvider, bool) {
		pk, ok := cbomProviderOf(s.Key)
		if !ok {
			return CBOMProvider{}, false
		}
		var p CBOMProvider
		if pk.runtime != "" {
			p = CBOMProvider{Kind: "runtime", Name: runtimeNames[pk.runtime]}
			table := pk.runtime
			if pk.runtime == "python-openssl" {
				// The interpreter's OpenSSL: no build file states it.
				table = "openssl"
			} else {
				v := rv.of(pk.runtime, s.File)
				p.Version, p.VersionFrom, p.Oldest = v.version, v.from, v.oldest
			}
			p.Ref = "runtime:" + pk.runtime
			if p.Version != "" {
				p.Ref += "@" + p.Version
			}
			p.PostQuantum = pqFor(table, p.Version)
		} else {
			if !read {
				comps, read = sbom(), true
			}
			c, found := sbomProviderComponent(comps, pk, s.File)
			if !found {
				name := pk.group
				if len(pk.names) > 0 {
					name = pk.names[0] // for Go, the package: its module is not known
				}
				p = CBOMProvider{Kind: "package", Name: name, Group: pk.group, Ref: pk.eco + ":" + strings.Trim(pk.group+"/"+name, "/"),
					Note: "not in the SBOM or no unique match in this build unit"}
				if pk.eco == "maven" && pk.group == "org.bouncycastle" {
					p.Name, p.Ref = "Bouncy Castle", "maven:org.bouncycastle"
				}
			} else {
				p = CBOMProvider{Kind: "package", Name: c.Name, Group: c.Group, Version: c.Version, PURL: c.PURL, Ref: c.Ref,
					VersionFrom: strings.Join(c.Sources, ", "), Ecosystem: c.Ecosystem}
			}
			table := pk.eco + ":" + pk.group
			if pk.group == "" {
				table = pk.eco + ":" + strings.ToLower(p.Name)
			}
			// A line for one artifact of a group (com.github.mwiede:jsch,
			// not the unmaintained com.jcraft:jsch).
			if exact := pk.eco + ":" + p.Group + "/" + strings.ToLower(p.Name); p.Group != "" {
				if _, ok := pqTable[exact]; ok {
					table = exact
				}
			}
			if _, ok := pqTable[table]; ok {
				p.PostQuantum = pqFor(table, p.Version)
				rv.checkPQMinimum(&p, table, s.File)
			} else if p.Note == "" {
				p.Note = pqNotInTable
			} else {
				p.Note += "; " + pqNotInTable
			}
		}
		return p, true
	}
	for i := range rep.Sites {
		s := &rep.Sites[i]
		if s.Decision != "asset" {
			continue
		}
		p, ok := of(s)
		if !ok {
			continue
		}
		e := byRef[p.Ref]
		if e == nil {
			e = &p
			byRef[p.Ref] = e
		} else {
			// A package version can serve several modules. A higher
			// minimum in one cannot establish support in all of them.
			for j, q := range p.PostQuantum {
				if j < len(e.PostQuantum) && q.Status == pqUnknown && e.PostQuantum[j].Status == pqOffered {
					e.PostQuantum[j], e.Note = q, p.Note
				}
			}
		}
		s.Provider = e.Ref
		e.Sites++
		if quantum[s.Asset] {
			e.QuantumVulnerable++
		}
		if s.Asset != "" && !slices.Contains(e.Assets, s.Asset) {
			e.Assets = append(e.Assets, s.Asset)
		}
	}
	for _, p := range byRef {
		sort.Strings(p.Assets)
		rep.Providers = append(rep.Providers, *p)
	}
	sort.Slice(rep.Providers, func(i, j int) bool {
		a, b := rep.Providers[i], rep.Providers[j]
		if a.QuantumVulnerable != b.QuantumVulnerable {
			return a.QuantumVulnerable > b.QuantumVulnerable
		}
		if a.Sites != b.Sites {
			return a.Sites > b.Sites
		}
		return a.Ref < b.Ref
	})
	// Each asset site's provider, on the asset's copy of the site too.
	byPlace := map[string]string{}
	for _, s := range rep.Sites {
		if s.Provider != "" {
			byPlace[s.Asset+"\x00"+s.File+"\x00"+strconv.Itoa(s.Line)+"\x00"+strconv.Itoa(s.Col)+"\x00"+s.Key] = s.Provider
		}
	}
	for i := range rep.Assets {
		for j := range rep.Assets[i].Sites {
			s := &rep.Assets[i].Sites[j]
			s.Provider = byPlace[rep.Assets[i].Ref+"\x00"+s.File+"\x00"+strconv.Itoa(s.Line)+"\x00"+strconv.Itoa(s.Col)+"\x00"+s.Key]
			// A method called on a value of the asset (cipher.doFinal,
			// h.update) goes through what made the value. It is named
			// here and not counted: a provider's sites are where an
			// asset is named.
			if s.Provider == "" && s.Decision == "operation" {
				if p, ok := of(s); ok && byRef[p.Ref] != nil {
					s.Provider = p.Ref
				}
			}
		}
	}
}

func pqFor(table, version string) []CBOMPostQuantum {
	var out []CBOMPostQuantum
	for _, o := range pqTable[table] {
		status := pqStatus(version, o.since)
		out = append(out, CBOMPostQuantum{Offers: o.offers, Since: o.since, Status: status, Source: o.source})
	}
	return out
}

// A qualifying release may still need a backend, a companion module or a
// newer runtime. Keep that condition visible in Offers. When a build states
// a lower runtime minimum, a newer deployment remains possible.
func (r *runtimeVersions) checkPQMinimum(p *CBOMProvider, table, file string) {
	for i, q := range p.PostQuantum {
		if q.Status != pqOffered {
			continue
		}
		var runtime, need string
		switch table + "@" + q.Since {
		case "go:golang.org/x/crypto@0.38.0":
			runtime, need = "go", "1.24"
		case "go:github.com/go-jose/go-jose/v4@4.1.8":
			runtime, need = "go", "1.27"
		case "maven:com.github.mwiede/jsch@0.2.25":
			runtime, need = "jdk", "24"
		default:
			continue
		}
		v := r.of(runtime, file)
		if v.version != "" && pqStatus(v.version, need) != pqOffered {
			p.PostQuantum[i].Status = pqUnknown
			p.Note = fmt.Sprintf("%s does not establish the required %s %s or later", v.from, runtimeNames[runtime], need)
		}
	}
}

var pyNameSeparator = regexp.MustCompile(`[-_.]+`)

// Match only ancestor build units. npm lockfiles also record the actual
// installation path. A nested dependency is invisible to a root import.
func providerDepth(c SBOMComponent, file string) int {
	depth := -1
	if len(c.Scopes) == 0 {
		depth = 0
	}
	for _, sc := range c.Scopes {
		if sc == "." || sc == "" {
			depth = max(depth, 0)
		} else if strings.HasPrefix(file, sc+"/") {
			depth = max(depth, 1+strings.Count(sc, "/"))
		}
	}
	if depth < 0 || c.Ecosystem != "npm" || len(c.Paths) == 0 {
		return depth
	}
	best := -1
	for dir := path.Dir(file); ; dir = path.Dir(dir) {
		if slices.Contains(c.Paths, path.Join(dir, "node_modules", c.Group, c.Name)) {
			best = 1 + strings.Count(dir, "/")
			if dir != "." {
				best++
			}
			break
		}
		if dir == "." || dir == "/" {
			break
		}
	}
	return best
}

// sbomProviderComponent declines equally plausible versions.
func sbomProviderComponent(comps []SBOMComponent, pk providerKey, file string) (SBOMComponent, bool) {
	norm := func(s string) string {
		if pk.eco == "pypi" {
			return pyNameSeparator.ReplaceAllString(strings.ToLower(s), "-")
		}
		return s
	}
	for _, name := range append(pk.names, "") {
		var cands []SBOMComponent
		for _, c := range comps {
			if c.Ecosystem != pk.eco || c.Local {
				continue
			}
			if pk.group != "" && c.Group != pk.group && !(pk.eco == "maven" && pk.group == "com" && (c.Group == "com.github.mwiede" || c.Group == "com.jcraft")) {
				continue
			}
			if pk.group == "" && c.Group != "" {
				continue // jsonwebtoken, not @types/jsonwebtoken
			}
			if name != "" && norm(c.Name) != norm(name) && !slices.Contains(c.Replaces, name) {
				continue
			}
			if name == "" && (pk.group == "" || len(pk.names) > 0) {
				continue // a name is required unless the group alone says it
			}
			cands = append(cands, c)
		}
		if len(cands) == 0 {
			continue
		}
		var best SBOMComponent
		score, ambiguous := -1, false
		for _, c := range cands {
			d := providerDepth(c, file)
			if d < 0 {
				continue
			}
			d *= 2
			if pk.group == "org.bouncycastle" && strings.HasPrefix(c.Name, "bcprov") {
				d++
			}
			if d > score {
				score, best, ambiguous = d, c, false
			} else if d == score {
				ambiguous = true
			}
		}
		if ambiguous {
			return SBOMComponent{}, false
		}
		if score >= 0 {
			return best, true
		}
	}
	return SBOMComponent{}, false
}

// cdxProviderComponent writes a provider as a CycloneDX component: a
// runtime as a platform, a package as a library, with what the table says
// it offers for post-quantum cryptography.
func cdxProviderComponent(p CBOMProvider) CDXComponent {
	c := CDXComponent{Type: "library", BOMRef: p.Ref, Group: p.Group, Name: p.Name, Version: p.Version, PURL: p.PURL}
	if p.Kind == "runtime" {
		c.Type = "platform"
	}
	if p.VersionFrom != "" {
		c.Properties = append(c.Properties, CDXProperty{Name: "prism:cbom:version-from", Value: p.VersionFrom})
	}
	c.Properties = append(c.Properties,
		CDXProperty{Name: "prism:cbom:sites", Value: strconv.Itoa(p.Sites)},
		CDXProperty{Name: "prism:cbom:quantum-vulnerable-sites", Value: strconv.Itoa(p.QuantumVulnerable)})
	for _, q := range p.PostQuantum {
		c.Properties = append(c.Properties, CDXProperty{Name: "prism:cbom:post-quantum", Value: pqText(q, p)})
	}
	if p.Note != "" {
		c.Properties = append(c.Properties, CDXProperty{Name: "prism:cbom:provider-note", Value: p.Note})
	}
	return c
}

// pqText says one capability and whether the stated version has it:
// "ML-KEM (crypto/mlkem) from 1.24: offered by 1.24 (Go 1.24 release
// notes)".
func pqText(q CBOMPostQuantum, p CBOMProvider) string {
	s := q.Offers + " from " + q.Since + ": "
	switch q.Status {
	case pqOffered:
		s += "offered by " + p.Version
		if p.Oldest {
			s += ", the oldest version the build allows"
		}
	case pqLater:
		s += "not in " + p.Version
		if p.Oldest {
			s += ", the oldest version the build allows; a newer one it runs on may offer it"
		}
	default:
		if p.Version == "" {
			s += "no usable version is stated"
		} else {
			s += "availability unverified for " + p.Version
		}
	}
	return s + " (" + q.Source + ")"
}

// writeCBOMProvidersText lists the runtimes and packages the cryptography
// goes through, with what each offers for post-quantum cryptography from
// which version, against the version the build states.
func writeCBOMProvidersText(b *strings.Builder, rep CBOMReport) {
	if len(rep.Providers) == 0 {
		return
	}
	b.WriteString("runtimes and packages the cryptography goes through (post-quantum: what each offers from which version; not whether the code uses it):\n")
	for _, p := range rep.Providers {
		name := p.Name
		if p.Group != "" && p.Kind == "package" && p.Name != "Bouncy Castle" {
			name = p.Group + ":" + p.Name
		}
		ver := p.Version
		switch {
		case ver == "":
			ver = "version not stated"
		case p.Oldest:
			ver += " or later"
		}
		line := fmt.Sprintf("  %s %s: %d site(s), %d quantum-vulnerable", name, ver, p.Sites, p.QuantumVulnerable)
		if p.VersionFrom != "" && p.Kind == "runtime" {
			line += " [" + p.VersionFrom + "]"
		}
		b.WriteString(line + "\n")
		for _, q := range p.PostQuantum {
			fmt.Fprintf(b, "    %s\n", pqText(q, p))
		}
		if p.Note != "" {
			fmt.Fprintf(b, "    %s\n", p.Note)
		}
	}
}

// CBOMPostQuantumText is pqText for other packages (the explorer).
func CBOMPostQuantumText(q CBOMPostQuantum, p CBOMProvider) string { return pqText(q, p) }
