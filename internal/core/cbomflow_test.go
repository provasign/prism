package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// cbomAssetSites is a report's asset sites as "file:line name [via
// file:line]", sorted, and its forwarded sites as "file:line forwarded".
func cbomAssetSites(rep CBOMReport) []string {
	var out []string
	for _, a := range rep.Assets {
		for _, s := range a.Sites {
			line := s.File + ":" + strconv.Itoa(s.Line) + " " + a.Asset.Name
			if len(a.Functions) > 0 {
				line += " (" + strings.Join(a.Functions, ",") + ")"
			}
			if s.Via != "" {
				line += " via " + s.Via
			}
			out = append(out, line)
		}
	}
	for _, s := range rep.Sites {
		if s.Decision == "forwarded" {
			out = append(out, s.File+":"+strconv.Itoa(s.Line)+" forwarded")
		}
	}
	sort.Strings(out)
	return out
}

func checkAssetSites(t *testing.T, rep CBOMReport, want []string) {
	t.Helper()
	got := cbomAssetSites(rep)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("asset sites:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// An algorithm that is not written at the call is read from where the
// function's own code takes it: the block cipher an earlier call made, a
// key of a fixed length, and the function's parameter at its callers.
func TestCBOMFlowGo(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"go.mod": "module example.com/fl\n\ngo 1.26\n",
		"fl.go": `package fl

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"hash"
)

const tagBytes = 32

func Seal256() (cipher.AEAD, error) {
	var key [tagBytes]byte
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func mac(h func() hash.Hash, key []byte) hash.Hash { return hmac.New(h, key) }

func tag(key []byte, h func() hash.Hash) hash.Hash { return mac(h, key) }

func Tag256(key []byte) hash.Hash { return tag(key, sha256.New) }

func Tag512(key []byte) hash.Hash { return mac(sha512.New, key) }

// Open is called from outside: its hash stays unspecified.
func Open(h func() hash.Hash, key []byte) hash.Hash { return hmac.New(h, key) }

func stream(key, iv []byte) cipher.Stream {
	block, _ := aes.NewCipher(key)
	return cipher.NewCTR(block, iv)
}
`,
		"fl_test.go": "package fl\n\nimport (\n\t\"crypto/sha1\"\n\t\"testing\"\n)\n\nfunc TestOpen(t *testing.T) { _ = Open(sha1.New, nil) }\n",
	}, nil)
	ctx := context.Background()
	rep, err := CBOM(ctx, dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkAssetSites(t, rep, []string{
		"fl.go:16 AES-256",
		"fl.go:20 AES-256-GCM",
		"fl.go:23 forwarded",
		"fl.go:27 HMAC-SHA-256 (tag) via fl.go:23",
		"fl.go:27 SHA-256 (digest)",
		"fl.go:29 HMAC-SHA-512 (tag) via fl.go:23",
		"fl.go:29 SHA-512 (digest)",
		// Open's one caller is a test: the shipped call keeps its own
		// occurrence.
		"fl.go:32 HMAC (tag)",
		"fl_test.go:8 HMAC-SHA-1 (tag) via fl.go:32",
		"fl_test.go:8 SHA-1 (digest)",
		"fl.go:35 AES",
		"fl.go:36 AES-CTR",
	})
	checkCBOMGolden(t, "go-flow", CycloneDXCBOM(rep, "fl", "test"))

	noTests, err := CBOM(ctx, dir, CBOMOptions{NoTests: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range noTests.Sites {
		if s.Test || strings.HasSuffix(s.File, "_test.go") {
			t.Errorf("--no-tests kept %s:%d", s.File, s.Line)
		}
	}
}

func TestCBOMFlowJava(t *testing.T) {
	javac := fixtureJavac(t)
	t.Setenv("JAVA_HOME", filepath.Dir(filepath.Dir(javac)))
	dir := cbomFixture(t, map[string]string{
		"src/main/java/fl/Names.java": `package fl;

public final class Names {
    public static final String SHA_256 = "SHA-256";
    public static final String MD5 = "MD5";
    private Names() {}
}
`,
		"src/main/java/fl/Digests.java": `package fl;

import java.security.MessageDigest;
import java.security.KeyPairGenerator;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.SecretKeySpec;

public class Digests {
    private static MessageDigest get(String algorithm) throws Exception {
        return MessageDigest.getInstance(algorithm);
    }

    private static MessageDigest named(String name) throws Exception {
        return get(name);
    }

    static MessageDigest sha256() throws Exception { return named(Names.SHA_256); }

    static MessageDigest md5() throws Exception { return get(Names.MD5); }

    static MessageDigest sha1() throws Exception { return get("SHA-1"); }

    static SecretKey key() throws Exception {
        KeyGenerator kg = KeyGenerator.getInstance("AES");
        kg.init(192);
        return kg.generateKey();
    }

    static void pair() throws Exception {
        KeyPairGenerator kpg = KeyPairGenerator.getInstance("RSA");
        kpg.initialize(4096);
    }

    static Cipher open(boolean plain, byte[] pw) throws Exception {
        final byte[] raw;
        if (plain) {
            raw = new byte[32];
        } else {
            final MessageDigest d;
            d = MessageDigest.getInstance("SHA-256");
            raw = d.digest(pw);
        }
        final SecretKey k = new SecretKeySpec(raw, "AES");
        final Cipher c = Cipher.getInstance("AES/CBC/NoPadding");
        c.init(Cipher.DECRYPT_MODE, k);
        return c;
    }
}
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !cbomJavaComplete(rep) {
		t.Skipf("the Java pass did not complete here: %+v", rep.Coverage)
	}
	const f = "src/main/java/fl/Digests.java"
	checkAssetSites(t, rep, []string{
		f + ":12 forwarded",
		f + ":19 SHA-256 (digest) via " + f + ":12",
		f + ":21 MD5 (digest) via " + f + ":12",
		f + ":23 SHA-1 (digest) via " + f + ":12",
		f + ":26 AES-192 (keygen)",
		f + ":32 RSA-4096 (keygen)",
		f + ":42 SHA-256 (digest)",
		f + ":45 AES-256",
		f + ":46 AES-256-CBC-NoPadding (decrypt)",
	})
	checkCBOMGolden(t, "java-flow", CycloneDXCBOM(rep, "fl", "test"))
}

func TestCBOMFlowTypeScript(t *testing.T) {
	if os.Getenv("GROVE_TEST_TYPESCRIPT") == "" {
		t.Skip("GROVE_TEST_TYPESCRIPT not set")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
	dir := cbomFixture(t, map[string]string{
		"package.json":                          `{"name":"flts","version":"1.0.0","devDependencies":{"typescript":"5","@types/node":"20.0.0"}}`,
		"tsconfig.json":                         `{"compilerOptions":{"strict":true,"target":"es2022","module":"commonjs","moduleResolution":"node","lib":["es2022"],"types":["node"]},"include":["src"]}`,
		"node_modules/@types/node/package.json": `{"name":"@types/node","version":"20.0.0","types":"index.d.ts"}`,
		"node_modules/@types/node/index.d.ts": `declare module "crypto" {
    interface Hash {
        update(data: string): Hash;
        digest(encoding: "hex"): string;
    }
    function createHash(algorithm: string): Hash;
    function createHmac(algorithm: string, key: string): Hash;
}
declare module "node:crypto" {
    export * from "crypto";
}
`,
		"src/names.ts": "export const SHA512 = 'sha512'\n",
		"src/a.ts": `import { createHash, createHmac } from "node:crypto";
import { SHA512 } from "./names";

function digest(algorithm: string, s: string): string {
  return createHash(algorithm).update(s).digest("hex");
}

const mac = (name: string, key: string, s: string): string => {
  return createHmac(name, key).update(s).digest("hex");
};

export const sha256 = (s: string) => digest("sha256", s);

export function sha512(s: string): string {
  return digest(SHA512, s);
}

export function sign(key: string, s: string): string {
  return mac('sha384', key, s);
}
`,
	}, func(dir string) {
		if err := os.Symlink(os.Getenv("GROVE_TEST_TYPESCRIPT"), filepath.Join(dir, "node_modules", "typescript")); err != nil {
			t.Skip("symlinks unavailable")
		}
	})
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkAssetSites(t, rep, []string{
		"src/a.ts:5 forwarded",
		"src/a.ts:9 forwarded",
		"src/a.ts:12 SHA-256 (digest) via src/a.ts:5",
		"src/a.ts:15 SHA-512 (digest) via src/a.ts:5",
		"src/a.ts:19 HMAC-SHA-384 (tag) via src/a.ts:9",
	})
}

// Python has no compiler pass: a call is read through the name its file
// imported, its arguments from the source (by position or by keyword),
// and a name read without being called (a digest passed to hmac, a mode
// constant) where it is read. The report says the language is not
// compiler-resolved.
func TestCBOMPython(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"requirements.txt": "cryptography==42.0.0\npycryptodome==3.20.0\nbcrypt==4.1.2\n",
		"app.py": `import hashlib
import hmac
import os
import ssl
from hashlib import pbkdf2_hmac
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.asymmetric import rsa, ec, padding
from cryptography.hazmat.primitives.ciphers import Cipher, algorithms, modes
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from Crypto.Cipher import AES
import bcrypt


def digest(data):
    return hashlib.sha256(data), hashlib.new("sha3_256", data)


def mac(key, msg):
    return hmac.new(key, msg, hashlib.sha512), hmac.new(key, msg, digestmod="md5")


def kdf(pw, salt):
    return pbkdf2_hmac("sha256", pw, salt, 100000), bcrypt.hashpw(pw, salt)


def keys():
    k = rsa.generate_private_key(public_exponent=65537, key_size=3072)
    e = ec.generate_private_key(ec.SECP384R1())
    return k, e, padding.OAEP(mgf=None, algorithm=hashes.SHA256(), label=None)


def enc(key, iv):
    c = Cipher(
        algorithms.AES(key),  # the cipher, its key from the caller
        mode=modes.CBC(iv),
    )
    return c, AESGCM(b"0123456789abcdef"), AES.new(b"0123456789abcdef0123456789abcdef", AES.MODE_GCM)


def tls():
    return ssl.create_default_context(), ssl.PROTOCOL_TLSv1_2, os.urandom(16)


def unknown(name):
    return hashlib.new(name)


from hashlib import sha1, md5 as weak


def more(key, msg):
    ctx = ssl.create_default_context()
    ctx.minimum_version = ssl.TLSVersion.TLSv1_3
    return ctx, hmac.new(key, msg, sha1), hmac.new(key, msg, weak)


def shadowed(key, msg, sha1):
    return hmac.new(key, msg, sha1)
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkAssetSites(t, rep, []string{
		"app.py:15 SHA-256 (digest)",
		"app.py:15 SHA3-256 (digest)",
		"app.py:19 HMAC-SHA-512 (tag)",
		"app.py:19 SHA-512 (digest)",
		"app.py:19 HMAC-MD5 (tag)",
		"app.py:23 PBKDF2-SHA-256 (keyderive)",
		"app.py:23 bcrypt (keyderive)",
		"app.py:27 RSA-3072 (keygen)",
		"app.py:28 EC-P-384 (keygen)",
		"app.py:28 EC-P-384 (keygen)",
		"app.py:29 RSA-OAEP-SHA-256",
		"app.py:29 SHA-256 (digest)",
		"app.py:33 AES-CBC",
		"app.py:34 AES",
		"app.py:37 AES-128-GCM",
		"app.py:37 AES-256-GCM",
		"app.py:41 TLS",
		"app.py:41 TLS 1.2",
		"app.py:41 system CSPRNG (generate)",
		"app.py:45 unspecified hash (digest)",
		"app.py:52 TLS",
		"app.py:53 TLS 1.3",
		// A name the file imported, passed as it is.
		"app.py:54 HMAC-SHA-1 (tag)",
		"app.py:54 HMAC-MD5 (tag)",
		// The function's own parameter hides the import.
		"app.py:58 HMAC (tag)",
	})
	if rep.Complete || !strings.Contains(rep.Incomplete, "python (read through imported names") {
		t.Errorf("complete=%v incomplete=%q, want python named as not compiler-resolved", rep.Complete, rep.Incomplete)
	}
}
