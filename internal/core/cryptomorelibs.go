package core

import "strings"

// More libraries the CBOM reads: SSH (JSch for Java, paramiko for Python),
// jwcrypto and PyJWT's algorithm classes for Python, and jasypt for Java.
// Each has a rule for the names that fix an algorithm; the rest of the
// library names none.

const (
	whySSHLib    = "part of an SSH library that names no algorithm (sessions, channels, host keys, options)"
	whyJasyptLib = "part of jasypt that names no algorithm (configuration, pooling, property handling)"
)

// moreLibsJVM: the Java packages read here.
var moreLibsJVM = []string{"com.jcraft.jsch", "org.jasypt"}

// moreLibsScope reports a key of a library this file's rules read.
func moreLibsScope(key string) bool {
	if !strings.HasPrefix(key, "jvm:") {
		return false
	}
	pkg, _, _ := strings.Cut(key[4:], "#")
	for _, p := range moreLibsJVM {
		if pkg == p || strings.HasPrefix(pkg, p+".") {
			return true
		}
	}
	return false
}

var sshProtocol = protocol("SSH", "ssh", "")

func moreLibsCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	// JSch: KeyPair.genKeyPair(jsch, KeyPair.RSA, 2048); the key types are
	// int constants.
	j := "jvm:com.jcraft.jsch"
	none(j+"#", whySSHLib)
	none(j+".", whySSHLib)
	// A constant compared (KeyPair.RSA == type) is not listed
	// (jvmConstantCompared).
	for c, a := range jschKeyTypes {
		named(j+"#KeyPair."+c, a, "")
	}
	byArg(j+"#KeyPair.genKeyPair", 1, jschKeyType, unresolved("signature"), "keygen")
	none(j+"#KeyPair.load", whyKeyCodec)
	for _, m := range []string{"writePrivateKey", "writePublicKey", "writeSECSHPublicKey", "decrypt", "getFingerPrint",
		"getPublicKeyBlob", "getSignature", "getVerifier", "getKeySize", "getKeyType", "dispose", "isEncrypted",
		"getPublicKeyComment", "setPublicKeyComment", "setPassphrase", "forSSHAgent"} {
		op(j+"#KeyPair."+m, whyMethod)
	}
	named(j+"#JSch.getSession", sshProtocol, "")

	// jasypt: an encryptor's or a configuration's setAlgorithm names a
	// JCA password-based algorithm (classifyCrypto reads that method on
	// any jasypt class); the fixed-algorithm utilities name theirs.
	ja := "jvm:org.jasypt"
	none(ja+"#", whyJasyptLib)
	none(ja+".", whyJasyptLib)
	for c, n := range map[string]string{"BasicTextEncryptor": "PBEWithMD5AndDES", "StrongTextEncryptor": "PBEWithMD5AndTripleDES",
		"AES256TextEncryptor": "PBEWithHMACSHA512AndAES_256"} {
		if a, ok := parseJCAAlgorithm(n); ok {
			named(ja+".util.text#"+c+"."+c, a, "encrypt")
		}
	}

	// jwcrypto: the algorithm is a header's "alg", often set elsewhere; a
	// token made or read here is a signature (or, for JWE, an encryption)
	// whose algorithm the site does not fix.
	jc := "py:jwcrypto"
	none(jc+".jwk", whyKeyCodec)
	byArg(jc+".jwk.JWK.generate", 0, jwkKeyType, unresolved("other"), "keygen")
	// jwt.JWT(key=k, jwt=token, algs=["RS256"]) does fix it.
	byArg(jc+".jwt.JWT", 4, joseAlgorithmList, unresolved("signature"), "")
	op(jc+".jwt.JWT.", whyMethod)
	for cls, a := range map[string]CryptoAsset{"jws.JWS": unresolved("signature"), "jwe.JWE": unresolved("ae")} {
		named(jc+"."+cls, a, "")
		op(jc+"."+cls+".", whyMethod)
	}

	// PyJWT's algorithm classes (jwt.algorithms.RSAAlgorithm(hashes.SHA256))
	// and the hashes module it re-exports from cryptography.
	al := "py:jwt.algorithms."
	named(al+"RSAAlgorithm", CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "signature", Padding: "pkcs1v15"}, "sign")
	named(al+"RSAPSSAlgorithm", CryptoAsset{Type: "algorithm", Name: "RSA-PSS", Primitive: "signature", Padding: "pss"}, "sign")
	named(al+"ECAlgorithm", algorithm("ECDSA", "signature"), "sign")
	named(al+"OKPAlgorithm", algorithm("EdDSA", "signature"), "sign")
	named(al+"HMACAlgorithm", algorithm("HMAC", "mac"), "tag")
	for _, n := range []string{"SHA1", "SHA224", "SHA256", "SHA384", "SHA512"} {
		named(al+"hashes."+n, pyHash(n), "digest")
		for _, c := range []string{"RSAAlgorithm", "RSAPSSAlgorithm", "ECAlgorithm", "HMACAlgorithm"} {
			named(al+c+"."+n, pyHash(n), "digest")
		}
	}

	// paramiko: the key classes name the algorithm; a client or a
	// transport is an SSH session.
	pm := "py:paramiko"
	none(pm, whySSHLib)
	none(pm+".", whySSHLib)
	for _, path := range []string{"", ".rsakey", ".dsskey", ".ecdsakey", ".ed25519key", ".client", ".transport"} {
		p := pm + path + "."
		named(p+"RSAKey", pyRSA, "")
		byArg(p+"RSAKey.generate", 0, withParams(pyRSA), pyRSA, "keygen")
		named(p+"DSSKey", algorithm("DSA", "signature"), "")
		named(p+"ECDSAKey", algorithm("ECDSA", "signature"), "")
		named(p+"Ed25519Key", algorithm("Ed25519", "signature"), "")
		named(p+"SSHClient", sshProtocol, "")
		named(p+"Transport", sshProtocol, "")
	}
}

// jschKeyTypes: JSch's KeyPair type constants, by name.
var jschKeyTypes = map[string]CryptoAsset{
	"DSA": algorithm("DSA", "signature"), "RSA": algorithm("RSA", "pke"), "ECDSA": algorithm("ECDSA", "signature"),
	"ED25519": algorithm("Ed25519", "signature"), "ED448": algorithm("Ed448", "signature"),
}

// jschKeyType reads a JSch key type: the constant's name (KeyPair.RSA) or
// its value (DSA 1, RSA 2, ECDSA 3, ED25519 5, ED448 6).
func jschKeyType(s string) (CryptoAsset, bool) {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '.'); i >= 0 {
		s = s[i+1:]
	}
	if n, ok := map[string]string{"1": "DSA", "2": "RSA", "3": "ECDSA", "5": "ED25519", "6": "ED448"}[s]; ok {
		s = n
	}
	a, ok := jschKeyTypes[s]
	return a, ok
}

// jwkKeyType reads a JWK key type that names an algorithm family (RSA,
// EC); OKP and oct name none on their own.
func jwkKeyType(s string) (CryptoAsset, bool) {
	switch strings.ToUpper(strings.Trim(strings.TrimSpace(s), "\"'")) {
	case "RSA":
		return algorithm("RSA", "pke"), true
	case "EC":
		return algorithm("EC", "other"), true
	}
	return CryptoAsset{}, false
}

func init() {
	cryptoParams["py:jwcrypto.jwk.JWK.generate"] = []string{"kty", "size", "crv", "alg", "kid", "use"}
	cryptoParams["py:jwcrypto.jwt.JWT"] = []string{"header", "claims", "jwt", "key", "algs", "default_claims", "check_claims", "expected_type"}
	for _, path := range []string{"", ".rsakey"} {
		cryptoParams["py:paramiko"+path+".RSAKey.generate"] = []string{"bits", "progress_func"}
	}
}
