package core

import (
	"regexp"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// JavaScript and TypeScript cryptography libraries other than Node's
// crypto module: JWT and JOSE (jsonwebtoken, jose), RSA (jsencrypt,
// node-rsa), elliptic curves (elliptic), NaCl (tweetnacl) and node-forge.
// The compiler pass records no call into a dependency, so these are read
// by name, from the names a file imports from the module.

// jsLibModules: the modules read, and the name a default import or a
// require() of the whole module is called by when it is itself the
// constructor (new JSEncrypt()).
var jsLibModules = map[string]string{
	"jsonwebtoken": "", "jose": "", "jsencrypt": "JSEncrypt", "node-rsa": "NodeRSA",
	"elliptic": "", "tweetnacl": "", "node-forge": "",
}

// A path inside the package (jsencrypt/bin/jsencrypt.min, jose/jwt/sign) is
// the package.
const jsLibModulePattern = `jsonwebtoken|jose|jsencrypt|node-rsa|elliptic|tweetnacl|node-forge`

var (
	reJSLibImport  = regexp.MustCompile(`(?s)import\s+(?:type\s+)?([^;'"]*?)\s+from\s*['"](` + jsLibModulePattern + `)(?:/[^'"]*)?['"]`)
	reJSLibRequire = regexp.MustCompile(`(?:const|let|var)\s+([^=;]+?)\s*=\s*require\(\s*['"](` + jsLibModulePattern + `)(?:/[^'"]*)?['"]\s*\)((?:\s*\.\s*[\p{L}_$][\p{L}\p{N}_$]*)*)`)
	reJSLibAlg     = regexp.MustCompile(`(?:^|[{,\s])algs?\s*:\s*['"]([^'"]+)['"]`)
	reJSLibAlgo    = regexp.MustCompile(`(?:^|[{,\s])algorithms?\s*:\s*(\[?)\s*['"]([^'"]+)['"]\s*(,?)`)
	reJSLibEnc     = regexp.MustCompile(`(?:^|[{,\s])enc\s*:\s*['"]([^'"]+)['"]`)
	reJSLibBits    = regexp.MustCompile(`(?:^|[{,\s])(?:b|bits)\s*:\s*(\d+)`)
)

// jsLibInstanceMethods: methods on an object a library constructor made.
var jsLibInstanceMethods = map[string]map[string]bool{
	"jsencrypt": {"setPublicKey": true, "setPrivateKey": true, "setKey": true, "encrypt": true, "decrypt": true,
		"sign": true, "verify": true, "getKey": true},
	"node-rsa": {"importKey": true, "exportKey": true, "generateKeyPair": true, "encrypt": true, "decrypt": true,
		"encryptPrivate": true, "decryptPublic": true, "sign": true, "verify": true},
}

// cbomJSLibRefs reads one file's calls into the libraries (code has its
// comments blanked; lines are code's lines with string contents masked).
func cbomJSLibRefs(code string, lines []string, offsets []int, rel string) []grove.ExternalRef {
	whole := map[string]string{}  // a local bound to the whole module (or a member path of it)
	member := map[string]string{} // a local bound to one export: module#export
	for _, m := range reJSLibImport.FindAllStringSubmatch(code, -1) {
		jsLibBind(m[1], m[2], whole, member)
	}
	for _, m := range reJSLibRequire.FindAllStringSubmatch(code, -1) {
		lhs, mod, path := strings.TrimSpace(m[1]), m[2], strings.ReplaceAll(strings.ReplaceAll(m[3], " ", ""), "\t", "")
		if path != "" {
			if !strings.HasPrefix(lhs, "{") {
				member[lhs] = mod + "#" + strings.TrimPrefix(path, ".")
			}
			continue
		}
		jsLibBind(lhs, mod, whole, member)
	}
	if len(whole) == 0 && len(member) == 0 {
		return nil
	}
	raw := strings.Split(code, "\n")
	var out []grove.ExternalRef
	add := func(key string, line, col, open int) {
		var args []string
		if open >= 0 {
			raw := jsRawArgs(code, open)
			for i, a := range raw {
				// jwtVerify(t, key, options): an object a const above
				// in the file holds.
				if obj := jsConstObject(code, a, open); obj != "" {
					raw[i] = obj
				}
			}
			args = jsLibArgs(key, raw)
		}
		out = append(out, grove.ExternalRef{Key: key, File: rel, Line: line + 1, Col: col + 1, Args: args, From: jsEnclosing(lines, line)})
	}
	instance := map[string]string{} // a variable a constructor made: its module
	reNew := regexp.MustCompile(`([\p{L}_$][\p{L}\p{N}_$]*)\s*=\s*new\s+([\p{L}_$][\p{L}\p{N}_$]*(?:\s*\.\s*[\p{L}_$][\p{L}\p{N}_$]*)*)\s*\(`)
	for _, l := range lines {
		for _, m := range reNew.FindAllStringSubmatch(l, -1) {
			if key := jsLibKey(strings.ReplaceAll(m[2], " ", ""), whole, member); key != "" {
				mod, _, _ := strings.Cut(strings.TrimPrefix(key, "npm:"), "#")
				instance[m[1]] = mod
			}
		}
	}
	reCall := regexp.MustCompile(`([\p{L}_$][\p{L}\p{N}_$]*(?:\s*\.\s*[\p{L}_$][\p{L}\p{N}_$]*)*)\s*\(`)
	usesJose := false
	for _, mod := range whole {
		usesJose = usesJose || mod == "jose"
	}
	for _, key := range member {
		usesJose = usesJose || strings.HasPrefix(key, "jose#")
	}
	for i, l := range lines {
		for _, m := range reCall.FindAllStringSubmatchIndex(l, -1) {
			if m[0] > 0 && (identRune(rune(l[m[0]-1])) || l[m[0]-1] == '.') {
				continue // the path goes on before: its own match
			}
			path := strings.Join(strings.Fields(l[m[2]:m[3]]), "")
			open := offsets[i] + m[1] - 1
			if key := jsLibKey(path, whole, member); key != "" {
				if jsShadowed(raw, i, strings.Split(path, ".")[0]) {
					continue
				}
				add(key, i, m[2], open)
				continue
			}
			parts := strings.Split(path, ".")
			if len(parts) == 2 {
				if mod := instance[parts[0]]; mod != "" && jsLibInstanceMethods[mod][parts[1]] {
					add("npm:"+mod+"#"+jsLibModules[mod]+"."+parts[1], i, m[2]+len(l[m[2]:m[3]])-len(parts[1]), -1)
				}
			}
		}
		// new SignJWT(p).setProtectedHeader({ alg: 'ES256' }): a jose
		// builder's header names its algorithm.
		if usesJose {
			for _, m := range regexp.MustCompile(`\.\s*(setProtectedHeader)\s*\(`).FindAllStringSubmatchIndex(l, -1) {
				add("npm:jose#setProtectedHeader", i, m[2], offsets[i]+m[1]-1)
			}
		}
	}
	return out
}

// jsLibBind records the locals an import or require clause binds.
func jsLibBind(clause, mod string, whole, member map[string]string) {
	clause = strings.TrimSpace(clause)
	named := ""
	if a, b, ok := strings.Cut(clause, "{"); ok {
		named = strings.TrimSuffix(strings.TrimSpace(b), "}")
		named, _, _ = strings.Cut(named, "}")
		clause = strings.TrimSuffix(strings.TrimSpace(a), ",")
	}
	clause = strings.TrimSpace(clause)
	if l, ok := strings.CutPrefix(clause, "* as "); ok {
		whole[strings.TrimSpace(l)] = mod
	} else if clause != "" {
		whole[clause] = mod
	}
	for _, part := range strings.Split(named, ",") {
		part = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(part), "type "))
		if part == "" {
			continue
		}
		name, local, ok := strings.Cut(part, " as ")
		if !ok {
			name, local, ok = strings.Cut(part, ":")
		}
		if !ok {
			local = name
		}
		member[strings.TrimSpace(local)] = mod + "#" + strings.TrimSpace(name)
	}
}

// jsLibKey is the key a called path names (jwt.sign, nacl.sign.detached,
// a named import, new JSEncrypt), or "".
func jsLibKey(path string, whole, member map[string]string) string {
	head, rest, _ := strings.Cut(path, ".")
	if key, ok := member[head]; ok {
		if rest != "" {
			return "npm:" + key + "." + rest
		}
		return "npm:" + key
	}
	if mod, ok := whole[head]; ok {
		if rest != "" {
			return "npm:" + mod + "#" + rest
		}
		if d := jsLibModules[mod]; d != "" {
			return "npm:" + mod + "#" + d
		}
	}
	return ""
}

// jsConstObject is the object literal `const name = { ... }` assigns,
// the last such declaration before offset before, or "" when name is not
// a plain identifier or no such declaration is found.
func jsConstObject(code, name string, before int) string {
	if !reJSIdent.MatchString(name) {
		return ""
	}
	re := regexp.MustCompile(`\b(?:const|let|var)\s+` + regexp.QuoteMeta(name) + `\s*(?::[^=]+)?=\s*\{`)
	locs := re.FindAllStringIndex(code[:before], -1)
	if len(locs) == 0 {
		return ""
	}
	start := locs[len(locs)-1][1] - 1 // the brace
	depth := 0
	var quote byte
	for i := start; i < len(code) && i < start+4000; i++ {
		c := code[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return code[start : i+1]
			}
		}
	}
	return ""
}

var reJSIdent = regexp.MustCompile(`^[\p{L}_$][\p{L}\p{N}_$]*$`)

// jsRawArgs is a call's arguments as written (open is the offset of its
// opening parenthesis in code).
func jsRawArgs(code string, open int) []string {
	var args []string
	depth, start := 0, open+1
	var quote byte
	for i := open + 1; i < len(code) && i < open+4000; i++ {
		c := code[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			if depth == 0 {
				if s := strings.TrimSpace(code[start:i]); s != "" {
					args = append(args, s)
				}
				return args
			}
			depth--
		case c == ',' && depth == 0:
			args = append(args, strings.TrimSpace(code[start:i]))
			start = i + 1
		}
	}
	return nil
}

// joseVerify: jose's verifiers, whose third argument's algorithms option
// names what they accept.
var joseVerify = map[string]bool{"jwtVerify": true, "compactVerify": true, "flattenedVerify": true, "generalVerify": true}

// jsLibArgs turns a call's written arguments into the values its rule
// reads: a string literal's value, the algorithm an options object names.
func jsLibArgs(key string, raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, len(raw))
	for i, a := range raw {
		out[i] = jsArgValue(a)
		if !strings.HasPrefix(a, "{") {
			continue
		}
		switch {
		case key == "npm:jose#setProtectedHeader":
			if m := reJSLibAlg.FindStringSubmatch(a); m != nil {
				out[i] = m[1]
				if m[1] == "dir" {
					if e := reJSLibEnc.FindStringSubmatch(a); e != nil {
						out[i] = e[1]
					}
				}
			}
		case strings.HasPrefix(key, "npm:jsonwebtoken#") || joseVerify[strings.TrimPrefix(key, "npm:jose#")]:
			if i != 2 {
				continue
			}
			if m := reJSLibAlgo.FindStringSubmatch(a); m != nil && (m[1] == "" || m[3] == "") {
				out[i] = m[2] // one algorithm, not a list of several
			} else if m == nil && key == "npm:jsonwebtoken#sign" && !strings.Contains(a, "...") {
				out[i] = "HS256" // jsonwebtoken signs with HS256 unless told otherwise
			}
		default:
			if m := reJSLibBits.FindStringSubmatch(a); m != nil {
				out[i] = m[1]
			}
		}
	}
	return out
}

// jsCurve reads an elliptic curve name as the elliptic package writes it
// (p256, secp256k1, curve25519, ed25519).
func jsCurve(s string) (CryptoAsset, bool) {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(s), "\"'`")) {
	case "p192":
		return CryptoAsset{Type: "algorithm", Name: "ECDSA-P-192", Primitive: "signature", Curve: "P-192"}, true
	case "p224":
		return CryptoAsset{Type: "algorithm", Name: "ECDSA-P-224", Primitive: "signature", Curve: "P-224"}, true
	case "p256":
		return CryptoAsset{Type: "algorithm", Name: "ECDSA-P-256", Primitive: "signature", Curve: "P-256"}, true
	case "p384":
		return CryptoAsset{Type: "algorithm", Name: "ECDSA-P-384", Primitive: "signature", Curve: "P-384"}, true
	case "p521":
		return CryptoAsset{Type: "algorithm", Name: "ECDSA-P-521", Primitive: "signature", Curve: "P-521"}, true
	case "secp256k1":
		return CryptoAsset{Type: "algorithm", Name: "ECDSA-secp256k1", Primitive: "signature", Curve: "secp256k1"}, true
	case "curve25519":
		return CryptoAsset{Type: "algorithm", Name: "x25519", Primitive: "key-agree", Curve: "Curve25519"}, true
	case "ed25519":
		return algorithm("Ed25519", "signature"), true
	}
	return CryptoAsset{}, false
}

// jsLibCatalog: the rules for the keys cbomJSLibRefs makes.
func jsLibCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	jws := unresolved("signature")
	for mod := range jsLibModules {
		none("npm:"+mod+"#", whyJOSE)
	}
	// jsonwebtoken: sign(payload, key, { algorithm }), verify(token, key,
	// { algorithms }).
	byArg("npm:jsonwebtoken#sign", 2, joseAlgorithm, jws, "sign")
	byArg("npm:jsonwebtoken#verify", 2, joseAlgorithmList, jws, "verify")
	// jose: key imports and generators take the algorithm; a builder's
	// protected header names it.
	for _, f := range []string{"importPKCS8", "importSPKI", "importX509", "importJWK"} {
		byArg("npm:jose#"+f, 1, joseAlgorithm, jws, "")
	}
	byArg("npm:jose#generateKeyPair", 0, joseAlgorithm, jws, "keygen")
	byArg("npm:jose#generateSecret", 0, joseAlgorithm, unresolved("mac"), "keygen")
	byArg("npm:jose#setProtectedHeader", 0, joseAlgorithm, jws, "sign")
	// jwtVerify(jwt, key, { algorithms }) and the JWS verifiers, read as
	// jsonwebtoken's verify is.
	for f := range joseVerify {
		byArg("npm:jose#"+f, 2, joseAlgorithmList, jws, "verify")
	}
	// jsencrypt: RSA with PKCS #1 v1.5 padding.
	rsa15 := CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "pke", Padding: "pkcs1v15"}
	named("npm:jsencrypt#JSEncrypt", rsa15, "encrypt")
	op("npm:jsencrypt#JSEncrypt.", whyMethod)
	// node-rsa: new NodeRSA({ b: 2048 }).
	byArg("npm:node-rsa#NodeRSA", 0, withParams(algorithm("RSA", "pke")), algorithm("RSA", "pke"), "keygen")
	op("npm:node-rsa#NodeRSA.", whyMethod)
	// elliptic: new EC('p256'), new eddsa('ed25519').
	byArg("npm:elliptic#ec", 0, jsCurve, algorithm("ECDSA", "signature"), "")
	byArg("npm:elliptic#eddsa", 0, jsCurve, algorithm("EdDSA", "signature"), "")
	// tweetnacl.
	for f, a := range map[string]CryptoAsset{
		"sign": algorithm("Ed25519", "signature"), "sign.detached": algorithm("Ed25519", "signature"),
		"sign.detached.verify": algorithm("Ed25519", "signature"), "sign.open": algorithm("Ed25519", "signature"),
		"sign.keyPair": algorithm("Ed25519", "signature"), "sign.keyPair.fromSeed": algorithm("Ed25519", "signature"),
		"sign.keyPair.fromSecretKey": algorithm("Ed25519", "signature"),
		"box":                        algorithm("x25519", "key-agree"), "box.open": algorithm("x25519", "key-agree"),
		"box.keyPair": algorithm("x25519", "key-agree"), "box.before": algorithm("x25519", "key-agree"),
		"box.keyPair.fromSecretKey": algorithm("x25519", "key-agree"), "scalarMult": algorithm("x25519", "key-agree"),
		"scalarMult.base": algorithm("x25519", "key-agree"),
		"secretbox":       algorithm("XSalsa20-Poly1305", "ae"), "secretbox.open": algorithm("XSalsa20-Poly1305", "ae"),
		"hash": algorithm("SHA-512", "hash"), "randomBytes": systemRandom,
	} {
		named("npm:tweetnacl#"+f, a, "")
	}
	// node-forge.
	byArg("npm:node-forge#pki.rsa.generateKeyPair", 0, withParams(algorithm("RSA", "pke")), algorithm("RSA", "pke"), "keygen")
	named("npm:node-forge#pki.createCertificate", x509Certificate, "")
	named("npm:node-forge#pki.certificateFromPem", x509Certificate, "")
	for h, n := range map[string]string{"md5": "MD5", "sha1": "SHA-1", "sha256": "SHA-256", "sha384": "SHA-384", "sha512": "SHA-512"} {
		named("npm:node-forge#md."+h+".create", algorithm(n, "hash"), "digest")
	}
	byArg("npm:node-forge#cipher.createCipher", 0, parseForgeCipher, unresolved("block-cipher"), "encrypt")
	byArg("npm:node-forge#cipher.createDecipher", 0, parseForgeCipher, unresolved("block-cipher"), "decrypt")
}

// parseForgeCipher reads node-forge's cipher names (AES-CBC, 3DES-ECB).
func parseForgeCipher(s string) (CryptoAsset, bool) {
	s = strings.ToUpper(strings.Trim(strings.TrimSpace(s), "\"'`"))
	alg, mode, ok := strings.Cut(s, "-")
	if !ok {
		return CryptoAsset{}, false
	}
	m := strings.ToLower(mode)
	switch alg {
	case "AES":
		p := "block-cipher"
		if m == "gcm" {
			p = "ae"
		}
		return CryptoAsset{Type: "algorithm", Name: "AES-" + mode, Primitive: p, Mode: m}, true
	case "3DES":
		return CryptoAsset{Type: "algorithm", Name: "3DES-" + mode, Primitive: "block-cipher", Mode: m}, true
	case "DES":
		return CryptoAsset{Type: "algorithm", Name: "DES-" + mode, Primitive: "block-cipher", Mode: m}, true
	}
	return CryptoAsset{}, false
}
