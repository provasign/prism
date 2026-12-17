package core

import (
	"regexp"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// JavaScript and TypeScript cryptography libraries other than Node's
// crypto module: JWT and JOSE (jsonwebtoken, jose, fast-jwt), RSA
// (jsencrypt, node-rsa), elliptic curves (elliptic, @noble/curves), NaCl
// and libsodium (tweetnacl, libsodium-wrappers, sodium-native), hashes
// and password hashing (@noble/hashes, bcrypt, bcryptjs, argon2),
// crypto-js and node-forge.
// The compiler pass records no call into a dependency, so these are read
// by name, from the names a file imports from the module.

// jsLibModules: the modules read, and the name a default import or a
// require() of the whole module is called by when it is itself the
// constructor (new JSEncrypt()).
var jsLibModules = map[string]string{
	"jsonwebtoken": "", "jose": "", "jsencrypt": "JSEncrypt", "node-rsa": "NodeRSA",
	"elliptic": "", "tweetnacl": "", "node-forge": "",
	"fast-jwt": "", "libsodium-wrappers": "", "libsodium-wrappers-sumo": "", "sodium-native": "",
	"crypto-js": "", "bcrypt": "", "bcryptjs": "", "argon2": "",
	"@noble/curves": "", "@noble/hashes": "", "@noble/ed25519": "", "@noble/secp256k1": "",
	"otplib": "", "speakeasy": "", "argon2-browser": "",
}

// jsLibJOSE: the modules that are JWT or JOSE libraries (what the rest of
// one is, is said in those words).
var jsLibJOSE = map[string]bool{"jsonwebtoken": true, "jose": true, "fast-jwt": true}

// A path inside the package (jsencrypt/bin/jsencrypt.min, jose/jwt/sign) is
// the package.
const jsLibModulePattern = `jsonwebtoken|jose|jsencrypt|node-rsa|elliptic|tweetnacl|node-forge|fast-jwt|` +
	`libsodium-wrappers-sumo|libsodium-wrappers|sodium-native|crypto-js|bcryptjs|bcrypt|argon2-browser|argon2|` +
	`otplib|speakeasy|` +
	`@noble/curves|@noble/hashes|@noble/ed25519|@noble/secp256k1`

// cryptoJSFiles: crypto-js's files that export one function or object
// (import sha256 from 'crypto-js/sha256'), by the name the package's main
// export gives it.
var cryptoJSFiles = map[string]string{
	"md5": "MD5", "sha1": "SHA1", "sha224": "SHA224", "sha256": "SHA256", "sha384": "SHA384", "sha512": "SHA512",
	"sha3": "SHA3", "ripemd160": "RIPEMD160", "hmac-md5": "HmacMD5", "hmac-sha1": "HmacSHA1", "hmac-sha224": "HmacSHA224",
	"hmac-sha256": "HmacSHA256", "hmac-sha384": "HmacSHA384", "hmac-sha512": "HmacSHA512", "hmac-sha3": "HmacSHA3",
	"hmac-ripemd160": "HmacRIPEMD160", "pbkdf2": "PBKDF2", "aes": "AES", "tripledes": "TripleDES", "rc4": "RC4",
	"rabbit": "Rabbit", "evpkdf": "EvpKDF",
}

var (
	reJSLibImport    = regexp.MustCompile(`(?s)import\s+(?:type\s+)?([^;'"]*?)\s+from\s*['"](` + jsLibModulePattern + `)(/[^'"]*)?['"]`)
	reJSLibRequire   = regexp.MustCompile(`(?:const|let|var)\s+([^=;]+?)\s*=\s*require\(\s*['"](` + jsLibModulePattern + `)(/[^'"]*)?['"]\s*\)((?:\s*\.\s*[\p{L}_$][\p{L}\p{N}_$]*)*)`)
	reJSLibMode      = regexp.MustCompile(`(?:^|[{,\s])mode\s*:\s*(?:[\p{L}_$][\p{L}\p{N}_$]*\s*\.\s*)*mode\s*\.\s*([A-Za-z0-9]+)`)
	reJSLibArgonType = regexp.MustCompile(`(?:^|[{,\s])type\s*:\s*(?:[\p{L}_$][\p{L}\p{N}_$]*\s*\.\s*)*(Argon2id|Argon2i|Argon2d)\b`)
	reJSLibHasAlgo   = regexp.MustCompile(`\balgorithm\b`)
	reJSLibHashOpt   = regexp.MustCompile(`(?:^|[{,\s])algorithm\s*:\s*['"]([A-Za-z0-9-]+)['"]`)
	reJSLibType      = regexp.MustCompile(`(?:^|[{,\s])type\s*:\s*(?:[\p{L}_$][\p{L}\p{N}_$]*\s*\.\s*)*(argon2id|argon2i|argon2d)\b`)
	reJSLibAlg       = regexp.MustCompile(`(?:^|[{,\s])algs?\s*:\s*['"]([^'"]+)['"]`)
	reJSLibAlgo      = regexp.MustCompile(`(?:^|[{,\s])algorithms?\s*:\s*(\[?)\s*['"]([^'"]+)['"]\s*(,?)`)
	reJSLibEnc       = regexp.MustCompile(`(?:^|[{,\s])enc\s*:\s*['"]([^'"]+)['"]`)
	reJSLibBits      = regexp.MustCompile(`(?:^|[{,\s])(?:b|bits)\s*:\s*(\d+)`)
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
		if jsLibFile(m[1], m[2], m[3], member) {
			continue
		}
		jsLibBind(m[1], m[2], whole, member)
	}
	for _, m := range reJSLibRequire.FindAllStringSubmatch(code, -1) {
		lhs, mod, path := strings.TrimSpace(m[1]), m[2], strings.ReplaceAll(strings.ReplaceAll(m[4], " ", ""), "\t", "")
		if path != "" {
			if !strings.HasPrefix(lhs, "{") {
				member[lhs] = mod + "#" + strings.TrimPrefix(path, ".")
			}
			continue
		}
		if jsLibFile(lhs, mod, m[3], member) {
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

// jsLibFile binds a default import of one of a package's files that
// exports a single function (import sha256 from 'crypto-js/sha256') to
// that function, and reports whether it did.
func jsLibFile(clause, mod, file string, member map[string]string) bool {
	clause = strings.TrimSpace(clause)
	if mod != "crypto-js" || file == "" || !reJSIdent.MatchString(clause) {
		return false
	}
	name, ok := cryptoJSFiles[strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(file, "/"), ".js"))]
	if !ok {
		return false
	}
	member[clause] = mod + "#" + name
	return true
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
		case strings.HasPrefix(key, "npm:fast-jwt#"):
			if m := reJSLibAlgo.FindStringSubmatch(a); m != nil && (m[1] == "" || m[3] == "") {
				out[i] = m[2]
			}
		case strings.HasPrefix(key, "npm:crypto-js#"):
			if m := reJSLibMode.FindStringSubmatch(a); m != nil {
				out[i] = m[1]
			} else if i == 2 {
				out[i] = "CBC" // crypto-js's block ciphers run in CBC unless told otherwise
			}
		case strings.HasPrefix(key, "npm:argon2-browser#"):
			if m := reJSLibArgonType.FindStringSubmatch(a); m != nil {
				out[i] = strings.ToLower(m[1])
			}
		case strings.HasPrefix(key, "npm:speakeasy#") || strings.HasPrefix(key, "npm:otplib#"):
			if m := reJSLibHashOpt.FindStringSubmatch(a); m != nil {
				out[i] = m[1]
			} else if i == 0 && !reJSLibHasAlgo.MatchString(a) && !strings.Contains(a, "...") {
				out[i] = "sha1" // the default of both, where the options name no algorithm
			}
		case strings.HasPrefix(key, "npm:argon2#"):
			if m := reJSLibType.FindStringSubmatch(a); m != nil {
				out[i] = m[1]
			} else if i == 1 {
				out[i] = "argon2id" // node-argon2's default type
			}
		default:
			if m := reJSLibBits.FindStringSubmatch(a); m != nil {
				out[i] = m[1]
			}
		}
	}
	// hmac(sha256, key, msg), pbkdf2(sha512, ...): @noble/hashes takes the
	// hash as a name the file imported.
	if strings.HasPrefix(key, "npm:@noble/hashes#") && out[0] == "" && reJSIdent.MatchString(raw[0]) {
		out[0] = raw[0]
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
		if jsLibJOSE[mod] {
			none("npm:"+mod+"#", whyJOSE)
		} else {
			none("npm:"+mod+"#", whyCryptoLib)
		}
	}
	jsMoreLibsCatalog(named, byArg, op, none)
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

const whyCryptoLib = "part of a cryptography library that names no algorithm (encodings, constants, helpers)"

func init() {
	// crypto-js's block ciphers run in CBC when no options are passed;
	// node-argon2 hashes with Argon2id.
	for _, c := range []string{"AES", "TripleDES", "DES"} {
		cryptoArgDefault["npm:crypto-js#"+c+".encrypt"] = "CBC"
		cryptoArgDefault["npm:crypto-js#"+c+".decrypt"] = "CBC"
	}
	cryptoArgDefault["npm:argon2#hash"] = "argon2id"
}

// sodiumFamilies: libsodium's function families, each a name prefix
// (crypto_box_keypair, crypto_box_easy and crypto_box_seal are crypto_box),
// with the construction libsodium documents for it.
var sodiumFamilies = []struct {
	prefix string
	asset  CryptoAsset
	fn     string
}{
	{"crypto_box", algorithm("NaCl-box-x25519-XSalsa20-Poly1305", "pke"), ""},
	{"crypto_box_curve25519xchacha20poly1305", algorithm("NaCl-box-x25519-XChaCha20-Poly1305", "pke"), ""},
	{"crypto_kx", algorithm("x25519", "key-agree"), "keygen"},
	{"crypto_scalarmult", algorithm("x25519", "key-agree"), ""},
	{"crypto_scalarmult_ed25519", algorithm("Ed25519", "signature"), ""},
	{"crypto_sign", algorithm("Ed25519", "signature"), ""},
	{"crypto_secretbox", algorithm("XSalsa20-Poly1305", "ae"), ""},
	{"crypto_secretstream_xchacha20poly1305", algorithm("XChaCha20-Poly1305", "ae"), ""},
	{"crypto_aead_xchacha20poly1305", algorithm("XChaCha20-Poly1305", "ae"), ""},
	{"crypto_aead_chacha20poly1305", algorithm("ChaCha20-Poly1305", "ae"), ""},
	{"crypto_aead_aes256gcm", CryptoAsset{Type: "algorithm", Name: "AES-256-GCM", Primitive: "ae", Mode: "gcm", Params: "256"}, ""},
	{"crypto_aead_aegis128l", algorithm("AEGIS-128L", "ae"), ""},
	{"crypto_aead_aegis256", algorithm("AEGIS-256", "ae"), ""},
	{"crypto_generichash", algorithm("BLAKE2b", "hash"), "digest"},
	{"crypto_hash", algorithm("SHA-512", "hash"), "digest"},
	{"crypto_hash_sha256", algorithm("SHA-256", "hash"), "digest"},
	{"crypto_hash_sha512", algorithm("SHA-512", "hash"), "digest"},
	{"crypto_auth", algorithm("HMAC-SHA-512-256", "mac"), "tag"},
	{"crypto_auth_hmacsha256", algorithm("HMAC-SHA-256", "mac"), "tag"},
	{"crypto_auth_hmacsha512", algorithm("HMAC-SHA-512", "mac"), "tag"},
	{"crypto_auth_hmacsha512256", algorithm("HMAC-SHA-512-256", "mac"), "tag"},
	{"crypto_onetimeauth", algorithm("Poly1305", "mac"), "tag"},
	{"crypto_shorthash", algorithm("SipHash-2-4", "mac"), "tag"},
	{"crypto_pwhash", algorithm("Argon2id", "kdf"), "keyderive"},
	{"crypto_pwhash_scryptsalsa208sha256", algorithm("scrypt", "kdf"), "keyderive"},
	{"crypto_kdf", algorithm("BLAKE2b", "kdf"), "keyderive"},
	{"crypto_kdf_hkdf_sha256", algorithm("HKDF-SHA-256", "kdf"), "keyderive"},
	{"crypto_kdf_hkdf_sha512", algorithm("HKDF-SHA-512", "kdf"), "keyderive"},
	{"crypto_stream", algorithm("XSalsa20", "stream-cipher"), ""},
	{"crypto_stream_chacha20", algorithm("ChaCha20", "stream-cipher"), ""},
	{"crypto_stream_xchacha20", algorithm("XChaCha20", "stream-cipher"), ""},
	{"crypto_stream_salsa20", algorithm("Salsa20", "stream-cipher"), ""},
	{"randombytes", systemRandom, "generate"},
}

// jsMoreLibsCatalog: libsodium, crypto-js, bcrypt, argon2, fast-jwt and
// the noble packages.
func jsMoreLibsCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	jws := unresolved("signature")
	// fast-jwt: createSigner({ algorithm, key }), createVerifier({
	// algorithms, key }).
	byArg("npm:fast-jwt#createSigner", 0, joseAlgorithm, jws, "sign")
	byArg("npm:fast-jwt#createVerifier", 0, joseAlgorithmList, jws, "verify")

	// libsodium: the family a function's name starts with says what it
	// does. A family is matched as a name or a name followed by "_"
	// (crypto_box, crypto_box_easy), so crypto_boxed is not one.
	for _, mod := range []string{"libsodium-wrappers", "libsodium-wrappers-sumo", "sodium-native"} {
		p := "npm:" + mod + "#"
		for _, f := range sodiumFamilies {
			named(p+f.prefix, f.asset, f.fn)
			named(p+f.prefix+"_*", f.asset, f.fn)
		}
		// to_hex, from_base64, memcmp, sodium_malloc and the like are the
		// module's rule (whyCryptoLib).
	}

	// crypto-js: CryptoJS.SHA256(m), CryptoJS.HmacSHA256(m, k),
	// CryptoJS.AES.encrypt(m, key, { mode }), CryptoJS.PBKDF2(p, s, opts).
	cj := "npm:crypto-js#"
	for n, h := range map[string]string{"MD5": "MD5", "SHA1": "SHA-1", "SHA224": "SHA-224", "SHA256": "SHA-256",
		"SHA384": "SHA-384", "SHA512": "SHA-512", "SHA3": "SHA-3", "RIPEMD160": "RIPEMD-160"} {
		named(cj+n, algorithm(h, "hash"), "digest")
		named(cj+"Hmac"+n, algorithm("HMAC-"+h, "mac"), "tag")
		named(cj+"algo."+n+".create", algorithm(h, "hash"), "digest")
	}
	named(cj+"PBKDF2", algorithm("PBKDF2", "kdf"), "keyderive")
	named(cj+"EvpKDF", algorithm("EVP_BytesToKey-MD5", "kdf"), "keyderive")
	for n, a := range map[string]CryptoAsset{"AES": algorithm("AES", "block-cipher"),
		"TripleDES": algorithm("3DES", "block-cipher"), "DES": algorithm("DES", "block-cipher")} {
		for f, fn := range map[string]string{"encrypt": "encrypt", "decrypt": "decrypt"} {
			byArg(cj+n+"."+f, 2, cryptoJSMode(a), a, fn)
		}
	}
	for n, a := range map[string]CryptoAsset{"RC4": algorithm("RC4", "stream-cipher"), "RC4Drop": algorithm("RC4", "stream-cipher"),
		"Rabbit": algorithm("Rabbit", "stream-cipher"), "RabbitLegacy": algorithm("Rabbit", "stream-cipher")} {
		named(cj+n+".encrypt", a, "encrypt")
		named(cj+n+".decrypt", a, "decrypt")
	}
	named(cj+"lib.WordArray.random", systemRandom, "generate")

	// bcrypt and bcryptjs; node-argon2.
	bc := algorithm("bcrypt", "kdf")
	for _, mod := range []string{"bcrypt", "bcryptjs"} {
		for _, f := range []string{"hash", "hashSync", "compare", "compareSync", "genSalt", "genSaltSync"} {
			named("npm:"+mod+"#"+f, bc, "keyderive")
		}
	}
	byArg("npm:argon2#hash", 1, jsArgon2Type, algorithm("Argon2", "kdf"), "keyderive")
	named("npm:argon2#verify", algorithm("Argon2", "kdf"), "keyderive")

	// @noble/curves: the export is the curve (ed25519.sign, x25519.
	// getSharedSecret, secp256k1.sign, p256.verify).
	nc := "npm:@noble/curves#"
	for n, a := range map[string]CryptoAsset{
		"ed25519": algorithm("Ed25519", "signature"), "ed25519ph": algorithm("Ed25519ph", "signature"),
		"ed25519ctx": algorithm("Ed25519", "signature"), "ed448": algorithm("Ed448", "signature"),
		"ed448ph": algorithm("Ed448ph", "signature"),
		"x25519":  algorithm("x25519", "key-agree"), "x448": algorithm("x448", "key-agree"),
		"secp256k1": {Type: "algorithm", Name: "ECDSA-secp256k1", Primitive: "signature", Curve: "secp256k1"},
		"schnorr":   {Type: "algorithm", Name: "ECDSA-secp256k1", Primitive: "signature", Curve: "secp256k1"},
		"p256":      {Type: "algorithm", Name: "ECDSA-P-256", Primitive: "signature", Curve: "P-256"},
		"secp256r1": {Type: "algorithm", Name: "ECDSA-P-256", Primitive: "signature", Curve: "P-256"},
		"p384":      {Type: "algorithm", Name: "ECDSA-P-384", Primitive: "signature", Curve: "P-384"},
		"secp384r1": {Type: "algorithm", Name: "ECDSA-P-384", Primitive: "signature", Curve: "P-384"},
		"p521":      {Type: "algorithm", Name: "ECDSA-P-521", Primitive: "signature", Curve: "P-521"},
		"secp521r1": {Type: "algorithm", Name: "ECDSA-P-521", Primitive: "signature", Curve: "P-521"},
	} {
		named(nc+n, a, "")
	}
	// @noble/ed25519 and @noble/secp256k1: the module is the curve.
	for _, f := range []string{"sign", "signAsync", "verify", "verifyAsync", "getPublicKey", "getPublicKeyAsync", "keygen", "keygenAsync"} {
		named("npm:@noble/ed25519#"+f, algorithm("Ed25519", "signature"), "")
		named("npm:@noble/secp256k1#"+f, CryptoAsset{Type: "algorithm", Name: "ECDSA-secp256k1", Primitive: "signature", Curve: "secp256k1"}, "")
	}
	named("npm:@noble/secp256k1#getSharedSecret", CryptoAsset{Type: "algorithm", Name: "ECDH-secp256k1", Primitive: "key-agree", Curve: "secp256k1"}, "")
	// @noble/hashes: the export is the function.
	nh := "npm:@noble/hashes#"
	for n, h := range nobleHashes {
		named(nh+n, algorithm(h, "hash"), "digest")
	}
	nobleHash := func(prefix, primitive string) func(string) (CryptoAsset, bool) {
		return func(s string) (CryptoAsset, bool) {
			if h, ok := nobleHashes[strings.TrimSpace(s)]; ok {
				return algorithm(prefix+"-"+h, primitive), true
			}
			return CryptoAsset{}, false
		}
	}
	byArg(nh+"hmac", 0, nobleHash("HMAC", "mac"), algorithm("HMAC", "mac"), "tag")
	for _, f := range []string{"pbkdf2", "pbkdf2Async"} {
		byArg(nh+f, 0, nobleHash("PBKDF2", "kdf"), algorithm("PBKDF2", "kdf"), "keyderive")
	}
	byArg(nh+"hkdf", 0, nobleHash("HKDF", "kdf"), algorithm("HKDF", "kdf"), "keyderive")
	for _, f := range []string{"scrypt", "scryptAsync"} {
		named(nh+f, algorithm("scrypt", "kdf"), "keyderive")
	}
	for n, a := range map[string]string{"argon2id": "Argon2id", "argon2i": "Argon2i", "argon2d": "Argon2d"} {
		named(nh+n, algorithm(a, "kdf"), "keyderive")
		named(nh+n+"Async", algorithm(a, "kdf"), "keyderive")
	}
	named(nh+"randomBytes", systemRandom, "generate")
}

// nobleHashes: @noble/hashes' hash functions, by export.
var nobleHashes = map[string]string{"sha1": "SHA-1", "sha224": "SHA-224", "sha256": "SHA-256", "sha384": "SHA-384",
	"sha512": "SHA-512", "sha512_256": "SHA-512/256", "sha3_224": "SHA3-224", "sha3_256": "SHA3-256", "sha3_384": "SHA3-384",
	"sha3_512": "SHA3-512", "keccak_256": "Keccak-256", "keccak_512": "Keccak-512", "blake2b": "BLAKE2b", "blake2s": "BLAKE2s",
	"blake3": "BLAKE3", "ripemd160": "RIPEMD-160", "md5": "MD5"}

// cryptoJSMode reads a crypto-js mode of operation (CBC, ECB, CTR) onto
// the block cipher a.
func cryptoJSMode(a CryptoAsset) func(string) (CryptoAsset, bool) {
	return func(s string) (CryptoAsset, bool) {
		m := strings.ToLower(strings.TrimSpace(s))
		switch m {
		case "cbc", "ecb", "ctr", "cfb", "ofb":
			r := a
			r.Mode = m
			r.Name += "-" + strings.ToUpper(m)
			return r, true
		case "ctrgladman":
			r := a
			r.Mode = "ctr"
			r.Name += "-CTR"
			return r, true
		}
		return CryptoAsset{}, false
	}
}

// jsArgon2Type reads node-argon2's type option (argon2id, argon2i, argon2d).
func jsArgon2Type(s string) (CryptoAsset, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "argon2id":
		return algorithm("Argon2id", "kdf"), true
	case "argon2i":
		return algorithm("Argon2i", "kdf"), true
	case "argon2d":
		return algorithm("Argon2d", "kdf"), true
	}
	return CryptoAsset{}, false
}
