package core

import "strings"

// Bouncy Castle's lightweight API (org.bouncycastle.crypto and
// org.bouncycastle.pqc.crypto) and its JCA provider class. The library is
// a dependency, not the JDK: the index records a constructor call as the
// type's own name, so a type's name is an asset only where the source
// writes `new Type(` (bcConstructed). A class's methods are operations;
// a static generator (OpenBSDBCrypt.generate) names its algorithm.

const bcPrefix = "jvm:org.bouncycastle."

// bcScope: the Bouncy Castle packages the CBOM reads. Its encoders, ASN.1
// and certificate builders are not cryptographic assets of their own.
func bcScope(key string) bool {
	pkg, _, _ := strings.Cut(strings.TrimPrefix(key, "jvm:"), "#")
	for _, p := range []string{"org.bouncycastle.crypto", "org.bouncycastle.pqc.crypto", "org.bouncycastle.jce.provider",
		"org.bouncycastle.pqc.jcajce.provider"} {
		if pkg == p || strings.HasPrefix(pkg, p+".") {
			return true
		}
	}
	return false
}

func bcCatalog(named namedFn, byArg byArgFn, op, none whyFn) {
	cls := func(pkg, class string, a CryptoAsset, fn string) { bcClass(named, op, pkg, class, a, fn) }
	static := func(pkg, class string, a CryptoAsset, fn string, methods ...string) {
		p := bcPrefix + pkg + "#" + class
		none(p, whyTypeName)
		op(p+".", whyMethod)
		for _, m := range methods {
			named(p+"."+m, a, fn)
		}
	}

	// Digests.
	for c, n := range map[string]string{
		"MD2Digest": "MD2", "MD4Digest": "MD4", "MD5Digest": "MD5", "SHA1Digest": "SHA-1", "SHA224Digest": "SHA-224",
		"SHA256Digest": "SHA-256", "SHA384Digest": "SHA-384", "SHA512Digest": "SHA-512", "RIPEMD128Digest": "RIPEMD-128",
		"RIPEMD160Digest": "RIPEMD-160", "RIPEMD256Digest": "RIPEMD-256", "RIPEMD320Digest": "RIPEMD-320",
		"SM3Digest": "SM3", "WhirlpoolDigest": "Whirlpool", "TigerDigest": "Tiger", "GOST3411Digest": "GOST R 34.11-94",
		"GOST3411_2012_256Digest": "Streebog-256", "GOST3411_2012_512Digest": "Streebog-512", "Blake3Digest": "BLAKE3",
		"SHA512tDigest": "SHA-512/t", "SHA3Digest": "SHA3", "KeccakDigest": "Keccak", "SHAKEDigest": "SHAKE",
		"Blake2bDigest": "BLAKE2b", "Blake2sDigest": "BLAKE2s", "Blake2xsDigest": "BLAKE2xs", "CSHAKEDigest": "cSHAKE",
		"TupleHash": "TupleHash", "ParallelHash": "ParallelHash", "Haraka256Digest": "Haraka-256", "Haraka512Digest": "Haraka-512",
		"AsconHash": "Ascon-Hash", "AsconHash256": "Ascon-Hash256", "AsconXof128": "Ascon-XOF128", "ISAPDigest": "ISAP-Hash",
		"NullDigest": "", "ShortenedDigest": "", "NonMemoableDigest": "", "Prehash": "", "EncodableDigest": "",
	} {
		if n == "" {
			op(bcPrefix+"crypto.digests#"+c, "a wrapper around a digest chosen where it is made")
			continue
		}
		prim := "hash"
		if strings.HasPrefix(n, "SHAKE") || strings.HasPrefix(n, "cSHAKE") || strings.Contains(n, "XOF") {
			prim = "xof"
		}
		cls("crypto.digests", c, algorithm(n, prim), "digest")
	}

	// Block and stream ciphers, and RSA and ElGamal engines.
	for c, a := range map[string]CryptoAsset{
		"AESEngine": algorithm("AES", "block-cipher"), "AESFastEngine": algorithm("AES", "block-cipher"),
		"AESLightEngine": algorithm("AES", "block-cipher"), "AESWrapEngine": {Type: "algorithm", Name: "AES-KW", Primitive: "other", Mode: "other"},
		"AESWrapPadEngine": {Type: "algorithm", Name: "AES-KWP", Primitive: "other", Mode: "other"},
		"DESEngine":        algorithm("DES", "block-cipher"), "DESedeEngine": algorithm("3DES", "block-cipher"),
		"DESedeWrapEngine": algorithm("3DES", "block-cipher"),
		"BlowfishEngine":   algorithm("Blowfish", "block-cipher"), "TwofishEngine": algorithm("Twofish", "block-cipher"),
		"SerpentEngine": algorithm("Serpent", "block-cipher"), "CamelliaEngine": algorithm("CAMELLIA", "block-cipher"),
		"CamelliaLightEngine": algorithm("CAMELLIA", "block-cipher"), "ARIAEngine": algorithm("ARIA", "block-cipher"),
		"SM4Engine": algorithm("SM4", "block-cipher"), "SEEDEngine": algorithm("SEED", "block-cipher"),
		"CAST5Engine": algorithm("CAST5", "block-cipher"), "CAST6Engine": algorithm("CAST6", "block-cipher"),
		"IDEAEngine": algorithm("IDEA", "block-cipher"), "RC2Engine": algorithm("RC2", "block-cipher"),
		"RC532Engine": algorithm("RC5", "block-cipher"), "RC6Engine": algorithm("RC6", "block-cipher"),
		"GOST28147Engine": algorithm("GOST 28147-89", "block-cipher"), "GOST3412_2015Engine": algorithm("Kuznyechik", "block-cipher"),
		"ThreefishEngine": algorithm("Threefish", "block-cipher"), "XTEAEngine": algorithm("XTEA", "block-cipher"),
		"TEAEngine": algorithm("TEA", "block-cipher"), "NoekeonEngine": algorithm("Noekeon", "block-cipher"),
		"RC4Engine": algorithm("RC4", "stream-cipher"), "ChaChaEngine": algorithm("ChaCha", "stream-cipher"),
		"ChaCha7539Engine": algorithm("ChaCha20", "stream-cipher"), "Salsa20Engine": algorithm("Salsa20", "stream-cipher"),
		"XSalsa20Engine": algorithm("XSalsa20", "stream-cipher"), "HC128Engine": algorithm("HC-128", "stream-cipher"),
		"HC256Engine": algorithm("HC-256", "stream-cipher"), "Grain128Engine": algorithm("Grain-128", "stream-cipher"),
		"Zuc128Engine": algorithm("ZUC-128", "stream-cipher"), "Zuc256Engine": algorithm("ZUC-256", "stream-cipher"),
		"RSAEngine": algorithm("RSA", "pke"), "RSABlindedEngine": algorithm("RSA", "pke"), "ElGamalEngine": algorithm("ElGamal", "pke"),
		"SM2Engine": algorithm("SM2", "pke"), "ChaCha20Poly1305": algorithm("ChaCha20-Poly1305", "ae"),
		"AsconAEAD128": algorithm("Ascon-AEAD128", "ae"), "AsconEngine": algorithm("Ascon", "ae"),
	} {
		cls("crypto.engines", c, a, "")
	}
	op(bcPrefix+"crypto.engines#RSACoreEngine", whyMethod)

	// Modes: the cipher is the one the mode is made over.
	for c, a := range map[string]CryptoAsset{
		"GCMBlockCipher":    {Type: "algorithm", Name: "GCM", Primitive: "ae", Mode: "gcm", Unresolved: true},
		"GCMSIVBlockCipher": {Type: "algorithm", Name: "GCM-SIV", Primitive: "ae", Mode: "other", Unresolved: true},
		"CCMBlockCipher":    {Type: "algorithm", Name: "CCM", Primitive: "ae", Mode: "ccm", Unresolved: true},
		"EAXBlockCipher":    {Type: "algorithm", Name: "EAX", Primitive: "ae", Mode: "other", Unresolved: true},
		"OCBBlockCipher":    {Type: "algorithm", Name: "OCB", Primitive: "ae", Mode: "other", Unresolved: true},
		"CBCBlockCipher":    {Type: "algorithm", Name: "CBC", Primitive: "block-cipher", Mode: "cbc", Unresolved: true},
		"CTRBlockCipher":    {Type: "algorithm", Name: "CTR", Primitive: "block-cipher", Mode: "ctr", Unresolved: true},
		"SICBlockCipher":    {Type: "algorithm", Name: "CTR", Primitive: "block-cipher", Mode: "ctr", Unresolved: true},
		"CFBBlockCipher":    {Type: "algorithm", Name: "CFB", Primitive: "block-cipher", Mode: "cfb", Unresolved: true},
		"OFBBlockCipher":    {Type: "algorithm", Name: "OFB", Primitive: "block-cipher", Mode: "ofb", Unresolved: true},
		"ChaCha20Poly1305":  algorithm("ChaCha20-Poly1305", "ae"),
	} {
		cls("crypto.modes", c, a, "")
	}
	op(bcPrefix+"crypto.modes#", "a block cipher mode's helper; the cipher is chosen where it is made")
	op(bcPrefix+"crypto.paddings#", "a padding over a cipher chosen where it is made")

	// MACs.
	for c, a := range map[string]CryptoAsset{
		"HMac": algorithm("HMAC", "mac"), "CMac": algorithm("CMAC", "mac"), "GMac": algorithm("GMAC", "mac"),
		"Poly1305": algorithm("Poly1305", "mac"), "KMAC": algorithm("KMAC", "mac"), "SipHash": algorithm("SipHash", "mac"),
		"CBCBlockCipherMac": algorithm("CBC-MAC", "mac"), "Blake3Mac": algorithm("BLAKE3", "mac"),
	} {
		cls("crypto.macs", c, a, "tag")
	}

	// Signers.
	for c, a := range map[string]CryptoAsset{
		"Ed25519Signer": algorithm("Ed25519", "signature"), "Ed25519ctxSigner": algorithm("Ed25519", "signature"),
		"Ed25519phSigner": algorithm("Ed25519ph", "signature"), "Ed448Signer": algorithm("Ed448", "signature"),
		"Ed448phSigner": algorithm("Ed448ph", "signature"), "ECDSASigner": algorithm("ECDSA", "signature"),
		"DSASigner": algorithm("DSA", "signature"), "RSADigestSigner": {Type: "algorithm", Name: "RSA-PKCS1-1.5", Primitive: "signature", Padding: "pkcs1v15"},
		"PSSSigner": algorithm("RSA-PSS", "signature"), "SM2Signer": algorithm("SM2", "signature"),
		"ECGOST3410Signer": algorithm("GOST R 34.10-2001", "signature"), "ISO9796d2Signer": algorithm("ISO 9796-2", "signature"),
	} {
		cls("crypto.signers", c, a, "sign")
	}
	op(bcPrefix+"crypto.signers#HMacDSAKCalculator", "a deterministic nonce for a signer chosen where it is made")
	op(bcPrefix+"crypto.signers#RandomDSAKCalculator", "a nonce for a signer chosen where it is made")

	// Key derivation and key generation.
	g := "crypto.generators"
	cls(g, "Argon2BytesGenerator", algorithm("Argon2", "kdf"), "keyderive")
	cls(g, "HKDFBytesGenerator", algorithm("HKDF", "kdf"), "keyderive")
	cls(g, "PKCS5S2ParametersGenerator", algorithm("PBKDF2", "kdf"), "keyderive")
	cls(g, "PKCS5S1ParametersGenerator", algorithm("PBKDF1", "kdf"), "keyderive")
	cls(g, "PKCS12ParametersGenerator", algorithm("PKCS12-KDF", "kdf"), "keyderive")
	cls(g, "KDF2BytesGenerator", algorithm("KDF2", "kdf"), "keyderive")
	cls(g, "ConcatenationKDFGenerator", algorithm("ConcatKDF", "kdf"), "keyderive")
	static(g, "OpenBSDBCrypt", algorithm("bcrypt", "kdf"), "keyderive", "generate")
	static(g, "BCrypt", algorithm("bcrypt", "kdf"), "keyderive", "generate", "passwordToByteArray")
	static(g, "SCrypt", algorithm("scrypt", "kdf"), "keyderive", "generate")
	for c, a := range map[string]CryptoAsset{
		"RSAKeyPairGenerator": algorithm("RSA", "pke"), "ECKeyPairGenerator": algorithm("EC", "other"),
		"DSAKeyPairGenerator": algorithm("DSA", "signature"), "DHKeyPairGenerator": algorithm("FFDH", "key-agree"),
		"Ed25519KeyPairGenerator": algorithm("Ed25519", "signature"), "Ed448KeyPairGenerator": algorithm("Ed448", "signature"),
		"X25519KeyPairGenerator":  {Type: "algorithm", Name: "x25519", Primitive: "key-agree", Curve: "Curve25519"},
		"X448KeyPairGenerator":    {Type: "algorithm", Name: "x448", Primitive: "key-agree", Curve: "Curve448"},
		"ElGamalKeyPairGenerator": algorithm("ElGamal", "pke"), "CipherKeyGenerator": unresolved("other"),
	} {
		cls(g, c, a, "keygen")
	}

	// Key agreement.
	for c, a := range map[string]CryptoAsset{
		"X25519Agreement":    {Type: "algorithm", Name: "x25519", Primitive: "key-agree", Curve: "Curve25519"},
		"X448Agreement":      {Type: "algorithm", Name: "x448", Primitive: "key-agree", Curve: "Curve448"},
		"ECDHBasicAgreement": algorithm("ECDH", "key-agree"), "ECDHCBasicAgreement": algorithm("ECDH", "key-agree"),
		"DHBasicAgreement": algorithm("FFDH", "key-agree"), "DHAgreement": algorithm("FFDH", "key-agree"),
	} {
		cls("crypto.agreement", c, a, "keygen")
	}

	bcParams(named, op, none)
	bcPQCAndHelpers(named, op, none)
}

// bcConstructed reports a Bouncy Castle type's own name written as the
// class of a new object (new Argon2BytesGenerator()).
func bcConstructed(line []rune, col int) bool {
	if col < 1 || col > len(line) {
		return false
	}
	before := []rune(strings.TrimRight(string(line[:col-1]), " \t"))
	n := len(before)
	return n >= 3 && string(before[n-3:]) == "new" && (n == 3 || !identRune(before[n-4]))
}

// bcClass registers a BouncyCastle class that names one algorithm: the
// type, its constructor, and its methods as operations.
func bcClass(named namedFn, op whyFn, pkg, class string, a CryptoAsset, fn string) {
	p := bcPrefix + pkg + "#" + class
	named(p, a, fn)
	op(p+".", whyMethod)
	named(p+"."+class, a, fn)
}

// bcPQCAndHelpers registers the post-quantum packages and the classes
// that name no algorithm.
func bcPQCAndHelpers(named namedFn, op, none whyFn) {
	// Post-quantum algorithms: each package's signer, KEM generator and
	// extractor, and key pair generator.
	for pkg, x := range map[string]struct {
		class string
		a     CryptoAsset
	}{
		"mlkem": {"MLKEM", algorithm("ML-KEM", "kem")}, "mldsa": {"MLDSA", algorithm("ML-DSA", "signature")},
		"slhdsa": {"SLHDSA", algorithm("SLH-DSA", "signature")}, "falcon": {"Falcon", algorithm("Falcon", "signature")},
		"crystals.kyber": {"Kyber", algorithm("ML-KEM", "kem")}, "crystals.dilithium": {"Dilithium", algorithm("ML-DSA", "signature")},
		"sphincsplus": {"SPHINCSPlus", algorithm("SPHINCS+", "signature")}, "frodo": {"Frodo", algorithm("FrodoKEM", "kem")},
		"bike": {"BIKE", algorithm("BIKE", "kem")}, "hqc": {"HQC", algorithm("HQC", "kem")},
		"cmce": {"CMCE", algorithm("Classic McEliece", "kem")}, "ntru": {"NTRU", algorithm("NTRU", "kem")},
		"xmss": {"XMSS", algorithm("XMSS", "signature")}, "lms": {"LMS", algorithm("LMS", "signature")},
	} {
		pkgName := "pqc.crypto." + pkg
		op(bcPrefix+pkgName+"#", whyOptions)
		bcClass(named, op, pkgName, x.class+"Signer", x.a, "sign")
		for _, kem := range []string{"KEM", ""} { // KyberKEMGenerator, MLKEMGenerator
			bcClass(named, op, pkgName, x.class+kem+"Generator", x.a, "encapsulate")
			bcClass(named, op, pkgName, x.class+kem+"Extractor", x.a, "decapsulate")
		}
		bcClass(named, op, pkgName, x.class+"KeyPairGenerator", x.a, "keygen")
	}

	// Interfaces and helpers that name no algorithm.
	none(bcPrefix+"crypto#", whyTypeName)
	op(bcPrefix+"crypto.util#", whyKeyCodec)
	op(bcPrefix+"crypto.io#", "a stream over a cipher, digest or signer chosen where it is made")
	none(bcPrefix+"crypto#CryptoException", whyError)
	none(bcPrefix+"crypto#DataLengthException", whyError)
	none(bcPrefix+"crypto#InvalidCipherTextException", whyError)
	none(bcPrefix+"crypto#OutputLengthException", whyError)
	none(bcPrefix+"crypto#CryptoServicesRegistrar", whyProviders)
	none(bcPrefix+"jce.provider#", whyProviders)
	none(bcPrefix+"pqc.jcajce.provider#", whyProviders)
}

// bcParams registers the parameter classes: keys and IVs are materials,
// the rest are options; Argon2's type constants name the variant.
func bcParams(named namedFn, op, none whyFn) {
	cls := func(pkg, class string, a CryptoAsset, fn string) { bcClass(named, op, pkg, class, a, fn) }
	// Parameters: keys and IVs are materials; the rest are options.
	pp := "crypto.params"
	op(bcPrefix+pp+"#", whyOptions)
	cls(pp, "KeyParameter", material("secret key", "secret-key"), "")
	cls(pp, "ParametersWithIV", material("initialization vector", "initialization-vector"), "")
	cls(pp, "AEADParameters", material("initialization vector", "initialization-vector"), "")
	for _, k := range []string{"RSAPrivateCrtKeyParameters", "ECPrivateKeyParameters", "Ed25519PrivateKeyParameters",
		"Ed448PrivateKeyParameters", "X25519PrivateKeyParameters", "X448PrivateKeyParameters", "DSAPrivateKeyParameters",
		"DHPrivateKeyParameters"} {
		cls(pp, k, material(strings.TrimSuffix(strings.TrimSuffix(k, "KeyParameters"), "Private")+" private key", "private-key"), "")
	}
	for _, k := range []string{"ECPublicKeyParameters", "Ed25519PublicKeyParameters", "Ed448PublicKeyParameters",
		"X25519PublicKeyParameters", "X448PublicKeyParameters", "DSAPublicKeyParameters", "DHPublicKeyParameters"} {
		cls(pp, k, material(strings.TrimSuffix(strings.TrimSuffix(k, "KeyParameters"), "Public")+" public key", "public-key"), "")
	}
	for c, n := range map[string]string{"ARGON2_i": "Argon2i", "ARGON2_d": "Argon2d", "ARGON2_id": "Argon2id"} {
		named(bcPrefix+pp+"#Argon2Parameters."+c, algorithm(n, "kdf"), "keyderive")
	}

}
