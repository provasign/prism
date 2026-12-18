package core

import (
	"strings"
	"unicode"
)

// Widely used libraries whose calls name their algorithm: password
// hashing (Spring Security, jBCrypt, passlib, Werkzeug, Django), digest
// helpers (Commons Codec, Guava), signed tokens (itsdangerous, Django),
// one-time passwords (pquerna/otp, pyotp, otplib, speakeasy) and
// Cloudflare's circl, which is where Go code most often takes its
// post-quantum algorithms from.

const (
	whyHelperLib = "part of a helper library that names no algorithm here (configuration, encoding, non-cryptographic hashes)"
	whyCirclLib  = "part of circl that names no algorithm read here (field arithmetic, groups, protocols built on them)"
)

// popularJVM: the Java packages read here, whole.
var popularJVM = []string{"org.springframework.security.crypto", "org.apache.commons.codec.digest", "org.mindrot.jbcrypt"}

// guavaHashing: Guava is read for its Hashing class alone.
const guavaHashing = "jvm:com.google.common.hash#Hashing"

// popularGo: the Go modules read here, whole.
var popularGo = []string{"github.com/cloudflare/circl", "github.com/pquerna/otp"}

// popularPy: the Python modules read here below a top-level package that
// is not itself read (werkzeug, django).
var popularPy = []string{"werkzeug.security", "django.contrib.auth.hashers", "django.utils.crypto", "django.core.signing"}

// popularLibsScope reports a key of a library this file's rules read.
func popularLibsScope(key string) bool {
	switch {
	case strings.HasPrefix(key, "jvm:"):
		if capPrefixMatch(key, guavaHashing) {
			return true
		}
		pkg, _, _ := strings.Cut(key[4:], "#")
		for _, p := range popularJVM {
			if pkg == p || strings.HasPrefix(pkg, p+".") {
				return true
			}
		}
	case strings.HasPrefix(key, "go:"):
		pkg, _, _ := strings.Cut(key[3:], "#")
		for _, p := range popularGo {
			if pkg == p || strings.HasPrefix(pkg, p+"/") {
				return true
			}
		}
	case strings.HasPrefix(key, "py:"):
		path := strings.Replace(key[3:], "#", ".", 1)
		for _, p := range popularPy {
			if capPrefixMatch(path, p) {
				return true
			}
		}
	}
	return false
}

var (
	hmacSHA1   = algorithm("HMAC-SHA-1", "mac")
	bcryptKDF  = algorithm("bcrypt", "kdf")
	scryptKDF  = algorithm("scrypt", "kdf")
	aes256GCM  = CryptoAsset{Type: "algorithm", Name: "AES-256-GCM", Primitive: "ae", Mode: "gcm", Params: "256"}
	aes256CBC  = CryptoAsset{Type: "algorithm", Name: "AES-256-CBC", Primitive: "block-cipher", Mode: "cbc", Params: "256"}
	pbkdf2SHA2 = algorithm("PBKDF2-SHA-256", "kdf")
)

func popularLibsCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	popularJVMCatalog(named, byArg, none)
	popularGoCatalog(named, op, none)
	popularPyCatalog(named, byArg, op, none)
	popularJSCatalog(named, byArg, none)
}

func popularJVMCatalog(named namedFn, byArg byArgFn, none whyFn) {
	// Spring Security's crypto module: an encoder's class is its
	// algorithm.
	sp := "jvm:org.springframework.security.crypto"
	none(sp+"#", whyHelperLib)
	none(sp+".", whyHelperLib)
	for cls, a := range map[string]CryptoAsset{
		".bcrypt#BCryptPasswordEncoder":   bcryptKDF,
		".bcrypt#BCrypt":                  bcryptKDF,
		".argon2#Argon2PasswordEncoder":   algorithm("Argon2id", "kdf"),
		".scrypt#SCryptPasswordEncoder":   scryptKDF,
		".password#Pbkdf2PasswordEncoder": algorithm("PBKDF2", "kdf"),
		// SHA-256 over the salted password, 1024 times.
		".password#StandardPasswordEncoder": algorithm("SHA-256", "hash"),
		".password#LdapShaPasswordEncoder":  algorithm("SHA-1", "hash"),
		".password#Md4PasswordEncoder":      algorithm("MD4", "hash"),
		// The delegating encoder encodes with bcrypt.
		".factory#PasswordEncoderFactories.createDelegatingPasswordEncoder": bcryptKDF,
	} {
		// The class named as a type (a field, a parameter, X.class) uses
		// nothing: cbomBuild.add lists the bare name only where it is
		// constructed (jvmTypeConstructedOnly).
		named(sp+cls, a, "keyderive")
		none(sp+cls+".class", whyTypeName)
	}
	byArg(sp+".password#MessageDigestPasswordEncoder", 0, parseJCAAlgorithm, unresolved("hash"), "digest")
	for m, a := range map[string]CryptoAsset{"stronger": aes256GCM, "delux": aes256GCM, "standard": aes256CBC,
		"text": aes256CBC, "queryableText": aes256CBC} {
		named(sp+".encrypt#Encryptors."+m, a, "encrypt")
	}
	named(sp+".encrypt#AesBytesEncryptor", algorithm("AES-256", "block-cipher"), "encrypt")
	named(sp+".encrypt#BouncyCastleAesGcmBytesEncryptor", aes256GCM, "encrypt")
	named(sp+".encrypt#BouncyCastleAesCbcBytesEncryptor", aes256CBC, "encrypt")
	named(sp+".keygen#KeyGenerators.", systemRandom, "generate")

	// jBCrypt.
	none("jvm:org.mindrot.jbcrypt#", whyTypeName)
	named("jvm:org.mindrot.jbcrypt#BCrypt.", bcryptKDF, "keyderive")

	// Commons Codec: DigestUtils.sha256Hex(data), HmacUtils.hmacSha256Hex,
	// the algorithm name constants, and the crypt(3) schemes.
	cc := "jvm:org.apache.commons.codec.digest"
	none(cc+"#", whyHelperLib)
	for n, h := range commonsHashes {
		a := algorithm(h, "hash")
		lower := strings.ToLower(n[:1]) + n[1:]
		named(cc+"#DigestUtils."+lower, a, "digest")
		named(cc+"#DigestUtils."+lower+"Hex", a, "digest")
		named(cc+"#DigestUtils.get"+n+"Digest", a, "digest")
		named(cc+"#MessageDigestAlgorithms."+commonsConst(h), a, "digest")
		if strings.HasPrefix(h, "SHA3") || strings.Contains(n, "_") || n == "Md2" {
			continue // no HMAC helper for these
		}
		m := algorithm("HMAC-"+h, "mac")
		named(cc+"#HmacUtils.hmac"+n, m, "tag")
		named(cc+"#HmacUtils.hmac"+n+"Hex", m, "tag")
		named(cc+"#HmacUtils.getHmac"+n, m, "tag")
		named(cc+"#HmacAlgorithms.HMAC_"+commonsConst(h), m, "tag")
	}
	// DigestUtils.sha and shaHex are SHA-1 under their old name.
	named(cc+"#DigestUtils.sha", algorithm("SHA-1", "hash"), "digest")
	named(cc+"#DigestUtils.shaHex", algorithm("SHA-1", "hash"), "digest")
	named(cc+"#DigestUtils.getShaDigest", algorithm("SHA-1", "hash"), "digest")
	byArg(cc+"#DigestUtils.getDigest", 0, parseJCAAlgorithm, unresolved("hash"), "digest")
	named(cc+"#Md5Crypt", algorithm("md5-crypt", "kdf"), "keyderive")
	named(cc+"#Sha2Crypt.sha256Crypt", algorithm("sha256-crypt", "kdf"), "keyderive")
	named(cc+"#Sha2Crypt.sha512Crypt", algorithm("sha512-crypt", "kdf"), "keyderive")
	named(cc+"#UnixCrypt", algorithm("DES-crypt", "kdf"), "keyderive")
	named(cc+"#Crypt.crypt", unresolved("kdf"), "keyderive")

	// Guava: Hashing.sha256(), Hashing.hmacSha256(key). The other
	// functions of the class (murmur3, crc32, sipHash24) are not
	// cryptographic.
	none(guavaHashing, whyHelperLib)
	for n, h := range map[string]string{"md5": "MD5", "sha1": "SHA-1", "sha256": "SHA-256", "sha384": "SHA-384", "sha512": "SHA-512"} {
		named(guavaHashing+"."+n, algorithm(h, "hash"), "digest")
		named(guavaHashing+".hmac"+strings.ToUpper(n[:1])+n[1:], algorithm("HMAC-"+h, "mac"), "tag")
	}
}

// commonsHashes: Commons Codec's digests, by the name its methods carry
// (DigestUtils.sha3_256Hex) and the algorithm.
var commonsHashes = map[string]string{
	"Md2": "MD2", "Md5": "MD5", "Sha1": "SHA-1", "Sha224": "SHA-224", "Sha256": "SHA-256", "Sha384": "SHA-384",
	"Sha512": "SHA-512", "Sha512_224": "SHA-512/224", "Sha512_256": "SHA-512/256",
	"Sha3_224": "SHA3-224", "Sha3_256": "SHA3-256", "Sha3_384": "SHA3-384", "Sha3_512": "SHA3-512",
}

// commonsConst is the name of Commons Codec's constant for a hash
// (MessageDigestAlgorithms.SHA_256, SHA3_256, SHA_512_224, MD5).
func commonsConst(h string) string {
	return strings.NewReplacer("/", "_", "-", "_").Replace(h)
}

func popularGoCatalog(named namedFn, op, none whyFn) {
	// circl: the package is the algorithm (kem/mlkem/mlkem768,
	// sign/mldsa/mldsa65, dh/x25519).
	c := "go:github.com/cloudflare/circl"
	none(c+"#", whyCirclLib)
	none(c+"/*", whyCirclLib)
	named(c+"/kem/*", unresolved("kem"), "")
	named(c+"/sign/*", unresolved("signature"), "")
	// The kem.Scheme and sign.Scheme interfaces: a method of a scheme
	// chosen where it was made.
	op(c+"/kem#", whyMethod)
	op(c+"/sign#", whyMethod)
	pkg := func(path string, a CryptoAsset) { named(c+"/"+path+"#", a, "") }
	for _, n := range []string{"512", "768", "1024"} {
		pkg("kem/mlkem/mlkem"+n, CryptoAsset{Type: "algorithm", Name: "ML-KEM-" + n, Primitive: "kem", Params: n})
		pkg("kem/kyber/kyber"+n, CryptoAsset{Type: "algorithm", Name: "Kyber-" + n, Primitive: "kem", Params: n})
		pkg("pke/kyber/kyber"+n, CryptoAsset{Type: "algorithm", Name: "Kyber-" + n, Primitive: "pke", Params: n})
	}
	for _, n := range []string{"44", "65", "87"} {
		pkg("sign/mldsa/mldsa"+n, CryptoAsset{Type: "algorithm", Name: "ML-DSA-" + n, Primitive: "signature", Params: n})
	}
	for _, n := range []string{"2", "3", "5"} {
		pkg("sign/dilithium/mode"+n, CryptoAsset{Type: "algorithm", Name: "Dilithium-" + n, Primitive: "signature", Params: n})
	}
	pkg("sign/slhdsa", algorithm("SLH-DSA", "signature"))
	pkg("sign/ed25519", algorithm("Ed25519", "signature"))
	pkg("sign/ed448", algorithm("Ed448", "signature"))
	pkg("dh/x25519", algorithm("x25519", "key-agree"))
	pkg("dh/x448", algorithm("x448", "key-agree"))
	pkg("hpke", algorithm("HPKE", "pke"))
	named(c+"/kem/hybrid#X25519MLKEM768", algorithm("X25519MLKEM768", "key-agree"), "")

	// pquerna/otp: a code made or checked without options is HMAC-SHA-1.
	o := "go:github.com/pquerna/otp"
	none(o+"#", whyHelperLib)
	for _, p := range []string{"/totp#", "/hotp#"} {
		none(o+p, whyHelperLib)
		for _, f := range []string{"GenerateCode", "Validate"} {
			named(o+p+f, hmacSHA1, "tag")
		}
		// The Custom variants take the hash in their options
		// (otp.AlgorithmSHA256 names it where it is set).
		for _, f := range []string{"GenerateCodeCustom", "ValidateCustom"} {
			named(o+p+f, unresolved("mac"), "tag")
		}
		// Generate makes a key: a random secret, no code.
		named(o+p+"Generate", systemRandom, "generate")
	}
	for n, h := range map[string]string{"SHA1": "SHA-1", "SHA256": "SHA-256", "SHA512": "SHA-512", "MD5": "MD5"} {
		named(o+"#Algorithm"+n, algorithm("HMAC-"+h, "mac"), "tag")
	}
}

func popularPyCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	kdf := unresolved("kdf")
	class := func(path string, a CryptoAsset, fn string) {
		named(path, a, fn)
		op(path+".", whyMethod)
	}

	// passlib: passlib.hash.<scheme>.hash(pw); CryptContext(schemes=[...]).
	pl := "py:passlib"
	none(pl, whyHelperLib)
	none(pl+".", whyHelperLib)
	for n, a := range passlibSchemes {
		named(pl+".hash."+n, a, "keyderive")
	}
	byArg(pl+".context.CryptContext", 0, passlibScheme, kdf, "keyderive")
	op(pl+".context.CryptContext.", whyMethod)
	class(pl+".totp.TOTP", hmacSHA1, "tag")
	named(pl+".pwd.genword", systemRandom, "generate")
	named(pl+".pwd.genphrase", systemRandom, "generate")

	// Werkzeug: generate_password_hash(pw, method="scrypt"); the default
	// changed between releases, and a check reads it from the stored hash.
	wz := "py:werkzeug.security"
	none(wz, whyHelperLib)
	none(wz+".", whyHelperLib)
	byArg(wz+".generate_password_hash", 1, werkzeugMethod, kdf, "keyderive")
	named(wz+".check_password_hash", kdf, "keyderive")
	named(wz+".gen_salt", systemRandom, "generate")

	// Django: the hasher is the settings' unless named; signing is
	// HMAC-SHA-256 and salted_hmac HMAC-SHA-1 unless told otherwise.
	dh := "py:django.contrib.auth.hashers"
	none(dh, whyHelperLib)
	none(dh+".", whyHelperLib)
	byArg(dh+".make_password", 2, djangoHasher, kdf, "keyderive")
	named(dh+".check_password", kdf, "keyderive")
	named(dh+".acheck_password", kdf, "keyderive")
	for n, a := range map[string]CryptoAsset{"PBKDF2PasswordHasher": pbkdf2SHA2, "PBKDF2SHA1PasswordHasher": algorithm("PBKDF2-SHA-1", "kdf"),
		"Argon2PasswordHasher": algorithm("Argon2id", "kdf"), "BCryptSHA256PasswordHasher": bcryptKDF, "BCryptPasswordHasher": bcryptKDF,
		"ScryptPasswordHasher": scryptKDF, "MD5PasswordHasher": algorithm("MD5", "hash")} {
		named(dh+"."+n, a, "keyderive")
	}
	du := "py:django.utils.crypto"
	none(du, whyHelperLib)
	none(du+".", whyHelperLib)
	named(du+".get_random_string", systemRandom, "generate")
	byArg(du+".salted_hmac", 3, djangoHMAC, hmacSHA1, "tag")
	named(du+".pbkdf2", pbkdf2SHA2, "keyderive")
	ds := "py:django.core.signing"
	none(ds, whyHelperLib)
	none(ds+".", whyHelperLib)
	hs256 := algorithm("HMAC-SHA-256", "mac")
	for _, f := range []string{"dumps", "loads", "sign_object", "unsign_object"} {
		named(ds+"."+f, hs256, "tag")
	}
	class(ds+".Signer", hs256, "tag")
	class(ds+".TimestampSigner", hs256, "tag")

	// itsdangerous signs with HMAC-SHA-1 unless a digest method is given.
	it := "py:itsdangerous"
	none(it, whyHelperLib)
	none(it+".", whyHelperLib)
	for _, c := range []string{"Signer", "signer.Signer", "TimestampSigner", "timed.TimestampSigner", "Serializer",
		"serializer.Serializer", "TimedSerializer", "timed.TimedSerializer", "URLSafeSerializer", "url_safe.URLSafeSerializer",
		"URLSafeTimedSerializer", "url_safe.URLSafeTimedSerializer"} {
		class(it+"."+c, hmacSHA1, "tag")
	}

	// pyotp.
	po := "py:pyotp"
	none(po, whyHelperLib)
	none(po+".", whyHelperLib)
	for _, c := range []string{"TOTP", "totp.TOTP", "HOTP", "hotp.HOTP"} {
		class(po+"."+c, hmacSHA1, "tag")
	}
	named(po+".random_base32", systemRandom, "generate")
	named(po+".random_hex", systemRandom, "generate")
}

// passlibSchemes: passlib's hash schemes, by name.
var passlibSchemes = map[string]CryptoAsset{
	"bcrypt": bcryptKDF, "bcrypt_sha256": bcryptKDF, "scrypt": scryptKDF, "argon2": algorithm("Argon2", "kdf"),
	"pbkdf2_sha1": algorithm("PBKDF2-SHA-1", "kdf"), "pbkdf2_sha256": pbkdf2SHA2, "pbkdf2_sha512": algorithm("PBKDF2-SHA-512", "kdf"),
	"django_pbkdf2_sha256": pbkdf2SHA2, "sha256_crypt": algorithm("sha256-crypt", "kdf"), "sha512_crypt": algorithm("sha512-crypt", "kdf"),
	"md5_crypt": algorithm("md5-crypt", "kdf"), "apr_md5_crypt": algorithm("md5-crypt", "kdf"), "des_crypt": algorithm("DES-crypt", "kdf"),
	"hex_md5": algorithm("MD5", "hash"), "hex_sha1": algorithm("SHA-1", "hash"), "hex_sha256": algorithm("SHA-256", "hash"),
	"hex_sha512": algorithm("SHA-512", "hash"), "ldap_salted_sha1": algorithm("SHA-1", "hash"),
}

// pyOneName reads a string, or a list of one string, as the name it holds.
func pyOneName(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[") || strings.HasPrefix(s, "(") {
		s = strings.TrimSuffix(strings.TrimSpace(s[1:len(s)-1]), ",")
	}
	return strings.Trim(strings.TrimSpace(s), "\"'")
}

// passlibScheme reads CryptContext's schemes where it names one; any other
// value fixes no one algorithm.
func passlibScheme(s string) (CryptoAsset, bool) {
	if a, ok := passlibSchemes[pyOneName(s)]; ok {
		return a, true
	}
	return unresolved("kdf"), true
}

// werkzeugMethod reads generate_password_hash's method: "scrypt",
// "scrypt:32768:8:1", "pbkdf2", "pbkdf2:sha256:600000".
func werkzeugMethod(s string) (CryptoAsset, bool) {
	parts := strings.Split(pyOneName(s), ":")
	switch parts[0] {
	case "scrypt":
		return scryptKDF, true
	case "pbkdf2":
		if len(parts) > 1 {
			if a, ok := pbkdf2Of(parts[1]); ok {
				return a, true
			}
			return algorithm("PBKDF2", "kdf"), true
		}
		return pbkdf2SHA2, true
	}
	return unresolved("kdf"), true
}

// djangoHasher reads make_password's hasher: an algorithm's name, or
// "default" for the settings' first.
func djangoHasher(s string) (CryptoAsset, bool) {
	switch pyOneName(s) {
	case "pbkdf2_sha256":
		return pbkdf2SHA2, true
	case "pbkdf2_sha1":
		return algorithm("PBKDF2-SHA-1", "kdf"), true
	case "argon2":
		return algorithm("Argon2id", "kdf"), true
	case "bcrypt_sha256", "bcrypt":
		return bcryptKDF, true
	case "scrypt":
		return scryptKDF, true
	case "md5":
		return algorithm("MD5", "hash"), true
	}
	return unresolved("kdf"), true
}

// djangoHMAC reads salted_hmac's algorithm ("sha1", "sha256").
func djangoHMAC(s string) (CryptoAsset, bool) {
	if h, ok := parseHashName(pyOneName(s)); ok {
		return algorithm("HMAC-"+h.Name, "mac"), true
	}
	return algorithm("HMAC", "mac"), true
}

func popularJSCatalog(named namedFn, byArg byArgFn, none whyFn) {
	// otplib: authenticator.generate(secret), totp.check(token, secret).
	ol := "npm:otplib#"
	for _, o := range []string{"authenticator", "totp", "hotp"} {
		named(ol+o, hmacSHA1, "tag")
		named(ol+o+".generateSecret", systemRandom, "generate")
		none(ol+o+".keyuri", whyHelperLib)
		none(ol+o+".options", whyHelperLib)
	}
	// otplib 13's functions take the hash in their options:
	// verifySync({ secret, token, algorithm: 'sha256' }).
	for _, f := range []string{"generate", "generateSync", "verify", "verifySync"} {
		byArg(ol+f, 0, otpHash, unresolved("mac"), "tag")
	}
	named(ol+"generateSecret", systemRandom, "generate")
	// speakeasy: speakeasy.totp({ secret, algorithm: 'sha512' }). The
	// options' hash is SHA-1 where they name none (jsLibArgs); options
	// held in a variable fix nothing here.
	sk := "npm:speakeasy#"
	for _, f := range []string{"totp", "hotp", "time", "counter"} {
		byArg(sk+f, 0, otpHash, unresolved("mac"), "tag")
	}
	for _, f := range []string{"generateSecret", "generateSecretASCII", "generate_key", "generate_key_ascii"} {
		named(sk+f, systemRandom, "generate")
	}
	none(sk+"otpauthURL", whyHelperLib)
	// argon2-browser: argon2.hash({ pass, salt, type: argon2.ArgonType.Argon2id }).
	ab := "npm:argon2-browser#"
	byArg(ab+"hash", 0, jsArgon2Type, algorithm("Argon2", "kdf"), "keyderive")
	named(ab+"verify", algorithm("Argon2", "kdf"), "keyderive")
	none(ab+"ArgonType", whyHelperLib)
	none(ab+"unloadRuntime", whyHelperLib)
}

// otpHash reads a one-time password's hash ("sha1", "sha256", "sha512").
func otpHash(s string) (CryptoAsset, bool) {
	if h, ok := parseHashName(strings.Trim(strings.TrimSpace(s), "\"'`")); ok {
		return algorithm("HMAC-"+h.Name, "mac"), true
	}
	return CryptoAsset{}, false
}

func init() {
	cryptoParams["py:passlib.context.CryptContext"] = []string{"schemes", "default", "deprecated"}
	cryptoParams["py:werkzeug.security.generate_password_hash"] = []string{"password", "method", "salt_length"}
	cryptoParams["py:django.contrib.auth.hashers.make_password"] = []string{"password", "salt", "hasher"}
	cryptoParams["py:django.utils.crypto.salted_hmac"] = []string{"key_salt", "value", "secret", "algorithm"}
}

// jvmTypeConstructedOnly: the key is a class of these libraries named with
// no member. Without the compiler pass "new X()" and a field of type X
// have the same key, so the line says which it is.
func jvmTypeConstructedOnly(key string) bool {
	if !strings.HasPrefix(key, "jvm:org.springframework.security.crypto") {
		return false
	}
	i := strings.IndexByte(key, '#')
	return i >= 0 && i+1 < len(key) && !strings.Contains(key[i+1:], ".")
}

// jvmConstantCompared: the reference at col is a constant (KeyPair.RSA)
// compared with a value or used as a case label, which names the algorithm
// without using it.
func jvmConstantCompared(line []rune, col int, key string) bool {
	name := []rune(key[strings.LastIndexAny(key, ".#")+1:])
	if len(name) == 0 || strings.ToUpper(string(name)) != string(name) || !unicode.IsUpper(name[0]) {
		return false
	}
	i := col - 1
	if i < 0 || i+len(name) > len(line) || string(line[i:i+len(name)]) != string(name) {
		return false
	}
	after := strings.TrimSpace(string(line[i+len(name):]))
	before := line[:i]
	for n := len(before); n > 0 && (identRune(before[n-1]) || before[n-1] == '.'); n = len(before) {
		before = before[:n-1]
	}
	b := strings.TrimRight(string(before), " \t")
	return strings.HasPrefix(after, "==") || strings.HasPrefix(after, "!=") || strings.HasSuffix(b, "==") ||
		strings.HasSuffix(b, "!=") || strings.HasSuffix(b, "case") && strings.HasPrefix(after, ":") ||
		strings.HasSuffix(b, "case") && strings.HasPrefix(after, "->")
}
