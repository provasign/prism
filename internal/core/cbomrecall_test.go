package core

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Node crypto and WebCrypto reached through values the checker does not
// type (a helper module's getter, an awaited WebCrypto) are read by name:
// a receiver named like the crypto module, or a name imported from it,
// with the call's constant arguments. Another module's createVerify, a
// commented-out call, a call named in a string and a local name that
// shadows the import are not; a call inside a template's ${...} is.
func TestCBOMJSNameRefs(t *testing.T) {
	dir := t.TempDir()
	src := `var helpers = require("./helpers");
const { createHash: ch } = require("crypto");
function sign(key, data) {
  var s = helpers.nodeCrypto.createSign("RSA-SHA256");
  return helpers.subtleCrypto.importKey("jwk", key, { name: "RSA-PSS", hash: "SHA-256" }, true, ["sign"]);
}
exports.d = (x) => ch("sha512").update(x).digest();
// helpers.nodeCrypto.createHash("md5") is not called
jose.JWS.createVerify(ks);
async function dig(data) {
  const WebCrypto = await getWebCrypto();
  return WebCrypto.subtle.digest("SHA-256", data);
}
x.padding = helpers.nodeCrypto.constants.RSA_PKCS1_PSS_PADDING;
throw new Error("crypto.getRandomValues() not supported");
function wasm() {
  const ch = require("./hash");
  return ch("md4");
}
const sri = (b) => ` + "`sha384-${helpers.nodeCrypto.createHash(\"sha384\").update(b)}`;\n"
	p := filepath.Join(dir, "lib.js")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range cbomJSFileRefs(p, "lib.js") {
		got = append(got, strconv.Itoa(r.Line)+" "+strings.TrimPrefix(r.Key, "npm:node:crypto#")+" "+r.From+" "+strings.Join(r.Args, "|"))
	}
	sort.Strings(got)
	want := []string{
		"12 SubtleCrypto.digest dig SHA-256|",
		"14 RSA_PKCS1_PSS_PADDING <top-level> ",
		"4 createSign sign RSA-SHA256",
		"5 SubtleCrypto.importKey sign jwk||RSA-PSS||",
		"7 createHash d sha512",
		"20 createHash sri sha384",
	}
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("refs:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A Deno project (deno.json, no package.json or tsconfig.json) is not
// loaded by the compiler pass: its WebCrypto calls are read by name, and
// the language is partial, saying so.
func TestCBOMDenoByName(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"deno.json": `{"name":"@x/y","exports":"./mod.ts"}`,
		"mod.ts": `export async function h(d: Uint8Array): Promise<ArrayBuffer> {
  return await globalThis.crypto.subtle.digest("SHA-384", d);
}
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range rep.Assets {
		for _, s := range a.Sites {
			if s.File == "mod.ts" && s.Line == 2 && a.Asset.Name == "SHA-384" {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("SHA-384 at mod.ts:2 not listed: %+v", rep.Assets)
	}
	for _, c := range rep.Coverage {
		if c.Language == "typescript" && (c.State != "partial" || !strings.Contains(c.Detail, "read by name") ||
			!strings.Contains(c.Detail, "npm install -g typescript@5")) {
			t.Errorf("typescript coverage %+v", c)
		}
	}
}

// A method on a Python cryptographic object a name holds is where the
// object is used: in its function, and through a helper that returns it.
// Each is an occurrence of the asset the constructor made. A parameter
// of the same name in another function is not the object.
func TestCBOMPythonValueCalls(t *testing.T) {
	dir := cbomFixture(t, map[string]string{
		"requirements.txt": "cryptography==42.0.0\n",
		"app.py": `import hashlib
from cryptography.hazmat.primitives import hmac, hashes
from cryptography.hazmat.primitives.ciphers import Cipher, algorithms, modes


class Signer:
    def _setup(self, key, data):
        h = hmac.HMAC(key, hashes.SHA256())
        h.update(data)
        return h

    def sign(self, key, data):
        h = self._setup(key, data)
        return h.finalize()


def enc(key, iv, data):
    cipher = Cipher(algorithms.AES(key), modes.GCM(iv))
    encryptor = cipher.encryptor()
    return encryptor.update(data)


def dig(data):
    d = hashlib.sha256()
    d.update(data)
    return d.hexdigest()


def other(h):
    return h.finalize()


def hexed(data):
    s = hashlib.sha256(data).hexdigest()
    return s.upper()
`,
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	uses := map[string]string{}
	for _, a := range rep.Assets {
		for _, s := range a.Sites {
			if s.Decision == "operation" {
				uses[s.File+":"+strconv.Itoa(s.Line)] = a.Asset.Name
			}
		}
	}
	for at, name := range map[string]string{"app.py:9": "HMAC-SHA-256", "app.py:14": "HMAC-SHA-256",
		"app.py:19": "AES-GCM", "app.py:25": "SHA-256", "app.py:26": "SHA-256"} {
		if uses[at] != name {
			t.Errorf("use at %s: %q, want %q (all: %v)", at, uses[at], name, uses)
		}
	}
	for _, at := range []string{"app.py:30", "app.py:35"} {
		if _, ok := uses[at]; ok {
			t.Errorf("%s: a parameter named h, or a digest's hex string, is not the object: %v", at, uses)
		}
	}
}

// A method on a Node crypto object the name pass found made is an
// operation linked to where it was made: in the same function, and in a
// then-callback of a promise of it. A same-named value in another function
// is not the object.
func TestCBOMJSValueCalls(t *testing.T) {
	dir := t.TempDir()
	src := `var helpers = require("./helpers");
function dig(x) {
  var h = helpers.nodeCrypto.createHash("sha256");
  h.update(x);
  return h.digest();
}
function sig(key, data) {
  var promise = Promise.resolve(helpers.nodeCrypto.createSign("RSA-SHA256"));
  promise = promise.then(function (sign) {
    sign.update(data);
    return sign.sign(key);
  });
  return promise;
}
function other(h) {
  return h.digest();
}
function bytes(x) {
  const d = helpers.nodeCrypto.createHash("sha256").update(x).digest();
  return d.toString("hex");
}
`
	p := filepath.Join(dir, "lib.js")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range cbomJSFileRefs(p, "lib.js") {
		if r.RecvLine > 0 {
			got = append(got, strconv.Itoa(r.Line)+" "+strings.TrimPrefix(r.Key, "npm:node:crypto#")+" <- "+strconv.Itoa(r.RecvLine))
		}
	}
	sort.Strings(got)
	want := []string{"10 Sign.update <- 8", "11 Sign.sign <- 8", "4 Hash.update <- 3", "5 Hash.digest <- 3"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("value calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
