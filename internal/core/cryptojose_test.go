package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

func TestJOSEAlgorithm(t *testing.T) {
	for in, want := range map[string]string{
		"RS256": "RSA-PKCS1-1.5-SHA-256", `"PS384"`: "RSA-PSS-SHA-384", "ES256": "ECDSA-P-256-SHA-256",
		"ES512": "ECDSA-P-521-SHA-512", "ES256K": "ECDSA-secp256k1-SHA-256", "HS512": "HMAC-SHA-512", "ML-DSA-65": "ML-DSA-65",
		"EdDSA": "EdDSA", "RSA_OAEP_256": "RSA-OAEP-SHA-256", "RSA-OAEP": "RSA-OAEP", "RSA1_5": "RSA-PKCS1-1.5",
		"ECDH-ES+A128KW": "ECDH-ES", "ECDH_ES": "ECDH-ES", "A256GCM": "AES-256-GCM", "A128CBC-HS256": "AES-128-CBC-HMAC-SHA-256",
		"A256KW": "AES-256-KW", "PBES2-HS256+A128KW": "PBES2-HS256+A128KW", "ECDSA512": "ECDSA-P-521-SHA-512", "RSA256": "RSA-PKCS1-1.5-SHA-256",
	} {
		a, ok := joseAlgorithm(in)
		if !ok || a.Name != want {
			t.Errorf("joseAlgorithm(%q) = %q, %v; want %q", in, a.Name, ok, want)
		}
	}
	for _, in := range []string{"none", "dir", "", "RS999"} {
		if a, ok := joseAlgorithm(in); ok {
			t.Errorf("joseAlgorithm(%q) = %q; want no asset", in, a.Name)
		}
	}
	if a, ok := joseAlgorithmList(`["ES384"]`); !ok || a.Name != "ECDSA-P-384-SHA-384" {
		t.Errorf("one-entry list: %q %v", a.Name, ok)
	}
	if _, ok := joseAlgorithmList(`["RS256", "ES256"]`); ok {
		t.Errorf("a list of two names one algorithm")
	}
}

func TestCryptoCatalogJOSE(t *testing.T) {
	for key, want := range map[string]string{
		"go:github.com/golang-jwt/jwt/v5#SigningMethodRS256":          "asset RSA-PKCS1-1.5-SHA-256",
		"go:github.com/golang-jwt/jwt/v5#SigningMethodES384":          "asset ECDSA-P-384-SHA-384",
		"go:github.com/golang-jwt/jwt/v5#GetSigningMethod":            "by-arg",
		"go:github.com/golang-jwt/jwt/v5#SigningMethodNone":           "not-asset",
		"go:github.com/golang-jwt/jwt/v5#MapClaims":                   "not-asset",
		"go:github.com/golang-jwt/jwt/v5#Token.SignedString":          "operation",
		"go:github.com/go-jose/go-jose/v4#RS256":                      "asset RSA-PKCS1-1.5-SHA-256",
		"go:github.com/go-jose/go-jose/v4#ECDH_ES_A256KW":             "asset ECDH-ES",
		"go:github.com/go-jose/go-jose/v4#A256GCM":                    "asset AES-256-GCM",
		"go:github.com/go-jose/go-jose/v4#ParseSignedCompact":         "not-asset",
		"jvm:com.auth0.jwt.algorithms#Algorithm.ECDSA512":             "asset ECDSA-P-521-SHA-512",
		"jvm:com.auth0.jwt.algorithms#Algorithm.HMAC256":              "asset HMAC-SHA-256",
		"jvm:com.auth0.jwt#JWT.decode":                                "not-asset",
		"jvm:io.jsonwebtoken#SignatureAlgorithm.HS512":                "asset HMAC-SHA-512",
		"jvm:com.nimbusds.jose#JWEAlgorithm.ECDH_ES":                  "asset ECDH-ES",
		"jvm:com.nimbusds.jose#EncryptionMethod.A256GCM":              "asset AES-256-GCM",
		"jvm:com.nimbusds.jose#JWSAlgorithm.ES256":                    "asset ECDSA-P-256-SHA-256",
		"jvm:com.nimbusds.jose.crypto#ECDHDecrypter.ECDHDecrypter":    "asset ECDH-ES",
		"jvm:com.nimbusds.jose.crypto#ECDHDecrypter.decrypt":          "operation",
		"jvm:com.nimbusds.jose.jwk.gen#ECKeyGenerator.ECKeyGenerator": "asset EC",
		"jvm:com.nimbusds.jose.jwk#Curve.P_384":                       "asset ECDSA-P-384",
		"jvm:com.nimbusds.jose#JWEObject.decrypt":                     "not-asset",
		"py:jwt#encode":                          "by-arg",
		"py:jwt#decode":                          "by-arg",
		"py:jwt#get_unverified_header":           "not-asset",
		"py:jose#jwt.encode":                     "by-arg",
		"npm:jsonwebtoken#sign":                  "by-arg",
		"npm:jose#importPKCS8":                   "by-arg",
		"npm:jose#setProtectedHeader":            "by-arg",
		"npm:jose#jwtVerify":                     "by-arg",
		"npm:jose#decodeJwt":                     "not-asset",
		"npm:jsencrypt#JSEncrypt":                "asset RSA-PKCS1-1.5",
		"npm:jsencrypt#JSEncrypt.setPublicKey":   "operation",
		"npm:tweetnacl#sign.detached":            "asset Ed25519",
		"npm:tweetnacl#box.keyPair":              "asset x25519",
		"npm:elliptic#ec":                        "by-arg",
		"npm:node-forge#pki.rsa.generateKeyPair": "by-arg",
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
		case r.Kind == cryptoByArg:
			got = "by-arg"
		case r.Kind == cryptoOperation:
			got = "operation"
		case r.Kind == cryptoNotAsset:
			got = "not-asset"
		}
		if got != want {
			t.Errorf("%s: %s, want %s", key, got, want)
		}
	}
	for _, key := range []string{"go:github.com/acme/jwtutil#Sign", "py:jwtkit#encode", "npm:jose-utils#sign", "jvm:com.auth0.other#X"} {
		if cryptoScope(key) {
			t.Errorf("%s: in scope, want out", key)
		}
	}
}

func TestCBOMJSLibRefs(t *testing.T) {
	src := `import jwt from 'jsonwebtoken'
import { SignJWT, importPKCS8, jwtVerify } from "jose"
import JSEncrypt from 'jsencrypt/bin/jsencrypt.min'
const nacl = require('tweetnacl')
const other = require('jose-utils')
other.sign(a, b)
const EC = require('elliptic').ec

export function a(k) {
  const t = jwt.sign({ sub: 1 }, k, { algorithm: 'RS256', expiresIn: '1h' })
  const u = jwt.sign({ sub: 1 }, k)
  jwt.verify(t, k, { algorithms: ['ES384'] })
  const key = await importPKCS8(pem, 'ES256')
  await jwtVerify(t, key, { algorithms: ['RS512'], issuer: 'x' })
  const opts = { issuer: 'y', algorithms: ['ML-DSA-65'] }
  await jwtVerify(t, key, opts)
  await new SignJWT({}).setProtectedHeader({ alg: 'PS256' }).sign(key)
  const enc = new JSEncrypt()
  enc.setPublicKey(pub)
  nacl.sign.detached(m, sk)
  const ec = new EC('secp256k1')
  // jwt.sign(x, y, { algorithm: 'HS512' }) in a comment
  const s = "jwt.sign(a, b)"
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
	for _, want := range []string{
		"npm:jsonwebtoken#sign ||RS256", "npm:jsonwebtoken#sign |", "npm:jose#SignJWT ", "npm:jsonwebtoken#verify ||ES384",
		"npm:jose#importPKCS8 |ES256", "npm:jose#setProtectedHeader PS256", "npm:jsencrypt#JSEncrypt ",
		"npm:jsencrypt#JSEncrypt.setPublicKey ", "npm:tweetnacl#sign.detached |", "npm:elliptic#ec secp256k1", "npm:jose#jwtVerify ||RS512", "npm:jose#jwtVerify ||ML-DSA-65",
	} {
		if !got[want] {
			t.Errorf("missing %q; have %v", want, got)
		}
	}
	if len(got) != 12 {
		t.Errorf("%d refs, want 12 (the comment and the string are not calls): %v", len(got), got)
	}
}

func TestCBOMPyReexported(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, src string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("app/__init__.py", "")
	write("app/deferred.py", "from typing import TYPE_CHECKING\nif TYPE_CHECKING:\n    import jwt\nelse:\n    jwt = LazyModule(\"jwt\")\n")
	write("app/tokens.py", "from app.deferred import jwt\n\ndef make(k):\n    return jwt.encode({}, k, algorithm=\"RS256\")\n\ndef read(t):\n    s = \"jwt.decode(t)\"  # jwt.decode(x)\n    return jwt.get_unverified_header(t)\n")
	write("app/other.py", "from app.deferred import LazyModule\nLazyModule.encode(1)\n")
	b := newCBOMBuild(context.Background(), dir, false)
	defer b.close()
	var got []string
	for _, r := range b.pyReexported(nil) {
		got = append(got, fmt.Sprintf("%s %s:%d:%d", r.Key, r.File, r.Line, r.Col))
	}
	want := []string{"py:jwt#encode app/tokens.py:4:16", "py:jwt#get_unverified_header app/tokens.py:8:16"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Parts of a certificate's name, an OCSP status and RSA's CRT helpers
// are not assets of their own; the certificate, the extension it is read
// for and the key made from its numbers are.
func TestCryptoCatalogParts(t *testing.T) {
	for key, want := range map[string]cryptoKind{
		"py:cryptography#x509.NameAttribute":                                    cryptoNotAsset,
		"py:cryptography.x509#Name":                                             cryptoNotAsset,
		"py:cryptography.x509.ocsp#OCSPResponseStatus.SUCCESSFUL":               cryptoNotAsset,
		"go:crypto/x509/pkix#Name":                                              cryptoNotAsset,
		"go:crypto/x509/pkix#Name.CommonName":                                   cryptoNotAsset,
		"py:cryptography.hazmat.primitives.asymmetric#rsa.rsa_crt_iqmp":         cryptoOperation,
		"py:cryptography.x509#ExtensionOID.SUBJECT_ALTERNATIVE_NAME":            cryptoNamed,
		"py:cryptography.x509#load_pem_x509_certificate":                        cryptoNamed,
		"py:cryptography.hazmat.primitives.asymmetric#rsa.RSAPrivateNumbers":    cryptoNamed,
		"go:crypto/x509/pkix#AlgorithmIdentifier":                               cryptoNamed,
		"py:cryptography.hazmat.primitives.asymmetric#rsa.generate_private_key": cryptoByArg,
	} {
		if r, ok := classifyCrypto(key); !ok || r.Kind != want {
			t.Errorf("%s: kind %v (found %v), want %v", key, r.Kind, ok, want)
		}
	}
}

// A call the compiler pass recorded has no arguments; the reading by name
// finds the same call and lends it its arguments, so generateKeyPair('RS256')
// names RSA rather than an unspecified signature.
func TestCBOMByNameLendsArgs(t *testing.T) {
	dir := t.TempDir()
	src := "import { generateKeyPair } from 'jose'\nexport async function k() {\n  return generateKeyPair('RS256')\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "k.ts"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cov := []DepsCoverage{{Language: "typescript", Files: 1, State: "complete"}}
	ext := []grove.ExternalRef{{Key: "npm:jose#generateKeyPair", File: "k.ts", Line: 3, Col: 10}}
	added := cbomByName(cov, dir, nil, ext)
	if len(added) != 0 {
		t.Errorf("the call was added again: %+v", added)
	}
	if strings.Join(ext[0].Args, "|") != "RS256" {
		t.Errorf("args: %q", ext[0].Args)
	}
}
