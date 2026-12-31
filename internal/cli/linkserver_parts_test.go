package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/testtool"
)

// storedCommit reads a bundle from a store's directory, without the two
// times that differ between any two uploads.
func storedCommit(t *testing.T, store, sha string) string {
	t.Helper()
	found, _ := filepath.Glob(filepath.Join(store, "*", sha+"=*.json"))
	if len(found) != 1 {
		t.Fatalf("commit %s in %s: %v", sha, store, found)
	}
	data, err := os.ReadFile(found[0])
	if err != nil {
		t.Fatal(err)
	}
	var b linkserver.Bundle
	if err := json.Unmarshal(data, &b); err != nil {
		t.Fatal(err)
	}
	b.Created = ""
	if b.Index != nil {
		b.Index.Built = ""
	}
	out, _ := json.Marshal(b)
	return string(out)
}

func headOf(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// `workspace push --missing-only` sends the records of the files that
// differ from what the server holds, and the server then stores what a
// whole push stores: after a change, after a change that alters another
// file's records, and for a commit with the same files. An older commit that
// arrives late leaves the branch.
func TestPushMissingOnly(t *testing.T) {
	testtool.Require(t, "git")
	base, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("PRISM_STATE_DIR", filepath.Join(base, "state"))
	t.Setenv("PRISM_LINK_TOKEN", "s3cret")
	servers := map[string]string{}
	for _, name := range []string{"whole", "parts"} {
		store, err := linkserver.Open(filepath.Join(base, name))
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(store.Handler("s3cret"))
		defer srv.Close()
		servers[name] = srv.URL
	}
	dir := filepath.Join(base, "shop")
	writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
	writeCLIFile(t, dir, "package.json", `{ "name": "shop" }`)
	writeCLIFile(t, dir, "app.js", "const app = require('express')();\napp.use('/v1', require('./orders'));\napp.use('/v1', require('./users'));\n")
	writeCLIFile(t, dir, "orders.js", "const router = require('express').Router();\nrouter.get('/orders', function list(req, res) { res.end(); });\nmodule.exports = router;\n")
	writeCLIFile(t, dir, "users.js", "const router = require('express').Router();\nrouter.get('/users', function list(req, res) { res.end(); });\nmodule.exports = router;\n")
	commitAll(t, dir)
	origin := filepath.Join(base, "origin.git")
	gitIn(t, base, "init", "-q", "--bare", origin)
	gitIn(t, dir, "remote", "add", "origin", "https://example.org/shop.git")
	gitIn(t, dir, "config", "url."+origin+".insteadOf", "https://example.org/shop.git")
	t.Chdir(dir)

	// push sends the commit whole to one server and with --missing-only to
	// the other, and returns what the second push said.
	push := func(args ...string) string {
		t.Helper()
		rc, out := 1, ""
		said := captureStderr(func() {
			captureStdout(func() {
				cmdIndex([]string{dir})
				rc = workspaceExport(true, append([]string{"--server", servers["whole"]}, args...))
			})
		})
		if rc != 0 {
			t.Fatalf("whole push: %s", said)
		}
		said = captureStderr(func() {
			out = captureStdout(func() {
				rc = workspaceExport(true, append([]string{"--missing-only", "--server", servers["parts"]}, args...))
			})
		})
		if rc != 0 {
			t.Fatalf("push --missing-only: %s%s", out, said)
		}
		sha := headOf(t, dir)
		if got, want := storedCommit(t, filepath.Join(base, "parts"), sha), storedCommit(t, filepath.Join(base, "whole"), sha); got != want {
			t.Fatalf("stored from parts\n%s\nstored whole\n%s", got, want)
		}
		return out + said
	}
	refsOf := func() (string, string) {
		found, _ := filepath.Glob(filepath.Join(base, "parts", "*", "refs.json"))
		data, _ := os.ReadFile(found[0])
		var refs struct {
			Refs   map[string]string `json:"refs"`
			Latest string            `json:"latest"`
		}
		if err := json.Unmarshal(data, &refs); err != nil {
			t.Fatal(err)
		}
		return refs.Refs["main"], refs.Latest
	}
	commit := func(msg string, args ...string) string {
		gitIn(t, dir, "add", "-A")
		gitIn(t, dir, append([]string{"commit", "-q", "-m", msg}, args...)...)
		return headOf(t, dir)
	}

	first := push()
	if !strings.Contains(first, "sent ") || strings.Contains(first, "sent 0 of") {
		t.Fatalf("first push: %s", first)
	}
	c1 := headOf(t, dir)

	// One file changes: one file's records are sent.
	writeCLIFile(t, dir, "users.js", "const router = require('express').Router();\nrouter.get('/users', function list(req, res) { res.end(); });\nrouter.post('/users', function add(req, res) { res.end(); });\nmodule.exports = router;\n")
	commit("users can be added")
	if out := push(); !strings.Contains(out, "sent 1 of ") {
		t.Fatalf("after one file changed: %s", out)
	}

	// A commit with the same files: nothing is read.
	c3 := commit("nothing", "--allow-empty")
	if out := push(); !strings.Contains(out, "nothing was read or sent") {
		t.Fatalf("a commit with the same files: %s", out)
	}

	// The older commit's pipeline finishes late: the branch stays, and the
	// push is no failure. It is one when origin does not answer.
	gitIn(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main")
	gitIn(t, dir, "checkout", "-q", "--detach", c1)
	for _, c := range []struct {
		rc   int
		want string
	}{{0, "skipped branch upload"}, {1, "cannot confirm refs/heads/main at origin"}} {
		rc := -1
		said := captureStderr(func() {
			captureStdout(func() {
				rc = workspaceExport(true, []string{"--missing-only", "--server", servers["parts"], "--ref", "main"})
			})
		})
		if main, latest := refsOf(); rc != c.rc || !strings.Contains(said, c.want) || main != c3 || latest != c3 {
			t.Fatalf("an older commit: rc=%d %s, main %s latest %s; want both at %s", rc, said, main, latest, c3)
		}
		if err := os.Rename(origin, origin+".away"); err != nil && c.rc == 0 {
			t.Fatal(err)
		}
	}
}

// A server from before uploads in parts gets the whole bundle, and the
// push says why.
func TestPushMissingOnlyToAnOlderServer(t *testing.T) {
	testtool.Require(t, "git")
	base, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("PRISM_STATE_DIR", filepath.Join(base, "state"))
	t.Setenv("PRISM_LINK_TOKEN", "s3cret")
	store, err := linkserver.Open(filepath.Join(base, "store"))
	if err != nil {
		t.Fatal(err)
	}
	now := store.Handler("s3cret")
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/link/parts") {
			http.NotFound(w, r)
			return
		}
		now.ServeHTTP(w, r)
	}))
	defer old.Close()
	dir := filepath.Join(base, "shop")
	writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
	writeCLIFile(t, dir, "package.json", `{ "name": "shop" }`)
	writeCLIFile(t, dir, "app.js", "const app = require('express')();\napp.get('/v1/orders', function list(req, res) { res.end(); });\n")
	commitAll(t, dir)
	t.Chdir(dir)
	rc, out := 1, ""
	said := captureStderr(func() {
		out = captureStdout(func() {
			cmdIndex([]string{dir})
			rc = workspaceExport(true, []string{"--missing-only", "--server", old.URL, "--repo", "example.org/shop"})
		})
	})
	if rc != 0 || !strings.Contains(said, "from before uploads in parts") || !strings.Contains(out, "pushed example.org/shop@") {
		t.Fatalf("rc=%d\n%s\n%s", rc, out, said)
	}
	storedCommit(t, filepath.Join(base, "store"), headOf(t, dir))
}
