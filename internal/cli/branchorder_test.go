package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/testtool"
)

func branchCommit(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestBranchOrderHistoryAndOrigin(t *testing.T) {
	testtool.Require(t, "git")
	base := t.TempDir()
	t.Setenv("PRISM_STATE_DIR", filepath.Join(base, "state"))
	t.Setenv("PRISM_UNTRUSTED", "0")
	dir := filepath.Join(base, "ci")
	writeCLIFile(t, dir, "file.txt", "one")
	commitAll(t, dir)
	first := branchCommit(t, dir)
	gitIn(t, dir, "commit", "--allow-empty", "-qm", "second")
	second := branchCommit(t, dir)
	check := func(dir, target, held string, want bool, wantErr bool) {
		t.Helper()
		ok, err := advanceBranch(dir, "main", target, held)
		if ok != want || (err != nil) != wantErr {
			t.Fatalf("advance %s to %s: %v %v", held, target, ok, err)
		}
	}
	check(dir, second, first, true, false)
	check(dir, first, second, false, false)
	check(dir, first, "--help", false, true)
	check(dir, second, strings.Repeat("f", 40), false, true)
	// A divergent force push cannot be inferred locally.
	gitIn(t, dir, "checkout", "-q", "--detach", first)
	gitIn(t, dir, "commit", "--allow-empty", "-qm", "rewrite")
	rewrite := branchCommit(t, dir)
	check(dir, rewrite, second, false, true)
	gitIn(t, dir, "remote", "add", "origin", dir)
	check(dir, first, second, false, false)
	check(dir, rewrite, second, false, false)
	gitIn(t, dir, "update-ref", "refs/heads/main", rewrite)
	check(dir, rewrite, second, true, false)
	gitIn(t, dir, "update-ref", "refs/remotes/origin/main", rewrite)
	check(dir, second, first, false, false) // origin confirms a different fork
	gitIn(t, dir, "update-ref", "refs/heads/main", first)
	check(dir, first, second, true, false) // deliberate reset to an ancestor
	gitIn(t, dir, "update-ref", "-d", "refs/heads/main")
	check(dir, first, second, false, true)
	gitIn(t, dir, "update-ref", "refs/heads/main", second)
	shallow := filepath.Join(base, "shallow")
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(dir)}
	gitIn(t, base, "clone", "-q", "--branch", "main", "--depth", "1", u.String(), shallow)
	check(shallow, second, first, true, false)
	gitIn(t, shallow, "remote", "set-url", "origin", filepath.Join(base, "unknown"))
	check(shallow, second, first, false, true)
}

func TestBranchOrderOvertakenCI(t *testing.T) {
	testtool.Require(t, "git")
	base := t.TempDir()
	t.Setenv("PRISM_STATE_DIR", filepath.Join(base, "state"))
	t.Setenv("PRISM_UNTRUSTED", "0")
	origin := filepath.Join(base, "origin")
	writeCLIFile(t, origin, "app.js", "export function f() {}\n")
	writeCLIFile(t, origin, ".gitignore", ".grove/\n.prism/\n")
	commitAll(t, origin)
	c0 := branchCommit(t, origin)
	gitIn(t, origin, "commit", "--allow-empty", "-qm", "c1")
	c1 := branchCommit(t, origin)
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(origin)}
	for _, depth := range []string{"1", "50"} {
		gitIn(t, base, "clone", "-q", "--branch", "main", "--depth", depth, u.String(), filepath.Join(base, depth))
	}
	gitIn(t, origin, "commit", "--allow-empty", "-qm", "c2")
	c2 := branchCommit(t, origin)
	s, err := linkserver.Open(filepath.Join(base, "store"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(linkserver.Bundle{Repo: "app", Ref: "main", SHA: c0}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s.Handler(""))
	defer server.Close()
	push := func(depth string, want int, head string) string {
		t.Helper()
		t.Chdir(filepath.Join(base, depth))
		var rc int
		var out string
		msg := captureStderr(func() {
			out = captureStdout(func() {
				rc = workspaceExport(true, []string{"--server", server.URL, "--repo", "app", "--ref", "main"})
			})
		})
		rows := s.Repos()
		if rc != want || len(rows) != 1 || rows[0].Refs["main"] != head || rows[0].Latest != head ||
			head == c0 && (rows[0].Commits != 1 || strings.Contains(out, "pushed ")) {
			t.Fatalf("depth %s, exit %d, repos %+v: %s %s", depth, rc, rows, out, msg)
		}
		return msg
	}
	msg := push("1", 0, c0)
	for _, want := range []string{"skipped", "origin/main", shortSHA(c1), shortSHA(c2)} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q in %q", want, msg)
		}
	}
	gitIn(t, filepath.Join(base, "1"), "remote", "set-url", "origin", filepath.Join(base, "unavailable"))
	if msg := push("1", 1, c0); !strings.Contains(msg, "cannot confirm") {
		t.Fatalf("unavailable origin: %s", msg)
	}
	// A deeper checkout can already prove c0 -> c1 locally.
	push("50", 0, c1)
}

func TestBranchOrderWorkspacePush(t *testing.T) {
	testtool.Require(t, "git")
	root := t.TempDir()
	t.Setenv("PRISM_STATE_DIR", filepath.Join(root, "state"))
	dir := filepath.Join(root, "app")
	writeCLIFile(t, dir, "app.js", "export function f() {}\n")
	writeCLIFile(t, dir, ".gitignore", ".grove/\n.prism/\n")
	commitAll(t, dir)
	first := branchCommit(t, dir)
	gitIn(t, dir, "commit", "--allow-empty", "-qm", "second")
	second := branchCommit(t, dir)
	s, err := linkserver.Open(filepath.Join(root, "store"))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s.Handler(""))
	defer server.Close()
	t.Chdir(dir)
	push := func(server string, want int) string {
		t.Helper()
		var rc int
		var out string
		msg := captureStderr(func() {
			out = captureStdout(func() {
				rc = workspaceExport(true, []string{"--ref", "main", "--repo", "app", "--server", server})
			})
		})
		if rc != want || want != 0 && strings.Contains(out, "pushed ") {
			t.Fatalf("push exit %d: %s %s", rc, out, msg)
		}
		return msg
	}
	push(server.URL, 0)
	gitIn(t, dir, "checkout", "-q", "--detach", first)
	if msg := push(server.URL, 0); !strings.Contains(msg, "skipped") || s.Repos()[0].Refs["main"] != second {
		t.Fatalf("late job: %s %+v", msg, s.Repos())
	}
	gitIn(t, dir, "commit", "--allow-empty", "-qm", "divergent")
	push(server.URL, 1)
	if s.Repos()[0].Refs["main"] != second {
		t.Fatal("unknown order moved branch")
	}
	tip := branchCommit(t, dir)
	gitIn(t, dir, "update-ref", "refs/heads/main", tip)
	gitIn(t, dir, "remote", "add", "origin", dir)
	push(server.URL, 0)
	if s.Repos()[0].Refs["main"] != tip {
		t.Fatal("force push did not move branch")
	}
	// The first upload loses a race. A failed second write reaches CI.
	var calls atomic.Int32
	h := s.Handler("")
	retry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 2:
			w.WriteHeader(http.StatusConflict)
		case 4:
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, "retry denied")
		default:
			h.ServeHTTP(w, r)
		}
	}))
	defer retry.Close()
	if msg := push(retry.URL, 1); !strings.Contains(msg, "retry denied") || calls.Load() != 4 {
		t.Fatalf("retry: %q (%d)", msg, calls.Load())
	}
}
