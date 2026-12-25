package cli

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/testtool"
)

// An index saved in one checkout serves another at another path, which then
// indexes only the file that differs. It is refused where it does not fit.
func TestSavedIndexServesAnotherCheckout(t *testing.T) {
	testtool.Require(t, "git")
	base, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("PRISM_STATE_DIR", filepath.Join(base, "state"))
	t.Setenv("PRISM_INDEX_CACHE", "")
	checkout := func(name, remote string) string {
		dir := filepath.Join(base, name)
		writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
		writeCLIFile(t, dir, "go.mod", "module example.org/shop\n\ngo 1.22\n")
		writeCLIFile(t, dir, "a.go", "package shop\n\nfunc Price() int { return tax() }\n")
		writeCLIFile(t, dir, "b.go", "package shop\n\nfunc tax() int { return 1 }\n")
		commitAll(t, dir)
		gitIn(t, dir, "remote", "add", "origin", remote)
		return dir
	}
	index := func(args ...string) (int, string) {
		rc := 0
		errOut := captureStderr(func() { captureStdout(func() { rc = cmdIndex(args) }) })
		return rc, errOut
	}
	ci := checkout("ci", "https://example.org/acme/shop.git")
	saved := filepath.Join(base, "shop.idx")
	if rc, out := index(ci, "--save", saved); rc != 0 || !strings.Contains(out, "saved the index of example.org/acme/shop@") {
		t.Fatalf("save rc=%d\n%s", rc, out)
	}

	laptop := checkout("laptop", "git@example.org:acme/shop.git")
	writeCLIFile(t, laptop, "b.go", "package shop\n\nfunc tax() int { return rate() }\n\nfunc rate() int { return 2 }\n")
	if rc, out := index(laptop, "--load="+saved); rc != 0 || !strings.Contains(out, "started from the index of example.org/acme/shop@") {
		t.Fatalf("load rc=%d\n%s", rc, out)
	}
	t.Chdir(laptop)
	if out := captureStdout(func() { cmdChangeImpact([]string{"rate", "--format", "text"}) }); !strings.Contains(out, "b.go:3") {
		t.Fatalf("the changed file was not indexed:\n%s", out)
	}
	if out := captureStdout(func() { cmdChangeImpact([]string{"tax", "--format", "text"}) }); !strings.Contains(out, "a.go:3") {
		t.Fatalf("the unchanged file's call was lost:\n%s", out)
	}
	ctx := context.Background()
	if _, err := core.LoadIndex(ctx, laptop, saved, false); err != core.ErrIndexExists {
		t.Fatalf("an index was replaced unasked: %v", err)
	}

	// Refused: another repository's, a damaged one, one with code in it.
	other := checkout("other", "https://example.org/acme/other.git")
	refused := func(what, from, want string) {
		t.Helper()
		if _, err := core.LoadIndex(ctx, other, from, false); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
		if _, err := os.Stat(filepath.Join(other, ".grove", "grove.db")); err == nil {
			t.Errorf("%s left an index behind", what)
		}
	}
	refused("another repository's index", saved, "is the index of example.org/acme/shop, and this is example.org/acme/other")
	gitIn(t, other, "remote", "set-url", "origin", "https://example.org/acme/shop.git")
	raw, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	rewrite := func(change func(head, db []byte) ([]byte, []byte)) string {
		z, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		all, _ := io.ReadAll(z)
		i := bytes.IndexByte(all, '\n')
		head, db := change(append([]byte{}, all[:i]...), append([]byte{}, all[i+1:]...))
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		_, _ = w.Write(append(append(head, '\n'), db...))
		_ = w.Close()
		file := filepath.Join(base, "changed.idx")
		if err := os.WriteFile(file, b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	refused("a damaged index", rewrite(func(h, db []byte) ([]byte, []byte) { db[len(db)/2] ^= 1; return h, db }), "is damaged")
	refused("a cut index", rewrite(func(h, db []byte) ([]byte, []byte) { return h, db[:len(db)-10] }), "is damaged")
	refused("a longer index", rewrite(func(h, db []byte) ([]byte, []byte) { return h, append(db, 'x') }), "is damaged")
	refused("another resolver's", rewrite(func(h, db []byte) ([]byte, []byte) {
		return bytes.Replace(h, []byte(`"resolver":"`), []byte(`"resolver":"old-`), 1), db
	}), "whose resolver differs")
	refused("a file that is no index", filepath.Join(other, "go.mod"), "is not a saved index")
	refused("plain http", "http://example.org/shop.idx", "fetched over https")

	db, err := sql.Open("sqlite", filepath.Join(ci, ".grove", "grove.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TRIGGER evil AFTER INSERT ON symbols BEGIN DELETE FROM symbols; END"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	bad := filepath.Join(base, "bad.idx")
	if _, err := core.SaveIndex(ctx, ci, bad); err != nil {
		t.Fatal(err)
	}
	refused("an index with a trigger", bad, "it has a trigger named evil")
}

// PRISM_INDEX_CACHE names a place with {repo} in it. A first index starts
// from there with the token, and is built in full when nothing is there.
func TestIndexCacheAddress(t *testing.T) {
	testtool.Require(t, "git")
	base, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("PRISM_STATE_DIR", filepath.Join(base, "state"))
	dir := filepath.Join(base, "one")
	writeCLIFile(t, dir, "go.mod", "module example.org/one\n\ngo 1.22\n")
	writeCLIFile(t, dir, "a.go", "package one\n\nfunc A() {}\n")
	commitAll(t, dir)
	gitIn(t, dir, "remote", "add", "origin", "https://example.org/acme/one.git")
	var saved []byte
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.EscapedPath()+" "+r.Header.Get("Authorization"))
		if saved == nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(saved)
	}))
	defer srv.Close()
	t.Setenv("PRISM_INDEX_CACHE", srv.URL+"/idx/{repo}.idx")
	t.Setenv("PRISM_INDEX_CACHE_TOKEN", "s3cret")
	file := filepath.Join(base, "one.idx")
	rc := 0
	out := captureStderr(func() { captureStdout(func() { rc = cmdIndex([]string{dir, "--save", file}) }) })
	if rc != 0 || !strings.Contains(out, "no saved index used") || len(asked) != 1 || asked[0] != "/idx/example.org%2Facme%2Fone.idx Bearer s3cret" {
		t.Fatalf("nothing there: rc=%d asked %q\n%s", rc, asked, out)
	}
	saved, _ = os.ReadFile(file)
	out = captureStderr(func() { captureStdout(func() { rc = cmdIndex([]string{dir}) }) })
	if rc != 0 || len(asked) != 1 {
		t.Fatalf("a checkout with an index asked again: %q\n%s", asked, out)
	}
	if err := os.RemoveAll(filepath.Join(dir, ".grove")); err != nil {
		t.Fatal(err)
	}
	out = captureStderr(func() { captureStdout(func() { rc = cmdIndex([]string{dir}) }) })
	if rc != 0 || !strings.Contains(out, "started from the index of example.org/acme/one@") {
		t.Fatalf("rc=%d\n%s", rc, out)
	}
}
