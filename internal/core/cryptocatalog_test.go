package core

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

var updateCBOMGolden = flag.Bool("update-cbom", false, "rewrite the CBOM golden files under testdata/cbom")

// The argument parsers, on names as each API writes them.
func TestCryptoArgumentParsers(t *testing.T) {
	type want struct{ name, primitive, mode, padding string }
	for _, tc := range []struct {
		parse func(string) (CryptoAsset, bool)
		in    string
		want  want
	}{
		{parseHashName, "SHA-256", want{"SHA-256", "hash", "", ""}},
		{parseHashName, "sha256", want{"SHA-256", "hash", "", ""}},
		{parseHashName, "SHA256", want{"SHA-256", "hash", "", ""}},
		{parseHashName, "SHA", want{"SHA-1", "hash", "", ""}},
		{parseHashName, "sha1", want{"SHA-1", "hash", "", ""}},
		{parseHashName, "MD5", want{"MD5", "hash", "", ""}},
		{parseHashName, "SHA-512/256", want{"SHA-512/256", "hash", "", ""}},
		{parseHashName, "sha512-256", want{"SHA-512/256", "hash", "", ""}},
		{parseHashName, "SHA3-256", want{"SHA3-256", "hash", "", ""}},
		{parseHashName, "shake256", want{"SHAKE256", "xof", "", ""}},
		{parseHashName, "ripemd160", want{"RIPEMD-160", "hash", "", ""}},
		{parseJCATransformation, "AES/GCM/NoPadding", want{"AES-GCM", "ae", "gcm", ""}},
		{parseJCATransformation, "AES/CBC/PKCS5Padding", want{"AES-CBC-PKCS5", "block-cipher", "cbc", "pkcs5"}},
		{parseJCATransformation, "AES/CBC/NoPadding", want{"AES-CBC-NoPadding", "block-cipher", "cbc", "raw"}},
		{parseJCATransformation, "AES/ECB/PKCS5Padding", want{"AES-ECB-PKCS5", "block-cipher", "ecb", "pkcs5"}},
		{parseJCATransformation, "AES", want{"AES-ECB-PKCS5", "block-cipher", "ecb", "pkcs5"}},
		{parseJCATransformation, "AES/CTR/NoPadding", want{"AES-CTR", "block-cipher", "ctr", ""}},
		{parseJCATransformation, "AES_256/GCM/NoPadding", want{"AES-256-GCM", "ae", "gcm", ""}},
		{parseJCATransformation, "DESede/CBC/PKCS5Padding", want{"3DES-CBC-PKCS5", "block-cipher", "cbc", "pkcs5"}},
		{parseJCATransformation, "RSA/ECB/PKCS1Padding", want{"RSA-PKCS1-1.5", "pke", "", "pkcs1v15"}},
		{parseJCATransformation, "RSA", want{"RSA-PKCS1-1.5", "pke", "", "pkcs1v15"}},
		{parseJCATransformation, "RSA/ECB/OAEPWithSHA-256AndMGF1Padding", want{"RSA-OAEP-SHA-256", "pke", "", "oaep"}},
		{parseJCATransformation, "RSA/ECB/OAEPPadding", want{"RSA-OAEP", "pke", "", "oaep"}},
		{parseJCATransformation, "RSA/ECB/NoPadding", want{"RSA", "pke", "", "raw"}},
		{parseJCATransformation, "ChaCha20-Poly1305", want{"ChaCha20-Poly1305", "ae", "", ""}},
		{parseJCASignature, "SHA256withRSA", want{"RSA-PKCS1-1.5-SHA-256", "signature", "", "pkcs1v15"}},
		{parseJCASignature, "SHA256withECDSA", want{"ECDSA-SHA-256", "signature", "", ""}},
		{parseJCASignature, "SHA256withRSA/PSS", want{"RSA-PSS-SHA-256", "signature", "", ""}},
		{parseJCASignature, "SHA256withRSAandMGF1", want{"RSA-PSS-SHA-256", "signature", "", ""}},
		{parseJCASignature, "SHA1withDSA", want{"DSA-SHA-1", "signature", "", ""}},
		{parseJCASignature, "NONEwithRSA", want{"RSA-PKCS1-1.5", "signature", "", "pkcs1v15"}},
		{parseJCASignature, "RSASSA-PSS", want{"RSA-PSS", "signature", "", ""}},
		{parseJCASignature, "Ed25519", want{"Ed25519", "signature", "", ""}},
		{parseJCASignature, "ML-DSA-65", want{"ML-DSA-65", "signature", "", ""}},
		{parseJCAAlgorithm, "HmacSHA256", want{"HMAC-SHA-256", "mac", "", ""}},
		{parseJCAAlgorithm, "HmacMD5", want{"HMAC-MD5", "mac", "", ""}},
		{parseJCAAlgorithm, "PBKDF2WithHmacSHA256", want{"PBKDF2-SHA-256", "kdf", "", ""}},
		{parseJCAAlgorithm, "PBEWithMD5AndDES", want{"PBES1-DES-MD5", "other", "", ""}},
		{parseJCAAlgorithm, "PBEWithHmacSHA256AndAES_256", want{"PBES2-AES-256-SHA-256", "other", "", ""}},
		{parseJCAAlgorithm, "EC", want{"EC", "other", "", ""}},
		{parseJCAAlgorithm, "X25519", want{"x25519", "key-agree", "", ""}},
		{parseJCAAlgorithm, "DiffieHellman", want{"FFDH", "key-agree", "", ""}},
		{parseJCAAlgorithm, "AESWrap", want{"AES-KW", "other", "other", ""}},
		{parseJCAAlgorithm, "ML-KEM-768", want{"ML-KEM-768", "kem", "", ""}},
		{parseNodeCipher, "aes-256-gcm", want{"AES-256-GCM", "ae", "gcm", ""}},
		{parseNodeCipher, "aes-128-cbc", want{"AES-128-CBC", "block-cipher", "cbc", ""}},
		{parseNodeCipher, "aes256", want{"AES-256-CBC", "block-cipher", "cbc", ""}},
		{parseNodeCipher, "aes-128-ctr", want{"AES-128-CTR", "block-cipher", "ctr", ""}},
		{parseNodeCipher, "chacha20-poly1305", want{"ChaCha20-Poly1305", "ae", "", ""}},
		{parseNodeCipher, "des-ede3-cbc", want{"3DES-CBC", "block-cipher", "cbc", ""}},
		{parseNodeCipher, "id-aes256-wrap", want{"AES-256-KW", "other", "other", ""}},
		{parseNodeCipher, "aes-128-cbc-hmac-sha256", want{"AES-128-CBC-HMAC-SHA256", "ae", "cbc", ""}},
		{parseNodeSignature, "RSA-SHA256", want{"RSA-PKCS1-1.5-SHA-256", "signature", "", "pkcs1v15"}},
		{parseNodeSignature, "sha256", want{"signature with SHA-256", "signature", "", ""}},
		{parseNodeSignature, "ecdsa-with-SHA384", want{"ECDSA-SHA-384", "signature", "", ""}},
		{parseNodeKeyType, "rsa", want{"RSA", "pke", "", ""}},
		{parseNodeKeyType, "ed25519", want{"Ed25519", "signature", "", ""}},
		{parseNodeKeyType, "ml-kem-768", want{"ML-KEM-768", "kem", "", ""}},
		{parseWebCrypto, "AES-GCM", want{"AES-GCM", "ae", "gcm", ""}},
		{parseWebCrypto, "AES-CBC", want{"AES-CBC-PKCS7", "block-cipher", "cbc", "pkcs7"}},
		{parseWebCrypto, "AES-KW", want{"AES-KW", "other", "other", ""}},
		{parseWebCrypto, "RSASSA-PKCS1-v1_5", want{"RSA-PKCS1-1.5", "signature", "", "pkcs1v15"}},
		{parseWebCrypto, "RSA-OAEP", want{"RSA-OAEP", "pke", "", "oaep"}},
		{parseWebCrypto, "SHA-384", want{"SHA-384", "hash", "", ""}},
		{parseWebCrypto, "X25519", want{"x25519", "key-agree", "", ""}},
		{parseTLSName, "TLSv1.3", want{"TLS 1.3", "", "", ""}},
		{parseTLSName, "TLS", want{"TLS", "", "", ""}},
		{parseTLSName, "SSLv3", want{"SSL 3.0", "", "", ""}},
		{parseKeyStore, "PKCS12", want{"PKCS12 key store", "", "", ""}},
		{parseCurve, "secp256r1", want{"EC-P-256", "other", "", ""}},
	} {
		got, ok := tc.parse(tc.in)
		if !ok {
			t.Errorf("%q: not recognized", tc.in)
			continue
		}
		g := want{got.Name, got.Primitive, got.Mode, got.Padding}
		if g != tc.want {
			t.Errorf("%q = %+v, want %+v", tc.in, g, tc.want)
		}
	}
	// Names no parser should accept: a wrong guess would name an asset.
	for _, tc := range []struct {
		parse func(string) (CryptoAsset, bool)
		in    string
	}{
		{parseHashName, "SHA-999"}, {parseJCATransformation, "AES/XYZ/NoPadding"}, {parseJCATransformation, "AES/CBC"},
		{parseJCASignature, "SHA999withRSA"}, {parseNodeCipher, "aes-999-gcm"}, {parseWebCrypto, "AES-XYZ"},
		{parseTLSName, "TLSv9"}, {withParams(algorithm("RSA", "pke")), "abc"},
	} {
		if got, ok := tc.parse(tc.in); ok {
			t.Errorf("%q accepted as %+v", tc.in, got)
		}
	}
}

// Every rule is reachable: no two rules share a prefix (the first would
// silently win), and each rule decides at least the key its prefix names.
func TestCryptoCatalogRulesReachable(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range cryptoCatalog {
		if seen[r.Prefix] {
			t.Errorf("two rules for %q", r.Prefix)
		}
		seen[r.Prefix] = true
		key := strings.TrimSuffix(r.Prefix, "*")
		switch {
		case strings.HasSuffix(key, "#"), strings.HasSuffix(key, "."), strings.HasSuffix(key, "/"):
			key += "Probe"
		case strings.HasSuffix(r.Prefix, "*"):
			key += "Probe"
		}
		got, ok := classifyCrypto(key)
		if !ok || got.Prefix != r.Prefix {
			t.Errorf("rule %q never decides %q (got %q)", r.Prefix, key, got.Prefix)
		}
		if !cryptoScope(key) {
			t.Errorf("rule %q is outside the cryptography scope", r.Prefix)
		}
		if r.Kind == cryptoByArg && r.Parse == nil {
			t.Errorf("rule %q reads an argument with no parser", r.Prefix)
		}
		if (r.Kind == cryptoNamed || r.Kind == cryptoByArg) && r.Asset.Name == "" {
			t.Errorf("rule %q names no asset", r.Prefix)
		}
		if (r.Kind == cryptoOperation || r.Kind == cryptoNotAsset) && r.Why == "" {
			t.Errorf("rule %q gives no reason", r.Prefix)
		}
	}
}

// Every key the compiler oracles found in the corpora is classified, and
// each decision is the reviewed one (testdata/cbom/corpus-keys.golden;
// -update-cbom rewrites it).
func TestCryptoCatalogCorpusKeys(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "cbom", "corpus-keys.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, key := range strings.Fields(string(data)) {
		r, ok := classifyCrypto(key)
		if !ok {
			t.Errorf("unclassified: %s", key)
			continue
		}
		var d string
		switch r.Kind {
		case cryptoNamed:
			d = "asset " + r.Asset.Name
		case cryptoByArg:
			at := fmt.Sprintf("argument %d", r.Arg)
			if r.Arg == lastArg {
				at = "the last argument"
			}
			d = fmt.Sprintf("asset from %s, else %s", at, r.Asset.Name)
		case cryptoOperation:
			d = "operation: " + r.Why
		case cryptoNotAsset:
			d = "not an asset: " + r.Why
		}
		lines = append(lines, key+"\t"+d)
	}
	sort.Strings(lines)
	got := strings.Join(lines, "\n") + "\n"
	golden := filepath.Join("testdata", "cbom", "corpus-keys.golden")
	if *updateCBOMGolden {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("decisions differ from %s (rerun with -update-cbom and review the diff):\n%s", golden, firstDiff(string(want), got))
	}
}

func firstDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(w) || i < len(g); i++ {
		var a, b string
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			return fmt.Sprintf("line %d:\n  want %s\n  got  %s", i+1, a, b)
		}
	}
	return ""
}

// Every public name of the APIs the CBOM reads is classified: the JDK's
// java.security, javax.crypto and javax.net.ssl; Go's crypto packages and
// golang.org/x/crypto; node:crypto, node:tls and WebCrypto. The lists and
// the programs that wrote them are under testdata/cbom/api.
func TestCryptoCatalogWholeAPI(t *testing.T) {
	for _, f := range []string{"jdk-keys.txt", "go-keys.txt", "node-keys.txt"} {
		data, err := os.ReadFile(filepath.Join("testdata", "cbom", "api", f))
		if err != nil {
			t.Fatal(err)
		}
		var missing []string
		n := 0
		for _, key := range strings.Fields(string(data)) {
			n++
			if !cryptoScope(key) {
				missing = append(missing, key+" (out of scope)")
				continue
			}
			if _, ok := classifyCrypto(key); !ok {
				missing = append(missing, key)
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s: %d of %d key(s) unclassified:\n%s", f, len(missing), n, strings.Join(missing, "\n"))
		}
	}
}

// A parser is a pure function: the same argument gives the same asset on
// every call (withParams once appended "-2048" to a shared asset per call,
// naming RSA-2048-2048-... on a repository calling GenerateKey twice).
func TestCryptoParsersStateless(t *testing.T) {
	inputs := []string{"2048", "4096", "AES", "AES/GCM/NoPadding", "sha256", "SHA-256", "SHA256withRSA", "HmacSHA256",
		"P-256", "secp256r1", "aes-256-gcm", "RSA-SHA256", "rsa", "TLSv1.3", "PKCS12", "X.509", "HKDF-SHA256", "argon2id", "x"}
	for _, r := range cryptoCatalog {
		if r.Parse == nil {
			continue
		}
		for _, in := range inputs {
			a1, ok1 := r.Parse(in)
			for i := 0; i < 3; i++ {
				a2, ok2 := r.Parse(in)
				if a1 != a2 || ok1 != ok2 {
					t.Fatalf("%s: Parse(%q) gave %+v, then %+v", r.Prefix, in, a1, a2)
				}
			}
		}
	}
}

// A Serializable type's version number is no algorithm use: every JDK key
// and exception type inherits one (RSAPrivateKey.serialVersionUID was
// reported as RSA).
func TestCryptoSerialVersionUID(t *testing.T) {
	for _, key := range []string{"jvm:java.security.interfaces#RSAPrivateKey.serialVersionUID",
		"jvm:java.security.interfaces#ECPublicKey.serialVersionUID", "jvm:javax.crypto#SecretKey.serialVersionUID"} {
		r, ok := classifyCrypto(key)
		if !ok || r.Kind != cryptoNotAsset || r.Why != whySerial {
			t.Errorf("%s: %+v, %v; want not an asset", key, r, ok)
		}
	}
}

// A key's getter reads a part of a key made elsewhere: an operation, not
// another use of RSA or EC. Making or loading the key still names it.
func TestCryptoKeyPartReads(t *testing.T) {
	for _, key := range []string{"jvm:java.security.interfaces#RSAPrivateKey.getPrivateExponent",
		"jvm:java.security.interfaces#RSAKey.getModulus", "jvm:java.security.interfaces#RSAPrivateCrtKey.getPrimeQ",
		"jvm:java.security.interfaces#ECPublicKey.getW", "jvm:java.security.spec#ECPoint.getAffineX",
		"jvm:java.security.spec#ECParameterSpec.getCurve", "jvm:java.security.spec#EdECPoint.isXOdd",
		"jvm:java.security.spec#EllipticCurve.getField", "jvm:java.security.interfaces#DSAParams.getP"} {
		if r, ok := classifyCrypto(key); !ok || r.Kind != cryptoOperation || r.Why != whyKeyPart {
			t.Errorf("%s: %+v, %v; want an operation", key, r, ok)
		}
	}
	for key, want := range map[string]string{
		"jvm:java.security.spec#RSAPublicKeySpec.RSAPublicKeySpec":     "RSA",
		"jvm:java.security.spec#ECPoint.ECPoint":                       "EC",
		"jvm:java.security.spec#ECGenParameterSpec.ECGenParameterSpec": "EC",
	} {
		r, ok := classifyCrypto(key)
		if !ok || (r.Kind != cryptoNamed && r.Kind != cryptoByArg) || r.Asset.Name != want {
			t.Errorf("%s: %+v, %v; want the %s asset", key, r, ok, want)
		}
	}
}

// Bouncy Castle's lightweight API: a class's constructor names its
// algorithm, its methods are operations, a static generator names its
// algorithm, and a type's own name is an asset only where it is
// constructed.
func TestCryptoCatalogBouncyCastle(t *testing.T) {
	const bc = "jvm:org.bouncycastle."
	for key, want := range map[string]string{
		bc + "crypto.digests#SHA256Digest.SHA256Digest":               "asset SHA-256",
		bc + "crypto.digests#SHA256Digest.update":                     "operation",
		bc + "crypto.engines#AESEngine":                               "asset AES",
		bc + "crypto.modes#GCMBlockCipher.GCMBlockCipher":             "asset GCM",
		bc + "crypto.generators#OpenBSDBCrypt":                        "not-asset",
		bc + "crypto.generators#OpenBSDBCrypt.generate":               "asset bcrypt",
		bc + "crypto.generators#Argon2BytesGenerator.init":            "operation",
		bc + "crypto.params#Argon2Parameters.ARGON2_id":               "asset Argon2id",
		bc + "crypto.params#Argon2Parameters.Builder":                 "operation",
		bc + "crypto.signers#Ed25519Signer.Ed25519Signer":             "asset Ed25519",
		bc + "pqc.crypto.mlkem#MLKEMGenerator.MLKEMGenerator":         "asset ML-KEM",
		bc + "pqc.crypto.mlkem#MLKEMParameters.ml_kem_768":            "operation",
		bc + "jce.provider#BouncyCastleProvider.BouncyCastleProvider": "not-asset",
	} {
		if !cryptoScope(key) {
			t.Errorf("%s: not in the cryptography scope", key)
			continue
		}
		r, ok := classifyCrypto(key)
		got := "unclassified"
		switch {
		case !ok:
		case r.Kind == cryptoNamed:
			got = "asset " + r.Asset.Name
		case r.Kind == cryptoOperation:
			got = "operation"
		case r.Kind == cryptoNotAsset:
			got = "not-asset"
		}
		if got != want {
			t.Errorf("%s: %s, want %s", key, got, want)
		}
	}
	if cryptoScope(bc + "util.encoders#Hex.decode") {
		t.Error("Bouncy Castle's encoders are not cryptography")
	}
	for src, want := range map[string]bool{"x = new Argon2BytesGenerator();": true, "final Argon2BytesGenerator gen": false,
		"renew Argon2BytesGenerator": false} {
		col := strings.Index(src, "Argon2BytesGenerator") + 1
		if got := bcConstructed([]rune(src), col); got != want {
			t.Errorf("bcConstructed(%q) = %v, want %v", src, got, want)
		}
	}
}
