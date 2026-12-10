package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

// cbomFixture writes files into a fresh repository and indexes it.
func cbomFixture(t *testing.T, files map[string]string, setup func(dir string)) string {
	t.Helper()
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	for name, body := range files {
		planWrite(t, dir, name, body)
	}
	if setup != nil {
		setup(dir)
	}
	gc := grove.NewClient().WithTokenFromDir(dir)
	if err := gc.EnsureRunning(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := gc.Index(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	gc.Shutdown()
	return dir
}

// cbomDecisions is a report's sites as "file:line key -> decision asset".
func cbomDecisions(rep CBOMReport) []string {
	var out []string
	for _, s := range rep.Sites {
		d := s.Decision
		if s.Asset != "" {
			d += " " + strings.TrimPrefix(s.Asset, "crypto/")
		}
		out = append(out, s.File+":"+strconv.Itoa(s.Line)+" "+cryptoSymbol(s.Key)+" -> "+d)
	}
	return out
}

// checkCBOMGolden compares the CycloneDX document with
// testdata/cbom/<name>.cdx.json, byte for byte (-update-cbom rewrites it).
func checkCBOMGolden(t *testing.T, name string, bom CDXBOM) {
	t.Helper()
	got, err := json.MarshalIndent(bom, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", "cbom", name+".cdx.json")
	if *updateCBOMGolden {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("%s differs (rerun with -update-cbom and review):\n%s", path, firstDiff(string(want), string(got)))
	}
}

func checkDecisions(t *testing.T, rep CBOMReport, want []string) {
	t.Helper()
	got := cbomDecisions(rep)
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("sites:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(rep.Unclassified) > 0 {
		t.Errorf("unclassified: %v", rep.Unclassified)
	}
}

func TestCBOMGo(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"go.mod": "module example.com/cb\n\ngo 1.26\n",
		"cb.go": `package cb

import (
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
)

var defaultHash = crypto.SHA256

const bits = 3072

func Seal(key, nonce, msg []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nonce, msg, nil), nil
}

func Key() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, bits) }

func Sign(k *rsa.PrivateKey, msg []byte) ([]byte, error) {
	sum := sha256.Sum256(msg)
	return rsa.SignPSS(rand.Reader, k, defaultHash, sum[:], nil)
}

func Same(a, b []byte) bool { return hmac.Equal(a, b) }

func Config() *tls.Config { return &tls.Config{MinVersion: tls.VersionTLS13} }

func Parse(der []byte) (*x509.Certificate, error) { return x509.ParseCertificate(der) }
`,
		"cb_test.go": "package cb\n\nimport (\n\t\"crypto/md5\"\n\t\"testing\"\n)\n\nfunc TestSum(t *testing.T) { _ = md5.Sum(nil) }\n",
	}, nil)
	ctx := context.Background()
	rep, err := CBOM(ctx, dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkDecisions(t, rep, []string{
		"cb.go:15 crypto.SHA256 -> asset algorithm/SHA-256",
		"cb.go:20 crypto/aes.NewCipher -> asset algorithm/AES",
		"cb.go:24 crypto/cipher.NewGCM -> asset algorithm/AES-GCM",
		"cb.go:28 crypto/cipher.AEAD.Seal -> operation",
		"cb.go:31 crypto/rsa.GenerateKey -> asset algorithm/RSA-3072",
		"cb.go:31 crypto/rand.Reader -> asset algorithm/system CSPRNG",
		"cb.go:34 crypto/sha256.Sum256 -> asset algorithm/SHA-256",
		"cb.go:35 crypto/rsa.SignPSS -> asset algorithm/RSA-PSS",
		"cb.go:35 crypto/rand.Reader -> asset algorithm/system CSPRNG",
		"cb.go:38 crypto/hmac.Equal -> not-asset",
		"cb.go:40 crypto/tls.VersionTLS13 -> asset protocol/TLS 1.3",
		"cb.go:42 crypto/x509.ParseCertificate -> asset certificate/X.509 certificate",
		"cb_test.go:8 crypto/md5.Sum -> asset algorithm/MD5",
	})
	if !rep.Complete {
		t.Errorf("a Go repository's CBOM is complete for its own code: %s", rep.Incomplete)
	}
	checkCBOMGolden(t, "go-fixture", CycloneDXCBOM(rep, "cb", "test"))

	noTests, err := CBOM(ctx, dir, CBOMOptions{NoTests: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range noTests.Sites {
		if s.Test {
			t.Errorf("--no-tests kept %s:%d", s.File, s.Line)
		}
	}
	if len(noTests.Sites) != len(rep.Sites)-1 {
		t.Errorf("--no-tests: %d sites, want %d", len(noTests.Sites), len(rep.Sites)-1)
	}
}

func TestCBOMJava(t *testing.T) {
	javac := fixtureJavac(t)
	t.Setenv("JAVA_HOME", filepath.Dir(filepath.Dir(javac)))
	dir := cbomFixture(t, map[string]string{
		"src/main/java/cb/Crypto.java": `package cb;

import java.security.*;
import javax.crypto.*;
import javax.crypto.spec.*;

public class Crypto {
    static final String HASH = "SHA-" + 256;

    byte[] digest(byte[] b) throws Exception {
        return MessageDigest.getInstance(HASH).digest(b);
    }

    byte[] seal(byte[] k, byte[] iv, byte[] m) throws Exception {
        Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
        c.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(k, "AES"), new GCMParameterSpec(128, iv));
        return c.doFinal(m);
    }

    byte[] mac(String alg, byte[] k, byte[] m) throws Exception {
        Mac mac = Mac.getInstance(alg);
        mac.init(new SecretKeySpec(k, alg));
        return mac.doFinal(m);
    }

    KeyPair pair() throws Exception {
        KeyPairGenerator g = KeyPairGenerator.getInstance("EC");
        g.initialize(256);
        return g.generateKeyPair();
    }

    boolean ok(byte[] s, PublicKey p, byte[] m) throws Exception {
        Signature v = Signature.getInstance("SHA256withECDSA");
        v.initVerify(p);
        v.update(m);
        return v.verify(s);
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
	checkDecisions(t, rep, []string{
		"src/main/java/cb/Crypto.java:11 java.security.MessageDigest.getInstance -> asset algorithm/SHA-256",
		"src/main/java/cb/Crypto.java:11 java.security.MessageDigest.digest -> operation",
		"src/main/java/cb/Crypto.java:15 javax.crypto.Cipher.getInstance -> asset algorithm/AES-GCM",
		"src/main/java/cb/Crypto.java:16 javax.crypto.Cipher.init -> operation",
		"src/main/java/cb/Crypto.java:16 javax.crypto.Cipher.ENCRYPT_MODE -> operation",
		"src/main/java/cb/Crypto.java:16 javax.crypto.spec.SecretKeySpec.SecretKeySpec -> asset algorithm/AES",
		"src/main/java/cb/Crypto.java:16 javax.crypto.spec.GCMParameterSpec.GCMParameterSpec -> asset algorithm/GCM",
		"src/main/java/cb/Crypto.java:17 javax.crypto.Cipher.doFinal -> operation",
		"src/main/java/cb/Crypto.java:21 javax.crypto.Mac.getInstance -> asset algorithm/unspecified MAC",
		"src/main/java/cb/Crypto.java:22 javax.crypto.Mac.init -> operation",
		"src/main/java/cb/Crypto.java:22 javax.crypto.spec.SecretKeySpec.SecretKeySpec -> asset algorithm/unspecified algorithm",
		"src/main/java/cb/Crypto.java:23 javax.crypto.Mac.doFinal -> operation",
		"src/main/java/cb/Crypto.java:27 java.security.KeyPairGenerator.getInstance -> asset algorithm/EC-P-256",
		"src/main/java/cb/Crypto.java:28 java.security.KeyPairGenerator.initialize -> operation",
		"src/main/java/cb/Crypto.java:29 java.security.KeyPairGenerator.generateKeyPair -> operation",
		"src/main/java/cb/Crypto.java:33 java.security.Signature.getInstance -> asset algorithm/ECDSA-SHA-256",
		"src/main/java/cb/Crypto.java:34 java.security.Signature.initVerify -> operation",
		"src/main/java/cb/Crypto.java:35 java.security.Signature.update -> operation",
		"src/main/java/cb/Crypto.java:36 java.security.Signature.verify -> operation",
	})
	checkCBOMGolden(t, "java-fixture", CycloneDXCBOM(rep, "cb", "test"))
}

func cbomJavaComplete(rep CBOMReport) bool {
	for _, c := range rep.Coverage {
		if c.Language == "java" {
			return c.State == "complete" || c.State == "partial"
		}
	}
	return false
}

// Needs a typescript package: GROVE_TEST_TYPESCRIPT (as grove's tests).
// Node's crypto module is a stub declaration; WebCrypto is TypeScript's
// own lib.dom.
func TestCBOMTypeScript(t *testing.T) {
	tsDir := os.Getenv("GROVE_TEST_TYPESCRIPT")
	if tsDir == "" {
		t.Skip("GROVE_TEST_TYPESCRIPT not set")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
	dir := cbomFixture(t, map[string]string{
		"package.json":                          `{"name":"cbts","version":"1.0.0","devDependencies":{"typescript":"5","@types/node":"20.0.0"}}`,
		"tsconfig.json":                         `{"compilerOptions":{"strict":true,"target":"es2022","module":"commonjs","moduleResolution":"node","lib":["es2022","dom"],"types":["node"]},"include":["src"]}`,
		"node_modules/@types/node/package.json": `{"name":"@types/node","version":"20.0.0","types":"index.d.ts"}`,
		"node_modules/@types/node/index.d.ts": `declare module "crypto" {
    interface Hash {
        update(data: string): Hash;
        digest(encoding: "hex"): string;
    }
    function createHash(algorithm: string): Hash;
    function randomBytes(size: number): Uint8Array;
}
declare module "node:crypto" {
    export * from "crypto";
}
`,
		"src/a.ts": `import { createHash, randomBytes } from "node:crypto";

const ALG = "sha256";

export function digest(s: string): string {
  return createHash(ALG).update(s).digest("hex");
}

export function nonce(): Uint8Array {
  return randomBytes(12);
}

export async function seal(key: CryptoKey, iv: Uint8Array, data: Uint8Array): Promise<ArrayBuffer> {
  return crypto.subtle.encrypt({ name: "AES-GCM", iv }, key, data);
}

export async function sha(data: Uint8Array): Promise<ArrayBuffer> {
  return crypto.subtle.digest("SHA-384", data);
}
`,
	}, func(dir string) {
		if err := os.Symlink(tsDir, filepath.Join(dir, "node_modules", "typescript")); err != nil {
			t.Skip("symlinks unavailable")
		}
	})
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkDecisions(t, rep, []string{
		"src/a.ts:6 node:crypto.createHash -> asset algorithm/SHA-256",
		"src/a.ts:6 node:crypto.Hash.update -> operation",
		"src/a.ts:6 node:crypto.Hash.digest -> operation",
		"src/a.ts:10 node:crypto.randomBytes -> asset algorithm/system CSPRNG",
		"src/a.ts:14 node:crypto.crypto -> operation",
		"src/a.ts:14 node:crypto.Crypto.subtle -> operation",
		"src/a.ts:14 node:crypto.SubtleCrypto.encrypt -> asset algorithm/AES-GCM",
		"src/a.ts:18 node:crypto.crypto -> operation",
		"src/a.ts:18 node:crypto.Crypto.subtle -> operation",
		"src/a.ts:18 node:crypto.SubtleCrypto.digest -> asset algorithm/SHA-384",
	})
	checkCBOMGolden(t, "ts-fixture", CycloneDXCBOM(rep, "cbts", "test"))
}

// TestCBOMCorpora checks indexed repositories against the compiler
// oracles' sites (grove-eval crypto --out <name>-crypto.json), when
// PRISM_CBOM_CORPORA names the directory holding <name>/ and
// <name>-crypto.json. No miss is allowed: every oracle site is in the
// report and classified; every reported site is the oracle's (or a type
// reference the oracle lists); every asset site is an occurrence in the
// CycloneDX document; and every constant at the argument a rule reads is
// one its parser recognizes.
func TestCBOMCorpora(t *testing.T) {
	root := os.Getenv("PRISM_CBOM_CORPORA")
	if root == "" {
		t.Skip("PRISM_CBOM_CORPORA not set")
	}
	oracles, _ := filepath.Glob(filepath.Join(root, "*-crypto.json"))
	if len(oracles) == 0 {
		t.Fatalf("no <name>-crypto.json under %s", root)
	}
	for _, o := range oracles {
		name := strings.TrimSuffix(filepath.Base(o), "-crypto.json")
		t.Run(name, func(t *testing.T) {
			var truth struct {
				Sites []struct {
					Key, File string
					Line      int
				} `json:"sites"`
				TypeKeys []string `json:"typeKeys"`
			}
			data, err := os.ReadFile(o)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &truth); err != nil {
				t.Fatal(err)
			}
			rep, err := CBOM(context.Background(), filepath.Join(root, name), CBOMOptions{})
			if err != nil {
				t.Fatal(err)
			}
			id := func(key, file string, line int) string { return key + " " + file + ":" + strconv.Itoa(line) }
			got := map[string][]CBOMSite{}
			var atCallers []CBOMSite
			for _, s := range rep.Sites {
				if s.Via != "" {
					// An asset named at a caller: the oracle's site is
					// the call the value reaches.
					atCallers = append(atCallers, s)
					continue
				}
				got[id(s.Key, s.File, s.Line)] = append(got[id(s.Key, s.File, s.Line)], s)
			}
			want := map[string]bool{}
			for _, s := range truth.Sites {
				k := id(s.Key, s.File, s.Line)
				want[k] = true
				if len(got[k]) == 0 {
					t.Errorf("missing: %s", k)
				}
			}
			for _, s := range atCallers {
				if !want[s.Key+" "+s.Via] {
					t.Errorf("an asset at %s:%d is said to reach %s, which is no site of %s", s.File, s.Line, s.Via, s.Key)
				}
			}
			types := map[string]bool{}
			for _, k := range truth.TypeKeys {
				types[k] = true
			}
			bom := CycloneDXCBOM(rep, name, "test")
			occ := map[string]bool{}
			for _, c := range bom.Components {
				if c.Evidence == nil {
					t.Errorf("component %s has no occurrences", c.BOMRef)
					continue
				}
				for _, oc := range c.Evidence.Occurrences {
					occ[oc.Symbol+" "+oc.Location+":"+strconv.Itoa(oc.Line)] = true
				}
			}
			for k, ss := range got {
				// The oracle is the compiler's list of API references:
				// what a key or certificate file names is outside it.
				if !want[k] && !types[ss[0].Key] && !strings.HasPrefix(ss[0].Key, "file:") {
					t.Errorf("extra: %s", k)
				}
				for _, s := range ss {
					switch s.Decision {
					case "unclassified":
						t.Errorf("unclassified: %s", k)
					case "asset":
						if !occ[cryptoSymbol(s.Key)+" "+s.File+":"+strconv.Itoa(s.Line)] {
							t.Errorf("asset site not an occurrence: %s", k)
						}
						r, _ := classifyCrypto(s.Key)
						if r.Kind == cryptoByArg && r.Arg < len(s.Args) && s.Args[r.Arg] != "" {
							if _, ok := r.Parse(s.Args[r.Arg]); !ok {
								t.Errorf("constant not recognized: %s argument %d %q", k, r.Arg, s.Args[r.Arg])
							}
						}
					}
				}
			}
			if !rep.Complete {
				t.Errorf("incomplete: %s", rep.Incomplete)
			}
			t.Logf("%d oracle sites, %d reported, %d named at callers, %d assets", len(want), len(got), len(atCallers), len(rep.Assets))
		})
	}
}

// A CBOM from an index another resolver version wrote could miss sites
// this build records; it is refused, naming the fix.
func TestCBOMStaleIndex(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"go.mod":  "module example.com/stale\n\ngo 1.22\n",
		"main.go": "package main\n\nimport \"crypto/sha256\"\n\nfunc main() { _ = sha256.Sum256(nil) }\n",
	}, nil)
	if _, err := CBOM(context.Background(), dir, CBOMOptions{}); err != nil {
		t.Fatalf("current index: %v", err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, ".grove", "grove.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE meta SET value = 'an-older-resolver' WHERE key = 'resolver-version'`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	_, err = CBOM(context.Background(), dir, CBOMOptions{})
	var stale *StaleIndexError
	if !errors.As(err, &stale) || stale.Have != "an-older-resolver" || stale.Want != grove.ResolverVersion {
		t.Fatalf("stale index: err %v", err)
	}
	if !strings.Contains(err.Error(), "prism index") {
		t.Errorf("message names no fix: %v", err)
	}
}

// A Go file using a cryptography package this toolchain lacks, or left
// out by its build constraint, makes Go coverage partial and is named.
func TestCBOMGoLeftOut(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("future.go", "//go:build go1.99\n\npackage p\n\nimport \"crypto/notyet\"\n\nvar _ = notyet.New\n")
	write("windows.go", "//go:build windows\n\npackage p\n\nimport \"crypto/sha256\"\n\nfunc f() { sha256.New() }\n")
	write("plain.go", "package p\n\nimport \"crypto/sha256\"\n\nfunc g() { sha256.New() }\n")
	write("built.go", "//go:build !windows\n\npackage p\n\nimport \"crypto/sha512\"\n\nfunc h() { sha512.New() }\n")
	refs := []grove.ExternalRef{{Key: "go:crypto/sha256#New", File: "plain.go"}, {Key: "go:crypto/sha512#New", File: "built.go"}}
	cov := []DepsCoverage{{Language: "go", Files: 4, State: "complete"}}
	read := cbomGoLeftOut(cov, dir, refs, false)
	var keys []string
	for _, r := range read {
		keys = append(keys, r.File+" "+r.Key)
	}
	if got := strings.Join(keys, ", "); got != "future.go go:crypto/notyet#New, windows.go go:crypto/sha256#New" {
		t.Errorf("read from syntax: %s", got)
	}
	want := "2 file(s) using cryptography the compiler pass could not read, read through imported package names instead: future.go (crypto/notyet not in this Go toolchain), windows.go (build constraint windows)"
	if cov[0].State != "partial" || cov[0].Detail != want {
		t.Errorf("got %s: %s\nwant partial: %s", cov[0].State, cov[0].Detail, want)
	}
	if ok, why := cbomComplete(cov); ok || !strings.Contains(why, "future.go") {
		t.Errorf("complete %v %q", ok, why)
	}
}

func TestCBOMCoverageLeavesFixturesOut(t *testing.T) {
	imports := map[string][]string{
		"main.go":                       {"crypto/sha256"},
		"internal/x/testdata/a/Keys.cs": {"System"},
		"pkg/fixtures/k.rs":             {"ring"},
		"web/__fixtures__/x.js":         {"crypto"},
		"testdata.go":                   {"fmt"},
	}
	got := withoutFixtures(imports)
	if len(got) != 2 || got["main.go"] == nil || got["testdata.go"] == nil {
		t.Errorf("without fixtures: %v", got)
	}
	cov := depsCoverage(got, map[string]bool{"go": true}, "", false)
	if ok, why := cbomComplete(cov); !ok {
		t.Errorf("a Go repository with C#, Rust and JS fixtures is incomplete: %s", why)
	}
}
