package core

import (
	"context"
	"sort"
	"strings"
	"testing"
)

func TestCryptoCatalogPopularLibraries(t *testing.T) {
	sp := "jvm:org.springframework.security.crypto"
	cc := "jvm:org.apache.commons.codec.digest#"
	circl := "go:github.com/cloudflare/circl/"
	for key, want := range map[string]string{
		sp + ".bcrypt#BCryptPasswordEncoder":                                     "asset bcrypt",
		sp + ".bcrypt#BCryptPasswordEncoder.BCryptPasswordEncoder":               "asset bcrypt",
		sp + ".bcrypt#BCryptPasswordEncoder.class":                               "not-asset",
		sp + ".bcrypt#BCryptPasswordEncoder.encode":                              "asset bcrypt",
		sp + ".argon2#Argon2PasswordEncoder.matches":                             "asset Argon2id",
		sp + ".password#PasswordEncoder.encode":                                  "not-asset",
		sp + ".password#MessageDigestPasswordEncoder":                            "by-arg",
		sp + ".encrypt#Encryptors.stronger":                                      "asset AES-256-GCM",
		sp + ".encrypt#Encryptors.text":                                          "asset AES-256-CBC",
		sp + ".keygen#KeyGenerators.secureRandom":                                "asset system CSPRNG",
		sp + ".factory#PasswordEncoderFactories.createDelegatingPasswordEncoder": "asset bcrypt",
		sp + ".codec#Hex.encode":                                                 "not-asset",
		"jvm:org.mindrot.jbcrypt#BCrypt.hashpw":                                  "asset bcrypt",
		cc + "DigestUtils.sha256Hex":                                             "asset SHA-256",
		cc + "DigestUtils.md5":                                                   "asset MD5",
		cc + "DigestUtils.shaHex":                                                "asset SHA-1",
		cc + "DigestUtils.sha3_256Hex":                                           "asset SHA3-256",
		cc + "DigestUtils.getSha512Digest":                                       "asset SHA-512",
		cc + "DigestUtils.getDigest":                                             "by-arg",
		cc + "DigestUtils.isAvailable":                                           "not-asset",
		cc + "HmacUtils.hmacSha256Hex":                                           "asset HMAC-SHA-256",
		cc + "HmacAlgorithms.HMAC_SHA_512":                                       "asset HMAC-SHA-512",
		cc + "MessageDigestAlgorithms.SHA_512_256":                               "asset SHA-512/256",
		cc + "MurmurHash3.hash32":                                                "not-asset",
		cc + "Sha2Crypt.sha512Crypt":                                             "asset sha512-crypt",
		"jvm:com.google.common.hash#Hashing.sha256":                              "asset SHA-256",
		"jvm:com.google.common.hash#Hashing.hmacSha1":                            "asset HMAC-SHA-1",
		"jvm:com.google.common.hash#Hashing.murmur3_128":                         "not-asset",
		circl + "kem/mlkem/mlkem768#GenerateKeyPair":                             "asset ML-KEM-768",
		circl + "kem/kyber/kyber1024#Scheme":                                     "asset Kyber-1024",
		circl + "sign/mldsa/mldsa65#PrivateKey.Sign":                             "asset ML-DSA-65",
		circl + "sign/dilithium/mode3#GenerateKey":                               "asset Dilithium-3",
		circl + "kem/hybrid#X25519MLKEM768":                                      "asset X25519MLKEM768",
		circl + "kem/hybrid#Kyber768X25519":                                      "asset unspecified key encapsulation",
		circl + "kem/frodo/frodo640shake#Scheme":                                 "asset unspecified key encapsulation",
		circl + "dh/x25519#KeyGen":                                               "asset x25519",
		circl + "group#P256":                                                     "not-asset",
		"go:github.com/pquerna/otp/totp#Validate":                                "asset HMAC-SHA-1",
		"go:github.com/pquerna/otp/totp#ValidateOpts":                            "not-asset",
		"go:github.com/pquerna/otp/totp#Generate":                                "asset system CSPRNG",
		"jvm:org.mindrot.jbcrypt#BCrypt":                                         "not-asset",
		circl + "kem#Scheme.Name":                                                "operation",
		circl + "sign#Scheme.Sign":                                               "operation",
		"go:github.com/pquerna/otp/totp#ValidateCustom":                          "asset unspecified MAC",
		"go:github.com/pquerna/otp#AlgorithmSHA512":                              "asset HMAC-SHA-512",
		"py:passlib.hash#bcrypt.hash":                                            "asset bcrypt",
		"py:passlib.hash#pbkdf2_sha256.verify":                                   "asset PBKDF2-SHA-256",
		"py:passlib.context#CryptContext":                                        "by-arg",
		"py:passlib.context#CryptContext.verify":                                 "operation",
		"py:passlib.utils#saslprep":                                              "not-asset",
		"py:werkzeug.security#generate_password_hash":                            "by-arg",
		"py:werkzeug.security#check_password_hash":                               "asset unspecified key derivation",
		"py:werkzeug.security#safe_join":                                         "not-asset",
		"py:django.contrib.auth.hashers#make_password":                           "by-arg",
		"py:django.contrib.auth.hashers#Argon2PasswordHasher":                    "asset Argon2id",
		"py:django.contrib.auth.hashers#is_password_usable":                      "not-asset",
		"py:django.utils.crypto#get_random_string":                               "asset system CSPRNG",
		"py:django.utils.crypto#constant_time_compare":                           "not-asset",
		"py:django.core.signing#dumps":                                           "asset HMAC-SHA-256",
		"py:django.core.signing#TimestampSigner.sign":                            "operation",
		"py:itsdangerous#URLSafeTimedSerializer":                                 "asset HMAC-SHA-1",
		"py:itsdangerous#URLSafeTimedSerializer.dumps":                           "operation",
		"py:itsdangerous#BadSignature":                                           "not-asset",
		"py:pyotp#TOTP":                                                          "asset HMAC-SHA-1",
		"py:pyotp#TOTP.verify":                                                   "operation",
		"py:pyotp#random_base32":                                                 "asset system CSPRNG",
		"npm:otplib#authenticator.check":                                         "asset HMAC-SHA-1",
		"npm:otplib#authenticator.generateSecret":                                "asset system CSPRNG",
		"npm:otplib#authenticator.keyuri":                                        "not-asset",
		"npm:speakeasy#totp.verify":                                              "by-arg",
		"npm:speakeasy#generateSecret":                                           "asset system CSPRNG",
		"npm:argon2-browser#hash":                                                "by-arg",
	} {
		if !cryptoScope(key) {
			t.Errorf("%s: not in the cryptography scope", key)
			continue
		}
		if got := classifyLabel(key); got != want {
			t.Errorf("%s: %s, want %s", key, got, want)
		}
	}
	// Only the parts read are in scope: Guava's other classes, Django's
	// and Werkzeug's other modules, other Go modules.
	for _, key := range []string{"jvm:com.google.common.hash#BloomFilter.create", "jvm:com.google.common.collect#Lists",
		"jvm:org.apache.commons.codec.binary#Base64.encodeBase64", "jvm:org.springframework.security.core#Authentication",
		"py:django.db#models.Model", "py:werkzeug.routing#Map", "go:github.com/cloudflare/circlx#Foo", "go:github.com/pquerna/otpx#Key"} {
		if cryptoScope(key) {
			t.Errorf("%s: in the cryptography scope", key)
		}
	}
	for in, want := range map[string]string{`"scrypt"`: "scrypt", `"scrypt:32768:8:1"`: "scrypt", `"pbkdf2"`: "PBKDF2-SHA-256",
		`"pbkdf2:sha512:600000"`: "PBKDF2-SHA-512", `"plain"`: "unspecified key derivation"} {
		if a, _ := werkzeugMethod(in); a.Name != want && !(a.Unresolved && strings.HasPrefix(want, "unspecified")) {
			t.Errorf("werkzeugMethod(%s) = %s, want %s", in, a.Name, want)
		}
	}
	for in, want := range map[string]string{`["bcrypt"]`: "bcrypt", `"argon2"`: "Argon2", `("pbkdf2_sha256",)`: "PBKDF2-SHA-256"} {
		if a, _ := passlibScheme(in); a.Name != want {
			t.Errorf("passlibScheme(%s) = %s, want %s", in, a.Name, want)
		}
	}
}

func TestCBOMPopularPythonLibraries(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"requirements.txt": "passlib==1.7.4\nwerkzeug==3.0.1\nitsdangerous==2.1.2\npyotp==2.9.0\nDjango==5.0\n",
		"auth.py": `import pyotp
from itsdangerous import URLSafeTimedSerializer
from passlib.context import CryptContext
from passlib.hash import sha512_crypt
from werkzeug.security import check_password_hash, generate_password_hash
from django.contrib.auth.hashers import make_password
from django.core import signing
from django.utils.crypto import get_random_string

pwd_context = CryptContext(schemes=["bcrypt"], deprecated="auto")


def register(password, secret_key):
    a = pwd_context.hash(password)
    b = sha512_crypt.hash(password)
    c = generate_password_hash(password, method="pbkdf2:sha256:600000")
    d = generate_password_hash(password)
    e = make_password(password, hasher="argon2")
    f = make_password(password)
    s = URLSafeTimedSerializer(secret_key)
    token = s.dumps({"id": 1})
    signed = signing.dumps({"id": 1})
    totp = pyotp.TOTP(pyotp.random_base32())
    return check_password_hash(c, password), totp.now(), get_random_string(32)
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range rep.Assets {
		for _, s := range a.Sites {
			got = append(got, "auth.py:"+itoa(s.Line)+" "+a.Asset.Name+" "+s.Decision+" "+s.Provider)
		}
	}
	sort.Strings(got)
	for _, want := range []string{
		"auth.py:10 bcrypt asset pkg:pypi/passlib@1.7.4",
		"auth.py:15 sha512-crypt asset pkg:pypi/passlib@1.7.4",
		"auth.py:16 PBKDF2-SHA-256 asset pkg:pypi/werkzeug@3.0.1",
		"auth.py:17 unspecified key derivation asset pkg:pypi/werkzeug@3.0.1",
		"auth.py:18 Argon2id asset pkg:pypi/django@5.0",
		"auth.py:19 unspecified key derivation asset pkg:pypi/django@5.0",
		"auth.py:20 HMAC-SHA-1 asset pkg:pypi/itsdangerous@2.1.2",
		"auth.py:21 HMAC-SHA-1 operation pkg:pypi/itsdangerous@2.1.2",
		"auth.py:22 HMAC-SHA-256 asset pkg:pypi/django@5.0",
		"auth.py:23 HMAC-SHA-1 asset pkg:pypi/pyotp@2.9.0",
		"auth.py:23 system CSPRNG asset pkg:pypi/pyotp@2.9.0",
		"auth.py:24 unspecified key derivation asset pkg:pypi/werkzeug@3.0.1",
		"auth.py:24 system CSPRNG asset pkg:pypi/django@5.0",
	} {
		found := false
		for _, g := range got {
			found = found || g == want
		}
		if !found {
			t.Errorf("missing %q", want)
		}
	}
}

func TestCBOMPopularJSLibraries(t *testing.T) {
	src := `import { authenticator } from 'otplib'
import speakeasy from 'speakeasy'
import argon2 from 'argon2-browser'
import { generateSecret, verifySync } from 'otplib'

export async function check(token, secret, pass, salt) {
  const checker = authenticator.clone({ window: 1 })
  const ok = authenticator.check(token, secret)
  const fresh = authenticator.generateSecret()
  const a = speakeasy.totp.verify({ secret, token, algorithm: 'sha512' })
  const b = speakeasy.totp({ secret })
  const c = await argon2.hash({ pass, salt, type: argon2.ArgonType.Argon2id })
  const d = await argon2.hash({ pass, salt })
  const e = verifySync({ secret, token, algorithm: 'sha256' })
  const f = verifySync({ secret, token, algorithm })
  const g = verifySync({ secret, token })
  const h = generateSecret()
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
	var all []string
	for _, r := range cbomJSLibRefs(code, lines, offsets, "a.ts") {
		k := r.Key + " " + strings.Join(r.Args, "|")
		got[k] = true
		all = append(all, k)
	}
	for _, want := range []string{
		"npm:otplib#authenticator.clone sha1",
		"npm:otplib#authenticator.check |",
		"npm:otplib#authenticator.generateSecret ",
		"npm:speakeasy#totp.verify sha512",
		"npm:speakeasy#totp sha1",
		"npm:argon2-browser#hash argon2id",
		"npm:argon2-browser#hash ",
		"npm:otplib#verifySync sha256",
		"npm:otplib#verifySync ",
		"npm:otplib#verifySync sha1",
		"npm:otplib#generateSecret ",
	} {
		if !got[want] {
			t.Errorf("missing %q; have %q", want, all)
		}
	}
	for key, arg := range map[string]string{"npm:speakeasy#totp.verify": "sha512", "npm:speakeasy#totp": "sha1"} {
		r, _ := classifyCrypto(key)
		if a, ok := r.Parse(arg); !ok || a.Name != "HMAC-"+map[string]string{"sha512": "SHA-512", "sha1": "SHA-1"}[arg] {
			t.Errorf("%s(%s): %+v %v", key, arg, a, ok)
		}
	}
}

// The post-quantum table's library lines, by the version the build states.
func TestPQTableLibraries(t *testing.T) {
	for _, c := range []struct{ table, version, want string }{
		{"go:github.com/cloudflare/circl", "v1.3.7", "later later later"},
		{"go:github.com/cloudflare/circl", "v1.5.0", "offered offered later"},
		{"go:github.com/cloudflare/circl", "v1.6.5", "offered offered offered"},
		{"go:golang.org/x/crypto", "v0.37.0", "later"},
		{"go:golang.org/x/crypto", "v0.38.0", "offered"},
		{"go:github.com/go-jose/go-jose/v4", "v4.1.8", "offered"},
		{"go:github.com/lestrrat-go/jwx/v4", "v4.0.0", "offered"},
		{"node", "24.22.1", "offered"},
		{"pypi:cryptography", "48.0.0", "offered"},
		{"pypi:paramiko", "5.1.0", "offered"},
		{"maven:com.github.mwiede/jsch", "0.2.21", "offered later later"},
		{"maven:com.github.mwiede/jsch", "2.28.9", "offered offered offered"},
		{"npm:jose", "5.9.6", "later"},
		{"npm:jose", "6.1.0", "offered"},
		{"pypi:pycryptodome", "3.24.2", "later later later"},
		{"pypi:pycryptodome", "4.2.0", "offered offered later"},
		{"pypi:paramiko", "", "unknown"},
	} {
		var got []string
		for _, o := range pqFor(c.table, c.version) {
			got = append(got, o.Status)
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%s at %q: %s, want %s", c.table, c.version, g, c.want)
		}
	}
	if _, ok := pqTable["maven:com"]; ok {
		t.Error("a line for the group alone would also cover com.jcraft:jsch")
	}
}

// A class of these libraries is an asset where it is constructed, not where
// it is a field's or a parameter's type; a constant compared is not a use.
func TestJVMTypeAndConstantSites(t *testing.T) {
	bc := "jvm:org.springframework.security.crypto.bcrypt#BCryptPasswordEncoder"
	if !jvmTypeConstructedOnly(bc) || jvmTypeConstructedOnly(bc+".encode") || jvmTypeConstructedOnly("jvm:java.security#SecureRandom") {
		t.Error("jvmTypeConstructedOnly: the bare class of the library only")
	}
	for line, want := range map[string]bool{
		"        return new BCryptPasswordEncoder();":                          true,
		"    private final BCryptPasswordEncoder defaultPasswordEncoder;":      false,
		"    public Enc(final BCryptPasswordEncoder defaultPasswordEncoder) {": false,
		"final class Bounded extends BCryptPasswordEncoder {":                  false,
		"        auth.passwordEncoder(new BCryptPasswordEncoder(12));":         true,
	} {
		col := strings.Index(line, "BCryptPasswordEncoder") + 1
		if got := bcConstructed([]rune(line), col); got != want {
			t.Errorf("constructed %q: %v", line, got)
		}
	}
	rsa := "jvm:com.jcraft.jsch#KeyPair.RSA"
	for line, want := range map[string]bool{
		"            if (KeyPair.RSA == type) {":                                   true,
		"            } else if (type != KeyPair.RSA) {":                            true,
		"            case KeyPair.RSA:":                                            true,
		"            case RSA -> \"ssh-rsa\";":                                     true,
		"        int type = KeyPair.RSA;":                                          false,
		"        KeyPair kp = KeyPair.genKeyPair(jsch, KeyPair.RSA, 2048);":        false,
		"        else if (\"rsa\".equalsIgnoreCase(KEY_TYPE)) type = KeyPair.RSA;": false,
	} {
		col := strings.LastIndex(line, "RSA") + 1
		if got := jvmConstantCompared([]rune(line), col, rsa); got != want {
			t.Errorf("compared %q: %v", line, got)
		}
	}
	if jvmConstantCompared([]rune("if (x.getInstance == y)"), 7, "jvm:java.security#MessageDigest.getInstance") {
		t.Error("a method is not a constant")
	}
}
