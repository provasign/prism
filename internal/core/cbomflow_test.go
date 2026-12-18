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
			if s.Decision == "operation" {
				continue // a use of the asset, checked by TestCBOMPythonValueCalls
			}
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

// TestCBOMFlowGoKeys: a key's curve comes from its generator's argument,
// and a method on the key names what the key was made as.
// A key a repository function in another package makes names the
// method calls on it (key.Public() is an X25519 key), when that function
// makes one kind of key.
func TestCBOMGoHelperKey(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"go.mod": "module example.com/h\n\ngo 1.26\n",
		"keys/keys.go": `package keys

import (
	"crypto/ecdh"
	"crypto/rand"
)

func X25519() (*ecdh.PrivateKey, error) {
	return ecdh.X25519().GenerateKey(rand.Reader)
}

func Any(c ecdh.Curve) (*ecdh.PrivateKey, error) {
	return c.GenerateKey(rand.Reader)
}
`,
		"use.go": `package h

import (
	"crypto/ecdh"

	"example.com/h/keys"
)

func Use() (*ecdh.PublicKey, *ecdh.PublicKey) {
	a, _ := keys.X25519()
	b, _ := keys.Any(ecdh.P256())
	return a.PublicKey(), b.PublicKey()
}
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range rep.Assets {
		for _, s := range a.Sites {
			if s.File == "use.go" && s.Line == 12 {
				got = append(got, a.Asset.Name)
			}
		}
	}
	sort.Strings(got)
	// keys.Any makes a key of any curve: its key stays ECDH.
	if want := "ECDH, x25519"; strings.Join(got, ", ") != want {
		t.Fatalf("use.go:12: got %v, want %s", got, want)
	}
}

func TestCBOMFlowGoKeys(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"go.mod": "module example.com/k\n\ngo 1.26\n",
		"k.go": `package k

import (
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"hash"
)

func Gen() (crypto.PublicKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return key.Public(), nil
}

func Any(c elliptic.Curve) (*ecdsa.PrivateKey, error) { return ecdsa.GenerateKey(c, rand.Reader) }

func ctr(block cipher.Block, iv []byte) cipher.Stream { return cipher.NewCTR(block, iv) }

func Use(key, iv []byte) cipher.Stream {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil
	}
	return ctr(block, iv)
}

func params(alg string) (int, func() hash.Hash) {
	switch alg {
	case "HS256":
		return 32, sha256.New
	}
	return 64, sha512.New
}

func Tag(alg string, key []byte) hash.Hash {
	_, h := params(alg)
	return hmac.New(h, key)
}

func X(k *ecdsa.PrivateKey) ([]byte, error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil || priv.Curve() != ecdh.X25519() {
		return nil, err
	}
	pub := priv.PublicKey()
	e, err := k.ECDH()
	if err != nil {
		return nil, err
	}
	_ = e
	return pub.Bytes(), nil
}
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkAssetSites(t, rep, []string{
		"k.go:18 ECDSA-P-384 (keygen)",
		"k.go:18 EC-P-384",
		"k.go:18 system CSPRNG (generate)",
		// Functions are per asset: Public shares ECDSA-P-384 with the
		// generator.
		"k.go:22 ECDSA-P-384 (keygen)",
		"k.go:25 ECDSA (keygen)",
		"k.go:25 system CSPRNG (generate)",
		// The caller's local block is aes.NewCipher's.
		"k.go:27 forwarded",
		"k.go:30 AES",
		"k.go:34 AES-CTR via k.go:27",
		// The JOSE name the switch checks ("HS256"), read from the string.
		"k.go:39 HMAC-SHA-256 (tag)",
		// A hash a helper of the same file returns, one of two.
		"k.go:40 SHA-256 (digest)",
		"k.go:42 SHA-512 (digest)",
		"k.go:47 HMAC-SHA-256 (tag)",
		"k.go:47 HMAC-SHA-512 (tag)",
		// An X25519 key named through its maker; a curve read in a guard
		// is no use; an ECDSA key turned into an ECDH one.
		"k.go:51 system CSPRNG (generate)",
		"k.go:51 x25519 (keygen)",
		"k.go:51 x25519 (keygen)",
		"k.go:55 x25519 (keygen)",
		"k.go:56 ECDH",
		"k.go:61 x25519 (keygen)",
	})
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

// A name kept in a field is read where it is written: through a getter,
// up a chain of super(...) calls, from an enum constant's arguments, and
// into a protected method its own class calls (the compiler's calls
// leave out a call an override could take). A JDK class's constructor
// called as a superclass's (a SecureRandom subclass) names no asset.
func TestCBOMFlowJavaFields(t *testing.T) {
	javac := fixtureJavac(t)
	t.Setenv("JAVA_HOME", filepath.Dir(filepath.Dir(javac)))
	dir := cbomFixture(t, map[string]string{
		"src/main/java/fl/Base.java": `package fl;

import javax.crypto.KeyGenerator;

public abstract class Base {
    private final String algorithmName;

    protected Base(String algorithmName) {
        this.algorithmName = algorithmName;
    }

    public String getAlgorithmName() {
        return this.algorithmName;
    }

    public KeyGenerator keys() throws Exception {
        return KeyGenerator.getInstance(getAlgorithmName());
    }
}
`,
		"src/main/java/fl/Hasher.java": `package fl;

import java.security.MessageDigest;

public class Hasher {
    private final String name;

    protected Hasher(String name) {
        this.name = name;
    }

    protected MessageDigest digest(String algorithm) throws Exception {
        return MessageDigest.getInstance(algorithm);
    }

    public MessageDigest hashOf() throws Exception {
        return digest(name);
    }

    public static final class Sha384 extends Hasher {
        public Sha384() {
            super("SHA-384");
        }
    }
}
`,
		"src/main/java/fl/Middle.java": `package fl;

public abstract class Middle extends Base {
    protected Middle(String name) {
        super(name);
    }
}
`,
		"src/main/java/fl/Aes.java": `package fl;

public class Aes extends Middle {
    private static final String NAME = "AES";

    public Aes() {
        super(NAME);
    }
}
`,
		"src/main/java/fl/Macs.java": `package fl;

public enum Macs {
    SHA256("HmacSHA256"),
    SHA512("HmacSHA512");

    private final String name;

    Macs(final String name) {
        this.name = name;
    }

    public String getName() {
        return name;
    }
}
`,
		"src/main/java/fl/Use.java": `package fl;

import javax.crypto.Mac;
import java.security.SecureRandom;

public class Use {
    static Mac mac(Macs m) throws Exception {
        return Mac.getInstance(m.getName());
    }

    static Mac sha256() throws Exception {
        return mac(Macs.SHA256);
    }

    static final class Fixed extends SecureRandom {
        Fixed() {
        }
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
	const b, u = "src/main/java/fl/Base.java", "src/main/java/fl/Use.java"
	const h = "src/main/java/fl/Hasher.java"
	checkAssetSites(t, rep, []string{
		b + ":17 forwarded",
		"src/main/java/fl/Aes.java:7 AES (keygen) via " + b + ":17",
		h + ":13 forwarded",
		h + ":22 SHA-384 (digest) via " + h + ":13",
		u + ":8 forwarded",
		"src/main/java/fl/Macs.java:4 HMAC-SHA-256 (tag) via " + u + ":8",
	})
	for _, s := range rep.Sites {
		if strings.Contains(s.Key, "SecureRandom.SecureRandom") && s.Decision != "not-asset" {
			t.Errorf("a SecureRandom subclass's constructor: %s %s", s.Decision, s.Asset)
		}
	}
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

// A function passed to promisify rather than called is named at the
// calls of the variable it is bound to, with the key generator's options
// as written there (a curve, a modulus length).
func TestCBOMFlowTypeScriptPromisify(t *testing.T) {
	if os.Getenv("GROVE_TEST_TYPESCRIPT") == "" {
		t.Skip("GROVE_TEST_TYPESCRIPT not set")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
	dir := cbomFixture(t, map[string]string{
		"package.json":                          `{"name":"flpr","version":"1.0.0","devDependencies":{"typescript":"5","@types/node":"20.0.0"}}`,
		"tsconfig.json":                         `{"compilerOptions":{"strict":true,"target":"es2022","module":"commonjs","moduleResolution":"node","lib":["es2022"],"types":["node"]},"include":["src"]}`,
		"node_modules/@types/node/package.json": `{"name":"@types/node","version":"20.0.0","types":"index.d.ts"}`,
		"node_modules/@types/node/index.d.ts": `declare module "crypto" {
    function generateKeyPair(type: string, options: any, cb: (err: Error | null, k: any) => void): void;
    function generateKeyPairSync(type: string, options?: any): any;
}
declare module "util" {
    function promisify(fn: Function): (...args: any[]) => Promise<any>;
}
declare module "node:crypto" {
    export * from "crypto";
}
`,
		"src/a.ts": `import { generateKeyPair as cb, generateKeyPairSync } from "crypto";
import { promisify } from "util";

const generate = promisify(cb);

export function ec() {
  return generate("ec", { namedCurve: "P-384" });
}

export function rsa() {
  return generate("rsa", { modulusLength: 3072 });
}

export function ed448() {
  return generate("ed448");
}

export const direct = () => generateKeyPairSync("ec", { namedCurve: "P-256" });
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
		"src/a.ts:4 forwarded",
		"src/a.ts:7 EC-P-384 (keygen) via src/a.ts:4",
		"src/a.ts:11 RSA-3072 (keygen) via src/a.ts:4",
		"src/a.ts:15 Ed448 (keygen) via src/a.ts:4",
		"src/a.ts:18 EC-P-256 (keygen)",
	})
}

// Plain JavaScript that never installed typescript or @types/node gets the
// compiler pass from a typescript outside the repository, with the Node
// types beside it: its require('crypto') calls reach the CBOM.
func TestCBOMFlowPlainJavaScript(t *testing.T) {
	if os.Getenv("GROVE_TEST_TYPESCRIPT") == "" {
		t.Skip("GROVE_TEST_TYPESCRIPT not set")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
	ext := t.TempDir()
	if err := os.Symlink(os.Getenv("GROVE_TEST_TYPESCRIPT"), filepath.Join(ext, "typescript")); err != nil {
		t.Skip("symlinks unavailable")
	}
	types := filepath.Join(ext, "@types", "node")
	if err := os.MkdirAll(types, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"package.json": `{"name":"@types/node","version":"20.0.0","types":"index.d.ts"}`,
		"index.d.ts": `declare module "crypto" {
    function createHash(algorithm: string): any;
    function randomBytes(size: number): any;
    function randomUUID(): string;
    function generateKeyPairSync(type: string, options?: any): any;
    function sign(algorithm: string, data: any, key: any): any;
    function pbkdf2Sync(password: any, salt: any, iterations: number, keylen: number, digest?: string): any;
    const constants: { RSA_PKCS1_PADDING: number; RSA_PKCS1_PSS_PADDING: number };
}
`,
	} {
		if err := os.WriteFile(filepath.Join(types, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GROVE_TYPESCRIPT", filepath.Join(ext, "typescript"))
	dir := cbomFixture(t, map[string]string{
		"package.json": `{"name":"plain","version":"1.0.0","dependencies":{"jws":"4.0.0"}}`,
		"lib/sign.js": `const { createHash, generateKeyPairSync } = require('crypto');
const nc = require('crypto');

exports.digest = (data) => createHash('sha256').update(data).digest();

exports.keys = () => generateKeyPairSync('rsa', { modulusLength: 2048 });

exports.pss = (key, data) => nc.sign('sha384', data, { key, padding: nc.constants.RSA_PKCS1_PSS_PADDING });

exports.any = (key, data) => nc.sign('sha256', data, key);
`,
		// Required later into a variable declared null: the checker types
		// it any; its members are still the module's.
		"lib/rand.js": `var _crypto = null;
if (typeof process !== 'undefined') {
  _crypto = require('crypto');
}
exports.rnd = (n) => _crypto.randomBytes(n);
`,
		// A function re-exported as an object's shorthand property.
		"lib/uuid.js": `const { randomUUID } = require('crypto');
module.exports = { randomUUID };
`,
		// Old Node: no digest argument means SHA-1.
		"lib/kdf.js": `const crypto = require('crypto');
exports.old = (p, s) => crypto.pbkdf2Sync(p, s, 1000, 32);
exports.cur = (p, s) => crypto.pbkdf2Sync(p, s, 1000, 32, 'sha512');
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkAssetSites(t, rep, []string{
		"lib/sign.js:4 SHA-256 (digest)",
		"lib/sign.js:6 RSA-2048 (keygen)",
		"lib/sign.js:8 RSA-PSS-SHA-384 (sign)",
		"lib/sign.js:10 signature with SHA-256 (sign)",
		"lib/rand.js:5 system CSPRNG (generate)",
		"lib/uuid.js:2 system CSPRNG (generate)",
		"lib/kdf.js:2 PBKDF2-SHA-1 (keyderive)",
		"lib/kdf.js:3 PBKDF2-SHA-512 (keyderive)",
	})
}

// A Python table names its ciphers once per entry: each entry's cipher is
// named with the mode and key size beside it, a bare imported name
// (TripleDES) included, and a class that names only modes takes the cipher
// its methods make a Cipher of.
func TestCBOMPythonTables(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"requirements.txt": "cryptography==42.0.0\n",
		"tables.py": `import hashlib
from hashlib import sha1, sha256
from cryptography.hazmat.primitives.ciphers import Cipher, aead, algorithms, modes
from cryptography.hazmat.decrepit.ciphers.algorithms import TripleDES


class Transport:
    SHA384 = hashlib.sha384
    _cipher_info = {
        "aes128-ctr": {
            "class": algorithms.AES,
            "mode": modes.CTR,
            "key-size": 16,
        },
        "aes256-cbc": {
            "class": algorithms.AES,
            "mode": modes.CBC,
            "key-size": 32,
        },
        "3des-cbc": {"class": TripleDES, "mode": modes.CBC},
        "aes256-gcm@openssh.com": {
            "class": aead.AESGCM,
            "key-size": 32,
        },
    }
    _mac_info = {
        "hmac-sha1": {"class": sha1, "size": 20},
        "hmac-sha2-256": {
            "class": sha256,
            "size": 32,
        },
    }
    _kex_hash = {"plain": {"class": sha256}}


class AESKey:
    MODES = {"A128GCM": modes.GCM, "A128CBC": modes.CBC}

    def encrypt(self, key, iv, alg):
        return Cipher(algorithms.AES(key), self.MODES[alg](iv))


from typing import Union
from cryptography.hazmat.primitives.asymmetric.ec import (
    EllipticCurvePrivateKey,
    EllipticCurvePublicKey,
)

AllowedKeys = Union[EllipticCurvePrivateKey, EllipticCurvePublicKey]
EC_TYPES = (EllipticCurvePrivateKey, EllipticCurvePublicKey)


from cryptography.hazmat.primitives.asymmetric import ec


def is_ec(key):
    return isinstance(key, (ec.EllipticCurvePublicKey, ec.EllipticCurvePrivateKey))


def make():
    return ec.generate_private_key(ec.SECP256R1())
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkAssetSites(t, rep, []string{
		"tables.py:8 SHA-384 (digest)",
		"tables.py:11 AES-128-CTR",
		"tables.py:16 AES-256-CBC",
		"tables.py:20 3DES-CBC",
		"tables.py:22 AES-256-GCM",
		"tables.py:27 HMAC-SHA-1 (tag)",
		"tables.py:29 HMAC-SHA-256 (tag)",
		"tables.py:33 SHA-256 (digest)",
		"tables.py:37 AES-GCM",
		"tables.py:37 AES-CBC",
		"tables.py:40 AES",
		"tables.py:40 AES",
		// isinstance(key, (ec.EllipticCurvePublicKey, ...)) at :57 is a type
		// check, not a use.
		"tables.py:61 EC-P-256 (keygen)",
		"tables.py:61 EC-P-256 (keygen)",
	})
}

// Python has no compiler pass: a call is read through the name its file
// imported, its arguments from the source (by position or by keyword),
// and a name read without being called (a digest passed to hmac, a mode
// constant) where it is read. The report says the language is not
// compiler-resolved.
// TestCBOMPythonKeyLengths: a key whose length the code fixes, by a
// slice, a repeated byte or a sized random call, sizes the cipher.
func TestCBOMPythonKeyLengths(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"requirements.txt": "cryptography==42.0.0\n",
		"keys.py": `import os
from cryptography.hazmat.primitives.ciphers import Cipher, algorithms, modes

zero_byte = bytes([0])


def unwrap(key_iv, blob):
    key = key_iv[:32]
    iv = key_iv[32:]
    return Cipher(algorithms.AES(key), modes.CBC(iv)).decryptor()


def fixed():
    return Cipher(algorithms.AES(zero_byte * 16), modes.CBC(b"\x55" * 16)).decryptor()


def fresh():
    key = os.urandom(24)
    return Cipher(algorithms.AES(key), modes.CTR(os.urandom(16)))


def unknown(key):
    return Cipher(algorithms.AES(key), modes.CTR(os.urandom(16)))
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range rep.Assets {
		for _, s := range a.Sites {
			if strings.HasPrefix(a.Asset.Name, "AES") {
				got = append(got, strconv.Itoa(s.Line)+" "+a.Asset.Name)
			}
		}
	}
	sort.Strings(got)
	// The cipher inside Cipher(...) takes the mode named beside it.
	want := "10 AES-256-CBC, 10 AES-256-CBC, 14 AES-128-CBC, 14 AES-128-CBC, 19 AES-192-CTR, 19 AES-192-CTR, 23 AES-CTR, 23 AES-CTR"
	if strings.Join(got, ", ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, ", "), want)
	}
}

// TestCBOMPythonSelfAttribute: a hash kept on the instance
// (self.hash_alg = hash_alg) is what the constructor's callers pass, read
// through the class's constants.
func TestCBOMPythonSelfAttribute(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"requirements.txt": "cryptography==42.0.0\n",
		"algs.py": `import hashlib
import hmac


class HMACAlgorithm:
    SHA256 = hashlib.sha256
    SHA512 = hashlib.sha512

    def __init__(self, hash_alg):
        self.hash_alg = hash_alg

    def sign(self, msg, key):
        return hmac.new(key, msg, self.hash_alg).digest()


def defaults():
    return {
        "HS256": HMACAlgorithm(HMACAlgorithm.SHA256),
        "HS512": HMACAlgorithm(HMACAlgorithm.SHA512),
    }
`,
		// The curve passed beside the hash is the key's only where the
		// class checks the key against it.
		"ec.py": `from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.asymmetric.ec import ECDSA, SECP256R1, SECP384R1


class ECAlgorithm:
    SHA256 = hashes.SHA256
    SHA384 = hashes.SHA384

    def __init__(self, hash_alg, expected_curve=None):
        self.hash_alg = hash_alg
        self.expected_curve = expected_curve

    def check(self, key):
        if not isinstance(key.curve, self.expected_curve):
            raise ValueError("curve")

    def sign(self, msg, key):
        return key.sign(msg, ECDSA(self.hash_alg()))


class Loose:
    SHA256 = hashes.SHA256

    def __init__(self, hash_alg, curve=None):
        self.hash_alg = hash_alg
        self.curve = curve

    def sign(self, msg, key):
        return key.sign(msg, ECDSA(self.hash_alg()))


ES256 = ECAlgorithm(ECAlgorithm.SHA256, SECP256R1)
ES384 = ECAlgorithm(ECAlgorithm.SHA384, SECP384R1)
L256 = Loose(Loose.SHA256, SECP256R1)
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkAssetSites(t, rep, []string{
		"algs.py:6 SHA-256 (digest)",
		"algs.py:7 SHA-512 (digest)",
		"algs.py:13 forwarded",
		"algs.py:18 HMAC-SHA-256 (tag) via algs.py:13",
		"algs.py:19 HMAC-SHA-512 (tag) via algs.py:13",
		"ec.py:6 SHA-256 (digest)",
		"ec.py:7 SHA-384 (digest)",
		"ec.py:18 forwarded",
		"ec.py:22 SHA-256 (digest)",
		"ec.py:29 forwarded",
		"ec.py:32 ECDSA-P-256-SHA-256 via ec.py:18",
		"ec.py:33 ECDSA-P-384-SHA-384 via ec.py:18",
		"ec.py:34 ECDSA-SHA-256 via ec.py:29",
	})
}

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
		"app.py:34 AES-CBC",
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
