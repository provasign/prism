package core

import "strings"

// JWT and JOSE libraries: the algorithm a token is signed or encrypted with
// is a JOSE name (RS256, ES384, ECDH-ES, A256GCM), written as a constant
// (jwt.SigningMethodRS256, jose.RS256, JWSAlgorithm.ES256), passed as a
// string (jwt.GetSigningMethod("RS256"), jwt.encode(..., algorithm="RS256"))
// or chosen by a factory (Algorithm.ECDSA512). Each names the asset at the
// line; the rest of a library (claims, parsing, key sets) names none.
//
// Read: Go's golang-jwt (and its forks) and go-jose; Java's auth0
// java-jwt, jjwt and Nimbus JOSE+JWT; Python's PyJWT and python-jose;
// and the JavaScript libraries cbomJSLibRefs reads by name.

// joseGoJWT: golang-jwt and the packages it was forked from.
var joseGoJWT = []string{"github.com/golang-jwt/jwt", "github.com/golang-jwt/jwt/v4", "github.com/golang-jwt/jwt/v5",
	"github.com/dgrijalva/jwt-go", "github.com/dgrijalva/jwt-go/v4", "github.com/form3tech-oss/jwt-go"}

// joseGoJose: go-jose and its earlier import paths.
var joseGoJose = []string{"github.com/go-jose/go-jose/v3", "github.com/go-jose/go-jose/v4",
	"gopkg.in/square/go-jose.v2", "gopkg.in/go-jose/go-jose.v2"}

// joseGoJWX: lestrrat-go/jwx, by major version. Its packages (jwa, jwt,
// jws, jwe, jwk) are read under each.
var joseGoJWX = []string{"github.com/lestrrat-go/jwx", "github.com/lestrrat-go/jwx/v2", "github.com/lestrrat-go/jwx/v3",
	"github.com/lestrrat-go/jwx/v4"}

// joseJVM: the Java packages read.
var joseJVM = []string{"com.auth0.jwt", "io.jsonwebtoken", "com.nimbusds.jose", "com.nimbusds.jwt"}

// josePy: the Python modules read (PyJWT is "jwt", python-jose is "jose",
// jwcrypto).
var josePy = map[string]bool{"jwt": true, "jose": true, "jwcrypto": true}

// joseScope reports a key in a JWT or JOSE library the CBOM reads.
func joseScope(key string) bool {
	switch {
	case strings.HasPrefix(key, "go:"):
		pkg, _, _ := strings.Cut(key[3:], "#")
		for _, p := range append(append([]string{}, joseGoJWT...), joseGoJose...) {
			if pkg == p {
				return true
			}
		}
		for _, p := range joseGoJWX {
			if rest, ok := strings.CutPrefix(pkg, p+"/"); ok && !strings.HasPrefix(rest, "v") {
				return true
			}
		}
	case strings.HasPrefix(key, "jvm:"):
		pkg, _, _ := strings.Cut(key[4:], "#")
		for _, p := range joseJVM {
			if pkg == p || strings.HasPrefix(pkg, p+".") {
				return true
			}
		}
	case strings.HasPrefix(key, "npm:"):
		mod, _, _ := strings.Cut(key[4:], "#")
		_, ok := jsLibModules[mod]
		return ok
	case strings.HasPrefix(key, "py:"):
		path := strings.Replace(key[3:], "#", ".", 1)
		top, _, _ := strings.Cut(path, ".")
		return josePy[top]
	}
	return false
}

const (
	whyJOSE     = "part of a JWT or JOSE library that names no algorithm (claims, parsing, key sets, options)"
	whyJOSENone = "the JOSE \"none\" algorithm: an unsigned token, no cryptography"
	// whyJOSEOption: jwx's jwt.Sign(tok, jwt.WithKey(alg, key)).
	whyJOSEOption = "signs, verifies or encrypts with the algorithm an option or the key names; the algorithm is listed where it is named"
)

// joseAlgorithm reads a JOSE algorithm name, as RFC 7518 writes it ("RS256",
// "ECDH-ES+A128KW", "A128CBC-HS256") or as a constant spells it (RSA_OAEP_256,
// ECDH_ES_A128KW).
func joseAlgorithm(s string) (CryptoAsset, bool) {
	s = strings.Trim(strings.TrimSpace(s), "\"'`")
	k := strings.ToUpper(strings.NewReplacer("_", "", "-", "", "+", "").Replace(s))
	sig := func(name, padding, curve string) (CryptoAsset, bool) {
		return CryptoAsset{Type: "algorithm", Name: name, Primitive: "signature", Padding: padding, Curve: curve}, true
	}
	switch k {
	case "HS256", "HS384", "HS512", "HMAC256", "HMAC384", "HMAC512":
		return algorithm("HMAC-SHA-"+k[len(k)-3:], "mac"), true
	case "RS256", "RS384", "RS512", "RSA256", "RSA384", "RSA512":
		return sig("RSA-PKCS1-1.5-SHA-"+k[len(k)-3:], "pkcs1v15", "")
	case "PS256", "PS384", "PS512":
		return sig("RSA-PSS-SHA-"+k[2:], "pss", "")
	case "ES256", "ECDSA256":
		return sig("ECDSA-P-256-SHA-256", "", "P-256")
	case "ES384", "ECDSA384":
		return sig("ECDSA-P-384-SHA-384", "", "P-384")
	case "ES512", "ECDSA512":
		return sig("ECDSA-P-521-SHA-512", "", "P-521")
	case "ES256K", "ECDSA256K":
		return sig("ECDSA-secp256k1-SHA-256", "", "secp256k1")
	case "EDDSA":
		return sig("EdDSA", "", "")
	case "ED25519":
		return sig("Ed25519", "", "")
	case "ED448":
		return sig("Ed448", "", "")
	case "RSA15":
		return CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "pke", Padding: "pkcs1v15"}, true
	case "RSAOAEP":
		return CryptoAsset{Type: "algorithm", Name: "RSA-OAEP", Primitive: "pke", Padding: "oaep"}, true
	case "RSAOAEP256", "RSAOAEP384", "RSAOAEP512":
		return CryptoAsset{Type: "algorithm", Name: "RSA-OAEP-SHA-" + k[7:], Primitive: "pke", Padding: "oaep"}, true
	case "ECDHES", "ECDHESA128KW", "ECDHESA192KW", "ECDHESA256KW":
		return algorithm("ECDH-ES", "key-agree"), true
	case "A128KW", "A192KW", "A256KW":
		return CryptoAsset{Type: "algorithm", Name: "AES-" + k[1:4] + "-KW", Primitive: "block-cipher", Mode: "kw"}, true
	case "A128GCMKW", "A192GCMKW", "A256GCMKW", "A128GCM", "A192GCM", "A256GCM":
		return CryptoAsset{Type: "algorithm", Name: "AES-" + k[1:4] + "-GCM", Primitive: "ae", Mode: "gcm"}, true
	case "A128CBCHS256", "A192CBCHS384", "A256CBCHS512":
		return CryptoAsset{Type: "algorithm", Name: "AES-" + k[1:4] + "-CBC-HMAC-SHA-" + k[9:], Primitive: "ae", Mode: "cbc"}, true
	case "MLDSA44", "MLDSA65", "MLDSA87":
		// The JOSE names of FIPS 204 (draft-ietf-cose-dilithium), as jose 6
		// and other libraries accept them.
		return CryptoAsset{Type: "algorithm", Name: "ML-DSA-" + k[5:], Primitive: "signature", Params: k[5:]}, true
	case "PBES2HS256A128KW", "PBES2HS384A192KW", "PBES2HS512A256KW":
		return algorithm("PBES2-HS"+k[7:10]+"+A"+k[11:14]+"KW", "kdf"), true
	}
	return CryptoAsset{}, false
}

// joseSigningNames: the JWS algorithms a library may name.
var joseSigningNames = []string{"HS256", "HS384", "HS512", "RS256", "RS384", "RS512", "PS256", "PS384", "PS512",
	"ES256", "ES384", "ES512", "ES256K", "EdDSA", "Ed25519", "Ed448"}

// joseEncryptionNames: the JWE key-management and content-encryption
// algorithms, as Go and Java constants spell them.
var joseEncryptionNames = []string{"RSA1_5", "RSA_OAEP", "RSA_OAEP_256", "RSA_OAEP_384", "RSA_OAEP_512",
	"ECDH_ES", "ECDH_ES_A128KW", "ECDH_ES_A192KW", "ECDH_ES_A256KW", "A128KW", "A192KW", "A256KW",
	"A128GCMKW", "A192GCMKW", "A256GCMKW", "PBES2_HS256_A128KW", "PBES2_HS384_A192KW", "PBES2_HS512_A256KW",
	"A128GCM", "A192GCM", "A256GCM", "A128CBC_HS256", "A192CBC_HS384", "A256CBC_HS512"}

func joseNamed(named namedFn, prefix, name, fn string) {
	if a, ok := joseAlgorithm(name); ok {
		named(prefix, a, fn)
	}
}

func joseCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	jwsFallback := unresolved("signature")

	// golang-jwt: SigningMethodRS256 and the rest are values of a signing
	// method; GetSigningMethod("RS256") looks one up by name.
	for _, pkg := range joseGoJWT {
		p := "go:" + pkg + "#"
		none(p, whyJOSE)
		for _, n := range joseSigningNames {
			joseNamed(named, p+"SigningMethod"+n, n, "sign")
		}
		none(p+"SigningMethodNone", whyJOSENone)
		byArg(p+"GetSigningMethod", 0, joseAlgorithm, jwsFallback, "sign")
		for _, t := range []string{"SigningMethodHMAC", "SigningMethodRSA", "SigningMethodRSAPSS", "SigningMethodECDSA", "SigningMethodEd25519"} {
			op(p+t+".", whyMethod)
		}
		op(p+"Token.SignedString", whyMethod)
		op(p+"Token.SigningString", whyMethod)
	}

	// go-jose: the algorithm constants (jose.RS256, jose.ECDH_ES,
	// jose.A256GCM).
	for _, pkg := range joseGoJose {
		p := "go:" + pkg + "#"
		none(p, whyJOSE)
		for _, n := range append(append([]string{}, joseSigningNames...), joseEncryptionNames...) {
			fn := "sign"
			if strings.Contains(n, "_") || strings.HasPrefix(n, "A1") || strings.HasPrefix(n, "A2") || strings.HasPrefix(n, "A9") {
				fn = "encrypt"
			}
			joseNamed(named, p+n, n, fn)
		}
		op(p+"JSONWebSignature.Verify", whyMethod)
		op(p+"JSONWebEncryption.Decrypt", whyMethod)
	}

	jwxCatalog(named, none, op)

	// auth0 java-jwt: Algorithm.RSA256(key), ECDSA512(key), HMAC256(secret).
	a0 := "jvm:com.auth0.jwt"
	none(a0+"#", whyJOSE)
	none(a0+".", whyJOSE)
	for _, n := range []string{"HMAC256", "HMAC384", "HMAC512", "RSA256", "RSA384", "RSA512", "ECDSA256", "ECDSA384", "ECDSA512", "ECDSA256K"} {
		fn := "sign"
		if strings.HasPrefix(n, "HMAC") {
			fn = "tag"
		}
		joseNamed(named, a0+".algorithms#Algorithm."+n, n, fn)
	}
	none(a0+".algorithms#Algorithm.none", whyJOSENone)
	op(a0+".algorithms#Algorithm.sign", whyMethod)
	op(a0+".algorithms#Algorithm.verify", whyMethod)

	// jjwt: SignatureAlgorithm.RS256 (0.11) and Jwts.SIG.RS256 (0.12).
	jj := "jvm:io.jsonwebtoken"
	none(jj+"#", whyJOSE)
	none(jj+".", whyJOSE)
	for _, n := range joseSigningNames {
		joseNamed(named, jj+"#SignatureAlgorithm."+n, n, "sign")
		joseNamed(named, jj+"#Jwts.SIG."+n, n, "sign")
	}
	none(jj+"#SignatureAlgorithm.NONE", whyJOSENone)

	// Nimbus JOSE+JWT: the algorithm constants, their parse methods, and
	// the signers, encrypters and key generators that fix an algorithm.
	nb := "jvm:com.nimbusds.jose"
	none(nb+"#", whyJOSE)
	none(nb+".", whyJOSE)
	none("jvm:com.nimbusds.jwt#", whyJOSE)
	none("jvm:com.nimbusds.jwt.", whyJOSE)
	for _, n := range joseSigningNames {
		joseNamed(named, nb+"#JWSAlgorithm."+strings.ToUpper(n), n, "sign")
	}
	for _, n := range joseEncryptionNames {
		if strings.HasSuffix(n, "GCM") || strings.Contains(n, "CBC") {
			joseNamed(named, nb+"#EncryptionMethod."+n, n, "encrypt")
			continue
		}
		joseNamed(named, nb+"#JWEAlgorithm."+n, n, "encrypt")
	}
	none(nb+"#JWEAlgorithm.DIR", whyJOSE)
	byArg(nb+"#JWSAlgorithm.parse", 0, joseAlgorithm, jwsFallback, "sign")
	byArg(nb+"#JWEAlgorithm.parse", 0, joseAlgorithm, unresolved("pke"), "encrypt")
	byArg(nb+"#EncryptionMethod.parse", 0, joseAlgorithm, unresolved("ae"), "encrypt")
	for c, a := range map[string]struct {
		a  CryptoAsset
		fn string
	}{
		"RSASSASigner": {algorithm("RSA", "signature"), "sign"}, "RSASSAVerifier": {algorithm("RSA", "signature"), "verify"},
		"ECDSASigner": {algorithm("ECDSA", "signature"), "sign"}, "ECDSAVerifier": {algorithm("ECDSA", "signature"), "verify"},
		"Ed25519Signer": {algorithm("Ed25519", "signature"), "sign"}, "Ed25519Verifier": {algorithm("Ed25519", "signature"), "verify"},
		"MACSigner": {algorithm("HMAC", "mac"), "tag"}, "MACVerifier": {algorithm("HMAC", "mac"), "verify"},
		"RSAEncrypter": {algorithm("RSA", "pke"), "encrypt"}, "RSADecrypter": {algorithm("RSA", "pke"), "decrypt"},
		"ECDHEncrypter": {algorithm("ECDH-ES", "key-agree"), "encapsulate"}, "ECDHDecrypter": {algorithm("ECDH-ES", "key-agree"), "decapsulate"},
		"X25519Encrypter": {algorithm("x25519", "key-agree"), "encapsulate"}, "X25519Decrypter": {algorithm("x25519", "key-agree"), "decapsulate"},
		"AESEncrypter": {algorithm("AES-KW", "block-cipher"), "encrypt"}, "AESDecrypter": {algorithm("AES-KW", "block-cipher"), "decrypt"},
		"PasswordBasedEncrypter": {algorithm("PBES2", "kdf"), "encrypt"}, "PasswordBasedDecrypter": {algorithm("PBES2", "kdf"), "decrypt"},
	} {
		p := nb + ".crypto#" + c
		named(p+"."+c, a.a, a.fn) // the constructor
		op(p+".", whyMethod)
	}
	for c, a := range map[string]CryptoAsset{
		"RSAKeyGenerator": algorithm("RSA", "pke"), "ECKeyGenerator": algorithm("EC", "signature"),
		"OctetKeyPairGenerator": algorithm("EdDSA", "signature"), "OctetSequenceKeyGenerator": unresolved("mac"),
	} {
		p := nb + ".jwk.gen#" + c
		named(p+"."+c, a, "keygen")
		op(p+".", whyMethod)
	}
	for c, n := range map[string][2]string{"P_256": {"ECDSA-P-256", "P-256"}, "P_384": {"ECDSA-P-384", "P-384"},
		"P_521": {"ECDSA-P-521", "P-521"}, "SECP256K1": {"ECDSA-secp256k1", "secp256k1"}, "Ed25519": {"Ed25519", ""},
		"Ed448": {"Ed448", ""}, "X25519": {"x25519", ""}, "X448": {"x448", ""}} {
		prim := "signature"
		if strings.HasPrefix(c, "X") {
			prim = "key-agree"
		}
		named(nb+".jwk#Curve."+c, CryptoAsset{Type: "algorithm", Name: n[0], Primitive: prim, Curve: n[1]}, "")
	}

	// PyJWT: jwt.encode(payload, key, algorithm="HS256") and
	// jwt.decode(token, key, algorithms=[...]); python-jose the same, and
	// jws.sign(payload, key, headers, algorithm).
	for _, m := range []string{"py:jwt", "py:jose", "py:jose.jwt", "py:jose.jws", "py:jose.jwe", "py:jose.jwk", "py:jwcrypto"} {
		none(m, whyJOSE)
		none(m+".", whyJOSE)
	}
	for _, f := range []string{"py:jwt.encode", "py:jwt.PyJWT.encode", "py:jwt.api_jwt.encode", "py:jose.jwt.encode"} {
		byArg(f, 2, joseAlgorithm, jwsFallback, "sign")
	}
	byArg("py:jose.jws.sign", 3, joseAlgorithm, jwsFallback, "sign")
	for _, f := range []string{"py:jwt.decode", "py:jwt.PyJWT.decode", "py:jwt.api_jwt.decode", "py:jose.jwt.decode", "py:jose.jws.verify"} {
		byArg(f, 2, joseAlgorithmList, jwsFallback, "verify")
	}
	for _, c := range []string{"RSAAlgorithm", "RSAPSSAlgorithm", "ECAlgorithm", "OKPAlgorithm", "HMACAlgorithm"} {
		op("py:jwt.algorithms."+c+".", whyMethod)
	}
	jsLibCatalog(named, byArg, op, none)
}

// jwxCatalog: lestrrat-go/jwx.
func jwxCatalog(named namedFn, none, op whyFn) {
	// lestrrat-go/jwx: jwa.RS256 (a constant up to v2, a function from
	// v3), the curves jwa.P256 and jwa.Ed25519, and the calls that sign,
	// verify, encrypt and decrypt with the algorithm an option carries.
	for _, base := range joseGoJWX {
		for _, sub := range []string{"jwa", "jwt", "jws", "jwe", "jwk", "jwt/openid", "jws/jwsbb", "jwe/jwebb", "cert", "x25519"} {
			none("go:"+base+"/"+sub+"#", whyJOSE)
		}
		p := "go:" + base + "/jwa#"
		for _, n := range append(append([]string{}, joseSigningNames...), joseEncryptionNames...) {
			fn := "sign"
			if strings.Contains(n, "_") || strings.HasPrefix(n, "A1") || strings.HasPrefix(n, "A2") {
				fn = "encrypt"
			}
			joseNamed(named, p+n, n, fn)
		}
		for _, n := range []string{"MLDSA44", "MLDSA65", "MLDSA87"} {
			joseNamed(named, p+n, n, "sign")
		}
		none(p+"NoSignature", whyJOSENone)
		for c, n := range map[string][2]string{"P256": {"ECDSA-P-256", "P-256"}, "P384": {"ECDSA-P-384", "P-384"},
			"P521": {"ECDSA-P-521", "P-521"}, "Secp256k1": {"ECDSA-secp256k1", "secp256k1"},
			"X25519": {"x25519", ""}, "X448": {"x448", ""}} {
			prim := "signature"
			if strings.HasPrefix(c, "X") {
				prim = "key-agree"
			}
			named(p+c, CryptoAsset{Type: "algorithm", Name: n[0], Primitive: prim, Curve: n[1]}, "")
		}
		for f, why := range map[string]string{
			"jwt#Sign": whyJOSEOption, "jws#Sign": whyJOSEOption, "jws#Verify": whyJOSEOption, "jwt#Parse": whyJOSEOption,
			"jwt#ParseString": whyJOSEOption, "jwt#ParseRequest": whyJOSEOption, "jwe#Encrypt": whyJOSEOption,
			"jwe#Decrypt": whyJOSEOption} {
			op("go:"+base+"/"+f, why)
		}
	}
}

// joseAlgorithmList reads a list of JOSE names with one entry (["RS256"]);
// a list of several names no single algorithm.
func joseAlgorithmList(s string) (CryptoAsset, bool) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[") || strings.HasPrefix(s, "(") {
		s = strings.TrimSpace(s[1 : len(s)-1])
		s = strings.TrimSuffix(s, ",")
		if strings.Contains(s, ",") {
			return CryptoAsset{}, false
		}
	}
	return joseAlgorithm(s)
}
