package core

import (
	"context"
	"strings"
	"testing"
)

func classifyLabel(key string) string {
	r, ok := classifyCrypto(key)
	switch {
	case !ok:
		return "unclassified"
	case r.Kind == cryptoNamed:
		return "asset " + r.Asset.Name
	case r.Kind == cryptoByArg:
		return "by-arg"
	case r.Kind == cryptoOperation:
		return "operation"
	}
	return "not-asset"
}

// The libraries added beside the first set: jwx, jwcrypto, PyJWT's
// algorithm classes, paramiko, JSch, jasypt, libsodium, crypto-js, bcrypt,
// argon2, fast-jwt and the noble packages.
func TestCryptoCatalogMoreLibraries(t *testing.T) {
	for key, want := range map[string]string{
		"go:github.com/lestrrat-go/jwx/v4/jwa#RS256":       "asset RSA-PKCS1-1.5-SHA-256",
		"go:github.com/lestrrat-go/jwx/v2/jwa#ES384":       "asset ECDSA-P-384-SHA-384",
		"go:github.com/lestrrat-go/jwx/v3/jwa#MLDSA65":     "asset ML-DSA-65",
		"go:github.com/lestrrat-go/jwx/v3/jwa#ECDH_ES":     "asset ECDH-ES",
		"go:github.com/lestrrat-go/jwx/v3/jwa#P256":        "asset ECDSA-P-256",
		"go:github.com/lestrrat-go/jwx/v3/jwa#X25519":      "asset x25519",
		"go:github.com/lestrrat-go/jwx/v3/jwa#RSA":         "not-asset",
		"go:github.com/lestrrat-go/jwx/v3/jwa#NoSignature": "not-asset",
		"go:github.com/lestrrat-go/jwx/v4/jwt#Sign":        "operation",
		"go:github.com/lestrrat-go/jwx/v4/jws#Verify":      "operation",
		"go:github.com/lestrrat-go/jwx/v4/jwt#WithKey":     "not-asset",
		"go:github.com/lestrrat-go/jwx/v4/jwk#ParseKey":    "not-asset",
		"go:github.com/lestrrat-go/jwx/jwa#HS256":          "asset HMAC-SHA-256",

		"py:jwcrypto#jwt.JWT":                   "by-arg",
		"py:jwcrypto#jwt.JWT.make_signed_token": "operation",
		"py:jwcrypto#jws.JWS":                   "asset unspecified signature",
		"py:jwcrypto#jwe.JWE":                   "asset unspecified AEAD",
		"py:jwcrypto#jwk.JWK.generate":          "by-arg",
		"py:jwcrypto#jwk.JWK.from_pem":          "not-asset",
		"py:jwcrypto.common#base64url_encode":   "not-asset",
		"py:jwcrypto.jwt#JWTExpired":            "not-asset",
		"py:jwt.algorithms#RSAAlgorithm":        "asset RSA-PKCS1-1.5",
		"py:jwt.algorithms#RSAAlgorithm.sign":   "operation",
		"py:jwt.algorithms#RSAPSSAlgorithm":     "asset RSA-PSS",
		"py:jwt.algorithms#ECAlgorithm":         "asset ECDSA",
		"py:jwt.algorithms#hashes.SHA256":       "asset SHA-256",
		"py:jwt.algorithms#RSAAlgorithm.SHA512": "asset SHA-512",
		"py:paramiko#RSAKey":                    "asset RSA",
		"py:paramiko#RSAKey.generate":           "by-arg",
		"py:paramiko#Ed25519Key":                "asset Ed25519",
		"py:paramiko#ECDSAKey":                  "asset ECDSA",
		"py:paramiko#SSHClient":                 "asset SSH",
		"py:paramiko.client#SSHClient":          "asset SSH",
		"py:paramiko#AutoAddPolicy":             "not-asset",

		"jvm:com.jcraft.jsch#KeyPair.RSA":                                       "asset RSA",
		"jvm:com.jcraft.jsch#KeyPair.ED25519":                                   "asset Ed25519",
		"go:golang.org/x/crypto/ssh#MarshalAuthorizedKey":                       "not-asset",
		"go:golang.org/x/crypto/ssh#ParsePrivateKey":                            "not-asset",
		"go:golang.org/x/crypto/ssh#PublicKey.Marshal":                          "not-asset",
		"go:golang.org/x/crypto/ssh#FingerprintSHA256":                          "asset SHA-256",
		"go:golang.org/x/crypto/ssh#Dial":                                       "asset SSH",
		"jvm:com.jcraft.jsch#KeyPair.genKeyPair":                                "by-arg",
		"jvm:com.jcraft.jsch#KeyPair.writePrivateKey":                           "operation",
		"jvm:com.jcraft.jsch#KeyPair.load":                                      "not-asset",
		"jvm:com.jcraft.jsch#KeyPair.ERROR":                                     "not-asset",
		"jvm:com.jcraft.jsch#JSch.getSession":                                   "asset SSH",
		"jvm:com.jcraft.jsch#Session.setConfig":                                 "not-asset",
		"jvm:com.jcraft.jsch#ChannelSftp.put":                                   "not-asset",
		"jvm:org.jasypt.encryption.pbe.config#SimplePBEConfig.setAlgorithm":     "by-arg",
		"jvm:org.jasypt.encryption.pbe#StandardPBEStringEncryptor.setAlgorithm": "by-arg",
		"jvm:org.jasypt.encryption#StringEncryptor.encrypt":                     "not-asset",
		"jvm:org.jasypt.util.text#BasicTextEncryptor.BasicTextEncryptor":        "asset PBES1-DES-MD5",

		"npm:libsodium-wrappers#crypto_box_keypair":                              "asset NaCl-box-x25519-XSalsa20-Poly1305",
		"npm:libsodium-wrappers-sumo#crypto_box_seal":                            "asset NaCl-box-x25519-XSalsa20-Poly1305",
		"npm:libsodium-wrappers-sumo#crypto_sign_detached":                       "asset Ed25519",
		"npm:libsodium-wrappers-sumo#crypto_secretbox_easy":                      "asset XSalsa20-Poly1305",
		"npm:libsodium-wrappers-sumo#crypto_aead_xchacha20poly1305_ietf_encrypt": "asset XChaCha20-Poly1305",
		"npm:sodium-native#crypto_generichash":                                   "asset BLAKE2b",
		"npm:sodium-native#crypto_pwhash_str":                                    "asset Argon2id",
		"npm:sodium-native#crypto_pwhash_scryptsalsa208sha256":                   "asset scrypt",
		"npm:sodium-native#crypto_auth_hmacsha256_init":                          "asset HMAC-SHA-256",
		"npm:sodium-native#crypto_hash_sha256":                                   "asset SHA-256",
		"npm:sodium-native#crypto_hash":                                          "asset SHA-512",
		"npm:sodium-native#crypto_kx_keypair":                                    "asset x25519",
		"npm:sodium-native#randombytes_buf":                                      "asset system CSPRNG",
		"npm:sodium-native#crypto_boxed":                                         "not-asset",
		"npm:libsodium-wrappers#to_hex":                                          "not-asset",
		"npm:crypto-js#SHA256":                                                   "asset SHA-256",
		"npm:crypto-js#HmacSHA512":                                               "asset HMAC-SHA-512",
		"npm:crypto-js#AES.encrypt":                                              "by-arg",
		"npm:crypto-js#PBKDF2":                                                   "asset PBKDF2",
		"npm:crypto-js#enc.Hex.stringify":                                        "not-asset",
		"npm:bcrypt#hash":                                                        "asset bcrypt",
		"npm:bcryptjs#compareSync":                                               "asset bcrypt",
		"npm:argon2#hash":                                                        "by-arg",
		"npm:argon2#verify":                                                      "asset Argon2",
		"npm:fast-jwt#createSigner":                                              "by-arg",
		"npm:fast-jwt#createDecoder":                                             "not-asset",
		"npm:@noble/curves#ed25519.sign":                                         "asset Ed25519",
		"npm:@noble/curves#x25519.getSharedSecret":                               "asset x25519",
		"npm:@noble/curves#secp256k1.sign":                                       "asset ECDSA-secp256k1",
		"npm:@noble/curves#p256.verify":                                          "asset ECDSA-P-256",
		"npm:@noble/hashes#sha256":                                               "asset SHA-256",
		"npm:@noble/hashes#hmac":                                                 "by-arg",
		"npm:@noble/hashes#scrypt":                                               "asset scrypt",
		"npm:@noble/ed25519#sign":                                                "asset Ed25519",
		"npm:@noble/secp256k1#getSharedSecret":                                   "asset ECDH-secp256k1",
	} {
		if !cryptoScope(key) {
			t.Errorf("%s: not in the cryptography scope", key)
			continue
		}
		if got := classifyLabel(key); got != want {
			t.Errorf("%s: %s, want %s", key, got, want)
		}
	}
	for _, key := range []string{"go:github.com/lestrrat-go/jwxtra/jwa#RS256", "go:github.com/lestrrat-go/httprc/v3#Client",
		"py:jwcryptography#x", "jvm:com.jcraft.jzlib#Deflater", "jvm:org.jasyptx#A", "npm:sodium#x", "npm:@noble/other#x"} {
		if cryptoScope(key) {
			t.Errorf("%s: in scope, want out", key)
		}
	}
	// The values a rule reads.
	for _, c := range []struct{ key, arg, want string }{
		{"jvm:com.jcraft.jsch#KeyPair.genKeyPair", "KeyPair.ECDSA", "ECDSA"},
		{"jvm:com.jcraft.jsch#KeyPair.genKeyPair", "2", "RSA"},
		{"jvm:org.jasypt.encryption.pbe.config#SimplePBEConfig.setAlgorithm", "PBEWITHHMACSHA512ANDAES_256", "PBES2-AES-256-SHA-512"},
		{"py:jwcrypto#jwk.JWK.generate", "RSA", "RSA"},
		{"npm:crypto-js#AES.encrypt", "ECB", "AES-ECB"},
		{"npm:argon2#hash", "argon2i", "Argon2i"},
		{"npm:@noble/hashes#hmac", "sha512", "HMAC-SHA-512"},
		{"npm:fast-jwt#createSigner", "ES256", "ECDSA-P-256-SHA-256"},
	} {
		r, _ := classifyCrypto(c.key)
		if r.Parse == nil {
			t.Errorf("%s: no parser", c.key)
			continue
		}
		if a, ok := r.Parse(c.arg); !ok || a.Name != c.want {
			t.Errorf("%s(%q) = %q, %v; want %q", c.key, c.arg, a.Name, ok, c.want)
		}
	}
	if _, ok := jwkKeyType("oct"); ok {
		t.Errorf("an oct JWK names no algorithm family")
	}
}

func TestCBOMJSMoreLibRefs(t *testing.T) {
	src := `import sodium from 'libsodium-wrappers-sumo'
import CryptoJS from 'crypto-js'
import sha256 from 'crypto-js/sha256'
import Base64 from 'crypto-js/enc-base64'
import bcrypt from 'bcryptjs'
import * as argon2 from 'argon2'
import { createSigner, createVerifier } from 'fast-jwt'
import { ed25519 } from '@noble/curves/ed25519'
import { sha512 } from '@noble/hashes/sha512'
import { hmac } from '@noble/hashes/hmac'
const sodiumLike = require('sodium-utils')

export async function a(k, m) {
  const kp = sodium.crypto_box_keypair()
  const n = sodium.randombytes_buf(sodium.crypto_box_NONCEBYTES)
  const c1 = CryptoJS.AES.encrypt(m, k)
  const c2 = CryptoJS.AES.encrypt(m, k, { mode: CryptoJS.mode.ECB, padding: CryptoJS.pad.Pkcs7 })
  const c3 = CryptoJS.AES.encrypt(m, k, { iv })
  const d = sha256(m)
  const e = Base64.stringify(d)
  const h = await bcrypt.hash(m, 10)
  const p = await argon2.hash(m, { type: argon2.argon2i })
  const q = await argon2.hash(m)
  const sign = createSigner({ algorithm: 'ES256', key: k })
  const verify = createVerifier({ key: k, algorithms: ['RS256'] })
  const sig = ed25519.sign(m, k)
  const tag = hmac(sha512, k, m)
  sodiumLike.crypto_box_keypair()
}
`
	code := jsStripComments(src)
	lines := strings.Split(jsMaskStrings(code), "\n")
	offsets := make([]int, len(lines))
	o := 0
	for i, l := range lines {
		offsets[i] = o
		o += len(l) + 1
	}
	got := map[string]bool{}
	for _, r := range cbomJSLibRefs(code, lines, offsets, "a.ts") {
		got[r.Key+" "+strings.Join(r.Args, "|")] = true
	}
	want := []string{
		"npm:libsodium-wrappers-sumo#crypto_box_keypair ",
		"npm:libsodium-wrappers-sumo#randombytes_buf ",
		"npm:crypto-js#AES.encrypt |",
		"npm:crypto-js#AES.encrypt ||ECB",
		"npm:crypto-js#AES.encrypt ||CBC",
		"npm:crypto-js#SHA256 ",
		"npm:bcryptjs#hash |",
		"npm:argon2#hash |argon2i",
		"npm:argon2#hash ",
		"npm:fast-jwt#createSigner ES256",
		"npm:fast-jwt#createVerifier RS256",
		"npm:@noble/curves#ed25519.sign |",
		"npm:@noble/hashes#hmac sha512||",
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing %q; have %v", w, got)
		}
	}
	for k := range got {
		if strings.Contains(k, "sodium-utils") || strings.Contains(k, "NONCEBYTES") {
			t.Errorf("read %q: another package, or a constant that is no call", k)
		}
	}
	// A missing options argument is the library's default.
	if cryptoArgDefault["npm:crypto-js#AES.encrypt"] != "CBC" || cryptoArgDefault["npm:argon2#hash"] != "argon2id" {
		t.Errorf("defaults: %v", cryptoArgDefault)
	}
}

func gapNamedLines(ns []cbomNamed) []string {
	var out []string
	for _, n := range ns {
		l := itoa(n.Line) + " " + strings.TrimPrefix(n.Key, "file:") + ":"
		for _, a := range n.assets {
			l += " " + a.Name
		}
		out = append(out, l)
	}
	return out
}

func TestCBOMCommandNames(t *testing.T) {
	sh := `#!/bin/sh
# openssl genrsa -out old.key 1024
openssl genrsa -aes256 -out ca.key 4096
openssl req -x509 -new -key ca.key -sha256 -days 3650 -out ca.pem
openssl req -newkey rsa:2048 -nodes -keyout s.key -out s.csr
openssl ecparam -name prime256v1 -genkey -noout -out ec.key
openssl genpkey -algorithm ED25519 -out ed.key
openssl genpkey -algorithm RSA \
    -pkeyopt rsa_keygen_bits:3072 -out r.key
openssl genpkey -algorithm ML-KEM-768 -out k.key
openssl dhparam -out dh.pem 2048
openssl enc -aes-256-cbc -pbkdf2 -in a -out b
openssl dgst -sha512 file
openssl x509 -in ca.pem -noout -text
openssl rand -hex 32
ssh-keygen -t ed25519 -f id -N ""
ssh-keygen -t rsa -b 4096 -f id_rsa
/usr/bin/ssh-keygen -t ecdsa -b 384 -f id_ec
keytool -genkeypair -alias a -keyalg RSA -keysize 2048 -sigalg SHA256withRSA -keystore k.jks
keytool -genkeypair -alias b -keyalg EC -groupname secp384r1 -keystore k.jks
keytool -list -keystore k.jks
echo "see the openssl manual"
`
	got := gapNamedLines(cbomCommandNames("gen.sh", "gen.sh", ".sh", []byte(sh)))
	want := []string{
		"3 command#openssl: RSA-4096 AES-256-CBC",
		"4 command#openssl: SHA-256",
		"5 command#openssl: RSA-2048",
		"6 command#openssl: EC-P-256",
		"7 command#openssl: Ed25519",
		"8 command#openssl: RSA-3072",
		"10 command#openssl: ML-KEM-768",
		"11 command#openssl: FFDH-2048",
		"12 command#openssl: AES-256-CBC PBKDF2",
		"13 command#openssl: SHA-512",
		"16 command#ssh-keygen: Ed25519",
		"17 command#ssh-keygen: RSA-4096",
		"18 command#ssh-keygen: ECDSA-P-384",
		"19 command#keytool: RSA-2048 SHA256withRSA",
		"20 command#keytool: EC-P-384",
	}
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		// The signature's name is the catalog's.
		if a, ok := parseJCASignature("SHA256withRSA"); ok {
			w = strings.Replace(w, "SHA256withRSA", a.Name, 1)
		}
		if g != w {
			t.Errorf("script:\n%s\nwant:\n%s", g, w)
		}
	}

	// Argument lists in source code, the program's name left out or held
	// in a variable.
	java := `class K {
  void gen() throws Exception {
    Process p = new ProcessBuilder(
        keytool, "-genkeypair",
        "-alias", ALIAS,
        "-keyalg", "RSA", "-keysize", "2048", "-sigalg", "SHA256withRSA",
        "-keystore", file).start();
    String doc = "run genpkey to make a key";
  }
}
`
	got = gapNamedLines(cbomCommandNames("K.java", "k.java", ".java", []byte(java)))
	if len(got) != 1 || !strings.HasPrefix(got[0], "6 command#keytool: RSA-2048 ") {
		t.Errorf("java: %v", got)
	}
	ts := `var params = ['genpkey', '-algorithm', 'RSA']
var dh = ['genpkey',
  '-genparam',
  '-algorithm',
  'DH']
const words = ['req', 'res']
`
	got = gapNamedLines(cbomCommandNames("pem.ts", "pem.ts", ".ts", []byte(ts)))
	if strings.Join(got, "; ") != "1 command#openssl: RSA; 2 command#openssl: FFDH" {
		t.Errorf("ts: %v", got)
	}
	gradle := `task keystore(type: Exec) {
    executable "keytool"
    args(
            "-genkey",
            "-keyalg", "RSA",
            "-keysize", "2048",
            "-validity", "10000")
}
`
	got = gapNamedLines(cbomCommandNames("keystore.gradle", "keystore.gradle", ".gradle", []byte(gradle)))
	if strings.Join(got, "; ") != "5 command#keytool: RSA-2048" {
		t.Errorf("gradle: %v", got)
	}
	// A file that is neither a script nor source is not read.
	if got := cbomCommandNames("README.md", "readme.md", ".md", []byte("openssl genrsa 2048\n")); got != nil {
		t.Errorf("markdown read: %v", gapNamedLines(got))
	}
}

func TestCBOMAlgorithmNames(t *testing.T) {
	src := `ALGS = ["RS256", "RS384", "ES256"]
header = {"alg": "PS256", "typ": "JWT"}
TABLE = {
    "RS256": RSAAlgorithm(RSAAlgorithm.SHA256),
    "ES256": ECAlgorithm(ECAlgorithm.SHA256),
}
# "RS512" in a comment
label = "uses RS256 for tokens"
kex = "curve25519-sha256,ecdh-sha2-nistp256"
types = ["ssh-ed25519", "rsa-sha2-512", "ssh-rsa"]
mixed = "ssh-ed25519,not-an-algorithm"
name = "ssh-agent"
key_format = b"ssh-rsa"
CIPHERS = {
    "aes128-ctr": {"class": AES},
}
enc = "A256GCM"
other = "Ed25519"
`
	got := gapNamedLines(cbomAlgorithmNames("a.py", ".py", []byte(src)))
	want := []string{
		"1 source#jose-algorithm: RSA-PKCS1-1.5-SHA-256 RSA-PKCS1-1.5-SHA-384 ECDSA-P-256-SHA-256",
		"2 source#jose-algorithm: RSA-PSS-SHA-256",
		"9 source#ssh-algorithm: x25519 ECDH-P-256",
		"10 source#ssh-algorithm: Ed25519 RSA-PKCS1-1.5-SHA-512 RSA-PKCS1-1.5-SHA-1",
		"13 source#ssh-algorithm: RSA",
		"17 source#jose-algorithm: AES-256-GCM",
	}
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		t.Errorf("names:\n%s\nwant:\n%s", g, w)
	}
	// A case label is a check of the name, and is read.
	goSrc := "switch alg {\ncase \"ES384\":\n\treturn 48\n}\n"
	if got := gapNamedLines(cbomAlgorithmNames("a.go", ".go", []byte(goSrc))); strings.Join(got, "; ") != "2 source#jose-algorithm: ECDSA-P-384-SHA-384" {
		t.Errorf("case label: %v", got)
	}
	// A map entry's key written as a call, and a name method's answer, are
	// not uses; the value beside a key still is.
	javaSrc := "Map.ofEntries(\n  entry(\"RS256\", new Jws(RSA, 256)),\n  entry(\"alg\", \"PS384\"));\nm.put(\"ES256\", x);\nheader.setAlgorithm(\"ES512\");\n"
	if got := gapNamedLines(cbomAlgorithmNames("A.java", ".java", []byte(javaSrc))); strings.Join(got, "; ") !=
		"3 source#jose-algorithm: RSA-PSS-SHA-384; 5 source#jose-algorithm: ECDSA-P-521-SHA-512" {
		t.Errorf("map entry keys: %v", got)
	}
	jcaSrc := "sigAlgs.put(\"RS384\", \"SHA384withRSA\");\nsigAlgs.put(\"HS512\", \"HMACSHA512\");\nsigAlgs.put(\"ES256\", DEFAULT_EC);\nm.put(\"RS256\", \"a label\");\n"
	if got := gapNamedLines(cbomAlgorithmNames("A.java", ".java", []byte(jcaSrc))); strings.Join(got, "; ") !=
		"1 source#jose-algorithm: RSA-PKCS1-1.5-SHA-384; 2 source#jose-algorithm: HMAC-SHA-512" {
		t.Errorf("a row's JCA value: %v", got)
	}
	nameSrc := "switch a {\ncase RS256:\n\treturn \"RS256\"\ncase other:\n\treturn \"ES256\"\n}\n"
	if got := gapNamedLines(cbomAlgorithmNames("a.go", ".go", []byte(nameSrc))); strings.Join(got, "; ") != "5 source#jose-algorithm: ECDSA-P-256-SHA-256" {
		t.Errorf("name method: %v", got)
	}
	// sshd_config lists: "+" adds to the defaults, "-" takes away.
	if a := sshNameList("+ssh-rsa,ssh-dss", true); len(a) != 2 {
		t.Errorf("added algorithms: %v", a)
	}
	if a := sshNameList("-ssh-rsa", true); a != nil {
		t.Errorf("a removed algorithm is not in use: %v", a)
	}
	if a, ok := sshNames["hmac-sha2-256-etm@openssh.com"]; !ok || a.Name != "HMAC-SHA-256" {
		t.Errorf("etm MAC: %v %v", a, ok)
	}
	if a, ok := sshNames["ssh-ed25519-cert-v01@openssh.com"]; !ok || a.Name != "Ed25519" {
		t.Errorf("certificate key type: %v %v", a, ok)
	}
	if q, ok := CryptoQuantumOf(sshNames["mlkem768x25519-sha256"]); !ok || q.Class != QuantumHybrid {
		t.Errorf("mlkem768x25519-sha256: %v %v", q, ok)
	}
}

// Names in strings are read from shipped code, not from tests, and a name
// a library's rule already listed on the line is not listed twice.
func TestCBOMAlgorithmNamesInScan(t *testing.T) {
	dir := t.TempDir()
	writeCBOMFiles(t, dir, map[string][]byte{
		"app/settings.py":      []byte("ALGS = [\"RS256\", \"ES256\"]\n"),
		"tests/test_tokens.py": []byte("def test_alg():\n    assert alg == \"RS256\"\n"),
		"scripts/gen.sh":       []byte("openssl genrsa -out k.pem 2048\n"),
		"tests/gen.sh":         []byte("ssh-keygen -t ed25519 -f id\n"),
	})
	_, _, named := scanTestRepoFiles(dir, false)
	var got []string
	for _, n := range named {
		l := n.File + ":" + itoa(n.Line) + " " + n.Key
		if n.Test {
			l += " test"
		}
		got = append(got, l)
	}
	want := "app/settings.py:1 file:source#jose-algorithm; scripts/gen.sh:1 file:command#openssl; tests/gen.sh:1 file:command#ssh-keygen test"
	if g := strings.Join(got, "; "); g != want {
		t.Errorf("named:\n%s\nwant:\n%s", g, want)
	}
}

// A command or a name in a docstring, a block comment or a TypeScript
// union type is not what the code runs.
func TestCBOMNamesNotInProse(t *testing.T) {
	py := `def make():
    """Make parameters.

    Run C{openssl dhparam -out dh.pem 2048} first, or use 'ssh-ed25519'.
    """
    return ["ssh-ed25519"]

DOC = """
openssl genrsa 2048
"""
x = run("openssl genrsa -out k 4096")
`
	if got := gapNamedLines(cbomCommandNames("a.py", "a.py", ".py", []byte(py))); strings.Join(got, "; ") != "11 command#openssl: RSA-4096" {
		t.Errorf("python commands: %v", got)
	}
	if got := gapNamedLines(cbomAlgorithmNames("a.py", ".py", []byte(py))); strings.Join(got, "; ") != "6 source#ssh-algorithm: Ed25519" {
		t.Errorf("python names: %v", got)
	}
	ts := `/*
 * algorithms: "RS256"
   and "ES256"
 */
export type Alg =
  | "ES512"
  | "HS256"
type Opt = { alg: 'ES256' | 'ES384' }
const a = opts.alg || "PS256"
const b = { alg: "RS384" } /* "RS512" */
`
	got := gapNamedLines(cbomAlgorithmNames("a.ts", ".ts", []byte(ts)))
	want := "9 source#jose-algorithm: RSA-PSS-SHA-256; 10 source#jose-algorithm: RSA-PKCS1-1.5-SHA-384"
	if strings.Join(got, "; ") != want {
		t.Errorf("typescript names: %v, want %s", got, want)
	}
}

// jwcrypto's JWT takes the accepted algorithms as its "algs" keyword.
func TestCryptoCatalogJWCryptoAlgs(t *testing.T) {
	r, ok := classifyCrypto("py:jwcrypto#jwt.JWT")
	if !ok || r.Kind != cryptoByArg {
		t.Fatalf("rule: %+v (found %v)", r, ok)
	}
	if p := cryptoParams["py:jwcrypto.jwt.JWT"]; r.Arg >= len(p) || p[r.Arg] != "algs" {
		t.Errorf("argument %d of %v is not algs", r.Arg, p)
	}
	if a, ok := r.Parse(`["ES256"]`); !ok || a.Name != "ECDSA-P-256-SHA-256" {
		t.Errorf("algs: %+v %v", a, ok)
	}
}

// A Python verifier's list of algorithms is read where it has one entry;
// with several, the call's algorithm is not fixed and the names are read
// from the strings. A name the call already gave is not listed twice, and
// "ssh-rsa" alone is the key's type.
func TestCBOMPythonAlgorithmLists(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"requirements.txt": "pyjwt==2.8.0\njwcrypto==1.5.6\n",
		"tokens.py": `import jwt as pyjwt
from jwcrypto import jwt


def read(assertion, key):
    one = jwt.JWT(algs=["ES256"])
    two = jwt.JWT(key=key, jwt=assertion, algs=["RS256", "PS256"])
    three = jwt.JWT(key=key, jwt=assertion)
    four = pyjwt.decode(
        assertion,
        key,
        algorithms=["RS512"],
    )
    key_format = b"ssh-rsa"
    return one, two, three, four, key_format
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkAssetSites(t, rep, []string{
		"tokens.py:6 ECDSA-P-256-SHA-256",
		"tokens.py:7 unspecified signature",
		"tokens.py:7 RSA-PKCS1-1.5-SHA-256",
		"tokens.py:7 RSA-PSS-SHA-256",
		"tokens.py:8 unspecified signature",
		"tokens.py:9 RSA-PKCS1-1.5-SHA-512 (verify)",
		"tokens.py:14 RSA",
	})
}

// A method called on a value of an asset goes through the provider that
// made the value; the provider's count stays the sites that name an asset.
func TestCBOMOperationProvider(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"digest.py": `import hashlib


def digest(data):
    h = hashlib.sha256()
    h.update(data)
    return h.hexdigest()
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range rep.Assets {
		for _, s := range a.Sites {
			got = append(got, itoa(s.Line)+" "+s.Decision+" "+s.Provider)
		}
	}
	want := "5 asset runtime:python-openssl; 6 operation runtime:python-openssl; 7 operation runtime:python-openssl"
	if g := strings.Join(got, "; "); g != want {
		t.Errorf("sites: %s\nwant:  %s", g, want)
	}
	if len(rep.Providers) != 1 || rep.Providers[0].Sites != 1 {
		t.Errorf("providers: %+v", rep.Providers)
	}
}

// A bundle on one long line is a copy of the code, and is not read.
func TestCBOMNamesNotInBundles(t *testing.T) {
	long := "var a=" + strings.Repeat("f(1);", 500) + `run(['genpkey','-algorithm','RSA']);x("RS256");run("openssl genrsa 2048")`
	if got := cbomCommandNames("dist/index.js", "index.js", ".js", []byte(long)); len(got) != 0 {
		t.Errorf("commands in a bundle: %v", gapNamedLines(got))
	}
	if got := cbomAlgorithmNames("dist/index.js", ".js", []byte(long)); len(got) != 0 {
		t.Errorf("names in a bundle: %v", gapNamedLines(got))
	}
	suites := `tls.connect({ciphers: "ECDHE-RSA-AES128-GCM-SHA256:DHE-RSA-AES256-SHA"})`
	if got := cbomSourceSuites("lib/a.js", ".js", []byte(suites)); len(got) != 1 {
		t.Fatalf("cipher string in source: %v", gapNamedLines(got))
	}
	if got := cbomSourceSuites("dist/index.js", ".js", []byte(long+suites)); len(got) != 0 {
		t.Errorf("cipher string in a bundle: %v", gapNamedLines(got))
	}
}
