package core

import (
	"bytes"
	"path"
	"regexp"
	"strings"
)

// Cipher suites named in source code and in configuration files that
// cbomSettings does not otherwise read. A suite is named by its own name:
// IANA's (a Java or Python string, a C# TlsCipherSuite member, a rustls
// constant) or OpenSSL's (in a cipher string). Go's crypto/tls constants
// are the index's references and are read by the catalog instead.

// cbomNamed is a line that names cryptography outside the index's
// references: its assets, and the cipher-string keywords it enables
// whose suites were not listed.
type cbomNamed struct {
	File  string
	Line  int
	Key   string
	Test  bool
	Rules []string

	assets []CryptoAsset
}

// cbomSourceExts: the source files read for suite names.
var cbomSourceExts = map[string]bool{".java": true, ".kt": true, ".kts": true, ".scala": true, ".groovy": true,
	".py": true, ".js": true, ".jsx": true, ".mjs": true, ".cjs": true, ".ts": true, ".tsx": true, ".mts": true, ".cts": true,
	".go": true, ".cs": true, ".rs": true, ".php": true, ".swift": true, ".c": true, ".cc": true, ".cpp": true, ".cxx": true,
	".h": true, ".hpp": true, ".hh": true, ".m": true, ".mm": true}

var (
	// reSuiteName: a word that may be a suite's IANA name.
	reSuiteName = regexp.MustCompile(`\b(?:TLS13|TLS|SSL)_[A-Za-z0-9_]+\b`)
	// reStringLiteral: a one-line string literal's text.
	reStringLiteral = regexp.MustCompile("\"((?:[^\"\\\\\\n]|\\\\.)*)\"|'((?:[^'\\\\\\n]|\\\\.)*)'|`([^`\\n]*)`")
	// reCipherContext: a line that sets a cipher list (set_ciphers,
	// ciphers:, setCipherSuites, CipherString); a cipher string made only
	// of keywords ("HIGH:!aNULL") is read only on one.
	reCipherContext = regexp.MustCompile(`(?i)ciphers|cipher_?list|cipher_?string|cipher_?suites?`)
)

// cbomSourceSuites reads a source file for the cipher suites and cipher
// strings it names.
func cbomSourceSuites(rel, ext string, data []byte) []cbomNamed {
	if !cbomSourceExts[ext] {
		return nil
	}
	if !bytes.Contains(data, []byte("TLS")) && !bytes.Contains(data, []byte("SSL_")) && !bytes.Contains(bytes.ToLower(data), []byte("cipher")) {
		return nil
	}
	var out []cbomNamed
	for i, l := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*") ||
			strings.HasPrefix(t, "#") && ext != ".c" && ext != ".h" && ext != ".cpp" && ext != ".cc" {
			continue
		}
		n := cbomNamed{File: rel, Line: i + 1, Key: "file:source#cipher-suite"}
		seen := map[CryptoAsset]bool{}
		add := func(a CryptoAsset) {
			if !seen[a] {
				seen[a] = true
				n.assets = append(n.assets, a)
			}
		}
		// IANA names as words; in Go only inside strings, the constants
		// being the index's.
		if ext != ".go" {
			for _, w := range reSuiteName.FindAllString(l, -1) {
				if s, ok := lookupTLSSuite(w); ok {
					add(s.asset())
				}
			}
		}
		context := reCipherContext.MatchString(l)
		for _, m := range reStringLiteral.FindAllStringSubmatch(l, -1) {
			lit := m[1] + m[2] + m[3]
			if lit == "" {
				continue
			}
			list, ok := parseCipherList(lit)
			if !ok || list.Suites == 0 && !context {
				continue
			}
			for _, a := range list.Assets {
				add(a)
			}
			n.Rules = append(n.Rules, list.Rules...)
		}
		if len(n.assets) > 0 || len(n.Rules) > 0 {
			out = append(out, n)
		}
	}
	return out
}

// reConfigCipherKey: a properties, YAML, TOML or ini key that holds a
// cipher list (Spring Boot's server.ssl.ciphers, ssl.cipher.suites,
// jdk.tls.client.cipherSuites).
var reConfigCipherKey = regexp.MustCompile(`(?i)^\s*(?:-\s*)?([A-Za-z0-9_.\-\[\]"]*cipher[A-Za-z0-9_.\-\[\]"]*)\s*[:=]\s*(.*?)\s*$`)

// cbomConfigSuites reads a properties, YAML, TOML, ini or .env file for
// cipher-list settings, as settings.
func cbomConfigSuites(rel, base string, data []byte) []CBOMSetting {
	ext := path.Ext(base)
	switch ext {
	case ".properties", ".yml", ".yaml", ".toml", ".ini", ".env", ".cfg":
	default:
		if base != ".env" {
			return nil
		}
	}
	if !bytes.Contains(bytes.ToLower(data), []byte("cipher")) {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	var out []CBOMSetting
	for i := 0; i < len(lines); i++ {
		l := strings.TrimRight(lines[i], "\r")
		if t := strings.TrimSpace(l); t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, ";") || strings.HasPrefix(t, "!") {
			continue
		}
		m := reConfigCipherKey.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		key, value := strings.Trim(m[1], `"`), m[2]
		line := i + 1
		// YAML's block list: the items on the lines below.
		if value == "" && (ext == ".yml" || ext == ".yaml") {
			var items []string
			for j := i + 1; j < len(lines); j++ {
				t := strings.TrimSpace(lines[j])
				if !strings.HasPrefix(t, "- ") {
					break
				}
				items = append(items, strings.Trim(strings.TrimSpace(t[2:]), `"'`))
			}
			value = strings.Join(items, ",")
		}
		// A properties continuation line.
		for ext == ".properties" && strings.HasSuffix(value, "\\") && i+1 < len(lines) {
			i++
			value = strings.TrimSuffix(value, "\\") + strings.TrimSpace(strings.TrimRight(lines[i], "\r"))
		}
		value = strings.Trim(strings.TrimSpace(strings.TrimSuffix(strings.Trim(value, "[]"), ",")), `"'`)
		value = strings.NewReplacer(`", "`, ",", `","`, ",", `', '`, ",", `','`, ",").Replace(value)
		list, ok := parseCipherList(value)
		if !ok || len(list.Assets) == 0 && len(list.Rules) == 0 {
			continue
		}
		out = append(out, CBOMSetting{File: rel, Line: line, Kind: strings.TrimPrefix(ext, "."), Key: key, Value: value,
			Rules: list.Rules, assets: list.Assets})
	}
	return out
}

// cbomCipherSetting reads a server's cipher setting (nginx's ssl_ciphers,
// Apache's SSLCipherSuite, OpenSSL's CipherString and Ciphersuites). Its
// value may start with what it sets ("Ciphersuites TLS_AES_...",
// Apache's "TLSv1.3 TLS_AES_...").
func cbomCipherSetting(s *CBOMSetting, value string) {
	f := strings.Fields(strings.Trim(value, `"'`))
	if len(f) > 1 {
		switch strings.ToLower(f[0]) {
		case "ciphersuites", "cipherstring", "tlsv1.3", "ssl", "-ciphersuites", "-cipher":
			f = f[1:]
		}
	}
	list, ok := parseCipherList(strings.Join(f, " "))
	if !ok {
		return
	}
	s.assets = append(s.assets, list.Assets...)
	s.Rules = list.Rules
}
