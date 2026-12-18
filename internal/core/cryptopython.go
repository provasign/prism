package core

import (
	"regexp"
	"strconv"
	"strings"
)

// Python's cryptography: the standard library (hashlib, hmac, secrets,
// ssl, os.urandom) and the distributions that implement primitives
// (cryptography, PyCryptodome, PyNaCl, pyOpenSSL, bcrypt, argon2-cffi,
// scrypt, ecdsa, rsa) or a protocol on them (paramiko, cryptomorelibs.go).
//
// A Python key is written as the file imported the name: the module and
// the name under it ("py:cryptography.hazmat.primitives#hashes.SHA256",
// "py:cryptography.hazmat.primitives.hashes#SHA256"). Rules are written
// against the dotted path both spell ("py:cryptography.hazmat.primitives.hashes.SHA256").

// pyCryptoModules: the top-level modules the CBOM reads.
var pyCryptoModules = map[string]bool{"hashlib": true, "hmac": true, "ssl": true, "secrets": true,
	"cryptography": true, "Crypto": true, "Cryptodome": true, "nacl": true, "OpenSSL": true, "bcrypt": true,
	"argon2": true, "scrypt": true, "ecdsa": true, "rsa": true, "paramiko": true,
	"passlib": true, "itsdangerous": true, "pyotp": true}

// pyCryptoScope reports a Python key the CBOM reads, as the index writes it
// ("py:os#urandom") or as a rule does ("py:os.urandom").
func pyCryptoScope(key string) bool {
	rest, ok := strings.CutPrefix(key, "py:")
	if !ok {
		return false
	}
	path := strings.Replace(rest, "#", ".", 1)
	top, _, _ := strings.Cut(path, ".")
	if pyCryptoModules[top] {
		return true
	}
	return capPrefixMatch(path, "os.urandom") || capPrefixMatch(path, "random.SystemRandom")
}

// cryptoRuleKey is the key a rule is matched against: a Python key's
// dotted path, any other key as it is.
func cryptoRuleKey(key string) string {
	if strings.HasPrefix(key, "py:") {
		return strings.Replace(key, "#", ".", 1)
	}
	return key
}

// cryptoParams: the parameter names of the Python calls whose keyword
// arguments a rule reads, in positional order. An argument passed by
// keyword is read at its parameter's position.
var cryptoParams = map[string][]string{
	"py:jwt.encode":          {"payload", "key", "algorithm", "headers"},
	"py:jwt.decode":          {"jwt", "key", "algorithms", "options"},
	"py:jose.jwt.encode":     {"claims", "key", "algorithm", "headers"},
	"py:jose.jwt.decode":     {"token", "key", "algorithms", "options"},
	"py:jose.jws.sign":       {"payload", "key", "headers", "algorithm"},
	"py:jose.jws.verify":     {"token", "key", "algorithms"},
	"py:hashlib.new":         {"name", "data"},
	"py:hashlib.pbkdf2_hmac": {"hash_name", "password", "salt", "iterations", "dklen"},
	"py:hashlib.file_digest": {"fileobj", "digest"},
	"py:hmac.new":            {"key", "msg", "digestmod"},
	"py:hmac.HMAC":           {"key", "msg", "digestmod"},
	"py:hmac.digest":         {"key", "msg", "digest"},
	"py:cryptography.hazmat.primitives.hashes.Hash":                         {"algorithm", "backend"},
	"py:cryptography.hazmat.primitives.hmac.HMAC":                           {"key", "algorithm", "backend"},
	"py:cryptography.hazmat.primitives.ciphers.Cipher":                      {"algorithm", "mode", "backend"},
	"py:cryptography.hazmat.primitives.ciphers.algorithms.AES":              {"key"},
	"py:cryptography.hazmat.primitives.ciphers.aead.AESGCM":                 {"key"},
	"py:cryptography.hazmat.primitives.asymmetric.rsa.generate_private_key": {"public_exponent", "key_size", "backend"},
	"py:cryptography.hazmat.primitives.asymmetric.ec.generate_private_key":  {"curve", "backend"},
	"py:cryptography.hazmat.primitives.asymmetric.ec.ECDSA":                 {"algorithm"},
	"py:cryptography.hazmat.primitives.asymmetric.dsa.generate_private_key": {"key_size", "backend"},
	"py:cryptography.hazmat.primitives.asymmetric.dh.generate_parameters":   {"generator", "key_size", "backend"},
	"py:cryptography.hazmat.primitives.asymmetric.padding.OAEP":             {"mgf", "algorithm", "label"},
	"py:cryptography.hazmat.primitives.kdf.pbkdf2.PBKDF2HMAC":               {"algorithm", "length", "salt", "iterations", "backend"},
	"py:cryptography.hazmat.primitives.kdf.hkdf.HKDF":                       {"algorithm", "length", "salt", "info", "backend"},
	"py:cryptography.hazmat.primitives.kdf.hkdf.HKDFExpand":                 {"algorithm", "length", "info", "backend"},
	"py:Crypto.PublicKey.RSA.generate":                                      {"bits", "randfunc", "e"},
	"py:Crypto.PublicKey.ECC.generate":                                      {"curve"},
	"py:Crypto.Hash.HMAC.new":                                               {"key", "msg", "digestmod"},
	"py:Crypto.Protocol.KDF.PBKDF2":                                         {"password", "salt", "dkLen", "count", "prf", "hmac_hash_module"},
	"py:Crypto.Protocol.KDF.HKDF":                                           {"master", "key_len", "salt", "hashmod"},
	"py:Cryptodome.PublicKey.RSA.generate":                                  {"bits", "randfunc", "e"},
	"py:Cryptodome.PublicKey.ECC.generate":                                  {"curve"},
	"py:Cryptodome.Hash.HMAC.new":                                           {"key", "msg", "digestmod"},
	"py:Cryptodome.Protocol.KDF.PBKDF2":                                     {"password", "salt", "dkLen", "count", "prf", "hmac_hash_module"},
	"py:Cryptodome.Protocol.KDF.HKDF":                                       {"master", "key_len", "salt", "hashmod"},
}

func init() {
	// A cipher's key and its mode of operation are arguments beside the
	// one that names it.
	cryptoExtras["py:cryptography.hazmat.primitives.ciphers.Cipher"] = cryptoExtra{ModeArg: 2}
	cryptoExtras["py:cryptography.hazmat.primitives.ciphers.algorithms.AES"] = cryptoExtra{KeyArg: 1}
	cryptoExtras["py:cryptography.hazmat.primitives.ciphers.aead.AESGCM"] = cryptoExtra{KeyArg: 1}
	for _, root := range []string{"py:Crypto.Cipher.", "py:Cryptodome.Cipher."} {
		for _, c := range []string{"AES", "DES", "DES3", "Blowfish", "CAST", "ARC2"} {
			x := cryptoExtra{ModeArg: 2}
			if c == "AES" {
				x.KeyArg = 1
			}
			cryptoExtras[root+c+".new"] = x
		}
	}
}

// pyModes: a mode of operation as the cryptography package (modes.CBC)
// and PyCryptodome (AES.MODE_CBC) name it.
var pyModes = map[string]string{"cbc": "cbc", "ctr": "ctr", "ofb": "ofb", "cfb": "cfb", "cfb8": "cfb", "gcm": "gcm", "ecb": "ecb",
	"ccm": "ccm", "xts": "xts", "eax": "eax", "ocb": "ocb", "siv": "siv"}

// pyMode reads the mode a Python key names ("...modes.CBC",
// "...AES.MODE_GCM").
func pyMode(key string) (string, bool) {
	name := key[strings.LastIndexAny(key, ".#")+1:]
	m, ok := pyModes[strings.ToLower(strings.TrimPrefix(name, "MODE_"))]
	return m, ok
}

// withMode names a cipher with its mode of operation: AES-256-CBC.
func withMode(a CryptoAsset, mode string) (CryptoAsset, bool) {
	if a.Type != "algorithm" || a.Mode != "" || a.Unresolved || !blockCipherName.MatchString(a.Name) {
		return a, false
	}
	a.Name += "-" + strings.ToUpper(mode)
	switch mode {
	case "gcm", "ccm", "eax", "ocb", "siv":
		a.Primitive = "ae"
	}
	a.Mode = mode
	switch mode {
	case "xts", "eax", "ocb", "siv":
		a.Mode = "other" // not a mode CycloneDX names
	}
	return a, true
}

// sameAsset takes the name of the asset an argument's reference made
// (algorithms.AES(key) for Cipher, ec.SECP256R1() for
// generate_private_key) as the call's own, when it is one of want's kind.
func sameAsset(names *regexp.Regexp, make func(name string) CryptoAsset) func(string) (CryptoAsset, bool) {
	return func(s string) (CryptoAsset, bool) {
		if !names.MatchString(s) {
			return CryptoAsset{}, false
		}
		return make(s), true
	}
}

var (
	pyCipherNames = regexp.MustCompile(`^(AES|3DES|DES|Blowfish|CAST5|SM4|ARIA|CAMELLIA|SEED-128|IDEA|RC2|RC4|ChaCha20)(-(128|192|256))?$`)
	pyCurveNames  = regexp.MustCompile(`^EC-.+$`)
)

func pyCipherAsset(name string) CryptoAsset {
	a := algorithm(name, "block-cipher")
	if name == "RC4" || name == "ChaCha20" {
		a.Primitive = "stream-cipher"
	}
	if m := pyCipherNames.FindStringSubmatch(name); m != nil {
		a.Params = m[3]
	}
	return a
}

func ecdsaOf(s string) (CryptoAsset, bool) {
	n, ok := hashName(s)
	return algorithm("ECDSA-"+n, "signature"), ok
}

func oaepOf(s string) (CryptoAsset, bool) {
	n, ok := hashName(s)
	return CryptoAsset{Type: "algorithm", Name: "RSA-OAEP-" + n, Primitive: "pke", Padding: "oaep"}, ok
}

// pyHashNames: hashlib's constructors and the algorithms they are.
var pyHashNames = map[string]string{"md5": "MD5", "sha1": "SHA-1", "sha224": "SHA-224", "sha256": "SHA-256", "sha384": "SHA-384",
	"sha512": "SHA-512", "sha3_224": "SHA3-224", "sha3_256": "SHA3-256", "sha3_384": "SHA3-384", "sha3_512": "SHA3-512",
	"shake_128": "SHAKE128", "shake_256": "SHAKE256", "blake2b": "BLAKE2b-512", "blake2s": "BLAKE2s-256"}

func pyHash(n string) CryptoAsset {
	a, _ := parseHashName(n)
	return a
}

const whyPyHelper = "a helper of the package that names no algorithm"

// The public-key algorithms several packages name.
var (
	pyRSA = algorithm("RSA", "pke")
	pyEC  = algorithm("EC", "other")
	pyDSA = algorithm("DSA", "signature")
)

func pyCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	pyStdlibCatalog(named, byArg, op, none)
	pyCryptographyCatalog(named, byArg, op, none)
	pyCryptodomeCatalog(named, byArg, op, none)
	pyOtherCatalog(named, byArg, op, none)
}

// pyStdlibCatalog: hashlib, hmac, secrets, os.urandom and ssl.
func pyStdlibCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	// hashlib, hmac, secrets, os.urandom.
	h := "py:hashlib."
	named("py:hashlib", unresolved("hash"), "digest")
	for f, n := range pyHashNames {
		named(h+f, pyHash(n), "digest")
	}
	byArg(h+"new", 0, parseHashName, unresolved("hash"), "digest")
	byArg(h+"file_digest", 1, parseHashName, unresolved("hash"), "digest")
	byArg(h+"pbkdf2_hmac", 0, pbkdf2Of, algorithm("PBKDF2", "kdf"), "keyderive")
	named(h+"scrypt", algorithm("scrypt", "kdf"), "keyderive")
	none(h+"algorithms_available", whyProviders)
	none(h+"algorithms_guaranteed", whyProviders)
	named("py:hmac", algorithm("HMAC", "mac"), "tag")
	for _, f := range []string{"new", "HMAC", "digest"} {
		byArg("py:hmac."+f, 2, hmacOf, algorithm("HMAC", "mac"), "tag")
	}
	none("py:hmac.compare_digest", whyCompare)
	// A method on the object a constructor made (h = hashlib.sha256();
	// h.hexdigest()): the algorithm is the constructor's.
	for f := range pyHashNames {
		op(h+f+".", whyMethod)
	}
	op(h+"new.", whyMethod)
	for _, f := range []string{"new.", "HMAC."} {
		op("py:hmac."+f, whyMethod)
	}
	named("py:secrets", systemRandom, "generate")
	none("py:secrets.compare_digest", whyCompare)
	named("py:os.urandom", systemRandom, "generate")
	named("py:random.SystemRandom", systemRandom, "generate")

	// ssl.
	named("py:ssl", tlsProtocol, "")
	byArg("py:ssl.TLSVersion", 0, pyTLSVersion, tlsProtocol, "")
	for c, v := range map[string]string{"PROTOCOL_TLSv1": "1.0", "PROTOCOL_TLSv1_1": "1.1", "PROTOCOL_TLSv1_2": "1.2"} {
		named("py:ssl."+c, protocol("TLS", "tls", v), "")
	}
	named("py:ssl.PROTOCOL_SSLv3", protocol("SSL", "tls", "3.0"), "")
	named("py:ssl.PROTOCOL_SSLv2", protocol("SSL", "tls", "2.0"), "")
	named("py:ssl.PROTOCOL_SSLv23", protocol("SSL", "tls", ""), "")
	for _, f := range []string{"get_server_certificate", "DER_cert_to_PEM_cert", "PEM_cert_to_DER_cert", "cert_time_to_seconds",
		"CERT_NONE", "CERT_OPTIONAL", "CERT_REQUIRED", "VerifyMode", "VerifyFlags", "match_hostname", "get_default_verify_paths"} {
		named("py:ssl."+f, x509Certificate, "")
	}
	for _, f := range []string{"RAND_bytes", "RAND_pseudo_bytes"} {
		named("py:ssl."+f, systemRandom, "generate")
	}
	for _, e := range []string{"SSLError", "SSLZeroReturnError", "SSLWantReadError", "SSLWantWriteError", "SSLSyscallError",
		"SSLEOFError", "SSLCertVerificationError", "CertificateError"} {
		none("py:ssl."+e, whyError)
	}
}

// pyCryptographyCatalog: the cryptography package.
func pyCryptographyCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	// cryptography.
	c := "py:cryptography."
	p := c + "hazmat.primitives."
	op("py:cryptography", whyPyHelper)
	none(c+"exceptions", whyError)
	none(c+"hazmat.backends", whyProviders)
	named(c+"fernet", algorithm("Fernet", "ae"), "")
	none(c+"fernet.InvalidToken", whyError)
	named(c+"x509", x509Certificate, "")
	// A distinguished name and its attributes: parts of a certificate or
	// request, listed where it is built or parsed. An OCSP response's
	// status is a value read off a response.
	for _, x := range []string{"x509.Name", "x509.NameAttribute", "x509.RelativeDistinguishedName"} {
		none(c+x, whyX509Name)
	}
	none(c+"x509.ocsp.OCSPResponseStatus", whyStatus)
	none(c+"x509.ocsp.OCSPCertStatus", whyStatus)
	named(p+"hashes", unresolved("hash"), "digest")
	for _, n := range []string{"SHA1", "SHA224", "SHA256", "SHA384", "SHA512", "SHA512_224", "SHA512_256", "SHA3_224", "SHA3_256",
		"SHA3_384", "SHA3_512", "SHAKE128", "SHAKE256", "MD5", "BLAKE2b", "BLAKE2s", "SM3"} {
		named(p+"hashes."+n, pyHash(n), "digest")
	}
	byArg(p+"hashes.Hash", 0, parseHashName, unresolved("hash"), "digest")
	op(p+"hashes.HashAlgorithm", whyTypeName)
	op(p+"hashes.HashContext", whyTypeName)
	named(p+"hmac", algorithm("HMAC", "mac"), "tag")
	byArg(p+"hmac.HMAC", 1, hmacOf, algorithm("HMAC", "mac"), "tag")
	op(p+"hmac.HMAC.", whyMethod)
	op(p+"hashes.Hash.", whyMethod)
	named(p+"cmac", algorithm("CMAC", "mac"), "tag")
	named(p+"poly1305", algorithm("Poly1305", "mac"), "tag")
	none(p+"constant_time", whyCompare)
	none(p+"serialization", whyKeyCodec)
	op(p+"padding", "block padding, applied where the cipher is made")
	named(p+"keywrap", CryptoAsset{Type: "algorithm", Name: "AES-KW", Primitive: "other", Mode: "other"}, "")
	named(p+"twofactor", algorithm("HOTP", "mac"), "tag")
	named(p+"twofactor.totp", algorithm("TOTP", "mac"), "tag")

	// Ciphers: Cipher(algorithm, mode) names both.
	ci := p + "ciphers."
	byArg(ci+"Cipher", 0, sameAsset(pyCipherNames, pyCipherAsset), unresolved("block-cipher"), "")
	op(ci+"CipherContext", whyTypeName)
	op(ci+"Cipher.", whyMethod)
	op(ci+"modes", "a mode of operation, named with its cipher where the Cipher is made")
	op(ci+"algorithms", whyPyHelper)
	for n, a := range map[string]string{"AES": "AES", "AES128": "AES-128", "AES256": "AES-256", "Camellia": "CAMELLIA",
		"TripleDES": "3DES", "Blowfish": "Blowfish", "CAST5": "CAST5", "SEED": "SEED-128", "SM4": "SM4", "IDEA": "IDEA",
		"ChaCha20": "ChaCha20", "ARC4": "RC4"} {
		named(ci+"algorithms."+n, pyCipherAsset(a), "")
	}
	// The legacy ciphers cryptography moved to its decrepit package.
	for n, a := range map[string]string{"TripleDES": "3DES", "Blowfish": "Blowfish", "CAST5": "CAST5", "SEED": "SEED-128",
		"IDEA": "IDEA", "ARC4": "RC4", "RC2": "RC2"} {
		named("py:cryptography.hazmat.decrepit.ciphers.algorithms."+n, pyCipherAsset(a), "")
	}
	op("py:cryptography.hazmat.decrepit.ciphers.modes", "a mode of operation, named with its cipher where the Cipher is made")
	for n, a := range map[string]string{"AESGCM": "AES-GCM", "AESCCM": "AES-CCM", "AESOCB3": "AES-OCB", "AESSIV": "AES-SIV",
		"AESGCMSIV": "AES-GCM-SIV", "ChaCha20Poly1305": "ChaCha20-Poly1305"} {
		x := algorithm(a, "ae")
		switch a {
		case "AES-GCM":
			x.Mode = "gcm"
		case "AES-CCM":
			x.Mode = "ccm"
		}
		named(ci+"aead."+n, x, "")
	}

	// Public-key algorithms.
	as := p + "asymmetric."
	named(as+"rsa", pyRSA, "")
	byArg(as+"rsa.generate_private_key", 1, withParams(pyRSA), pyRSA, "keygen")
	// The CRT helpers compute a private key's parts from its primes; the
	// key is listed where RSAPrivateNumbers makes it.
	for _, f := range []string{"rsa_crt_iqmp", "rsa_crt_dmp1", "rsa_crt_dmq1", "rsa_recover_prime_factors", "rsa_recover_private_exponent"} {
		op(as+"rsa."+f, whyKeyPart)
	}
	named(as+"ec", pyEC, "")
	for n, cv := range map[string]string{"SECP192R1": "P-192", "SECP224R1": "P-224", "SECP256R1": "P-256", "SECP384R1": "P-384",
		"SECP521R1": "P-521", "SECP256K1": "secp256k1", "BrainpoolP256R1": "brainpoolP256r1", "BrainpoolP384R1": "brainpoolP384r1",
		"BrainpoolP512R1": "brainpoolP512r1"} {
		named(as+"ec."+n, CryptoAsset{Type: "algorithm", Name: "EC-" + cv, Primitive: "other", Curve: cv}, "")
	}
	byArg(as+"ec.generate_private_key", 0, sameAsset(pyCurveNames, func(n string) CryptoAsset {
		return CryptoAsset{Type: "algorithm", Name: n, Primitive: "other", Curve: strings.TrimPrefix(n, "EC-")}
	}), pyEC, "keygen")
	byArg(as+"ec.ECDSA", 0, ecdsaOf, algorithm("ECDSA", "signature"), "")
	named(as+"ec.ECDH", algorithm("ECDH", "key-agree"), "")
	named(as+"ed25519", algorithm("Ed25519", "signature"), "")
	named(as+"ed448", algorithm("Ed448", "signature"), "")
	named(as+"x25519", CryptoAsset{Type: "algorithm", Name: "x25519", Primitive: "key-agree", Curve: "Curve25519"}, "")
	named(as+"x448", CryptoAsset{Type: "algorithm", Name: "x448", Primitive: "key-agree", Curve: "Curve448"}, "")
	named(as+"dsa", pyDSA, "")
	byArg(as+"dsa.generate_private_key", 0, withParams(pyDSA), pyDSA, "keygen")
	dh := algorithm("FFDH", "key-agree")
	named(as+"dh", dh, "")
	byArg(as+"dh.generate_parameters", 1, withParams(dh), dh, "keygen")
	op(as+"padding", whyPyHelper)
	named(as+"padding.PSS", algorithm("RSA-PSS", "signature"), "")
	byArg(as+"padding.OAEP", 1, oaepOf, CryptoAsset{Type: "algorithm", Name: "RSA-OAEP", Primitive: "pke", Padding: "oaep"}, "")
	named(as+"padding.PKCS1v15", CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "pke", Padding: "pkcs1v15"}, "")
	named(as+"padding.MGF1", algorithm("MGF1", "other"), "")
	// ML-KEM and ML-DSA: the parameter set is in the key type's name.
	named(as+"mlkem", unresolved("kem"), "")
	for _, n := range []string{"512", "768", "1024"} {
		a := algorithm("ML-KEM-"+n, "kem")
		named(as+"mlkem.MLKEM"+n+"PrivateKey", a, "")
		named(as+"mlkem.MLKEM"+n+"PublicKey", a, "")
		named(as+"mlkem.MLKEM"+n+"PrivateKey.generate", a, "keygen")
	}
	named(as+"mldsa", algorithm("ML-DSA", "signature"), "")
	for _, n := range []string{"44", "65", "87"} {
		a := algorithm("ML-DSA-"+n, "signature")
		named(as+"mldsa.MLDSA"+n+"PrivateKey", a, "")
		named(as+"mldsa.MLDSA"+n+"PublicKey", a, "")
		named(as+"mldsa.MLDSA"+n+"PrivateKey.generate", a, "keygen")
	}
	named(as+"ed25519.Ed25519PrivateKey.generate", algorithm("Ed25519", "signature"), "keygen")
	named(as+"ed448.Ed448PrivateKey.generate", algorithm("Ed448", "signature"), "keygen")
	named(as+"x25519.X25519PrivateKey.generate", CryptoAsset{Type: "algorithm", Name: "x25519", Primitive: "key-agree", Curve: "Curve25519"}, "keygen")
	named(as+"x448.X448PrivateKey.generate", CryptoAsset{Type: "algorithm", Name: "x448", Primitive: "key-agree", Curve: "Curve448"}, "keygen")
	op(as+"utils", whyPyHelper)
	op(as+"types", whyTypeName)

	// Key derivation.
	k := p + "kdf."
	named(p+"kdf", unresolved("kdf"), "keyderive")
	byArg(k+"pbkdf2.PBKDF2HMAC", 0, pbkdf2Of, algorithm("PBKDF2", "kdf"), "keyderive")
	named(k+"hkdf", algorithm("HKDF", "kdf"), "keyderive")
	for _, f := range []string{"HKDF", "HKDFExpand"} {
		byArg(k+"hkdf."+f, 0, hkdfOf, algorithm("HKDF", "kdf"), "keyderive")
	}
	named(k+"scrypt", algorithm("scrypt", "kdf"), "keyderive")
	named(k+"argon2", algorithm("Argon2id", "kdf"), "keyderive")
	named(k+"concatkdf", algorithm("ConcatKDF", "kdf"), "keyderive")
	named(k+"x963kdf", algorithm("X9.63-KDF", "kdf"), "keyderive")
	named(k+"kbkdf", algorithm("KBKDF", "kdf"), "keyderive")
}

// pyCryptodomeCatalog: PyCryptodome, under either of its names.
func pyCryptodomeCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	// PyCryptodome, under either of its names.
	for _, root := range []string{"py:Crypto", "py:Cryptodome"} {
		op(root, whyPyHelper)
		none(root+".Util", whyEncoding)
		none(root+".IO", whyKeyCodec)
		named(root+".Random", systemRandom, "generate")
		ciphers := root + ".Cipher."
		for n, a := range map[string]string{"AES": "AES", "DES": "DES", "DES3": "3DES", "Blowfish": "Blowfish", "CAST": "CAST5",
			"ARC2": "RC2", "ARC4": "RC4", "ChaCha20": "ChaCha20", "Salsa20": "Salsa20"} {
			x := pyCipherAsset(a)
			if a == "Salsa20" {
				x.Primitive = "stream-cipher"
			}
			// The module's other names are mode constants and sizes.
			op(ciphers+n, "a constant of the cipher's module, read where the cipher is made")
			named(ciphers+n+".new", x, "")
		}
		named(ciphers+"ChaCha20_Poly1305", algorithm("ChaCha20-Poly1305", "ae"), "")
		named(ciphers+"PKCS1_OAEP", CryptoAsset{Type: "algorithm", Name: "RSA-OAEP", Primitive: "pke", Padding: "oaep"}, "")
		named(ciphers+"PKCS1_v1_5", CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "pke", Padding: "pkcs1v15"}, "")
		hs := root + ".Hash."
		named(root+".Hash", unresolved("hash"), "digest")
		for _, n := range []string{"MD2", "MD4", "MD5", "SHA1", "SHA224", "SHA256", "SHA384", "SHA512", "SHA3_224", "SHA3_256",
			"SHA3_384", "SHA3_512", "SHAKE128", "SHAKE256", "RIPEMD160", "BLAKE2b", "BLAKE2s"} {
			named(hs+n, pyHash(n), "digest")
		}
		named(hs+"SHA", pyHash("SHA1"), "digest")
		named(hs+"RIPEMD", pyHash("RIPEMD160"), "digest")
		named(hs+"HMAC", algorithm("HMAC", "mac"), "tag")
		byArg(hs+"HMAC.new", 2, hmacOf, algorithm("HMAC", "mac"), "tag")
		named(hs+"CMAC", algorithm("CMAC", "mac"), "tag")
		named(hs+"Poly1305", algorithm("Poly1305", "mac"), "tag")
		pk := root + ".PublicKey."
		named(pk+"RSA", pyRSA, "")
		byArg(pk+"RSA.generate", 0, withParams(pyRSA), pyRSA, "keygen")
		none(pk+"RSA.import_key", whyKeyCodec)
		none(pk+"RSA.importKey", whyKeyCodec)
		named(pk+"ECC", pyEC, "")
		byArg(pk+"ECC.generate", 0, parseCurve, pyEC, "keygen")
		none(pk+"ECC.import_key", whyKeyCodec)
		named(pk+"DSA", pyDSA, "")
		byArg(pk+"DSA.generate", 0, withParams(pyDSA), pyDSA, "keygen")
		named(pk+"ElGamal", algorithm("ElGamal", "pke"), "")
		sg := root + ".Signature."
		named(root+".Signature", unresolved("signature"), "")
		named(sg+"pkcs1_15", CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "signature", Padding: "pkcs1v15"}, "")
		named(sg+"PKCS1_v1_5", CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "signature", Padding: "pkcs1v15"}, "")
		named(sg+"pss", algorithm("RSA-PSS", "signature"), "")
		named(sg+"PKCS1_PSS", algorithm("RSA-PSS", "signature"), "")
		named(sg+"eddsa", algorithm("EdDSA", "signature"), "")
		kd := root + ".Protocol.KDF."
		named(root+".Protocol.KDF", unresolved("kdf"), "keyderive")
		byArg(kd+"PBKDF2", 5, pbkdf2Of, algorithm("PBKDF2", "kdf"), "keyderive")
		byArg(kd+"HKDF", 3, hkdfOf, algorithm("HKDF", "kdf"), "keyderive")
		named(kd+"scrypt", algorithm("scrypt", "kdf"), "keyderive")
		named(kd+"bcrypt", algorithm("bcrypt", "kdf"), "keyderive")
		named(root+".Protocol.DH", algorithm("ECDH", "key-agree"), "")
	}
}

// pyOtherCatalog: PyNaCl, pyOpenSSL and the single-purpose packages.
func pyOtherCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	// PyNaCl, pyOpenSSL and the single-purpose packages.
	n := "py:nacl."
	op("py:nacl", whyPyHelper)
	none(n+"encoding", whyEncoding)
	none(n+"exceptions", whyError)
	named(n+"secret", algorithm("XSalsa20-Poly1305", "ae"), "")
	named(n+"secret.Aead", algorithm("XChaCha20-Poly1305", "ae"), "")
	named(n+"public", algorithm("NaCl-box-x25519-XSalsa20-Poly1305", "pke"), "")
	named(n+"signing", algorithm("Ed25519", "signature"), "")
	named(n+"hash", unresolved("hash"), "digest")
	named(n+"hash.sha256", pyHash("sha256"), "digest")
	named(n+"hash.sha512", pyHash("sha512"), "digest")
	named(n+"hash.blake2b", pyHash("blake2b"), "digest")
	named(n+"pwhash", algorithm("Argon2id", "kdf"), "keyderive")
	named(n+"pwhash.scrypt", algorithm("scrypt", "kdf"), "keyderive")
	named(n+"utils.random", systemRandom, "generate")
	op("py:OpenSSL", whyPyHelper)
	named("py:OpenSSL.SSL", tlsProtocol, "")
	named("py:OpenSSL.crypto", x509Certificate, "")
	named("py:bcrypt", algorithm("bcrypt", "kdf"), "keyderive")
	named("py:argon2", algorithm("Argon2id", "kdf"), "keyderive")
	none("py:argon2.exceptions", whyError)
	named("py:scrypt", algorithm("scrypt", "kdf"), "keyderive")
	named("py:ecdsa", algorithm("ECDSA", "signature"), "")
	named("py:rsa", pyRSA, "")
}

// Python literals an argument can be: a string, an integer, or bytes
// (whose length is what a key argument says).
var (
	rePyKeyword = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*=([^=][\s\S]*)$`)
	rePyString  = regexp.MustCompile(`^([bBrRuU]{0,2})("([^"\\\n]*)"|'([^'\\\n]*)')$`)
	rePyInt     = regexp.MustCompile(`^[0-9][0-9_]*$`)
	rePyRef     = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*)\s*(\([\s\S]*\))?$`)
)

// pyLiteral reads a string or integer literal; bytes gives the origin
// form of its length.
func pyLiteral(text string) (string, bool) {
	if rePyInt.MatchString(text) {
		return strings.ReplaceAll(text, "_", ""), true
	}
	m := rePyString.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	value := m[3] + m[4]
	prefix := strings.ToLower(m[1])
	if strings.Contains(prefix, "f") {
		return "", false
	}
	if strings.Contains(prefix, "b") {
		return "\x01n:" + strconv.Itoa(len(value)), true
	}
	return value, true
}

// pyTLSVersion reads a member of ssl.TLSVersion (TLSv1_2, SSLv3). The
// bounds MINIMUM_SUPPORTED and MAXIMUM_SUPPORTED name no version.
func pyTLSVersion(s string) (CryptoAsset, bool) {
	return parseTLSName(strings.ReplaceAll(s, "_", "."))
}
