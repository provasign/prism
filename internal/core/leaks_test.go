package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The bill of materials names the algorithm of a call and none of its other
// constants: those are the keys.
func TestCBOMShowsNoKeys(t *testing.T) {
	got := cbomShownArgs(3, 2, "HS256")
	if len(got) != 3 || got[0] != "" || got[1] != "" || got[2] != "HS256" {
		t.Fatalf("shown %q", got)
	}
	if cbomShownArgs(3, 1, "") != nil {
		t.Fatal("an argument nothing recognized is shown")
	}
	dir := cbomFixture(t, map[string]string{
		"pyproject.toml": "[project]\nname = \"demo\"\n",
		"package.json":   `{"name":"demo","version":"1.0.0","dependencies":{"jsonwebtoken":"9.0.2"}}`,
		"a.js": "const c = require('crypto');\nconst jwt = require('jsonwebtoken');\n" +
			"exports.a = (d) => c.createHmac('sha256', 'PLANTED1').update(d).digest('hex');\n" +
			"exports.b = (u) => jwt.sign({ u }, 'PLANTED2', { algorithm: 'HS256' });\n" +
			"exports.d = () => c.createCipheriv('PLANTED3', 'PLANTED4', 'PLANTED5');\n",
		"p.py": "import hashlib, hmac, jwt\n" +
			"def a(): return jwt.encode({}, \"PLANTED6\", algorithm=\"HS256\")\n" +
			"def b(): return hashlib.pbkdf2_hmac(\"sha256\", b\"PLANTED7\", b\"PLANTED8\", 1000)\n",
	}, nil)
	rep, err := CBOM(context.Background(), dir, CBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	full, _ := json.Marshal(rep)
	cdx, _ := json.Marshal(CycloneDXCBOM(rep, "demo", "test"))
	for name, text := range map[string]string{"report": string(full), "CycloneDX": string(cdx), "text": FormatCBOMText(rep, "demo")} {
		if i := strings.Index(text, "PLANTED"); i >= 0 {
			t.Errorf("%s: %s", name, text[max(0, i-100):min(len(text), i+20)])
		}
	}
	if !strings.Contains(string(cdx), "sha256") {
		t.Error("the algorithm itself is not shown")
	}
}

// An address with a password or a signature in it is named without them.
func TestSavedIndexAddressIsShownWithoutCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/text") {
			_, _ = w.Write([]byte("hello"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	for _, from := range []string{
		"http://bob:PLANTED@" + host + "/text?X-Sig=PLANTED",
		"http://bob:PLANTED@" + host + "/none?X-Sig=PLANTED",
		"http://bob:PLANTED@127.0.0.1:1/x?X-Sig=PLANTED",
		"http://bob:PLANTED@example.invalid/x?X-Sig=PLANTED",
		"https://bob:PLANTED%zz@example.invalid/x?X-Sig=PLANTED",
	} {
		_, err := LoadIndex(context.Background(), t.TempDir(), from, false)
		if err == nil || strings.Contains(err.Error(), "PLANTED") {
			t.Errorf("%v", err)
		}
	}
}

// The copy a package manager runs in has the project's registries, and a
// unit whose registry only another tool reads is not asked about.
func TestResolveKeepsTheRegistries(t *testing.T) {
	root := writeTree(t, map[string]string{
		"py/pyproject.toml": "[project]\nname = \"a\"\n", "py/uv.toml": "index-url = \"https://pypi.example.com/simple\"\n",
		"cs/App.csproj": "<Project/>", "cs/NuGet.config": "<configuration/>",
		"rs/Cargo.toml": "[package]\nname = \"a\"\n", "rs/.cargo/config.toml": "[registries]\n",
		"js/package.json": "{}", "js/.yarnrc.yml": "npmRegistryServer: https://npm.example.com\n",
		"js2/package.json": "{}", "js2/.yarnrc.yml": "npmRegistryServer: https://npm.example.com\n", "js2/.npmrc": "registry=https://npm.example.com\n",
		"js3/package.json": "{}", "js3/.yarnrc.yml": "nodeLinker: node-modules\n",
		"po/pyproject.toml": "[tool.poetry]\nname = \"a\"\n[[tool.poetry.source]]\nname = \"corp\"\nurl = \"https://pypi.example.com/simple\"\n",
		"pi/Pipfile":        "[[source]]\nurl = \"https://pypi.org/simple\"\nverify_ssl = true\nname = \"pypi\"\n",
	})
	shadow := t.TempDir()
	if err := copyBuildFiles(root, shadow); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"py/uv.toml", "cs/NuGet.config", "rs/.cargo/config.toml", "js2/.npmrc"} {
		if _, err := os.Stat(filepath.Join(shadow, filepath.FromSlash(f))); err != nil {
			t.Errorf("%s is not in the copy", f)
		}
	}
	for dir, want := range map[string]struct {
		eco   string
		asked bool
	}{"js": {"npm", false}, "js2": {"npm", true}, "js3": {"npm", true}, "po": {"pypi", false}, "pi": {"pypi", true}, "py": {"pypi", true}} {
		if why := foreignRegistry(shadow, filepath.Join(shadow, dir), want.eco); (why == "") != want.asked {
			t.Errorf("%s: %q", dir, why)
		}
	}
}
