package core

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Cryptography a file names outside the index's references and outside
// cipher lists (cbomsuites.go):
//
//   - a command line that generates a key or names an algorithm: openssl
//     (genrsa, genpkey, ecparam, dhparam, req -newkey, dgst, enc), keytool
//     (-keyalg, -keysize, -sigalg) and ssh-keygen (-t, -b), in scripts,
//     build files and the argument lists source code passes to a process;
//   - an SSH algorithm name in a string ("ssh-ed25519",
//     "curve25519-sha256,ecdh-sha2-nistp256");
//   - a JOSE algorithm name in a string ("RS256", "ECDH-ES+A256KW").
//
// Each is read from the line's text. A name is read only where the whole
// string is the name (or a list of such names), so a word inside prose is
// not one.

// cbomCommandExts and cbomCommandBases: the script and build files read
// for command lines, beside source files (cbomSourceExts).
var cbomCommandExts = map[string]bool{".sh": true, ".bash": true, ".zsh": true, ".ksh": true, ".ps1": true, ".bat": true,
	".cmd": true, ".mk": true, ".gradle": true, ".yml": true, ".yaml": true, ".tf": true, ".service": true, ".j2": true,
	".tpl": true, ".rb": true, ".pl": true}

func cbomCommandFile(base, ext string) bool {
	if cbomCommandExts[ext] || cbomSourceExts[ext] {
		return true
	}
	for _, p := range []string{"makefile", "dockerfile", "containerfile", "jenkinsfile", "vagrantfile", "rakefile", "justfile", "procfile"} {
		if base == p || strings.HasPrefix(base, p+".") || strings.HasSuffix(base, "."+p) {
			return true
		}
	}
	return base == "package.json"
}

var (
	// reCommandPunct: what separates an argument list's entries in
	// source ("-keyalg", "RSA", ...) and wraps a command in a script.
	reCommandPunct = regexp.MustCompile("[\"'`,\\[\\](){};]|\\\\$")
	reDigits       = regexp.MustCompile(`^[0-9]+$`)
	// reOpenSSLDigest and reOpenSSLCipher: an option that is an
	// algorithm's name (-sha256, -aes-256-cbc, -aes256, -des3).
	reOpenSSLDigest = regexp.MustCompile(`^-(md5|sha1|sha224|sha256|sha384|sha512|sha3-224|sha3-256|sha3-384|sha3-512|sm3|blake2b512|blake2s256)$`)
	reOpenSSLCipher = regexp.MustCompile(`^-((?:aes|aria|camellia|sm4|des|bf|cast5|rc2)[a-z0-9-]*|des3|chacha20(?:-poly1305)?|rc4)$`)
)

// opensslCommands: the subcommands read, and whether the digest and
// cipher options name what the command uses.
var opensslCommands = map[string]struct{ digest, cipher bool }{
	"genrsa": {false, true}, "genpkey": {false, true}, "ecparam": {}, "dhparam": {}, "gendh": {}, "dsaparam": {},
	"gendsa": {false, true}, "req": {true, false}, "x509": {true, false}, "ca": {true, false}, "crl": {true, false},
	"dgst": {true, false}, "enc": {false, true}, "cms": {true, true}, "smime": {true, true}, "ts": {true, false},
	"pkcs8": {false, true}, "pkcs12": {false, false},
}

// cbomCommandNames reads a file's command lines.
func cbomCommandNames(rel, base, ext string, data []byte) []cbomNamed {
	if !cbomCommandFile(base, ext) {
		return nil
	}
	text := string(data)
	if !strings.Contains(text, "openssl") && !strings.Contains(text, "-keyalg") && !strings.Contains(text, "ssh-keygen") &&
		!strings.Contains(text, "genpkey") && !strings.Contains(text, "-sigalg") {
		return nil
	}
	lines := strings.Split(text, "\n")
	source := cbomSourceExts[ext]
	var prose []bool
	if source {
		prose = cbomProseLines(lines, ext)
	}
	var out []cbomNamed
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if prose != nil && prose[i] || len(l) > cbomLongLine {
			continue
		}
		if t == "" || strings.HasPrefix(t, "//") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*") ||
			strings.HasPrefix(t, "#") && ext != ".c" && ext != ".h" && ext != ".cpp" && ext != ".cc" ||
			strings.HasPrefix(strings.ToLower(t), "rem ") {
			continue
		}
		toks := strings.Fields(reCommandPunct.ReplaceAllString(l, " "))
		// The command's other lines: a shell line continued with "\", or
		// the entries of an argument list that goes on (a line ending
		// with "," or an opening bracket), at most eight.
		all := append([]string{}, toks...)
		for j := i; j+1 < len(lines) && j < i+8; j++ {
			e := strings.TrimSpace(lines[j])
			if e == "" || !strings.ContainsAny(e[len(e)-1:], "\\,[(") {
				break
			}
			all = append(all, strings.Fields(reCommandPunct.ReplaceAllString(lines[j+1], " "))...)
		}
		var assets []CryptoAsset
		key := ""
		switch {
		case indexOf(toks, "-keyalg") >= 0 || indexOf(toks, "-sigalg") >= 0 && (hasBase(all, "keytool") || hasBase(all, "jarsigner")):
			key, assets = "keytool", keytoolAssets(all, toks)
		case hasBase(toks, "ssh-keygen"):
			key, assets = "ssh-keygen", sshKeygenAssets(all)
		default:
			if sub, rest, ok := opensslCommand(toks, all, source); ok {
				key, assets = "openssl", opensslAssets(sub, rest)
			}
		}
		if len(assets) > 0 {
			out = append(out, cbomNamed{File: rel, Line: i + 1, Key: "file:command#" + key, assets: assets})
		}
	}
	return out
}

func indexOf(toks []string, s string) int {
	for i, t := range toks {
		if t == s {
			return i
		}
	}
	return -1
}

// hasBase reports a token that is the program name, with or without a
// directory or an extension (/usr/bin/keytool, keytool.exe).
func hasBase(toks []string, name string) bool {
	for _, t := range toks {
		b := strings.TrimSuffix(strings.ToLower(path.Base(strings.ReplaceAll(t, `\`, "/"))), ".exe")
		if b == name {
			return true
		}
	}
	return false
}

func after(toks []string, flag string) string {
	if i := indexOf(toks, flag); i >= 0 && i+1 < len(toks) {
		return toks[i+1]
	}
	return ""
}

// keytoolAssets reads -keyalg, -keysize, -groupname and -sigalg. all is
// the line and the lines after it (the key size is often on the next
// one); line is the line itself.
func keytoolAssets(all, line []string) []CryptoAsset {
	var out []CryptoAsset
	if alg := after(all, "-keyalg"); alg != "" && indexOf(line, "-keyalg") >= 0 {
		a, ok := parseJCAAlgorithm(alg)
		if !ok {
			return nil
		}
		size := after(all, "-keysize")
		switch {
		case a.Name == "EC" && after(all, "-groupname") != "":
			if c, ok := parseCurve(after(all, "-groupname")); ok {
				a = c
			}
		case a.Name == "EC" && (size == "256" || size == "384" || size == "521"):
			if c, ok := parseCurve("secp" + size + "r1"); ok {
				a = c
			}
		case (a.Name == "RSA" || a.Name == "DSA") && reDigits.MatchString(size):
			a, _ = withParams(a)(size)
		}
		out = append(out, a)
	}
	if sig := after(all, "-sigalg"); sig != "" && indexOf(line, "-sigalg") >= 0 {
		if a, ok := parseJCASignature(sig); ok {
			out = append(out, a)
		}
	}
	return out
}

// sshKeygenAssets reads ssh-keygen's -t and -b.
func sshKeygenAssets(toks []string) []CryptoAsset {
	bits := after(toks, "-b")
	switch strings.ToLower(after(toks, "-t")) {
	case "rsa":
		a := algorithm("RSA", "pke")
		if reDigits.MatchString(bits) {
			a, _ = withParams(a)(bits)
		}
		return []CryptoAsset{a}
	case "dsa":
		return []CryptoAsset{algorithm("DSA", "signature")}
	case "ecdsa", "ecdsa-sk":
		if bits == "256" || bits == "384" || bits == "521" {
			return []CryptoAsset{{Type: "algorithm", Name: "ECDSA-P-" + bits, Primitive: "signature", Curve: "P-" + bits}}
		}
		return []CryptoAsset{algorithm("ECDSA", "signature")}
	case "ed25519", "ed25519-sk":
		return []CryptoAsset{algorithm("Ed25519", "signature")}
	}
	return nil
}

// opensslCommand finds the openssl subcommand a line starts and its
// arguments (all is the line with the command's other lines): the word
// after "openssl", or, in source code whose argument list leaves the
// program out (['genpkey', '-algorithm', 'RSA']), a subcommand with the
// option only it takes.
func opensslCommand(line, all []string, source bool) (string, []string, bool) {
	for i, t := range line {
		b := strings.TrimSuffix(strings.ToLower(path.Base(strings.ReplaceAll(t, `\`, "/"))), ".exe")
		if b == "openssl" && i+1 < len(all) {
			if _, ok := opensslCommands[all[i+1]]; ok {
				return all[i+1], all[i+2:], true
			}
		}
	}
	if !source {
		return "", nil, false
	}
	for i, t := range line {
		switch {
		case t == "genpkey" && indexOf(all, "-algorithm") > i,
			t == "ecparam" && indexOf(all, "-name") > i,
			t == "req" && indexOf(all, "-newkey") > i:
			return t, all[i+1:], true
		}
	}
	return "", nil, false
}

// opensslAssets reads what an openssl command line names.
func opensslAssets(sub string, args []string) []CryptoAsset {
	var out []CryptoAsset
	rsa := algorithm("RSA", "pke")
	sizedLast := func(a CryptoAsset) CryptoAsset {
		for j := len(args) - 1; j >= 0; j-- {
			if strings.HasPrefix(args[j], "-") || strings.ContainsAny(args[j], "|>&<") {
				continue
			}
			if n, err := strconv.Atoi(args[j]); err == nil && n >= 512 && n <= 16384 && (j == 0 || args[j-1] != "-days") {
				a, _ = withParams(a)(args[j])
			}
			break
		}
		return a
	}
	pkeyopt := func(name string) string {
		for j, a := range args {
			if a == "-pkeyopt" && j+1 < len(args) {
				if v, ok := strings.CutPrefix(args[j+1], name+":"); ok {
					return v
				}
			}
		}
		return ""
	}
	switch sub {
	case "genrsa":
		out = append(out, sizedLast(rsa))
	case "dhparam", "gendh":
		out = append(out, sizedLast(algorithm("FFDH", "key-agree")))
	case "dsaparam", "gendsa":
		out = append(out, sizedLast(algorithm("DSA", "signature")))
	case "ecparam":
		if c, ok := parseCurve(after(args, "-name")); ok {
			out = append(out, c)
		}
	case "genpkey":
		alg := strings.ToUpper(after(args, "-algorithm"))
		switch {
		case alg == "RSA" || alg == "RSA-PSS":
			a := rsa
			if n := pkeyopt("rsa_keygen_bits"); reDigits.MatchString(n) {
				a, _ = withParams(a)(n)
			}
			out = append(out, a)
		case alg == "EC":
			if c, ok := parseCurve(pkeyopt("ec_paramgen_curve")); ok {
				out = append(out, c)
			} else {
				out = append(out, algorithm("EC", "other"))
			}
		case alg == "ED25519":
			out = append(out, algorithm("Ed25519", "signature"))
		case alg == "ED448":
			out = append(out, algorithm("Ed448", "signature"))
		case alg == "X25519":
			out = append(out, algorithm("x25519", "key-agree"))
		case alg == "X448":
			out = append(out, algorithm("x448", "key-agree"))
		case alg == "DH" || alg == "DHX":
			a := algorithm("FFDH", "key-agree")
			if n := pkeyopt("dh_paramgen_prime_len"); reDigits.MatchString(n) {
				a, _ = withParams(a)(n)
			}
			out = append(out, a)
		case alg == "DSA":
			out = append(out, algorithm("DSA", "signature"))
		case reMLName.MatchString(alg):
			m := reMLName.FindStringSubmatch(alg)
			prim := "signature"
			if m[1] == "KEM" {
				prim = "kem"
			}
			out = append(out, CryptoAsset{Type: "algorithm", Name: "ML-" + m[1] + "-" + m[2], Primitive: prim, Params: m[2]})
		case strings.HasPrefix(alg, "SLH-DSA-"):
			out = append(out, algorithm(alg, "signature"))
		}
	case "req":
		if nk := after(args, "-newkey"); nk != "" {
			kind, size, _ := strings.Cut(strings.ToLower(nk), ":")
			switch kind {
			case "rsa":
				a := rsa
				if reDigits.MatchString(size) {
					a, _ = withParams(a)(size)
				}
				out = append(out, a)
			case "ec":
				out = append(out, algorithm("EC", "other"))
			case "ed25519":
				out = append(out, algorithm("Ed25519", "signature"))
			case "ed448":
				out = append(out, algorithm("Ed448", "signature"))
			}
		}
	}
	spec := opensslCommands[sub]
	for _, a := range args {
		l := strings.ToLower(a)
		if spec.digest {
			if m := reOpenSSLDigest.FindStringSubmatch(l); m != nil {
				if h, ok := parseHashName(m[1]); ok {
					out = append(out, h)
				}
			}
		}
		if spec.cipher {
			if m := reOpenSSLCipher.FindStringSubmatch(l); m != nil {
				if c, ok := parseNodeCipher(m[1]); ok {
					out = append(out, c)
				}
			}
		}
	}
	if sub == "enc" && indexOf(args, "-pbkdf2") >= 0 {
		out = append(out, algorithm("PBKDF2", "kdf"))
	}
	return out
}

// reMLName: ML-KEM-768, MLKEM768, ML-DSA-65, as openssl's -algorithm takes them.
var reMLName = regexp.MustCompile(`^ML-?(KEM|DSA)-?(44|65|87|512|768|1024)$`)

// sshNames: the algorithm names of the SSH protocol (RFC 4253 and its
// successors, and OpenSSH's), as a configuration or a library's option
// lists them.
var sshNames = func() map[string]CryptoAsset {
	sig := func(name, padding, curve string) CryptoAsset {
		return CryptoAsset{Type: "algorithm", Name: name, Primitive: "signature", Padding: padding, Curve: curve}
	}
	ka := func(name, curve string) CryptoAsset {
		return CryptoAsset{Type: "algorithm", Name: name, Primitive: "key-agree", Curve: curve}
	}
	m := map[string]CryptoAsset{
		"ssh-rsa": sig("RSA-PKCS1-1.5-SHA-1", "pkcs1v15", ""), "rsa-sha2-256": sig("RSA-PKCS1-1.5-SHA-256", "pkcs1v15", ""),
		"rsa-sha2-512": sig("RSA-PKCS1-1.5-SHA-512", "pkcs1v15", ""), "ssh-dss": sig("DSA", "", ""),
		"ssh-ed25519": sig("Ed25519", "", ""), "ssh-ed448": sig("Ed448", "", ""),
		"ecdsa-sha2-nistp256": sig("ECDSA-P-256-SHA-256", "", "P-256"), "ecdsa-sha2-nistp384": sig("ECDSA-P-384-SHA-384", "", "P-384"),
		"ecdsa-sha2-nistp521":                sig("ECDSA-P-521-SHA-512", "", "P-521"),
		"sk-ssh-ed25519@openssh.com":         sig("Ed25519", "", ""),
		"sk-ecdsa-sha2-nistp256@openssh.com": sig("ECDSA-P-256-SHA-256", "", "P-256"),
		"curve25519-sha256":                  ka("x25519", "Curve25519"), "curve25519-sha256@libssh.org": ka("x25519", "Curve25519"),
		"curve448-sha512":    ka("x448", "Curve448"),
		"ecdh-sha2-nistp256": ka("ECDH-P-256", "P-256"), "ecdh-sha2-nistp384": ka("ECDH-P-384", "P-384"),
		"ecdh-sha2-nistp521":                   ka("ECDH-P-521", "P-521"),
		"sntrup761x25519-sha512":               ka("sntrup761x25519-sha512", ""),
		"sntrup761x25519-sha512@openssh.com":   ka("sntrup761x25519-sha512", ""),
		"mlkem768x25519-sha256":                ka("X25519MLKEM768", ""),
		"aes128-ctr":                           {Type: "algorithm", Name: "AES-128-CTR", Primitive: "block-cipher", Mode: "ctr", Params: "128"},
		"aes192-ctr":                           {Type: "algorithm", Name: "AES-192-CTR", Primitive: "block-cipher", Mode: "ctr", Params: "192"},
		"aes256-ctr":                           {Type: "algorithm", Name: "AES-256-CTR", Primitive: "block-cipher", Mode: "ctr", Params: "256"},
		"aes128-cbc":                           {Type: "algorithm", Name: "AES-128-CBC", Primitive: "block-cipher", Mode: "cbc", Params: "128"},
		"aes192-cbc":                           {Type: "algorithm", Name: "AES-192-CBC", Primitive: "block-cipher", Mode: "cbc", Params: "192"},
		"aes256-cbc":                           {Type: "algorithm", Name: "AES-256-CBC", Primitive: "block-cipher", Mode: "cbc", Params: "256"},
		"3des-cbc":                             {Type: "algorithm", Name: "3DES-CBC", Primitive: "block-cipher", Mode: "cbc"},
		"aes128-gcm@openssh.com":               {Type: "algorithm", Name: "AES-128-GCM", Primitive: "ae", Mode: "gcm", Params: "128"},
		"aes256-gcm@openssh.com":               {Type: "algorithm", Name: "AES-256-GCM", Primitive: "ae", Mode: "gcm", Params: "256"},
		"chacha20-poly1305@openssh.com":        algorithm("ChaCha20-Poly1305", "ae"),
		"hmac-sha1":                            algorithm("HMAC-SHA-1", "mac"),
		"hmac-md5":                             algorithm("HMAC-MD5", "mac"),
		"hmac-sha2-256":                        algorithm("HMAC-SHA-256", "mac"),
		"hmac-sha2-512":                        algorithm("HMAC-SHA-512", "mac"),
		"diffie-hellman-group-exchange-sha1":   ka("FFDH", ""),
		"diffie-hellman-group-exchange-sha256": ka("FFDH", ""),
	}
	for g, bits := range map[string]string{"1": "1024", "14": "2048", "15": "3072", "16": "4096", "17": "6144", "18": "8192"} {
		for _, h := range []string{"sha1", "sha256", "sha512"} {
			m["diffie-hellman-group"+g+"-"+h] = CryptoAsset{Type: "algorithm", Name: "FFDH-" + bits, Primitive: "key-agree", Params: bits}
		}
	}
	more := map[string]CryptoAsset{}
	for n, a := range m {
		switch {
		case strings.HasPrefix(n, "hmac-"):
			more[n+"-etm@openssh.com"] = a
		case a.Primitive == "signature" && !strings.Contains(n, "@"):
			more[n+"-cert-v01@openssh.com"] = a
		}
	}
	for n, a := range more {
		m[n] = a
	}
	return m
}()

// sshNameList reads a string that is an SSH algorithm name or a
// comma-separated list of them; a list with any other entry is not one.
// A sshd_config value's entries may carry "+" or "^" (added to the
// default set); one that starts with "-" or "!" takes algorithms away
// and names none in use.
func sshNameList(s string, config bool) []CryptoAsset {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 2000 {
		return nil
	}
	if config {
		if s[0] == '-' || s[0] == '!' {
			return nil
		}
		s = strings.TrimLeft(s, "+^")
	}
	var out []CryptoAsset
	seen := map[CryptoAsset]bool{}
	for _, part := range strings.Split(s, ",") {
		a, ok := sshNames[strings.TrimSpace(part)]
		if !ok {
			return nil
		}
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

// reJOSEName: a string that is a JOSE algorithm's registered name, of the
// forms no other vocabulary uses (RS256, ES256K, EdDSA, RSA-OAEP-256,
// ECDH-ES+A128KW, A256GCM, A128CBC-HS256, PBES2-HS256+A128KW).
var reJOSEName = regexp.MustCompile(`^(?:[HRPE]S(?:256|384|512)|ES256K|EdDSA|RSA1_5|RSA-OAEP(?:-(?:256|384|512))?|` +
	`ECDH-ES(?:\+A(?:128|192|256)KW)?|A(?:128|192|256)(?:GCM)?KW|A(?:128|192|256)GCM|A128CBC-HS256|A192CBC-HS384|A256CBC-HS512|` +
	`PBES2-HS(?:256\+A128|384\+A192|512\+A256)KW)$`)

// cbomLongLine: a line longer than this is a bundle's or a minifier's
// output (dist/index.js on one line), a copy of code read where it was
// written.
const cbomLongLine = 2000

var reInlineComment = regexp.MustCompile(`/\*.*?\*/`)

// reMapKeyCall: the text before a map entry's key, where the entry is a
// call. reCaseIdent: a case label that is one identifier.
var (
	reMapKeyCall = regexp.MustCompile(`(?:\b(?:entry|Map\.entry|Map\.of|ImmutableMap\.of|Pair\.of)|\.(?:put|putIfAbsent|set))\(\s*$`)
	// reJCATableValue: a row's value that is a JCA signature, MAC or
	// transformation name.
	reJCATableValue = regexp.MustCompile(`^,\s*"((?i:SHA[\w-]*with\w+|Hmac\w+|\w+/\w+/\w+))"\s*\)`)
	reCaseIdent     = regexp.MustCompile(`^\s*case\s+(?:\w+\.)*(\w+)\s*:\s*$`)
)

// jcaTableValue reads a JCA name by its form: a signature
// (SHA384withRSA), a transformation (RSA/ECB/PKCS1Padding) or a MAC
// (HmacSHA512).
func jcaTableValue(s string) (CryptoAsset, bool) {
	switch {
	case strings.Contains(strings.ToLower(s), "with"):
		return parseJCASignature(s)
	case strings.Contains(s, "/"):
		return parseJCATransformation(s)
	}
	return parseJCAAlgorithm(s)
}

// cbomAlgorithmNames reads a source file's strings for SSH and JOSE
// algorithm names.
func cbomAlgorithmNames(rel, ext string, data []byte) []cbomNamed {
	if !cbomSourceExts[ext] {
		return nil
	}
	var out []cbomNamed
	lines := strings.Split(string(data), "\n")
	prose := cbomProseLines(lines, ext)
	typed := ext == ".ts" || ext == ".tsx" || ext == ".mts" || ext == ".cts"
	for i, l := range lines {
		if prose[i] || len(l) > cbomLongLine || !strings.ContainsAny(l, "\"'`") {
			continue
		}
		if ext != ".py" && strings.Contains(l, "/*") {
			// A comment closed on the line: blanked, positions kept.
			l = reInlineComment.ReplaceAllStringFunc(l, func(c string) string { return strings.Repeat(" ", len(c)) })
		}
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "//") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*") ||
			strings.HasPrefix(t, "#") && ext != ".c" && ext != ".h" && ext != ".cpp" && ext != ".cc" {
			continue
		}
		// Discovery metadata lists supported algorithms without selecting one.
		if strings.Contains(l, "_alg_values_supported") || (i > 0 && strings.Contains(lines[i-1], "_alg_values_supported") && strings.HasPrefix(strings.TrimSpace(lines[i-1]), "@")) {
			continue
		}
		var ssh, jose []CryptoAsset
		seen := map[CryptoAsset]bool{}
		isCase := strings.HasPrefix(t, "case ")
		for _, at := range reStringLiteral.FindAllStringSubmatchIndex(l, -1) {
			m := []string{"", "", "", ""}
			for g := 1; g <= 3; g++ {
				if at[2*g] >= 0 {
					m[g] = l[at[2*g]:at[2*g+1]]
				}
			}
			lit := m[1] + m[2] + m[3]
			if lit == "" {
				continue
			}
			// A table's key ("aes128-ctr": {...}, "RS256" => ...) names
			// the row, and the row's value is what is used; a case label
			// is a check of the name.
			rest, before := strings.TrimSpace(l[at[1]:]), strings.TrimSpace(l[:at[0]])
			if !isCase && (strings.HasPrefix(rest, ":") || strings.HasPrefix(rest, "=>")) {
				continue
			}
			// The same key written as a call: entry("RS256", ...),
			// map.put("RS256", ...), Map.of("RS256", ...). Its value is read
			// where it is the JDK's name for the algorithm
			// (put("RS384", "SHA384withRSA")).
			if strings.HasPrefix(rest, ",") && reMapKeyCall.MatchString(before) {
				if m := reJCATableValue.FindStringSubmatch(rest); m != nil && reJOSEName.MatchString(lit) {
					if a, ok := jcaTableValue(m[1]); ok && !seen[a] {
						seen[a] = true
						jose = append(jose, a)
					}
				}
				continue
			}
			// A name method's answer (case RS256: return "RS256") says how
			// a value is printed.
			if i > 0 && strings.HasPrefix(t, "return ") && (rest == "" || rest == ";") {
				if m := reCaseIdent.FindStringSubmatch(lines[i-1]); m != nil && strings.EqualFold(m[1], lit) {
					continue
				}
			}
			// A member of a TypeScript union type ('ES256' | 'ES512') says
			// what a value may be, not what the code uses.
			if typed && (tsUnionBar(rest, true) || tsUnionBar(before, false)) {
				continue
			}
			if reJOSEName.MatchString(lit) {
				if a, ok := joseAlgorithm(lit); ok && !seen[a] {
					seen[a] = true
					jose = append(jose, a)
				}
				continue
			}
			if strings.Contains(lit, "-") {
				for _, a := range sshNameList(lit, false) {
					if !seen[a] {
						seen[a] = true
						ssh = append(ssh, a)
					}
				}
			}
		}
		// "ssh-rsa" is also the RSA key's type ("ssh-rsa AAAA...",
		// keyFormat = "ssh-rsa"), which every RSA signature uses. It says
		// SHA-1 only as a signature algorithm: on a line that lists
		// another one (rsa-sha2-256, rsa-sha2-512).
		if !strings.Contains(l, "rsa-sha2-") {
			for j, a := range ssh {
				if a.Name == "RSA-PKCS1-1.5-SHA-1" {
					ssh[j] = algorithm("RSA", "pke")
				}
			}
		}
		if len(ssh) > 0 {
			out = append(out, cbomNamed{File: rel, Line: i + 1, Key: "file:source#ssh-algorithm", assets: ssh})
		}
		if len(jose) > 0 {
			out = append(out, cbomNamed{File: rel, Line: i + 1, Key: "file:source#jose-algorithm", assets: jose})
		}
	}
	return out
}

// cbomProseLines marks a source file's lines that are text, not code: the
// lines of a Python triple-quoted string that starts a statement (a
// docstring) and the lines inside a C-style block comment. A command or a
// name written there documents something; it is not what the code runs.
func cbomProseLines(lines []string, ext string) []bool {
	out := make([]bool, len(lines))
	if ext == ".py" {
		open := ""
		for i, l := range lines {
			t := strings.TrimSpace(l)
			if open != "" {
				out[i] = true
				if strings.Contains(l, open) {
					open = ""
				}
				continue
			}
			for _, q := range []string{`"""`, `'''`} {
				at := strings.Index(t, q)
				if at < 0 {
					continue
				}
				// A string that is the whole statement: only a prefix
				// (r, b, f, u) before the quotes.
				if at <= 2 && strings.Trim(strings.ToLower(t[:at]), "rbfu") == "" {
					out[i] = true
				}
				if !strings.Contains(t[at+3:], q) {
					open = q
				}
				break
			}
		}
		return out
	}
	in := false
	for i, l := range lines {
		rest := l
		if in {
			out[i] = true
			end := strings.Index(rest, "*/")
			if end < 0 {
				continue
			}
			in, rest = false, rest[end+2:]
			out[i] = strings.TrimSpace(rest) == ""
		}
		for {
			start := strings.Index(rest, "/*")
			if start < 0 {
				break
			}
			end := strings.Index(rest[start+2:], "*/")
			if end < 0 {
				in = true
				if strings.TrimSpace(rest[:start]) == "" {
					out[i] = true
				}
				break
			}
			rest = rest[start+2+end+2:]
		}
	}
	return out
}

// tsUnionBar reports a single "|" next to a string: at the start of what
// follows it, or at the end of what precedes it ("||" is the or operator).
func tsUnionBar(s string, leading bool) bool {
	if leading {
		return strings.HasPrefix(s, "|") && !strings.HasPrefix(s, "||")
	}
	return strings.HasSuffix(s, "|") && !strings.HasSuffix(s, "||")
}
