package core

import (
	"regexp"
	"strconv"
	"strings"
)

// The cryptography catalog: which cryptographic asset each recorded
// reference names, for a CycloneDX CBOM (cbom.go). Every key in the
// cryptography scope (cryptoScope) gets one of four decisions:
//
//   - cryptoNamed: the key itself names the asset (crypto/sha256#New is
//     SHA-256, rsa#SignPSS is RSA-PSS, tls#VersionTLS13 is TLS 1.3);
//   - cryptoByArg: an argument names it (Cipher.getInstance("AES/GCM/
//     NoPadding"), createHash('sha256')); when that argument is not a
//     compile-time constant the site still names an asset, of a known
//     primitive and an unresolved algorithm;
//   - cryptoOperation: a use of an object whose algorithm was chosen where
//     it was made (Cipher.doFinal, AEAD.Seal, Hash.update);
//   - cryptoNotAsset: in a cryptography package but no cryptographic asset
//     (an exception type, a constant-time comparison, ASN.1 encoding).
//
// The first two are CBOM occurrences. A key no rule matches is
// unclassified: the CBOM counts it, and the tests fail on it.
//
// Names follow the patterns of CycloneDX's cryptography registry
// (cryptography-defs.json): SHA-256, AES-256-GCM, RSA-PKCS1-1.5-SHA-256,
// HMAC-SHA-256, ECDSA-P-256-SHA-256, Ed25519, x25519.

type cryptoKind int

const (
	cryptoNamed cryptoKind = iota + 1
	cryptoByArg
	cryptoOperation
	cryptoNotAsset
)

// CryptoAsset is one cryptographic asset, as a CBOM component describes
// it. Two references to equal assets are occurrences of one component.
type CryptoAsset struct {
	// Type: algorithm, certificate, protocol or related-crypto-material.
	Type      string `json:"type"`
	Name      string `json:"name"`
	Primitive string `json:"primitive,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Padding   string `json:"padding,omitempty"`
	Curve     string `json:"curve,omitempty"`
	// Params: the parameter set (a key size: 2048).
	Params string `json:"params,omitempty"`
	// Material: a related-crypto-material type (private-key, secret-key).
	Material string `json:"material,omitempty"`
	// Protocol: a protocol's type (tls, ssh, other) and version.
	Protocol string `json:"protocol,omitempty"`
	Version  string `json:"version,omitempty"`
	// CipherSuite: a TLS cipher suite's IANA name (a protocol asset);
	// its algorithms are assets of their own (tlssuites.go).
	CipherSuite string `json:"cipherSuite,omitempty"`
	// Unresolved: the site names the kind of asset but not which one (an
	// algorithm chosen at run time).
	Unresolved bool `json:"unresolved,omitempty"`
}

// lastArg is the argument that names the algorithm when it comes last,
// after a number of others that varies.
const lastArg = -1

type cryptoRule struct {
	Prefix string
	Kind   cryptoKind
	// Asset: the asset a cryptoNamed key names; for cryptoByArg, the
	// asset when the argument is not a constant or not recognized.
	Asset CryptoAsset
	// Fn: the CycloneDX cryptoFunction the call performs (keygen, sign).
	Fn string
	// Arg: for cryptoByArg, the argument (0-based, or lastArg) and how to
	// read it.
	Arg   int
	Parse func(string) (CryptoAsset, bool)
	// Why: for cryptoOperation and cryptoNotAsset, the reason, as a user
	// reads it.
	Why string
}

// cryptoArgDefault: for a by-argument key, the value the API uses when
// the call leaves the argument out (Node's pbkdf2Sync(p, s, c, len) is
// PBKDF2 with SHA-1).
var cryptoArgDefault = map[string]string{
	"npm:node:crypto#pbkdf2":     "sha1",
	"npm:node:crypto#pbkdf2Sync": "sha1",
	// PyJWT's and python-jose's encode sign with HS256 when no algorithm
	// is given.
	"npm:jsonwebtoken#sign": "HS256",
	"py:jwt#encode":         "HS256",
	"py:jose#jwt.encode":    "HS256",
	"py:jose.jwt#encode":    "HS256",
	"py:jose#jws.sign":      "HS256",
	"py:jose.jws#sign":      "HS256",
}

func algorithm(name, primitive string) CryptoAsset {
	return CryptoAsset{Type: "algorithm", Name: name, Primitive: primitive}
}

var primitiveLabel = map[string]string{
	"hash": "hash", "mac": "MAC", "ae": "AEAD", "block-cipher": "block cipher", "stream-cipher": "stream cipher",
	"signature": "signature", "pke": "public-key encryption", "key-agree": "key agreement", "kdf": "key derivation",
	"drbg": "random bit generator", "kem": "key encapsulation", "xof": "XOF", "other": "algorithm",
}

// unresolved is an asset of a known primitive whose algorithm the site
// does not fix.
func unresolved(primitive string) CryptoAsset {
	return CryptoAsset{Type: "algorithm", Name: "unspecified " + primitiveLabel[primitive], Primitive: primitive, Unresolved: true}
}

func certificate(name string) CryptoAsset { return CryptoAsset{Type: "certificate", Name: name} }

func material(name, kind string) CryptoAsset {
	return CryptoAsset{Type: "related-crypto-material", Name: name, Material: kind}
}

func protocol(name, kind, version string) CryptoAsset {
	n := name
	if version != "" {
		n += " " + version
	}
	return CryptoAsset{Type: "protocol", Name: n, Protocol: kind, Version: version}
}

var x509Certificate = certificate("X.509 certificate")

// systemRandom: the operating system's CSPRNG behind crypto/rand,
// randomBytes and getRandomValues.
var systemRandom = algorithm("system CSPRNG", "drbg")

var tlsProtocol = protocol("TLS", "tls", "")

// classifyCrypto returns the rule for a key in the cryptography scope.
func classifyCrypto(key string) (cryptoRule, bool) {
	// A Serializable type's version number (RSAPrivateKey.serialVersionUID)
	// is a long every key and exception type declares; reading it uses no
	// algorithm.
	if strings.HasPrefix(key, "jvm:") && strings.HasSuffix(key, ".serialVersionUID") {
		return cryptoRule{Prefix: key, Kind: cryptoNotAsset, Why: whySerial}, true
	}
	// jasypt: setAlgorithm on any of its encryptors, digesters and
	// configurations takes a JCA algorithm name.
	if strings.HasPrefix(key, "jvm:org.jasypt") && strings.HasSuffix(key, ".setAlgorithm") {
		return cryptoRule{Prefix: key, Kind: cryptoByArg, Arg: 0, Parse: parseJCAAlgorithm, Asset: unresolved("other")}, true
	}
	key = cryptoRuleKey(key)
	best := -1
	for i, r := range cryptoCatalog {
		if cryptoPrefixMatch(key, r.Prefix) && (best < 0 || len(r.Prefix) > len(cryptoCatalog[best].Prefix)) {
			best = i
		}
	}
	if best >= 0 {
		return cryptoCatalog[best], true
	}
	// A type's own name (a declaration's or a conversion's type, recorded
	// as a reference): the type has rules for its members. It names no
	// asset; one made of it is where a constructor or factory runs.
	if _, member, ok := strings.Cut(key, "#"); ok && member != "" && !strings.Contains(member, ".") {
		for _, r := range cryptoCatalog {
			if strings.HasPrefix(r.Prefix, key+".") {
				if r.Kind == cryptoNotAsset {
					return cryptoRule{Prefix: key, Kind: cryptoNotAsset, Why: r.Why}, true
				}
				return cryptoRule{Prefix: key, Kind: cryptoNotAsset, Why: whyTypeName}, true
			}
		}
	}
	return cryptoRule{}, false
}

// cryptoPrefixMatch is capPrefixMatch, and a prefix ending in "*" matches
// any key that starts with the rest ("go:crypto/rsa#Err*").
func cryptoPrefixMatch(key, prefix string) bool {
	if p, ok := strings.CutSuffix(prefix, "*"); ok {
		return strings.HasPrefix(key, p)
	}
	return capPrefixMatch(key, prefix)
}

// cryptoScope reports a key the CBOM reads: Go's crypto packages and
// golang.org/x/crypto, the JDK's java.security, javax.crypto and
// javax.net.ssl, Node's crypto and tls modules (WebCrypto included),
// Python's cryptography modules (pyCryptoScope), and JWT and JOSE
// libraries (joseScope).
func cryptoScope(key string) bool {
	switch {
	case strings.HasPrefix(key, "go:"):
		pkg, _, _ := strings.Cut(key[3:], "#")
		return pkg == "crypto" || strings.HasPrefix(pkg, "crypto/") ||
			pkg == "golang.org/x/crypto" || strings.HasPrefix(pkg, "golang.org/x/crypto/") || joseScope(key) ||
			popularLibsScope(key)
	case strings.HasPrefix(key, bcPrefix):
		return bcScope(key)
	case strings.HasPrefix(key, "jvm:"):
		pkg, _, _ := strings.Cut(key[4:], "#")
		for _, p := range []string{"java.security", "javax.crypto", "javax.net.ssl"} {
			if pkg == p || strings.HasPrefix(pkg, p+".") {
				return true
			}
		}
		if moreLibsScope(key) || popularLibsScope(key) {
			return true
		}
	case strings.HasPrefix(key, "npm:node:crypto#"), strings.HasPrefix(key, "npm:node:tls#"):
		return true
	}
	return pyCryptoScope(key) || joseScope(key) || popularLibsScope(key)
}

var cryptoCatalog = func() []cryptoRule {
	var r []cryptoRule
	named := func(prefix string, a CryptoAsset, fn string) {
		r = append(r, cryptoRule{Prefix: prefix, Kind: cryptoNamed, Asset: a, Fn: fn})
	}
	byArg := func(prefix string, arg int, parse func(string) (CryptoAsset, bool), fallback CryptoAsset, fn string) {
		r = append(r, cryptoRule{Prefix: prefix, Kind: cryptoByArg, Arg: arg, Parse: parse, Asset: fallback, Fn: fn})
	}
	op := func(prefix, why string) { r = append(r, cryptoRule{Prefix: prefix, Kind: cryptoOperation, Why: why}) }
	none := func(prefix, why string) { r = append(r, cryptoRule{Prefix: prefix, Kind: cryptoNotAsset, Why: why}) }

	goCatalog(named, byArg, op, none)
	goPublicKeyCatalog(named, byArg, op, none)
	goTLSCatalog(named, byArg, op, none)
	goXCatalog(named, byArg, op, none)
	jvmCatalog(named, byArg, op, none)
	bcCatalog(named, byArg, op, none)
	nodeCatalog(named, byArg, op, none)
	pyCatalog(named, byArg, op, none)
	joseCatalog(named, byArg, op, none)
	moreLibsCatalog(named, byArg, op, none)
	popularLibsCatalog(named, byArg, op, none)
	return r
}()

type (
	namedFn func(prefix string, a CryptoAsset, fn string)
	byArgFn func(prefix string, arg int, parse func(string) (CryptoAsset, bool), fallback CryptoAsset, fn string)
	whyFn   func(prefix, why string)
)

const (
	whyMethod       = "a method of an object whose algorithm was chosen where it was made"
	whyKeyPart      = "reads a part of a key or its parameters; the algorithm is named where the key was made or loaded"
	whyError        = "an error or exception type"
	whyFeatureCheck = "a check that the function exists (typeof), not a call"
	whyTypeCheck    = "a type check (isinstance), not a use"
	whyAccessor     = "reads which curve a key is on, no operation with the key"
	whyCompare      = "a constant-time comparison"
	whyEncoding     = "a data-encoding helper, not cryptography"
	whyAccess       = "Java access control (permissions, protection domains), not cryptography"
	whyProviders    = "the provider registry or a list of supported algorithms"
	whySPI          = "a provider's implementation interface (SPI)"
	whyTypeName     = "a type's name; an asset of the type is listed where it is made"
	whyOptions      = "options or details of a call that is classified on its own"
	whyAlias        = "a type alias for data or encodings"
	whySerial       = "a serialization version number, not cryptography"
	whyKeyCodec     = "encodes or decodes a key or certificate whose algorithm was chosen elsewhere"
	whyUnknownAlg   = "a placeholder for an algorithm the library does not recognise, not an algorithm"
	whyHostname     = "checks a host name against the peer's certificate; the certificate is the TLS session's"
	whySuperCtor    = "a subclass's constructor calling its superclass's: the subclass decides what it does"
	whyX509Name     = "a distinguished name or its attributes; the certificate is listed where it is built or parsed"
	whyStatus       = "a status value read off a response, not an operation"
)

// withParams reads an integer argument as the asset's parameter set (a key
// size), naming it as the registry does (RSA-2048).
func withParams(a CryptoAsset) func(string) (CryptoAsset, bool) {
	return func(s string) (CryptoAsset, bool) {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			return CryptoAsset{}, false
		}
		r := a // a copy: a is shared by every call
		r.Params = s
		r.Name += "-" + s
		return r, true
	}
}

func goCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	// crypto: Hash constants name a hash; the interfaces are uses.
	for c, n := range map[string]string{"MD4": "MD4", "MD5": "MD5", "SHA1": "SHA-1", "SHA224": "SHA-224", "SHA256": "SHA-256",
		"SHA384": "SHA-384", "SHA512": "SHA-512", "SHA512_224": "SHA-512/224", "SHA512_256": "SHA-512/256",
		"SHA3_224": "SHA3-224", "SHA3_256": "SHA3-256", "SHA3_384": "SHA3-384", "SHA3_512": "SHA3-512",
		"RIPEMD160": "RIPEMD-160", "BLAKE2s_256": "BLAKE2s-256", "BLAKE2b_256": "BLAKE2b-256", "BLAKE2b_384": "BLAKE2b-384",
		"BLAKE2b_512": "BLAKE2b-512"} {
		named("go:crypto#"+c, algorithm(n, "hash"), "digest")
	}
	named("go:crypto#MD5SHA1", algorithm("MD5-SHA-1", "hash"), "digest")
	for _, t := range []string{"Hash.", "Signer.", "Decrypter.", "SignerOpts.", "PrivateKey", "PublicKey", "DecrypterOpts", "MessageSigner.",
		"Encapsulator.", "Decapsulator."} {
		op("go:crypto#"+t, whyMethod)
	}
	none("go:crypto#RegisterHash", whyProviders)
	named("go:crypto#SignMessage", unresolved("signature"), "sign")

	// Hash packages: the function names the variant.
	for p, n := range map[string]string{"md5": "MD5", "sha1": "SHA-1"} {
		named("go:crypto/"+p+"#", algorithm(n, "hash"), "digest")
	}
	named("go:crypto/sha256#", algorithm("SHA-256", "hash"), "digest")
	for _, f := range []string{"New224", "Sum224", "Size224"} {
		named("go:crypto/sha256#"+f, algorithm("SHA-224", "hash"), "digest")
	}
	named("go:crypto/sha512#", algorithm("SHA-512", "hash"), "digest")
	for f, n := range map[string]string{"New384": "SHA-384", "Sum384": "SHA-384", "Size384": "SHA-384",
		"New512_224": "SHA-512/224", "Sum512_224": "SHA-512/224", "Size224": "SHA-512/224",
		"New512_256": "SHA-512/256", "Sum512_256": "SHA-512/256", "Size256": "SHA-512/256"} {
		named("go:crypto/sha512#"+f, algorithm(n, "hash"), "digest")
	}
	goSHA3 := func(pkg string) {
		for _, b := range []string{"224", "256", "384", "512"} {
			for _, f := range []string{"New", "Sum"} {
				named(pkg+f+b, algorithm("SHA3-"+b, "hash"), "digest")
			}
		}
		for _, b := range []string{"128", "256"} {
			for _, f := range []string{"NewSHAKE", "SumSHAKE", "NewShake", "ShakeSum"} {
				named(pkg+f+b, algorithm("SHAKE"+b, "xof"), "digest")
			}
			for _, f := range []string{"NewCSHAKE", "NewCShake"} {
				named(pkg+f+b, algorithm("cSHAKE"+b, "xof"), "digest")
			}
		}
		named(pkg, unresolved("hash"), "digest")
		for _, t := range []string{"SHA3.", "SHAKE.", "ShakeHash."} {
			op(pkg+t, whyMethod)
		}
	}
	goSHA3("go:crypto/sha3#")

	// The hash is an argument: a constructor (sha256.New) the index
	// records by the reference that names it.
	named("go:crypto/hmac#", algorithm("HMAC", "mac"), "tag")
	byArg("go:crypto/hmac#New", 0, hmacOf, algorithm("HMAC", "mac"), "tag")
	none("go:crypto/hmac#Equal", whyCompare)
	named("go:crypto/hkdf#", algorithm("HKDF", "kdf"), "keyderive")
	for _, f := range []string{"Extract", "Expand", "Key"} {
		byArg("go:crypto/hkdf#"+f, 0, hkdfOf, algorithm("HKDF", "kdf"), "keyderive")
	}
	named("go:crypto/pbkdf2#", algorithm("PBKDF2", "kdf"), "keyderive")
	byArg("go:crypto/pbkdf2#Key", 0, pbkdf2Of, algorithm("PBKDF2", "kdf"), "keyderive")

	// Ciphers.
	named("go:crypto/aes#", algorithm("AES", "block-cipher"), "")
	named("go:crypto/des#", algorithm("DES", "block-cipher"), "")
	named("go:crypto/des#NewTripleDESCipher", algorithm("3DES", "block-cipher"), "")
	named("go:crypto/rc4#", algorithm("RC4", "stream-cipher"), "")
	op("go:crypto/rc4#Cipher.", whyMethod)
	for f, m := range map[string]string{"NewGCM": "gcm", "NewGCMWithNonceSize": "gcm", "NewGCMWithTagSize": "gcm",
		"NewGCMWithRandomNonce": "gcm", "NewCBCEncrypter": "cbc", "NewCBCDecrypter": "cbc", "NewCTR": "ctr",
		"NewCFBEncrypter": "cfb", "NewCFBDecrypter": "cfb", "NewOFB": "ofb"} {
		prim := "block-cipher"
		if m == "gcm" {
			prim = "ae"
		}
		a := CryptoAsset{Type: "algorithm", Name: strings.ToUpper(m), Primitive: prim, Mode: m, Unresolved: true}
		fn := ""
		if strings.HasSuffix(f, "Encrypter") {
			fn = "encrypt"
		} else if strings.HasSuffix(f, "Decrypter") {
			fn = "decrypt"
		}
		// The block cipher is the argument: AES-256-GCM when it comes
		// from aes.NewCipher over a 32-byte key.
		byArg("go:crypto/cipher#"+f, 0, blockMode(m), a, fn)
	}
	for _, t := range []string{"AEAD.", "Block.", "BlockMode.", "Stream.", "StreamReader", "StreamWriter"} {
		op("go:crypto/cipher#"+t, whyMethod)
	}
}

// goPublicKeyCatalog: RSA, ECDSA, Ed25519, DSA, ECDH, elliptic curves,
// ML-KEM and ML-DSA, HPKE, crypto/rand and crypto/subtle.
func goPublicKeyCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	rsa := algorithm("RSA", "pke")
	named("go:crypto/rsa#", rsa, "")
	byArg("go:crypto/rsa#GenerateKey", 1, withParams(rsa), rsa, "keygen")
	byArg("go:crypto/rsa#GenerateMultiPrimeKey", 2, withParams(rsa), rsa, "keygen")
	// The hash is an argument: a crypto.Hash constant, or for OAEP a
	// hash.Hash an earlier call made.
	pkcs1 := CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "signature", Padding: "pkcs1v15"}
	pss := algorithm("RSA-PSS", "signature")
	oaep := CryptoAsset{Type: "algorithm", Name: "RSA-OAEP", Primitive: "pke", Padding: "oaep"}
	byArg("go:crypto/rsa#SignPKCS1v15", 2, withGoHash(pkcs1), algorithm("RSA-PKCS1-1.5", "signature"), "sign")
	byArg("go:crypto/rsa#VerifyPKCS1v15", 1, withGoHash(pkcs1), algorithm("RSA-PKCS1-1.5", "signature"), "verify")
	byArg("go:crypto/rsa#SignPSS", 2, withGoHash(pss), pss, "sign")
	byArg("go:crypto/rsa#VerifyPSS", 1, withGoHash(pss), pss, "verify")
	for f, fn := range map[string]string{"PSSOptions": "sign", "PSSSaltLengthAuto": "sign", "PSSSaltLengthEqualsHash": "sign"} {
		named("go:crypto/rsa#"+f, pss, fn)
	}
	byArg("go:crypto/rsa#EncryptOAEP", 0, withGoHash(oaep), algorithm("RSA-OAEP", "pke"), "encrypt")
	byArg("go:crypto/rsa#DecryptOAEP", 0, withGoHash(oaep), algorithm("RSA-OAEP", "pke"), "decrypt")
	named("go:crypto/rsa#OAEPOptions", algorithm("RSA-OAEP", "pke"), "decrypt")
	for f, fn := range map[string]string{"EncryptPKCS1v15": "encrypt", "DecryptPKCS1v15": "decrypt",
		"DecryptPKCS1v15SessionKey": "decrypt", "PKCS1v15DecryptOptions": "decrypt"} {
		named("go:crypto/rsa#"+f, CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "pke", Padding: "pkcs1v15"}, fn)
	}
	none("go:crypto/rsa#Err*", whyError)

	named("go:crypto/ecdsa#", algorithm("ECDSA", "signature"), "")
	for f, fn := range map[string]string{"Sign": "sign", "SignASN1": "sign", "Verify": "verify",
		"VerifyASN1": "verify", "PrivateKey.Sign": "sign"} {
		named("go:crypto/ecdsa#"+f, algorithm("ECDSA", "signature"), fn)
	}
	// The curve is the argument: ECDSA-P-256 from elliptic.P256().
	byArg("go:crypto/ecdsa#GenerateKey", 0, onCurve("ECDSA", "signature"), algorithm("ECDSA", "signature"), "keygen")
	named("go:crypto/ed25519#", algorithm("Ed25519", "signature"), "")
	for f, fn := range map[string]string{"GenerateKey": "keygen", "NewKeyFromSeed": "keygen", "Sign": "sign",
		"PrivateKey.Sign": "sign", "Verify": "verify", "VerifyWithOptions": "verify"} {
		named("go:crypto/ed25519#"+f, algorithm("Ed25519", "signature"), fn)
	}
	named("go:crypto/dsa#", algorithm("DSA", "signature"), "")
	for c, n := range map[string]string{"L1024N160": "1024", "L2048N224": "2048", "L2048N256": "2048", "L3072N256": "3072"} {
		named("go:crypto/dsa#"+c, CryptoAsset{Type: "algorithm", Name: "DSA-" + n, Primitive: "signature", Params: n}, "keygen")
	}
	for f, fn := range map[string]string{"GenerateKey": "keygen", "GenerateParameters": "keygen", "Sign": "sign", "Verify": "verify"} {
		named("go:crypto/dsa#"+f, algorithm("DSA", "signature"), fn)
	}
	none("go:crypto/dsa#Err*", whyError)

	// ECDH: the curve functions name the group.
	ecdh := algorithm("ECDH", "key-agree")
	named("go:crypto/ecdh#", ecdh, "")
	for f, c := range map[string]string{"P256": "P-256", "P384": "P-384", "P521": "P-521"} {
		named("go:crypto/ecdh#"+f, CryptoAsset{Type: "algorithm", Name: "ECDH-" + c, Primitive: "key-agree", Curve: c}, "")
	}
	named("go:crypto/ecdh#X25519", CryptoAsset{Type: "algorithm", Name: "x25519", Primitive: "key-agree", Curve: "Curve25519"}, "")
	for _, t := range []string{"Curve.", "PrivateKey.", "PublicKey."} {
		named("go:crypto/ecdh#"+t, ecdh, "")
	}
	named("go:crypto/ecdh#Curve.GenerateKey", ecdh, "keygen")
	// The key's curve, read (k.Curve() == ecdh.X25519(), a message): no
	// operation with the key.
	op("go:crypto/ecdh#PrivateKey.Curve", whyAccessor)
	op("go:crypto/ecdh#PublicKey.Curve", whyAccessor)
	// An ECDSA key turned into an ECDH key: key agreement follows.
	named("go:crypto/ecdsa#PrivateKey.ECDH", ecdh, "")
	named("go:crypto/ecdsa#PublicKey.ECDH", ecdh, "")

	// crypto/elliptic: a curve for ECDSA or ECDH.
	for f, c := range map[string]string{"P224": "P-224", "P256": "P-256", "P384": "P-384", "P521": "P-521"} {
		named("go:crypto/elliptic#"+f, CryptoAsset{Type: "algorithm", Name: "EC-" + c, Primitive: "other", Curve: c}, "")
	}
	for _, t := range []string{"Curve.", "CurveParams.", "Marshal", "MarshalCompressed", "Unmarshal", "UnmarshalCompressed", "GenerateKey"} {
		op("go:crypto/elliptic#"+t, "elliptic-curve arithmetic on a curve chosen elsewhere")
	}

	// ML-KEM.
	for _, b := range []string{"768", "1024"} {
		a := algorithm("ML-KEM-"+b, "kem")
		for _, f := range []string{"GenerateKey", "NewDecapsulationKey", "NewEncapsulationKey", "DecapsulationKey", "EncapsulationKey"} {
			named("go:crypto/mlkem#"+f+b, a, map[bool]string{true: "keygen", false: ""}[strings.HasPrefix(f, "Generate") || strings.HasPrefix(f, "New")])
		}
		named("go:crypto/mlkem#EncapsulationKey"+b+".Encapsulate", a, "encapsulate")
		named("go:crypto/mlkem#DecapsulationKey"+b+".Decapsulate", a, "decapsulate")
	}
	named("go:crypto/mlkem#", unresolved("kem"), "")
	named("go:crypto/mlkem/mlkemtest#", unresolved("kem"), "encapsulate")
	for _, b := range []string{"768", "1024"} {
		named("go:crypto/mlkem/mlkemtest#Encapsulate"+b, algorithm("ML-KEM-"+b, "kem"), "encapsulate")
	}
	named("go:crypto/mldsa#", algorithm("ML-DSA", "signature"), "")
	for _, p := range []string{"44", "65", "87"} {
		// The parameter set: mldsa.MLDSA65().
		named("go:crypto/mldsa#MLDSA"+p, CryptoAsset{Type: "algorithm", Name: "ML-DSA-" + p, Primitive: "signature", Params: p}, "")
	}
	named("go:crypto/hpke#", algorithm("HPKE", "pke"), "")

	named("go:crypto/rand#", systemRandom, "generate")
	none("go:crypto/subtle#", whyCompare)
	none("go:crypto/subtle#XORBytes", "byte-slice XOR")
	none("go:crypto/subtle#WithDataIndependentTiming", "a timing-mode switch")
	none("go:crypto/fips140#", "a FIPS 140 mode switch or query")
	none("go:crypto/boring#", "a FIPS 140 mode query")
}

// goTLSCatalog: crypto/tls and crypto/x509, where constants name the
// protocol versions, signature schemes, groups and key encodings.
func goTLSCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	named("go:crypto/tls#", tlsProtocol, "")
	for c, v := range map[string]string{"VersionTLS10": "1.0", "VersionTLS11": "1.1", "VersionTLS12": "1.2", "VersionTLS13": "1.3"} {
		named("go:crypto/tls#"+c, protocol("TLS", "tls", v), "")
	}
	named("go:crypto/tls#VersionSSL30", protocol("SSL", "tls", "3.0"), "")
	// The cipher-suite constants: TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256.
	for _, c := range goTLSSuiteConstants {
		if s, ok := lookupTLSSuite(c); ok {
			named("go:crypto/tls#"+c, s.asset(), "")
		}
	}
	// TLS_FALLBACK_SCSV is not a cipher suite: it is TLS's downgrade
	// protection, so its site names TLS (the crypto/tls prefix rule).
	op("go:crypto/tls#Conn.", "a method of a TLS connection")
	op("go:crypto/tls#ConnectionState.", "a method of a TLS connection's state")
	op("go:crypto/tls#QUICConn.", "a method of a TLS connection")
	none("go:crypto/tls#RecordHeaderError", whyError)
	none("go:crypto/tls#AlertError", whyError)
	none("go:crypto/tls#CertificateVerificationError", whyError)
	none("go:crypto/tls#ECHRejectionError", whyError)
	named("go:crypto/tls#LoadX509KeyPair", x509Certificate, "")
	named("go:crypto/tls#X509KeyPair", x509Certificate, "")
	for c, n := range map[string]string{
		"PKCS1WithSHA1": "RSA-PKCS1-1.5-SHA-1", "PKCS1WithSHA256": "RSA-PKCS1-1.5-SHA-256", "PKCS1WithSHA384": "RSA-PKCS1-1.5-SHA-384",
		"PKCS1WithSHA512": "RSA-PKCS1-1.5-SHA-512", "PSSWithSHA256": "RSA-PSS-SHA-256", "PSSWithSHA384": "RSA-PSS-SHA-384",
		"PSSWithSHA512": "RSA-PSS-SHA-512", "ECDSAWithP256AndSHA256": "ECDSA-P-256-SHA-256", "ECDSAWithP384AndSHA384": "ECDSA-P-384-SHA-384",
		"ECDSAWithP521AndSHA512": "ECDSA-P-521-SHA-512", "ECDSAWithSHA1": "ECDSA-SHA-1", "Ed25519": "Ed25519"} {
		named("go:crypto/tls#"+c, algorithm(n, "signature"), "")
	}
	for c, n := range map[string][2]string{"CurveP256": {"ECDH-P-256", "P-256"}, "CurveP384": {"ECDH-P-384", "P-384"},
		"CurveP521": {"ECDH-P-521", "P-521"}, "X25519": {"x25519", "Curve25519"}} {
		named("go:crypto/tls#"+c, CryptoAsset{Type: "algorithm", Name: n[0], Primitive: "key-agree", Curve: n[1]}, "")
	}
	named("go:crypto/tls#X25519MLKEM768", algorithm("X25519MLKEM768", "kem"), "")
	named("go:crypto/tls#SecP256r1MLKEM768", algorithm("SecP256r1MLKEM768", "kem"), "")
	named("go:crypto/tls#SecP384r1MLKEM1024", algorithm("SecP384r1MLKEM1024", "kem"), "")

	// X.509.
	named("go:crypto/x509#", x509Certificate, "")
	named("go:crypto/x509/pkix#", x509Certificate, "")
	for _, t := range []string{"Name", "AttributeTypeAndValue", "AttributeTypeAndValueSET", "RDNSequence", "RelativeDistinguishedNameSET"} {
		none("go:crypto/x509/pkix#"+t, whyX509Name)
	}
	for c, n := range map[string]string{
		"MD2WithRSA": "RSA-PKCS1-1.5-MD2", "MD5WithRSA": "RSA-PKCS1-1.5-MD5", "SHA1WithRSA": "RSA-PKCS1-1.5-SHA-1",
		"SHA256WithRSA": "RSA-PKCS1-1.5-SHA-256", "SHA384WithRSA": "RSA-PKCS1-1.5-SHA-384", "SHA512WithRSA": "RSA-PKCS1-1.5-SHA-512",
		"SHA256WithRSAPSS": "RSA-PSS-SHA-256", "SHA384WithRSAPSS": "RSA-PSS-SHA-384", "SHA512WithRSAPSS": "RSA-PSS-SHA-512",
		"ECDSAWithSHA1": "ECDSA-SHA-1", "ECDSAWithSHA256": "ECDSA-SHA-256", "ECDSAWithSHA384": "ECDSA-SHA-384",
		"ECDSAWithSHA512": "ECDSA-SHA-512", "DSAWithSHA1": "DSA-SHA-1", "DSAWithSHA256": "DSA-SHA-256", "PureEd25519": "Ed25519"} {
		named("go:crypto/x509#"+c, algorithm(n, "signature"), "")
	}
	for c, a := range map[string]CryptoAsset{"RSA": algorithm("RSA", "pke"), "DSA": algorithm("DSA", "signature"),
		"ECDSA": algorithm("ECDSA", "signature"), "Ed25519": algorithm("Ed25519", "signature")} {
		named("go:crypto/x509#"+c, a, "")
	}
	for _, c := range []string{"UnknownSignatureAlgorithm", "UnknownPublicKeyAlgorithm"} {
		none("go:crypto/x509#"+c, whyUnknownAlg)
	}
	// Legacy encrypted PEM blocks hold private keys, not certificates.
	named("go:crypto/x509#DecryptPEMBlock", material("private key", "private-key"), "")
	named("go:crypto/x509#EncryptPEMBlock", material("private key", "private-key"), "")
	op("go:crypto/x509#IsEncryptedPEMBlock", whyOptions)
	// Key usages: options of the certificate a template makes.
	op("go:crypto/x509#ExtKeyUsage*", whyOptions)
	op("go:crypto/x509#KeyUsage*", whyOptions)
	for f, a := range map[string]CryptoAsset{
		"ParsePKCS1PrivateKey": material("RSA private key", "private-key"), "MarshalPKCS1PrivateKey": material("RSA private key", "private-key"),
		"ParsePKCS1PublicKey": material("RSA public key", "public-key"), "MarshalPKCS1PublicKey": material("RSA public key", "public-key"),
		"ParsePKCS8PrivateKey": material("private key", "private-key"), "MarshalPKCS8PrivateKey": material("private key", "private-key"),
		"ParseECPrivateKey": material("EC private key", "private-key"), "MarshalECPrivateKey": material("EC private key", "private-key"),
		"ParsePKIXPublicKey": material("public key", "public-key"), "MarshalPKIXPublicKey": material("public key", "public-key")} {
		named("go:crypto/x509#"+f, a, "")
	}
	for c, a := range map[string]CryptoAsset{"PEMCipherDES": algorithm("DES-CBC", "block-cipher"),
		"PEMCipher3DES": algorithm("3DES-CBC", "block-cipher"), "PEMCipherAES128": algorithm("AES-128-CBC", "block-cipher"),
		"PEMCipherAES192": algorithm("AES-192-CBC", "block-cipher"), "PEMCipherAES256": algorithm("AES-256-CBC", "block-cipher")} {
		a.Mode = "cbc"
		named("go:crypto/x509#"+c, a, "")
	}
	for _, e := range []string{"CertificateInvalidError", "HostnameError", "UnknownAuthorityError", "SystemRootsError",
		"ConstraintViolationError", "UnhandledCriticalExtension", "InsecureAlgorithmError", "ErrUnsupportedAlgorithm",
		"IncorrectPasswordError"} {
		none("go:crypto/x509#"+e, whyError)
	}
}

func goXCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	x := "go:golang.org/x/crypto/"
	named(x+"chacha20poly1305#", algorithm("ChaCha20-Poly1305", "ae"), "")
	for _, f := range []string{"NewX", "NonceSizeX"} {
		named(x+"chacha20poly1305#"+f, algorithm("XChaCha20-Poly1305", "ae"), "")
	}
	named(x+"chacha20#", algorithm("ChaCha20", "stream-cipher"), "")
	op(x+"chacha20#Cipher.", whyMethod)
	named(x+"poly1305#", algorithm("Poly1305", "mac"), "tag")
	op(x+"poly1305#MAC.", whyMethod)
	named(x+"salsa20#", algorithm("Salsa20", "stream-cipher"), "")
	named(x+"salsa20/salsa#", algorithm("Salsa20", "stream-cipher"), "")
	named(x+"nacl/secretbox#", algorithm("XSalsa20-Poly1305", "ae"), "")
	named(x+"nacl/box#", algorithm("NaCl-box-x25519-XSalsa20-Poly1305", "pke"), "")
	named(x+"nacl/sign#", algorithm("Ed25519", "signature"), "")
	named(x+"nacl/auth#", algorithm("HMAC-SHA-512/256", "mac"), "tag")
	named(x+"curve25519#", CryptoAsset{Type: "algorithm", Name: "x25519", Primitive: "key-agree", Curve: "Curve25519"}, "")
	named(x+"ed25519#", algorithm("Ed25519", "signature"), "")
	named(x+"hkdf#", algorithm("HKDF", "kdf"), "keyderive")
	for _, f := range []string{"New", "Extract", "Expand"} {
		byArg(x+"hkdf#"+f, 0, hkdfOf, algorithm("HKDF", "kdf"), "keyderive")
	}
	named(x+"pbkdf2#", algorithm("PBKDF2", "kdf"), "keyderive")
	byArg(x+"pbkdf2#Key", 4, pbkdf2Of, algorithm("PBKDF2", "kdf"), "keyderive")
	named(x+"scrypt#", algorithm("scrypt", "kdf"), "keyderive")
	named(x+"argon2#", algorithm("Argon2i", "kdf"), "keyderive")
	named(x+"argon2#IDKey", algorithm("Argon2id", "kdf"), "keyderive")
	named(x+"bcrypt#", algorithm("bcrypt", "kdf"), "keyderive")
	none(x+"bcrypt#Err*", whyError)
	none(x+"bcrypt#InvalidCostError", whyError)
	none(x+"bcrypt#InvalidHashPrefixError", whyError)
	none(x+"bcrypt#HashVersionTooNewError", whyError)
	named(x+"blake2b#", algorithm("BLAKE2b-512", "hash"), "digest")
	for _, b := range []string{"256", "384"} {
		named(x+"blake2b#New"+b, algorithm("BLAKE2b-"+b, "hash"), "digest")
		named(x+"blake2b#Sum"+b, algorithm("BLAKE2b-"+b, "hash"), "digest")
		named(x+"blake2b#Size"+b, algorithm("BLAKE2b-"+b, "hash"), "digest")
	}
	named(x+"blake2b#NewXOF", algorithm("BLAKE2Xb", "xof"), "digest")
	named(x+"blake2s#", algorithm("BLAKE2s-256", "hash"), "digest")
	named(x+"blake2s#New128", algorithm("BLAKE2s-128", "mac"), "tag")
	named(x+"blake2s#NewXOF", algorithm("BLAKE2Xs", "xof"), "digest")
	op(x+"blake2b#XOF.", whyMethod)
	op(x+"blake2s#XOF.", whyMethod)
	named(x+"md4#", algorithm("MD4", "hash"), "digest")
	named(x+"ripemd160#", algorithm("RIPEMD-160", "hash"), "digest")
	named(x+"blowfish#", algorithm("Blowfish", "block-cipher"), "")
	named(x+"twofish#", algorithm("Twofish", "block-cipher"), "")
	named(x+"cast5#", algorithm("CAST5", "block-cipher"), "")
	named(x+"tea#", algorithm("TEA", "block-cipher"), "")
	named(x+"xtea#", algorithm("XTEA", "block-cipher"), "")
	named(x+"xts#", CryptoAsset{Type: "algorithm", Name: "XTS", Primitive: "block-cipher", Mode: "other", Unresolved: true}, "")
	named(x+"sha3#", unresolved("hash"), "digest")
	for _, b := range []string{"224", "256", "384", "512"} {
		named(x+"sha3#New"+b, algorithm("SHA3-"+b, "hash"), "digest")
		named(x+"sha3#Sum"+b, algorithm("SHA3-"+b, "hash"), "digest")
		named(x+"sha3#NewLegacyKeccak"+b, algorithm("Keccak-"+b, "hash"), "digest")
	}
	for _, b := range []string{"128", "256"} {
		for _, f := range []string{"NewShake", "ShakeSum"} {
			named(x+"sha3#"+f+b, algorithm("SHAKE"+b, "xof"), "digest")
		}
		named(x+"sha3#NewCShake"+b, algorithm("cSHAKE"+b, "xof"), "digest")
	}
	op(x+"sha3#ShakeHash.", whyMethod)
	named(x+"ocsp#", x509Certificate, "")
	named(x+"pkcs12#", material("PKCS#12 key store", "key"), "")
	named(x+"ssh#", protocol("SSH", "ssh", ""), "")
	for _, e := range []string{"PassphraseMissingError", "ExitError", "ExitMissingError", "OpenChannelError",
		"ServerAuthError", "PartialSuccessError"} {
		none(x+"ssh#"+e, whyError)
	}
	// Keys read, written and wrapped: no connection, and the key's
	// algorithm is in the key.
	for _, f := range []string{"NewPublicKey", "MarshalAuthorizedKey", "ParseAuthorizedKey", "ParsePublicKey", "ParseKnownHosts",
		"ParsePrivateKey", "ParsePrivateKeyWithPassphrase", "ParseRawPrivateKey", "ParseRawPrivateKeyWithPassphrase",
		"MarshalPrivateKey", "MarshalPrivateKeyWithPassphrase", "NewSignerFromKey", "NewSignerFromSigner",
		"NewCertSigner", "Marshal", "Unmarshal", "PublicKey.", "CryptoPublicKey."} {
		none(x+"ssh#"+f, whyKeyCodec)
	}
	named(x+"ssh#ParseDSAPrivateKey", algorithm("DSA", "signature"), "")
	named(x+"ssh#FingerprintSHA256", algorithm("SHA-256", "hash"), "digest")
	named(x+"ssh#FingerprintLegacyMD5", algorithm("MD5", "hash"), "digest")
	named(x+"ssh/agent#", protocol("SSH", "ssh", ""), "")
	named(x+"ssh/knownhosts#", protocol("SSH", "ssh", ""), "")
	none(x+"ssh/terminal#", "terminal handling, not cryptography")
	named(x+"acme#", protocol("ACME", "other", ""), "")
	named(x+"acme/autocert#", protocol("ACME", "other", ""), "")
	openpgp := protocol("OpenPGP", "other", "")
	named(x+"openpgp#", openpgp, "")
	named(x+"openpgp/*", openpgp, "")
	none(x+"openpgp/armor#", whyEncoding)
	none(x+"openpgp/errors#", whyError)
	named(x+"openpgp/elgamal#", algorithm("ElGamal", "pke"), "")
	named(x+"openpgp/elgamal#Encrypt", algorithm("ElGamal", "pke"), "encrypt")
	named(x+"openpgp/elgamal#Decrypt", algorithm("ElGamal", "pke"), "decrypt")
	named(x+"openpgp/s2k#", algorithm("OpenPGP-S2K", "kdf"), "keyderive")
	pk := x + "openpgp/packet#"
	for c, a := range map[string]CryptoAsset{"Cipher3DES": algorithm("3DES", "block-cipher"), "CipherCAST5": algorithm("CAST5", "block-cipher"),
		"CipherAES128": algorithm("AES-128", "block-cipher"), "CipherAES192": algorithm("AES-192", "block-cipher"),
		"CipherAES256": algorithm("AES-256", "block-cipher"), "PubKeyAlgoRSA": algorithm("RSA", "pke"),
		"PubKeyAlgoRSAEncryptOnly": algorithm("RSA", "pke"), "PubKeyAlgoRSASignOnly": algorithm("RSA", "signature"),
		"PubKeyAlgoElGamal": algorithm("ElGamal", "pke"), "PubKeyAlgoDSA": algorithm("DSA", "signature"),
		"PubKeyAlgoECDH": algorithm("ECDH", "key-agree"), "PubKeyAlgoECDSA": algorithm("ECDSA", "signature"),
		"NewRSAPrivateKey": material("RSA private key", "private-key"), "NewRSAPublicKey": material("RSA public key", "public-key"),
		"NewDSAPrivateKey": material("DSA private key", "private-key"), "NewDSAPublicKey": material("DSA public key", "public-key"),
		"NewECDSAPrivateKey": material("ECDSA private key", "private-key"), "NewECDSAPublicKey": material("ECDSA public key", "public-key"),
		"NewElGamalPrivateKey": material("ElGamal private key", "private-key"), "NewElGamalPublicKey": material("ElGamal public key", "public-key"),
		"NewOCFBEncrypter": {Type: "algorithm", Name: "OCFB", Primitive: "block-cipher", Mode: "cfb", Unresolved: true},
		"NewOCFBDecrypter": {Type: "algorithm", Name: "OCFB", Primitive: "block-cipher", Mode: "cfb", Unresolved: true}} {
		named(pk+c, a, "")
	}
	for _, c := range []string{"BestCompression", "BestSpeed", "DefaultCompression", "NoCompression", "CompressionNone",
		"CompressionZIP", "CompressionZLIB", "CompressionAlgo", "CompressionConfig", "Compressed", "SerializeCompressed",
		"LiteralData", "SerializeLiteral", "UserId", "NewUserId", "UserAttribute", "NewUserAttribute", "NewUserAttributePhoto",
		"UserAttrImageSubpacket", "OpaquePacket", "OpaqueReader", "NewOpaqueReader", "OpaqueSubpacket", "OpaqueSubpackets",
		"Reader", "NewReader", "Read", "Packet"} {
		none(pk+c, "OpenPGP message framing or compression, not cryptography")
	}
	named(x+"bn256#", algorithm("BN256", "other"), "")
	named(x+"x509roots/*", x509Certificate, "")
	named(x+"otr#", protocol("OTR", "other", ""), "")
	none(x+"cryptobyte#", whyEncoding)
	none(x+"cryptobyte/asn1#", whyEncoding)
	none(x+"internal/*", "an internal package")
}

// The JCA's getInstance factories take the algorithm as their first
// argument; their other methods use the object they made.
func jvmCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	s, c := "jvm:java.security#", "jvm:javax.crypto#"
	byArg(s+"MessageDigest.getInstance", 0, parseHashName, unresolved("hash"), "digest")
	op(s+"MessageDigest.", whyMethod)
	none(s+"MessageDigest.isEqual", whyCompare)
	byArg(s+"Signature.getInstance", 0, parseJCASignature, unresolved("signature"), "")
	op(s+"Signature.", whyMethod)
	byArg(s+"KeyPairGenerator.getInstance", 0, parseJCAAlgorithm, unresolved("other"), "keygen")
	op(s+"KeyPairGenerator.", whyMethod)
	byArg(s+"KeyFactory.getInstance", 0, parseJCAAlgorithm, unresolved("other"), "")
	op(s+"KeyFactory.", whyMethod)
	byArg(s+"AlgorithmParameters.getInstance", 0, parseJCAAlgorithm, unresolved("other"), "")
	op(s+"AlgorithmParameters.", whyMethod)
	byArg(s+"AlgorithmParameterGenerator.getInstance", 0, parseJCAAlgorithm, unresolved("other"), "")
	op(s+"AlgorithmParameterGenerator.", whyMethod)
	keyStore := material("key store", "key")
	byArg(s+"KeyStore.getInstance", 0, parseKeyStore, keyStore, "")
	named(s+"KeyStore.getDefaultType", keyStore, "")
	op(s+"KeyStore.", "a method of a key store, or one of its entries")
	named(s+"SecureRandom.SecureRandom", algorithm("SecureRandom", "drbg"), "generate")
	byArg(s+"SecureRandom.getInstance", 0, parseSecureRandom, algorithm("SecureRandom", "drbg"), "generate")
	named(s+"SecureRandom.getInstanceStrong", algorithm("SecureRandom-strong", "drbg"), "generate")
	op(s+"SecureRandom.", whyMethod)
	for _, t := range []string{"Key.", "PrivateKey.", "PublicKey.", "KeyPair.", "KeyPair.KeyPair", "Signer.", "Identity."} {
		op(s+t, whyMethod)
	}
	for _, t := range []string{"AccessController.", "AccessControlContext.", "ProtectionDomain.", "CodeSource.", "Permission.",
		"Permissions.", "BasicPermission.", "AllPermission.", "Policy.", "PrivilegedAction.", "PrivilegedExceptionAction.",
		"PrivilegedActionException.", "Principal.", "SecureClassLoader.", "DomainCombiner.", "CodeSigner.", "Timestamp.",
		"PermissionCollection.", "UnresolvedPermission.", "SecurityPermission.", "Guard.", "GuardedObject."} {
		none(s+t, whyAccess)
	}
	for _, t := range []string{"Security.", "Provider.", "AuthProvider."} {
		none(s+t, whyProviders)
	}
	for _, t := range []string{"AlgorithmParameterGeneratorSpi", "AlgorithmParametersSpi", "KeyFactorySpi", "KeyPairGeneratorSpi",
		"KeyStoreSpi", "MessageDigestSpi", "PolicySpi", "SecureRandomSpi", "SignatureSpi"} {
		none(s+t, whySPI)
	}
	for _, t := range []string{"CipherSpi", "ExemptionMechanismSpi", "KDFSpi", "KEMSpi", "KeyAgreementSpi", "KeyGeneratorSpi",
		"MacSpi", "SecretKeyFactorySpi"} {
		none(c+t, whySPI)
	}
	none(s+"AlgorithmConstraints", "an algorithm-constraints policy, not a use")
	none(s+"CryptoPrimitive", "names a kind of primitive, for algorithm constraints")
	none(s+"IdentityScope", whyAccess)
	for _, t := range []string{"DigestInputStream", "DigestOutputStream", "SignedObject", "AsymmetricKey", "BinaryEncodable",
		"SecureRandomParameters", "Certificate", "DrbgParameters"} {
		op(s+t, whyMethod)
	}
	for _, t := range []string{"DomainLoadStoreParameter", "URIParameter", "PKCS12Attribute"} {
		op(s+t, "a key store's parameter or attribute")
	}
	for _, t := range []string{"KeyRep", "PEM", "PEMDecoder", "PEMEncoder"} {
		op(s+t, whyKeyCodec)
	}
	for _, e := range []string{"GeneralSecurityException", "NoSuchAlgorithmException", "NoSuchProviderException",
		"InvalidKeyException", "KeyException", "KeyStoreException", "KeyManagementException", "SignatureException",
		"InvalidAlgorithmParameterException", "InvalidParameterException", "DigestException", "UnrecoverableKeyException",
		"UnrecoverableEntryException", "ProviderException", "AccessControlException", "InvalidKeySpecException"} {
		none(s+e+".", whyError)
	}
	// java.security.interfaces and .spec: the type names the algorithm.
	in := "jvm:java.security.interfaces#"
	sp := "jvm:java.security.spec#"
	for t, a := range map[string]CryptoAsset{"RSA*": algorithm("RSA", "pke"), "EC*": algorithm("EC", "other"),
		"DSA*": algorithm("DSA", "signature"), "EdEC*": algorithm("EdDSA", "signature"), "XEC*": algorithm("XDH", "key-agree")} {
		named(in+t, a, "")
		named(sp+t, a, "")
	}
	named(sp+"EllipticCurve", algorithm("EC", "other"), "")
	// A key's or spec's getter (RSAKey.getModulus, ECPublicKey.getW) reads
	// a part of a key made or loaded elsewhere, where its algorithm is
	// named: an operation, not another use of the algorithm. Reviewers
	// judged these sites, mostly test assertions, as no RSA or EC use.
	for pkg, types := range map[string]string{
		in: "DSAKey DSAParams DSAPrivateKey DSAPublicKey ECKey ECPrivateKey ECPublicKey EdECKey EdECPrivateKey EdECPublicKey " +
			"RSAKey RSAMultiPrimePrivateCrtKey RSAPrivateCrtKey RSAPrivateKey RSAPublicKey XECKey XECPrivateKey XECPublicKey",
		sp: "DSAGenParameterSpec DSAParameterSpec DSAPrivateKeySpec DSAPublicKeySpec ECField ECFieldFp ECFieldF2m ECParameterSpec " +
			"ECPoint ECPrivateKeySpec ECPublicKeySpec EdECPoint EdECPrivateKeySpec EdECPublicKeySpec EllipticCurve " +
			"RSAKeyGenParameterSpec RSAMultiPrimePrivateCrtKeySpec RSAOtherPrimeInfo RSAPrivateCrtKeySpec RSAPrivateKeySpec " +
			"RSAPublicKeySpec XECPrivateKeySpec XECPublicKeySpec",
	} {
		for _, t := range strings.Fields(types) {
			op(pkg+t+".get*", whyKeyPart)
			op(pkg+t+".is*", whyKeyPart)
		}
	}
	named(sp+"EdDSAParameterSpec", algorithm("EdDSA", "signature"), "")
	byArg(sp+"RSAKeyGenParameterSpec.RSAKeyGenParameterSpec", 0, withParams(algorithm("RSA", "pke")), algorithm("RSA", "pke"), "keygen")
	named(sp+"PSSParameterSpec", algorithm("RSA-PSS", "signature"), "")
	named(sp+"MGF1ParameterSpec", algorithm("MGF1", "other"), "")
	byArg(sp+"ECGenParameterSpec.ECGenParameterSpec", 0, parseCurve, algorithm("EC", "other"), "keygen")
	byArg(sp+"NamedParameterSpec.NamedParameterSpec", 0, parseJCAAlgorithm, unresolved("other"), "")
	op(sp+"NamedParameterSpec.", whyMethod)
	for _, f := range []string{"ED25519", "ED448", "X25519", "X448", "ML_DSA_44", "ML_DSA_65", "ML_DSA_87", "ML_KEM_512",
		"ML_KEM_768", "ML_KEM_1024"} {
		a, ok := parseJCAAlgorithm(strings.ReplaceAll(f, "_", "-"))
		if !ok {
			panic("cryptocatalog: NamedParameterSpec." + f)
		}
		named(sp+"NamedParameterSpec."+f, a, "")
	}
	named(sp+"PKCS8EncodedKeySpec", material("private key", "private-key"), "")
	named(sp+"X509EncodedKeySpec", material("public key", "public-key"), "")
	op(sp+"EncodedKeySpec.", whyMethod)
	op(sp+"KeySpec", whyMethod)
	op(sp+"AlgorithmParameterSpec", whyMethod)
	none(sp+"InvalidKeySpecException", whyError)
	none(sp+"InvalidParameterSpecException", whyError)
	// Certificates.
	ce := "jvm:java.security.cert#"
	named(ce, x509Certificate, "")
	byArg(ce+"CertificateFactory.getInstance", 0, parseCertType, x509Certificate, "")
	for _, e := range []string{"CertificateException", "CertificateEncodingException", "CertificateExpiredException",
		"CertificateNotYetValidException", "CertificateParsingException", "CertPathValidatorException", "CertPathBuilderException",
		"CertStoreException", "CRLException"} {
		none(ce+e+".", whyError)
	}
	jvmCryptoCatalog(named, byArg, op, none)
}

// jvmCryptoCatalog: javax.crypto, its spec classes, and javax.net.ssl.
func jvmCryptoCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	c := "jvm:javax.crypto#"
	byArg(c+"Cipher.getInstance", 0, parseJCATransformation, unresolved("other"), "")
	op(c+"Cipher.", whyMethod)
	none(c+"Cipher.getMaxAllowedKeyLength", "queries the key-length policy")
	none(c+"Cipher.getMaxAllowedParameterSpec", "queries the key-length policy")
	op(c+"CipherInputStream.", whyMethod)
	op(c+"CipherOutputStream.", whyMethod)
	op(c+"SealedObject.", whyMethod)
	none(c+"NullCipher.", "a cipher that does not encrypt")
	byArg(c+"Mac.getInstance", 0, parseJCAAlgorithm, unresolved("mac"), "tag")
	op(c+"Mac.", whyMethod)
	byArg(c+"KeyGenerator.getInstance", 0, parseJCAAlgorithm, unresolved("other"), "keygen")
	op(c+"KeyGenerator.", whyMethod)
	byArg(c+"SecretKeyFactory.getInstance", 0, parseJCAAlgorithm, unresolved("kdf"), "keyderive")
	op(c+"SecretKeyFactory.", whyMethod)
	byArg(c+"KeyAgreement.getInstance", 0, parseJCAAlgorithm, unresolved("key-agree"), "")
	op(c+"KeyAgreement.", whyMethod)
	byArg(c+"KEM.getInstance", 0, parseJCAAlgorithm, unresolved("kem"), "")
	op(c+"KEM.", whyMethod)
	byArg(c+"KDF.getInstance", 0, parseJCAAlgorithm, unresolved("kdf"), "keyderive")
	op(c+"KDF.", whyMethod)
	op(c+"KDFParameters", whyMethod)
	none(c+"ExemptionMechanism", "an export-control exemption mechanism")
	none(c+"CryptoException", whyError)
	none(c+"DecapsulateException", whyError)
	op(c+"SecretKey.", whyMethod)
	named(c+"EncryptedPrivateKeyInfo.", material("encrypted private key", "private-key"), "")
	for _, e := range []string{"BadPaddingException", "IllegalBlockSizeException", "AEADBadTagException", "NoSuchPaddingException",
		"ShortBufferException", "ExemptionMechanismException"} {
		none(c+e+".", whyError)
	}
	op("jvm:javax.crypto.interfaces#", whyMethod)
	sc := "jvm:javax.crypto.spec#"
	// (key, algorithm) and (key, offset, length, algorithm).
	byArg(sc+"SecretKeySpec.SecretKeySpec", lastArg, parseJCAAlgorithm, unresolved("other"), "")
	op(sc+"SecretKeySpec.", whyMethod)
	named(sc+"IvParameterSpec.", material("initialization vector", "initialization-vector"), "")
	named(sc+"GCMParameterSpec.", CryptoAsset{Type: "algorithm", Name: "GCM", Primitive: "ae", Mode: "gcm", Unresolved: true}, "")
	named(sc+"PBEKeySpec.", material("password", "password"), "")
	named(sc+"PBEParameterSpec.", material("salt", "salt"), "")
	named(sc+"ChaCha20ParameterSpec.", algorithm("ChaCha20", "stream-cipher"), "")
	named(sc+"OAEPParameterSpec.", algorithm("RSA-OAEP", "pke"), "")
	// The digest is the first argument; DEFAULT is SHA-1 with MGF1-SHA-1.
	byArg(sc+"OAEPParameterSpec.OAEPParameterSpec", 0, oaepOf, algorithm("RSA-OAEP", "pke"), "")
	named(sc+"OAEPParameterSpec.DEFAULT", CryptoAsset{Type: "algorithm", Name: "RSA-OAEP-SHA-1", Primitive: "pke", Padding: "oaep"}, "")
	// The OAEP label: an option of the OAEPParameterSpec that names the algorithm.
	op(sc+"PSource", whyOptions)
	named(sc+"DHParameterSpec.", algorithm("FFDH", "key-agree"), "")
	named(sc+"DHGenParameterSpec.", algorithm("FFDH", "key-agree"), "keygen")
	named(sc+"DHPublicKeySpec.", algorithm("FFDH", "key-agree"), "")
	named(sc+"DHPrivateKeySpec.", algorithm("FFDH", "key-agree"), "")
	named(sc+"RC2ParameterSpec.", algorithm("RC2", "block-cipher"), "")
	named(sc+"RC5ParameterSpec.", algorithm("RC5", "block-cipher"), "")
	named(sc+"DESKeySpec.", algorithm("DES", "block-cipher"), "")
	named(sc+"DESedeKeySpec.", algorithm("3DES", "block-cipher"), "")
	named(sc+"HPKEParameterSpec.", algorithm("HPKE", "pke"), "")
	op(sc+"HKDFParameterSpec", "parameters of a key derivation chosen where the KDF was made")

	// javax.net.ssl: TLS, its trust and key managers.
	l := "jvm:javax.net.ssl#"
	named(l, tlsProtocol, "")
	byArg(l+"SSLContext.getInstance", 0, parseTLSName, tlsProtocol, "")
	for _, t := range []string{"TrustManagerFactory.", "X509TrustManager.", "X509ExtendedTrustManager.", "TrustManager.",
		"CertPathTrustManagerParameters."} {
		named(l+t, x509Certificate, "")
	}
	for _, t := range []string{"HostnameVerifier.", "HttpsURLConnection.setDefaultHostnameVerifier",
		"HttpsURLConnection.setHostnameVerifier"} {
		op(l+t, whyHostname)
	}
	// A TLS socket's, engine's or session's methods, and a context's
	// besides the ones that make it: the protocol is the asset where the
	// context or the default factory is made.
	for _, t := range []string{"SSLSocket.", "SSLServerSocket.", "SSLEngine.", "SSLSession.", "ExtendedSSLSession.",
		"SSLSocketFactory.createSocket", "SSLServerSocketFactory.createServerSocket", "SSLContext.init",
		"SSLContext.getSocketFactory", "SSLContext.getServerSocketFactory", "SSLContext.createSSLEngine",
		"SSLContext.getClientSessionContext", "SSLContext.getServerSessionContext", "SSLContext.getProtocol",
		"SSLContext.getProvider", "SSLContext.getSupportedSSLParameters", "SSLContext.getDefaultSSLParameters"} {
		op(l+t, whyMethod)
	}
	for _, e := range []string{"SSLException", "SSLHandshakeException", "SSLPeerUnverifiedException", "SSLProtocolException",
		"SSLKeyException"} {
		none(l+e+".", whyError)
	}
}

func nodeCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	n := "npm:node:crypto#"
	byArg(n+"createHash", 0, parseHashName, unresolved("hash"), "digest")
	byArg(n+"hash", 0, parseHashName, unresolved("hash"), "digest")
	op(n+"Hash.", whyMethod)
	byArg(n+"createHmac", 0, hmacOf, algorithm("HMAC", "mac"), "tag")
	op(n+"Hmac.", whyMethod)
	byArg(n+"createCipheriv", 0, parseNodeCipher, unresolved("other"), "encrypt")
	byArg(n+"createDecipheriv", 0, parseNodeCipher, unresolved("other"), "decrypt")
	byArg(n+"createCipher", 0, parseNodeCipher, unresolved("other"), "encrypt")
	byArg(n+"createDecipher", 0, parseNodeCipher, unresolved("other"), "decrypt")
	for _, t := range []string{"Cipher.", "Decipher.", "CipherGCM.", "DecipherGCM.", "CipherCCM.", "DecipherCCM.",
		"CipherOCB.", "DecipherOCB.", "CipherChaCha20Poly1305.", "DecipherChaCha20Poly1305."} {
		op(n+t, whyMethod)
	}
	byArg(n+"createSign", 0, parseNodeSignature, unresolved("signature"), "sign")
	byArg(n+"createVerify", 0, parseNodeSignature, unresolved("signature"), "verify")
	byArg(n+"sign", 0, parseNodeSignature, unresolved("signature"), "sign")
	byArg(n+"verify", 0, parseNodeSignature, unresolved("signature"), "verify")
	op(n+"Sign.", whyMethod)
	op(n+"Verify.", whyMethod)
	for _, f := range []string{"generateKeyPair", "generateKeyPairSync"} {
		byArg(n+f, 0, parseNodeKeyType, unresolved("other"), "keygen")
	}
	for _, f := range []string{"generateKey", "generateKeySync"} {
		byArg(n+f, 0, parseNodeKeyType, unresolved("other"), "keygen")
	}
	named(n+"createPrivateKey", material("private key", "private-key"), "")
	named(n+"createPublicKey", material("public key", "public-key"), "")
	named(n+"createSecretKey", material("secret key", "secret-key"), "")
	for _, t := range []string{"KeyObject", "AsymmetricKeyDetails.", "KeyPairKeyObjectResult.", "KeyPairSyncResult."} {
		op(n+t, "a key or key detail whose algorithm was chosen where the key was made")
	}
	for _, f := range []string{"pbkdf2", "pbkdf2Sync"} {
		byArg(n+f, 4, pbkdf2Of, algorithm("PBKDF2", "kdf"), "keyderive")
	}
	for _, f := range []string{"hkdf", "hkdfSync"} {
		byArg(n+f, 0, hkdfOf, algorithm("HKDF", "kdf"), "keyderive")
	}
	for _, f := range []string{"scrypt", "scryptSync"} {
		named(n+f, algorithm("scrypt", "kdf"), "keyderive")
	}
	for _, f := range []string{"argon2", "argon2Sync"} {
		byArg(n+f, 0, parseArgon2, algorithm("Argon2", "kdf"), "keyderive")
	}
	for _, f := range []string{"randomBytes", "randomFill", "randomFillSync", "randomInt", "randomUUID", "getRandomValues",
		"pseudoRandomBytes", "Crypto.getRandomValues", "Crypto.randomUUID"} {
		named(n+f, systemRandom, "generate")
	}
	for _, f := range []string{"createDiffieHellman", "createDiffieHellmanGroup", "DiffieHellman.", "DiffieHellmanGroup"} {
		named(n+f, algorithm("FFDH", "key-agree"), "")
	}
	byArg(n+"getDiffieHellman", 0, func(g string) (CryptoAsset, bool) {
		return algorithm("FFDH-"+g, "key-agree"), g != ""
	}, algorithm("FFDH", "key-agree"), "")
	byArg(n+"createECDH", 0, func(c string) (CryptoAsset, bool) {
		cv, ok := curveName(c)
		return CryptoAsset{Type: "algorithm", Name: "ECDH-" + cv, Primitive: "key-agree", Curve: cv}, ok
	}, algorithm("ECDH", "key-agree"), "")
	named(n+"ECDH.", algorithm("ECDH", "key-agree"), "")
	named(n+"diffieHellman", unresolved("key-agree"), "")
	for f, fn := range map[string]string{"publicEncrypt": "encrypt", "privateDecrypt": "decrypt", "privateEncrypt": "sign",
		"publicDecrypt": "verify"} {
		named(n+f, algorithm("RSA", "pke"), fn)
	}
	for c, a := range map[string]CryptoAsset{
		"RSA_PKCS1_PADDING":      {Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "pke", Padding: "pkcs1v15"},
		"RSA_PKCS1_OAEP_PADDING": {Type: "algorithm", Name: "RSA-OAEP", Primitive: "pke", Padding: "oaep"},
		"RSA_PKCS1_PSS_PADDING":  algorithm("RSA-PSS", "signature"),
		"RSA_NO_PADDING":         {Type: "algorithm", Name: "RSA", Primitive: "pke", Padding: "raw"},
		"RSA_X931_PADDING":       algorithm("RSA-X9.31", "signature"),
		"RSA_PSS_SALTLEN_DIGEST": algorithm("RSA-PSS", "signature"), "RSA_PSS_SALTLEN_MAX_SIGN": algorithm("RSA-PSS", "signature"),
		"RSA_PSS_SALTLEN_AUTO": algorithm("RSA-PSS", "signature")} {
		named(n+c, a, "")
	}
	named(n+"SSL_OP_*", tlsProtocol, "")
	named(n+"TLS1_*", tlsProtocol, "")
	named(n+"defaultCipherList", tlsProtocol, "")
	named(n+"defaultCoreCipherList", tlsProtocol, "")
	named(n+"X509Certificate", x509Certificate, "")
	named(n+"Certificate", x509Certificate, "")
	op(n+"constants", "Node's crypto constants namespace; each constant read is classified on its own")
	op(n+"webcrypto", "the WebCrypto entry point")
	op(n+"crypto", "the WebCrypto entry point")
	op(n+"subtle", "the WebCrypto entry point")
	op(n+"Crypto.subtle", "the WebCrypto entry point")
	for _, f := range []string{"getCiphers", "getHashes", "getCurves", "setEngine", "setFips", "getFips", "secureHeapUsed",
		"getCipherInfo"} {
		none(n+f, whyProviders)
	}
	none(n+"timingSafeEqual", whyCompare)
	none(n+"fips", whyProviders)
	named(n+"DiffieHellmanGroupConstructor", algorithm("FFDH", "key-agree"), "")
	for _, t := range []string{"BasePrivateKeyEncodingOptions", "CheckPrimeOptions", "CipherCCMOptions", "CipherChaCha20Poly1305Options",
		"CipherGCMOptions", "CipherOCBOptions", "CipherInfo", "CipherInfoOptions", "DSAKeyPairKeyObjectOptions", "DSAKeyPairOptions",
		"ECKeyPairKeyObjectOptions", "ECKeyPairOptions", "ED25519KeyPairKeyObjectOptions", "ED25519KeyPairOptions",
		"ED448KeyPairKeyObjectOptions", "ED448KeyPairOptions", "GeneratePrimeOptions", "GeneratePrimeOptionsArrayBuffer",
		"GeneratePrimeOptionsBigInt", "HashOptions", "JsonWebKey", "JsonWebKeyInput", "JwkKeyExportOptions", "KeyExportOptions",
		"PrivateKeyInput", "PublicKeyInput", "RandomUUIDOptions", "RSAKeyPairKeyObjectOptions", "RSAKeyPairOptions", "RsaPrivateKey",
		"RSAPSSKeyPairKeyObjectOptions", "RSAPSSKeyPairOptions", "RsaPublicKey", "ScryptOptions", "SecureHeapUsage", "SigningOptions",
		"SignJsonWebKeyInput", "SignKeyObjectInput", "SignPrivateKeyInput", "VerifyJsonWebKeyInput", "VerifyKeyObjectInput",
		"VerifyPublicKeyInput", "X25519KeyPairKeyObjectOptions", "X25519KeyPairOptions", "X448KeyPairKeyObjectOptions",
		"X448KeyPairOptions", "X509CheckOptions"} {
		op(n+t, whyOptions)
	}
	for _, t := range []string{"BinaryLike", "BinaryToTextEncoding", "CharacterEncoding", "CipherCCMTypes", "CipherChaCha20Poly1305Types",
		"CipherGCMTypes", "CipherOCBTypes", "CipherKey", "CipherMode", "DSAEncoding", "ECDHKeyFormat", "Encoding", "KeyFormat",
		"KeyLike", "KeyObjectType", "KeyType", "LargeNumberLike", "LegacyCharacterEncoding", "UUID"} {
		none(n+t, whyAlias)
	}
	none(n+"checkPrime", "prime-number utilities")
	none(n+"checkPrimeSync", "prime-number utilities")
	none(n+"generatePrime", "prime-number utilities")
	none(n+"generatePrimeSync", "prime-number utilities")

	// WebCrypto: the algorithm parameter names the asset.
	w := n + "SubtleCrypto."
	byArg(w+"digest", 0, parseWebCrypto, unresolved("hash"), "digest")
	byArg(w+"encrypt", 0, parseWebCrypto, unresolved("other"), "encrypt")
	byArg(w+"decrypt", 0, parseWebCrypto, unresolved("other"), "decrypt")
	byArg(w+"sign", 0, parseWebCrypto, unresolved("signature"), "sign")
	byArg(w+"verify", 0, parseWebCrypto, unresolved("signature"), "verify")
	byArg(w+"generateKey", 0, parseWebCrypto, unresolved("other"), "keygen")
	byArg(w+"deriveBits", 0, parseWebCrypto, unresolved("kdf"), "keyderive")
	byArg(w+"deriveKey", 0, parseWebCrypto, unresolved("kdf"), "keyderive")
	byArg(w+"importKey", 2, parseWebCrypto, unresolved("other"), "")
	byArg(w+"wrapKey", 3, parseWebCrypto, unresolved("other"), "encrypt")
	byArg(w+"unwrapKey", 3, parseWebCrypto, unresolved("other"), "decrypt")
	byArg(w+"encapsulateKey", 0, parseWebCrypto, unresolved("kem"), "encapsulate")
	byArg(w+"encapsulateBits", 0, parseWebCrypto, unresolved("kem"), "encapsulate")
	byArg(w+"decapsulateKey", 0, parseWebCrypto, unresolved("kem"), "decapsulate")
	byArg(w+"decapsulateBits", 0, parseWebCrypto, unresolved("kem"), "decapsulate")
	op(w+"exportKey", "exports a key whose algorithm was chosen where the key was made")
	op(w+"getPublicKey", "reads a key whose algorithm was chosen where the key was made")
	op(n+"CryptoKey.", "a key whose algorithm was chosen where the key was made")
	op(n+"CryptoKeyPair.", "a key pair whose algorithm was chosen where it was made")

	t := "npm:node:tls#"
	named(t, tlsProtocol, "")
	for _, f := range []string{"checkServerIdentity", "rootCertificates", "getCACertificates", "setDefaultCACertificates"} {
		named(t+f, x509Certificate, "")
	}
	none(t+"getCiphers", whyProviders)
	op(t+"TLSSocket.", "a method of a TLS connection")
}

// hashNames maps a hash's name, lower-cased with "-", "_", "/" and " "
// removed, to the registry's.
var hashNames = map[string]string{
	"md2": "MD2", "md4": "MD4", "md5": "MD5", "sha": "SHA-1", "sha1": "SHA-1", "sha224": "SHA-224", "sha256": "SHA-256",
	"sha384": "SHA-384", "sha512": "SHA-512", "sha512224": "SHA-512/224", "sha512256": "SHA-512/256",
	"sha3224": "SHA3-224", "sha3256": "SHA3-256", "sha3384": "SHA3-384", "sha3512": "SHA3-512",
	"shake128": "SHAKE128", "shake256": "SHAKE256", "ripemd160": "RIPEMD-160", "rmd160": "RIPEMD-160",
	"ripemd": "RIPEMD-160", "blake2b512": "BLAKE2b-512", "blake2s256": "BLAKE2s-256", "blake2b": "BLAKE2b-512",
	"blake2s": "BLAKE2s-256", "sm3": "SM3",
	"md5sha1": "MD5-SHA-1", "whirlpool": "Whirlpool",
}

func hashKey(s string) string {
	return strings.NewReplacer("-", "", "_", "", "/", "", " ", "").Replace(strings.ToLower(s))
}

// hashName is the registry name of a hash written as the JCA, Node, Go or
// WebCrypto write it ("SHA-256", "sha256", "SHA256", "sha3-256").
func hashName(s string) (string, bool) {
	n, ok := hashNames[hashKey(s)]
	return n, ok
}

func parseHashName(s string) (CryptoAsset, bool) {
	n, ok := hashName(s)
	if !ok {
		return CryptoAsset{}, false
	}
	prim := "hash"
	if strings.HasPrefix(n, "SHAKE") {
		prim = "xof"
	}
	return algorithm(n, prim), true
}

// goHashValues: crypto.Hash's constants, by value.
var goHashValues = map[string]string{"1": "MD4", "2": "MD5", "3": "SHA-1", "4": "SHA-224", "5": "SHA-256", "6": "SHA-384",
	"7": "SHA-512", "8": "MD5-SHA-1", "9": "RIPEMD-160", "10": "SHA3-224", "11": "SHA3-256", "12": "SHA3-384", "13": "SHA3-512",
	"14": "SHA-512/224", "15": "SHA-512/256", "16": "BLAKE2s-256", "17": "BLAKE2b-256", "18": "BLAKE2b-384", "19": "BLAKE2b-512"}

// withGoHash names the hash a Go call is given with its scheme
// (RSA-PKCS1-1.5-SHA-256): a crypto.Hash constant's value, or the name of
// the hash an earlier call made. crypto.Hash(0), signing the message
// unhashed, names the scheme alone.
func withGoHash(a CryptoAsset) func(string) (CryptoAsset, bool) {
	return func(s string) (CryptoAsset, bool) {
		if s == "0" {
			return a, true
		}
		h, ok := goHashValues[s]
		if !ok {
			if h, ok = hashName(s); !ok {
				return CryptoAsset{}, false
			}
		}
		r := a // a copy: a is shared by every call
		r.Name += "-" + h
		return r, true
	}
}

var blockCipherName = regexp.MustCompile(`^(AES|3DES|DES|Blowfish|Twofish|CAST5|TEA|XTEA|SM4|ARIA|CAMELLIA)(?:-(128|192|256))?$`)

// blockMode names a mode of operation with the block cipher it runs over,
// read from the asset an earlier call made (AES-256 gives AES-256-GCM).
// onCurve names an algorithm on the curve its argument gives: the asset
// of elliptic.P256() is EC-P-256, so ECDSA-P-256.
func onCurve(name, primitive string) func(string) (CryptoAsset, bool) {
	return func(s string) (CryptoAsset, bool) {
		c, ok := strings.CutPrefix(s, "EC-")
		if !ok || c == "" {
			return CryptoAsset{}, false
		}
		return CryptoAsset{Type: "algorithm", Name: name + "-" + c, Primitive: primitive, Curve: c}, true
	}
}

func blockMode(mode string) func(string) (CryptoAsset, bool) {
	return func(s string) (CryptoAsset, bool) {
		m := blockCipherName.FindStringSubmatch(s)
		if m == nil {
			return CryptoAsset{}, false
		}
		prim := "block-cipher"
		if mode == "gcm" {
			prim = "ae"
		}
		return CryptoAsset{Type: "algorithm", Name: s + "-" + strings.ToUpper(mode), Primitive: prim, Mode: mode, Params: m[2]}, true
	}
}

func hmacOf(s string) (CryptoAsset, bool) {
	n, ok := hashName(s)
	return algorithm("HMAC-"+n, "mac"), ok
}

func pbkdf2Of(s string) (CryptoAsset, bool) {
	n, ok := hashName(s)
	return algorithm("PBKDF2-"+n, "kdf"), ok
}

func hkdfOf(s string) (CryptoAsset, bool) {
	n, ok := hashName(s)
	return algorithm("HKDF-"+n, "kdf"), ok
}

func parseArgon2(s string) (CryptoAsset, bool) {
	switch strings.ToLower(s) {
	case "argon2id", "argon2i", "argon2d":
		return algorithm("Argon2"+strings.ToLower(s)[6:], "kdf"), true
	}
	return CryptoAsset{}, false
}

// curveNames maps the names the JCA, Node and OpenSSL give curves to the
// registry's.
var curveNames = map[string]string{
	"secp256r1": "P-256", "prime256v1": "P-256", "p256": "P-256", "nistp256": "P-256",
	"secp384r1": "P-384", "p384": "P-384", "nistp384": "P-384",
	"secp521r1": "P-521", "p521": "P-521", "nistp521": "P-521",
	"secp224r1": "P-224", "p224": "P-224", "secp256k1": "secp256k1",
	"x25519": "Curve25519", "curve25519": "Curve25519", "x448": "Curve448", "ed25519": "Edwards25519", "ed448": "Edwards448",
	"brainpoolp256r1": "brainpoolP256r1", "brainpoolp384r1": "brainpoolP384r1", "brainpoolp512r1": "brainpoolP512r1",
}

func curveName(s string) (string, bool) {
	c, ok := curveNames[strings.ReplaceAll(strings.ToLower(s), "-", "")]
	return c, ok
}

func parseCurve(s string) (CryptoAsset, bool) {
	c, ok := curveName(s)
	return CryptoAsset{Type: "algorithm", Name: "EC-" + c, Primitive: "other", Curve: c}, ok
}

var (
	jcaSigRe    = regexp.MustCompile(`(?i)^([A-Z0-9-/]+?)with(RSA|ECDSA|DSA|ECNR|PLAIN-ECDSA|CVC-ECDSA|RSA/ISO9796-2|RSA/X9\.31)(?:and(MGF1|SHAKE\d+)|/PSS|inP1363Format)?$`)
	jcaHmacRe   = regexp.MustCompile(`(?i)^Hmac(.+)$`)
	jcaPBKDF2Re = regexp.MustCompile(`(?i)^PBKDF2WithHmac(.+)$`)
	jcaPBERe    = regexp.MustCompile(`(?i)^PBEWith(Hmac)?(.+?)And(.+)$`)
	keySizeRe   = regexp.MustCompile(`^(AES|ARIA|CAMELLIA)_?(128|192|256)$`)
)

// parseJCASignature reads a JCA signature name: SHA256withRSA,
// SHA256withECDSA, SHA256withRSA/PSS, RSASSA-PSS, Ed25519, ML-DSA-65.
func parseJCASignature(s string) (CryptoAsset, bool) {
	if m := jcaSigRe.FindStringSubmatch(s); m != nil {
		hash := ""
		if !strings.EqualFold(m[1], "NONE") {
			h, ok := hashName(m[1])
			if !ok {
				return CryptoAsset{}, false
			}
			hash = "-" + h
		}
		pss := m[3] != "" || strings.Contains(strings.ToUpper(s), "/PSS")
		switch strings.ToUpper(m[2]) {
		case "RSA":
			if pss {
				return algorithm("RSA-PSS"+hash, "signature"), true
			}
			return CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5" + hash, Primitive: "signature", Padding: "pkcs1v15"}, true
		case "ECDSA", "PLAIN-ECDSA", "CVC-ECDSA":
			return algorithm("ECDSA"+hash, "signature"), true
		case "DSA":
			return algorithm("DSA"+hash, "signature"), true
		case "RSA/X9.31":
			return algorithm("RSA-X9.31"+hash, "signature"), true
		}
		return algorithm(strings.ToUpper(m[2])+hash, "signature"), true
	}
	return parseJCAAlgorithm(s)
}

// parseJCAAlgorithm reads a JCA standard algorithm name, as KeyGenerator,
// KeyPairGenerator, KeyFactory, KeyAgreement, Mac, SecretKeyFactory and
// SecretKeySpec take it.
func parseJCAAlgorithm(s string) (CryptoAsset, bool) {
	u := strings.ToUpper(s)
	switch u {
	case "RSA":
		return algorithm("RSA", "pke"), true
	case "RSASSA-PSS":
		return algorithm("RSA-PSS", "signature"), true
	case "EC":
		return algorithm("EC", "other"), true
	case "ECDSA":
		return algorithm("ECDSA", "signature"), true
	case "ECDH", "ECDHC", "ECCDH":
		return algorithm("ECDH", "key-agree"), true
	case "DSA":
		return algorithm("DSA", "signature"), true
	case "DH", "DIFFIEHELLMAN":
		return algorithm("FFDH", "key-agree"), true
	case "XDH":
		return algorithm("XDH", "key-agree"), true
	case "X25519":
		return CryptoAsset{Type: "algorithm", Name: "x25519", Primitive: "key-agree", Curve: "Curve25519"}, true
	case "X448":
		return CryptoAsset{Type: "algorithm", Name: "x448", Primitive: "key-agree", Curve: "Curve448"}, true
	case "ED25519":
		return algorithm("Ed25519", "signature"), true
	case "ED448":
		return algorithm("Ed448", "signature"), true
	case "EDDSA":
		return algorithm("EdDSA", "signature"), true
	case "AES":
		return algorithm("AES", "block-cipher"), true
	case "DES":
		return algorithm("DES", "block-cipher"), true
	case "DESEDE", "TRIPLEDES", "3DES":
		return algorithm("3DES", "block-cipher"), true
	case "BLOWFISH":
		return algorithm("Blowfish", "block-cipher"), true
	case "RC2":
		return algorithm("RC2", "block-cipher"), true
	case "RC4", "ARCFOUR":
		return algorithm("RC4", "stream-cipher"), true
	case "CHACHA20":
		return algorithm("ChaCha20", "stream-cipher"), true
	case "CHACHA20-POLY1305":
		return algorithm("ChaCha20-Poly1305", "ae"), true
	case "AESCMAC":
		return algorithm("AES-CMAC", "mac"), true
	case "AESWRAP", "AESKW":
		return CryptoAsset{Type: "algorithm", Name: "AES-KW", Primitive: "other", Mode: "other"}, true
	case "AESWRAPPAD", "AESKWP":
		return CryptoAsset{Type: "algorithm", Name: "AES-KWP", Primitive: "other", Mode: "other"}, true
	case "ML-KEM", "ML-DSA", "SLH-DSA", "HSS/LMS", "LMS":
		prim := map[string]string{"ML-KEM": "kem"}[u]
		if prim == "" {
			prim = "signature"
		}
		return algorithm(u, prim), true
	case "DHKEM":
		return algorithm("DHKEM", "kem"), true
	case "HPKE":
		return algorithm("HPKE", "pke"), true
	}
	if h, ok := strings.CutPrefix(u, "HKDF-"); ok {
		return hkdfOf(h)
	}
	if m := keySizeRe.FindStringSubmatch(u); m != nil {
		name := map[string]string{"AES": "AES", "ARIA": "ARIA", "CAMELLIA": "CAMELLIA"}[m[1]]
		return CryptoAsset{Type: "algorithm", Name: name + "-" + m[2], Primitive: "block-cipher", Params: m[2]}, true
	}
	for _, p := range []string{"ML-KEM-", "ML-DSA-", "SLH-DSA-"} {
		if strings.HasPrefix(u, p) {
			prim := "signature"
			if p == "ML-KEM-" {
				prim = "kem"
			}
			return algorithm(u, prim), true
		}
	}
	if m := jcaPBKDF2Re.FindStringSubmatch(s); m != nil {
		return pbkdf2Of(m[1])
	}
	if m := jcaPBERe.FindStringSubmatch(s); m != nil {
		h, ok := hashName(m[2])
		if !ok {
			return CryptoAsset{}, false
		}
		cipher := strings.ToUpper(m[3])
		if c, ok := parseJCAAlgorithm(m[3]); ok {
			cipher = c.Name
		}
		if m[1] != "" {
			return algorithm("PBES2-"+cipher+"-"+h, "other"), true
		}
		return algorithm("PBES1-"+cipher+"-"+h, "other"), true
	}
	if m := jcaHmacRe.FindStringSubmatch(s); m != nil {
		if strings.HasPrefix(strings.ToUpper(m[1]), "PBE") {
			if h, ok := hashName(m[1][3:]); ok {
				return algorithm("PBMAC1-HMAC-"+h, "mac"), true
			}
		}
		return hmacOf(m[1])
	}
	if h, ok := hashName(s); ok {
		return algorithm(h, "hash"), true
	}
	return CryptoAsset{}, false
}

// parseJCATransformation reads a Cipher transformation: "AES",
// "AES/GCM/NoPadding", "RSA/ECB/OAEPWithSHA-256AndMGF1Padding". A bare
// block cipher is SunJCE's default, ECB with PKCS#5 padding; bare RSA is
// PKCS#1 v1.5.
func parseJCATransformation(s string) (CryptoAsset, bool) {
	parts := strings.Split(s, "/")
	if len(parts) != 1 && len(parts) != 3 {
		return CryptoAsset{}, false
	}
	base, ok := parseJCAAlgorithm(parts[0])
	if !ok {
		return CryptoAsset{}, false
	}
	mode, padding := "ECB", "PKCS5Padding"
	if len(parts) == 3 {
		mode, padding = strings.ToUpper(parts[1]), parts[2]
	}
	pu := strings.ToUpper(padding)
	if base.Name == "RSA" {
		switch {
		case len(parts) == 1 || pu == "PKCS1PADDING":
			return CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "pke", Padding: "pkcs1v15"}, true
		case pu == "NOPADDING":
			return CryptoAsset{Type: "algorithm", Name: "RSA", Primitive: "pke", Padding: "raw"}, true
		case strings.HasPrefix(pu, "OAEP"):
			name := "RSA-OAEP"
			if m := regexp.MustCompile(`(?i)^OAEPWith(.+)AndMGF1Padding$`).FindStringSubmatch(padding); m != nil {
				h, ok := hashName(m[1])
				if !ok {
					return CryptoAsset{}, false
				}
				name += "-" + h
			}
			return CryptoAsset{Type: "algorithm", Name: name, Primitive: "pke", Padding: "oaep"}, true
		}
		return CryptoAsset{}, false
	}
	if base.Primitive != "block-cipher" {
		// A stream cipher or AEAD names no mode ("ChaCha20-Poly1305",
		// "ChaCha20-Poly1305/None/NoPadding").
		return base, true
	}
	modes := map[string]string{"ECB": "ecb", "CBC": "cbc", "GCM": "gcm", "CCM": "ccm", "CTR": "ctr", "CFB": "cfb", "CFB8": "cfb",
		"CFB64": "cfb", "CFB128": "cfb", "OFB": "ofb", "PCBC": "other", "CTS": "other", "KW": "other", "KWP": "other", "NONE": ""}
	m, ok := modes[mode]
	if !ok {
		return CryptoAsset{}, false
	}
	paddings := map[string]string{"NOPADDING": "raw", "PKCS5PADDING": "pkcs5", "PKCS7PADDING": "pkcs7", "ISO10126PADDING": "other"}
	p, ok := paddings[pu]
	if !ok {
		return CryptoAsset{}, false
	}
	a := base
	a.Mode = m
	if mode != "NONE" {
		a.Name += "-" + mode
	}
	switch {
	case m == "gcm" || m == "ccm":
		a.Primitive = "ae"
		p = "" // an AEAD mode is not padded
	case m == "ecb" || m == "cbc" || mode == "PCBC":
		// The padding matters only where the mode pads.
		a.Name += "-" + strings.TrimSuffix(padding, "Padding")
		if pu == "NOPADDING" {
			a.Name = strings.TrimSuffix(a.Name, "-No") + "-NoPadding"
		}
	default:
		p = ""
	}
	a.Padding = p
	return a, true
}

// parseNodeCipher reads an OpenSSL cipher name as Node takes it:
// "aes-256-gcm", "aes256", "chacha20-poly1305", "des-ede3-cbc".
func parseNodeCipher(s string) (CryptoAsset, bool) {
	l := strings.ToLower(s)
	switch l {
	case "chacha20-poly1305":
		return algorithm("ChaCha20-Poly1305", "ae"), true
	case "chacha20":
		return algorithm("ChaCha20", "stream-cipher"), true
	case "rc4", "rc4-40", "rc4-hmac-md5":
		return algorithm("RC4", "stream-cipher"), true
	case "aes128", "aes192", "aes256":
		l = "aes-" + l[3:] + "-cbc"
	case "des-ede3", "des3":
		l = "des-ede3-cbc"
	case "bf":
		l = "bf-cbc"
	}
	if m := regexp.MustCompile(`^id-aes(128|192|256)-wrap(-pad)?$`).FindStringSubmatch(l); m != nil {
		name := "AES-" + m[1] + "-KW"
		if m[2] != "" {
			name += "P"
		}
		return CryptoAsset{Type: "algorithm", Name: name, Primitive: "other", Mode: "other", Params: m[1]}, true
	}
	re := regexp.MustCompile(`^(aes|aria|camellia|sm4|des-ede3|des-ede|des|bf|cast5|seed|rc2)(?:-(128|192|256|40|64))?(?:-(ecb|cbc|gcm|ccm|ctr|ofb|cfb|cfb1|cfb8|ocb|xts|wrap|cbc-hmac-sha1|cbc-hmac-sha256))?$`)
	m := re.FindStringSubmatch(l)
	if m == nil {
		return CryptoAsset{}, false
	}
	names := map[string]string{"aes": "AES", "aria": "ARIA", "camellia": "CAMELLIA", "sm4": "SM4", "des-ede3": "3DES",
		"des-ede": "3DES", "des": "DES", "bf": "Blowfish", "cast5": "CAST5", "seed": "SEED-128", "rc2": "RC2"}
	a := CryptoAsset{Type: "algorithm", Name: names[m[1]], Primitive: "block-cipher", Params: m[2]}
	if m[2] != "" {
		a.Name += "-" + m[2]
	}
	if m[3] == "" {
		return a, true
	}
	modes := map[string]string{"ecb": "ecb", "cbc": "cbc", "gcm": "gcm", "ccm": "ccm", "ctr": "ctr", "ofb": "ofb", "cfb": "cfb",
		"cfb1": "cfb", "cfb8": "cfb", "ocb": "other", "xts": "other", "wrap": "other", "cbc-hmac-sha1": "cbc", "cbc-hmac-sha256": "cbc"}
	a.Mode = modes[m[3]]
	a.Name += "-" + strings.ToUpper(m[3])
	switch m[3] {
	case "gcm", "ccm", "ocb", "cbc-hmac-sha1", "cbc-hmac-sha256":
		a.Primitive = "ae"
	case "wrap":
		a.Primitive = "other"
		a.Name = strings.TrimSuffix(a.Name, "-WRAP") + "-KW"
	}
	return a, true
}

// parseNodeSignature reads the algorithm of createSign, sign and verify:
// "RSA-SHA256", "sha256" (the key decides the scheme), "ecdsa-with-SHA256".
func parseNodeSignature(s string) (CryptoAsset, bool) {
	l := strings.ToLower(s)
	if rest, ok := strings.CutPrefix(l, "rsa-"); ok {
		h, ok := hashName(rest)
		return CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5-" + h, Primitive: "signature", Padding: "pkcs1v15"}, ok
	}
	if rest, ok := strings.CutPrefix(l, "ecdsa-with-"); ok {
		h, ok := hashName(rest)
		return algorithm("ECDSA-"+h, "signature"), ok
	}
	if h, ok := hashName(l); ok {
		// The key's type picks the scheme: a signature with this hash.
		a := unresolved("signature")
		a.Name = "signature with " + h
		return a, true
	}
	return CryptoAsset{}, false
}

// parseNodeKeyType reads generateKeyPair's and generateKey's type.
func parseNodeKeyType(s string) (CryptoAsset, bool) {
	switch l := strings.ToLower(s); l {
	case "rsa":
		return algorithm("RSA", "pke"), true
	case "rsa-pss":
		return algorithm("RSA-PSS", "signature"), true
	case "dsa":
		return algorithm("DSA", "signature"), true
	case "ec":
		return algorithm("EC", "other"), true
	case "ed25519":
		return algorithm("Ed25519", "signature"), true
	case "ed448":
		return algorithm("Ed448", "signature"), true
	case "x25519":
		return CryptoAsset{Type: "algorithm", Name: "x25519", Primitive: "key-agree", Curve: "Curve25519"}, true
	case "x448":
		return CryptoAsset{Type: "algorithm", Name: "x448", Primitive: "key-agree", Curve: "Curve448"}, true
	case "dh":
		return algorithm("FFDH", "key-agree"), true
	case "aes":
		return algorithm("AES", "block-cipher"), true
	case "hmac":
		return algorithm("HMAC", "mac"), true
	default:
		for _, p := range []string{"ml-kem-", "ml-dsa-", "slh-dsa-"} {
			if strings.HasPrefix(l, p) {
				prim := "signature"
				if p == "ml-kem-" {
					prim = "kem"
				}
				return algorithm(strings.ToUpper(l), prim), true
			}
		}
	}
	return CryptoAsset{}, false
}

// parseWebCrypto reads a WebCrypto algorithm name ("AES-GCM",
// "RSASSA-PKCS1-v1_5", "SHA-256", "HMAC").
func parseWebCrypto(s string) (CryptoAsset, bool) {
	switch strings.ToUpper(s) {
	case "AES-GCM":
		return CryptoAsset{Type: "algorithm", Name: "AES-GCM", Primitive: "ae", Mode: "gcm"}, true
	case "AES-CBC":
		return CryptoAsset{Type: "algorithm", Name: "AES-CBC-PKCS7", Primitive: "block-cipher", Mode: "cbc", Padding: "pkcs7"}, true
	case "AES-CTR":
		return CryptoAsset{Type: "algorithm", Name: "AES-CTR", Primitive: "block-cipher", Mode: "ctr"}, true
	case "AES-KW":
		return CryptoAsset{Type: "algorithm", Name: "AES-KW", Primitive: "other", Mode: "other"}, true
	case "AES-OCB":
		return CryptoAsset{Type: "algorithm", Name: "AES-OCB", Primitive: "ae", Mode: "other"}, true
	case "CHACHA20-POLY1305":
		return algorithm("ChaCha20-Poly1305", "ae"), true
	case "RSA-OAEP":
		return CryptoAsset{Type: "algorithm", Name: "RSA-OAEP", Primitive: "pke", Padding: "oaep"}, true
	case "RSASSA-PKCS1-V1_5":
		return CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "signature", Padding: "pkcs1v15"}, true
	case "RSA-PSS":
		return algorithm("RSA-PSS", "signature"), true
	case "ECDSA":
		return algorithm("ECDSA", "signature"), true
	case "ECDH":
		return algorithm("ECDH", "key-agree"), true
	case "ED25519":
		return algorithm("Ed25519", "signature"), true
	case "ED448":
		return algorithm("Ed448", "signature"), true
	case "X25519":
		return CryptoAsset{Type: "algorithm", Name: "x25519", Primitive: "key-agree", Curve: "Curve25519"}, true
	case "X448":
		return CryptoAsset{Type: "algorithm", Name: "x448", Primitive: "key-agree", Curve: "Curve448"}, true
	case "HMAC":
		return algorithm("HMAC", "mac"), true
	case "HKDF":
		return algorithm("HKDF", "kdf"), true
	case "PBKDF2":
		return algorithm("PBKDF2", "kdf"), true
	case "ARGON2ID", "ARGON2I", "ARGON2D":
		return parseArgon2(s)
	}
	if strings.HasPrefix(strings.ToUpper(s), "ML-") || strings.HasPrefix(strings.ToUpper(s), "SLH-") {
		return parseJCAAlgorithm(s)
	}
	return parseHashName(s)
}

// parseTLSName reads SSLContext.getInstance's protocol.
func parseTLSName(s string) (CryptoAsset, bool) {
	u := strings.ToUpper(s)
	switch u {
	case "TLS", "DEFAULT":
		return tlsProtocol, true
	case "TLSV1":
		return protocol("TLS", "tls", "1.0"), true
	case "TLSV1.1", "TLSV1.2", "TLSV1.3":
		return protocol("TLS", "tls", u[4:]), true
	case "SSL":
		return protocol("SSL", "tls", ""), true
	case "SSLV3":
		return protocol("SSL", "tls", "3.0"), true
	case "DTLS":
		return protocol("DTLS", "other", ""), true
	case "DTLSV1.0", "DTLSV1.2", "DTLSV1.3":
		return protocol("DTLS", "other", u[5:]), true
	}
	return CryptoAsset{}, false
}

func parseKeyStore(s string) (CryptoAsset, bool) {
	switch u := strings.ToUpper(s); u {
	case "PKCS12", "JKS", "JCEKS", "BKS", "BCFKS", "PKCS11", "DKS", "UBER", "WINDOWS-MY", "WINDOWS-ROOT", "KEYCHAINSTORE":
		return material(u+" key store", "key"), true
	}
	return CryptoAsset{}, false
}

func parseSecureRandom(s string) (CryptoAsset, bool) {
	switch u := strings.ToUpper(s); u {
	case "SHA1PRNG", "NATIVEPRNG", "NATIVEPRNGBLOCKING", "NATIVEPRNGNONBLOCKING", "WINDOWS-PRNG", "PKCS11":
		return algorithm(s, "drbg"), true
	case "DRBG":
		return algorithm("DRBG", "drbg"), true
	}
	return CryptoAsset{}, false
}

func parseCertType(s string) (CryptoAsset, bool) {
	if strings.EqualFold(s, "X.509") || strings.EqualFold(s, "X509") {
		return x509Certificate, true
	}
	return CryptoAsset{}, false
}
