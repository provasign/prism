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
		if t == "" || len(l) > cbomLongLine || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*") ||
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

// cbomSuiteData drops the suite names a file holds as data rather than
// as a cipher list it sets: in test code, a name in a statement that
// states an expected value (expected_ciphers = {...}, assert ... == {...});
// anywhere, a name in a mapping table, a run of three or more entries
// that each pair a name with a value and call nothing
// ("ECDHE-RSA-AES128-SHA": "TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA").
func cbomSuiteData(named []cbomNamed, data []byte, test bool) []cbomNamed {
	if len(named) == 0 {
		return named
	}
	lines := strings.Split(string(data), "\n")
	text := func(n cbomNamed) string { return lines[n.Line-1] }
	// entryLine: a line that pairs a key with a value and calls nothing.
	entryLine := func(l string) bool {
		if reCipherContext.MatchString(l) {
			return false
		}
		rest := reStringLiteral.ReplaceAllString(l, `""`)
		if strings.Contains(rest, "(") {
			return false
		}
		return strings.Contains(rest, ":") || strings.Contains(rest, "=>")
	}
	entry := func(n cbomNamed) bool { return entryLine(text(n)) }
	// adjacent: two entries of one table, with only blank lines,
	// comments or other entries between them.
	adjacent := func(a, b int) bool {
		for _, l := range lines[a : b-1] {
			if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "//") && !entryLine(l) {
				return false
			}
		}
		return true
	}
	drop := make([]bool, len(named))
	for i := 0; i < len(named); {
		j := i
		for j < len(named) && entry(named[j]) && (j == i || adjacent(named[j-1].Line, named[j].Line)) {
			j++
		}
		if j-i >= 3 {
			for k := i; k < j; k++ {
				drop[k] = true
			}
		}
		i = max(j, i+1)
	}
	out := named[:0]
	for i, n := range named {
		if drop[i] || test && reExpected.MatchString(statementHead(lines, n.Line)) {
			continue
		}
		out = append(out, n)
	}
	return out
}

// reExpected: a test statement that states what a result should be.
var reExpected = regexp.MustCompile(`(?i)\bexpect|\bassert`)

// statementHead returns the text from the start of the statement that
// holds line (1-based) to the line: the lines above it while each ends
// inside an open list, set, map or call, at most 200.
func statementHead(lines []string, line int) string {
	k := line - 1
	for k > 0 && line-1-k < 200 {
		prev := strings.TrimSpace(lines[k-1])
		if prev == "" || !strings.ContainsAny(prev[len(prev)-1:], ",([{\\") {
			break
		}
		k--
	}
	return strings.Join(lines[k:line], "\n")
}
