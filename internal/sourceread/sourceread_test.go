package sourceread

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/policy"
)

const repoName = "github.com/acme/shop"

// bed is a repository on this machine, and a host that answers as GitHub
// does from its objects.
type bed struct {
	t      *testing.T
	dir    string
	o      Options // of the host alone
	asked  []string
	auth   []string
	before func(w http.ResponseWriter, r *http.Request) bool // true when it has answered
}

func (b *bed) git(args ...string) string {
	b.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", b.dir, "-c", "user.name=t", "-c", "user.email=t@example.org", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "-c", "core.autocrlf=false"}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		b.t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func (b *bed) write(file, text string) {
	b.t.Helper()
	p := filepath.Join(b.dir, filepath.FromSlash(file))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bed) commit() string {
	b.git("add", "-A", "-f")
	b.git("commit", "-q", "--allow-empty", "-m", "x")
	return b.git("rev-parse", "HEAD")
}

func newBed(t *testing.T) *bed {
	b := &bed{t: t, dir: t.TempDir()}
	b.git("init", "-q", "-b", "main")
	b.git("remote", "add", "origin", "git@github.com:acme/shop.git")
	srv := httptest.NewTLSServer(http.HandlerFunc(b.serve))
	t.Cleanup(srv.Close)
	c := srv.Client()
	c.Transport = toServer{srv.Listener.Addr().String(), c.Transport}
	b.o = Options{Hosts: map[string]string{"github.com": "github.com"}, Client: c, Token: func(context.Context, string) string { return "own-access" }}
	return b
}

// toServer sends what is meant for any host to the test server.
type toServer struct {
	addr string
	next http.RoundTripper
}

func (s toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host = r.URL.Host
	r.URL.Host = s.addr
	return s.next.RoundTrip(r)
}

func (b *bed) serve(w http.ResponseWriter, r *http.Request) {
	b.asked = append(b.asked, r.Method+" "+r.Host+r.URL.Path)
	b.auth = append(b.auth, r.Header.Get("Authorization"))
	if b.before != nil && b.before(w, r) {
		return
	}
	if oid, ok := strings.CutPrefix(r.URL.Path, "/repos/acme/shop/git/blobs/"); ok {
		cmd := exec.Command("git", "-C", b.dir, "cat-file", "blob", oid)
		out, _ := cmd.Output()
		_, _ = w.Write(out)
		return
	}
	var q struct{ Variables map[string]string }
	_ = json.NewDecoder(r.Body).Decode(&q)
	v := q.Variables
	if v["owner"] != "acme" || v["name"] != "shop" {
		_, _ = io.WriteString(w, `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve"}]}`)
		return
	}
	if exec.Command("git", "-C", b.dir, "cat-file", "-e", v["sha"]+"^{commit}").Run() != nil {
		_, _ = io.WriteString(w, `{"data":{"repository":{"object":null}}}`)
		return
	}
	object := map[string]any{"oid": v["sha"], "commit": v["sha"]}
	var errs []any
	for i := 0; ; i++ {
		p, ok := v[fmt.Sprintf("p%d", i)]
		if !ok {
			break
		}
		key := fmt.Sprintf("f%d", i)
		out := b.git("--literal-pathspecs", "ls-tree", "-l", v["sha"], "--", p)
		f := strings.Fields(out)
		if len(f) < 4 {
			object[key] = nil
			errs = append(errs, map[string]any{"type": "NOT_FOUND", "path": []any{"repository", "object", key}, "message": "Could not resolve file"})
			continue
		}
		mode, _ := strconv.ParseInt(f[0], 8, 64)
		o := map[string]any{"oid": f[2]}
		if n, err := strconv.Atoi(f[3]); err == nil {
			o["byteSize"] = n
		}
		object[key] = map[string]any{"mode": mode, "object": o}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"repository": map[string]any{"object": object}}, "errors": errs})
}

// both reads from the checkout and from the host, which have to agree.
func (b *bed) both(sha, file, lines string) (Answer, error) {
	b.t.Helper()
	r, err := Parse(repoName+"@"+sha, file, lines)
	if err != nil {
		return Answer{}, err
	}
	near, nearErr := Read(context.Background(), r, Options{Dirs: []string{b.t.TempDir(), b.dir}})
	b.asked = nil
	far, farErr := Read(context.Background(), r, b.o)
	if fmt.Sprint(nearErr) != fmt.Sprint(farErr) {
		b.t.Errorf("%s: the checkout says %v, the host %v", file, nearErr, farErr)
	}
	if nearErr == nil && (near.Source != "local" || far.Source != "github.com") {
		b.t.Errorf("%s: read from %q and %q", file, near.Source, far.Source)
	}
	near.Source, far.Source = "", ""
	if nearErr == nil && near != far {
		b.t.Errorf("%s: %+v\n%+v", file, near, far)
	}
	return far, farErr
}

func numbered(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "line %d\n", i+1)
	}
	return b.String()
}

func TestReadLines(t *testing.T) {
	b := newBed(t)
	b.write("a/long.go", numbered(1000))
	b.write("a/end.go", "one\r\ntwo\r\nthree")
	b.write("a/empty.go", "")
	b.write("a/min.js", strings.Repeat("x", 1<<20)+"\nshort\n")
	b.write("a/wide.go", strings.Repeat(strings.Repeat("y", 1500)+"\n", 100))
	odd := "a/b c [x]*.go"
	if runtime.GOOS == "windows" {
		odd = "a/b c [x].go" // no * in a name there
	}
	b.write(odd, "odd\n")
	b.write("a/latin.txt", "caf\xe9\n")
	b.write("a/key.go", "x\n-----BEGIN PRIVATE KEY-----\n"+strings.Repeat("QUJDREVGR0hJSktMTU5PUFFS\n", 9)+"-----END PRIVATE KEY-----\ny\nt = \"ghp_"+strings.Repeat("a1B2", 9)+"\"\n")
	sha := b.commit()
	for _, c := range []struct {
		file, lines    string
		from, to, next int
		text           string // "" for any
	}{
		{"a/long.go", "", 1, 400, 401, ""},
		{"a/long.go", "10-12", 10, 12, 0, "line 10\nline 11\nline 12\n"},
		{"a/long.go:10-12", "", 10, 12, 0, "line 10\nline 11\nline 12\n"},
		{"a/long.go", "7", 7, 7, 0, "line 7\n"},
		{"a/long.go", "998-2000", 998, 1000, 0, "line 998\nline 999\nline 1000\n"},
		{"a/long.go", "101-900", 101, 500, 501, ""},
		{"a/end.go", "", 1, 3, 0, "one\ntwo\nthree\n"},
		{"a/empty.go", "", 0, 0, 0, ""},
		{"a/min.js", "", 1, 2, 0, strings.Repeat("x", 2000) + " [1046576 more bytes in this line]\nshort\n"},
		{"a/wide.go", "", 1, 26, 27, ""},
		{odd, "1", 1, 1, 0, "odd\n"},
		{"a/latin.txt", "", 1, 1, 0, "caf\uFFFD\n"},
	} {
		a, err := b.both(sha, c.file, c.lines)
		if err != nil || a.From != c.from || a.To != c.to || a.Next != c.next || c.text != "" && a.Text != c.text || len(a.Text) > maxOut+maxLine {
			t.Errorf("%s %s: %d-%d, next %d, %d bytes: %.80q %v", c.file, c.lines, a.From, a.To, a.Next, len(a.Text), a.Text, err)
		}
	}
	// A window into a key is as closed as the whole of it.
	a, err := b.both(sha, "a/key.go", "5-14")
	if err != nil || a.Withheld != 8 || a.Redacted != 1 || strings.Contains(a.Text, "QUJD") || strings.Contains(a.Text, "ghp_") || !strings.Contains(a.Text, "\ny\n") {
		t.Errorf("%+v %v", a, err)
	}
	if _, err := b.both(sha, "a/long.go", "1001-1002"); !errors.Is(err, ErrNoFile) {
		t.Error(err)
	}
}

// What is read is the commit: not the branch, which has moved, and not the
// files that are checked out.
func TestReadIsOfTheCommit(t *testing.T) {
	b := newBed(t)
	b.write("a.go", "first\n")
	first := b.commit()
	b.write("a.go", "second\n")
	second := b.commit()
	b.write("a.go", "not committed\n")
	for sha, want := range map[string]string{first: "first\n", second: "second\n"} {
		if a, err := b.both(sha, "a.go", ""); err != nil || a.SHA != sha || a.Text != want {
			t.Errorf("%+v %v", a, err)
		}
	}
	// A replacement that the checkout defines is not what the commit has.
	b.git("replace", b.git("rev-parse", first+":a.go"), b.git("rev-parse", second+":a.go"))
	if a, err := Read(context.Background(), Request{Repo: repoName, SHA: first, File: "a.go"}, Options{Dirs: []string{b.dir}}); err != nil || a.Text != "first\n" {
		t.Errorf("%+v %v", a, err)
	}
}

func TestReadIsRefused(t *testing.T) {
	b := newBed(t)
	b.write("a.go", "x\n")
	b.write("README.md", "read me\n")
	b.write("conf/.env", "x\n")
	b.write("conf/server.pem", "x\n")
	b.write("bin/x.dat", "a\x00b")
	b.write("big.txt", strings.Repeat("0123456789abcde\n", maxFile/16+1))
	b.write("own/prism.yaml", "sensitive_paths: internal.txt, deep/*.txt, own/full/*.txt\n")
	b.write("own/full/named.txt", "x\n")
	b.write("own/deep/guide.md", "x\n")
	b.write("own/deep/other.txt", "x\n")
	b.write("own/internal.txt", "x\n")
	b.write("own/ok.go", "ok\n")
	b.write("old/prism.yml", "sensitive_paths: '*.rst'\n")
	b.write("old/guide.rst", "x\n")
	b.write("huge/prism.yaml", strings.Repeat("# x\n", policy.MaxSettings/4+1))
	b.write("huge/a.go", "x\n")
	b.write("named/prism.yaml", "sensitive_paths:\n  - .env.example\n  - .env.*\n  - kept/\n  - \"**/deep/*.go\"\n")
	b.write("named/.env.example", "x\n")
	b.write("named/a/.env.sample", "x\n")
	b.write("named/kept/a/b.go", "x\n")
	b.write("named/x/y/deep/b.go", "x\n")
	b.write("named/x/b.go", "x\n")
	b.write("free/.env.example", "x\n")
	b.write("odd2/prism.yaml", "sensitive-paths: a.go\n")
	b.write("odd2/a.go", "x\n")
	b.write("odd3/prism.yml", "sensitive_paths: a.go\n")
	b.write("odd3/a.go", "x\n")
	b.write("odd3/b.go", "x\n")
	for _, f := range []string{"requirements.txt", "api.yaml"} {
		b.write("own/"+f, "x\n")
	}
	if err := os.Symlink("conf/.env", filepath.Join(b.dir, "link.txt")); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	if err := os.MkdirAll(filepath.Join(b.dir, "odd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../a.go", filepath.Join(b.dir, "odd", "prism.yaml")); err != nil {
		t.Fatal(err)
	}
	b.write("odd/a.go", "x\n")
	b.git("update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",sub")
	b.git("add", "-A", "-f", "--", ".", ":!sub")
	b.git("commit", "-q", "-m", "x")
	sha := b.git("rev-parse", "HEAD")
	for file, want := range map[string]struct {
		err  error
		says string
	}{
		"a.go":                 {},
		"README.md":            {},
		"named/x/b.go":         {},
		"free/.env.example":    {},
		"named/.env.example":   {ErrHeld, "sensitive"},
		"named/a/.env.sample":  {ErrHeld, "sensitive"},
		"named/kept/a/b.go":    {ErrHeld, "sensitive"},
		"named/x/y/deep/b.go":  {ErrHeld, "sensitive"},
		"odd2/a.go":            {ErrHeld, "may name"},
		"odd3/a.go":            {ErrHeld, "sensitive"},
		"odd3/b.go":            {},
		"own/requirements.txt": {},
		"own/api.yaml":         {},
		"own/ok.go":            {},
		"nope.go":              {ErrNoFile, "has no nope.go"},
		"a.go/b":               {ErrNoFile, "has no"},
		"own":                  {ErrNoFile, "folder"},
		"link.txt":             {ErrNoFile, "symbolic link"},
		"sub":                  {ErrNoFile, "another repository"},
		"conf/.env":            {ErrHeld, "sensitive"},
		"conf/server.pem":      {ErrHeld, "sensitive"},
		"bin/x.dat":            {ErrHeld, "binary"},
		"big.txt":              {ErrHeld, "at most"},
		"own/internal.txt":     {ErrHeld, "sensitive"},
		"own/deep/other.txt":   {ErrHeld, "sensitive"},
		"own/full/named.txt":   {ErrHeld, "sensitive"},
		"own/deep/guide.md":    {},
		"old/guide.rst":        {ErrHeld, "sensitive"},
		"huge/a.go":            {ErrHeld, "settings that cannot be read"},
		"odd/a.go":             {ErrHeld, "settings that cannot be read"},
	} {
		_, err := b.both(sha, file, "")
		if !errors.Is(err, want.err) || err != nil && !strings.Contains(err.Error(), want.says) {
			t.Errorf("%s: %v", file, err)
		}
		oid := ""
		if want.err != nil && want.says != "binary" && !strings.Contains(want.says, "has no") {
			oid = b.git("rev-parse", sha+":"+file)
		}
		for _, a := range b.asked {
			if oid != "" && strings.HasSuffix(a, oid) {
				t.Errorf("%s was fetched before it was refused", file)
			}
		}
	}
}

func TestParse(t *testing.T) {
	sha := strings.Repeat("ab12", 10)
	for _, c := range [][3]string{
		{repoName, "a.go", ""}, {repoName + "@main", "a.go", ""}, {repoName + "@" + sha[:12], "a.go", ""}, {"shop@" + sha, "a.go", ""},
		{repoName + "@" + sha, "../a.go", ""}, {repoName + "@" + sha, "/etc/passwd", ""}, {repoName + "@" + sha, "a/../b.go", ""}, {repoName + "@" + sha, ".git/config", ""},
		{repoName + "@" + sha, "", ""}, {repoName + "@" + sha, `a\b.go`, ""}, {repoName + "@" + sha, "a//b.go", ""}, {repoName + "@" + sha, "a\n.go", ""}, {repoName + "@" + sha, strings.Repeat("a/", 50) + "b", ""},
		{repoName + "@" + sha, "a.go", "0-3"}, {repoName + "@" + sha, "a.go", "5-3"}, {repoName + "@" + sha, "a.go", "x"}, {repoName + "@" + sha, "a.go", "1-9999999999"},
	} {
		if r, err := Parse(c[0], c[1], c[2]); !errors.Is(err, ErrUsage) {
			t.Errorf("%v: %+v %v", c, r, err)
		}
	}
	r, err := Parse(repoName+".git@"+strings.ToUpper(sha), "./a:b.go:3-4", "")
	if err != nil || r != (Request{repoName, sha, "a:b.go", 3, 4}) {
		t.Errorf("%+v %v", r, err)
	}
	for list, ok := range map[string]bool{"": true, "github.com, git.example.org work=github.com": true, "https://github.com": false, "github.com/x": false, "a@b": false, "=x": false} {
		if h, err := Hosts(list); (err == nil) != ok {
			t.Errorf("%q: %v %v", list, h, err)
		}
	}
}

// The credential goes to the hosts that were allowed, and nowhere else.
func TestHostIsNotTakenFromTheRequest(t *testing.T) {
	b := newBed(t)
	b.write("a.go", "x\n")
	sha := b.commit()
	read := func(repo string, hosts map[string]string) (Answer, error) {
		b.asked, b.auth = nil, nil
		o := b.o
		o.Hosts = hosts
		return Read(context.Background(), Request{Repo: repo, SHA: sha, File: "a.go"}, o)
	}
	on := map[string]string{"github.com": "github.com"}
	for repo, hosts := range map[string]map[string]string{
		repoName: nil, "evil.example/acme/shop": on, "github.com.evil.example/acme/shop": on, "acme/shop": on, "github.com/acme/shop/more": on, "github.com/../shop": on, "github.com/acme/sh?op": on, "": on,
	} {
		if _, err := read(repo, hosts); !errors.Is(err, ErrNotOn) || len(b.asked) != 0 {
			t.Errorf("%q: %v, asked %v", repo, err, b.asked)
		}
	}
	for repo, host := range map[string][3]string{
		"work/acme/shop":          {"work", "github.com", "POST api.github.com/graphql"},
		"GitHub.com/acme/shop":    {"github.com", "github.com", "POST api.github.com/graphql"},
		"acme.ghe.com/acme/shop":  {"acme.ghe.com", "acme.ghe.com", "POST api.acme.ghe.com/graphql"},
		"git.example/acme/shop":   {"git.example", "git.example", "POST git.example/api/graphql"},
		"git.example/acme/shop\n": {"git.example", "git.example", ""},
	} {
		_, err := read(repo, map[string]string{host[0]: host[1]})
		if host[2] == "" {
			if err == nil {
				t.Errorf("%q was read", repo)
			}
		} else if len(b.asked) == 0 || b.asked[0] != host[2] || b.auth[0] != "Bearer own-access" {
			t.Errorf("%q: asked %v, %v", repo, b.asked, err)
		}
	}
	// Without access nothing is asked.
	b.asked, b.o.Token = nil, func(context.Context, string) string { return "" }
	if _, err := read(repoName, on); !errors.Is(err, ErrNoAccess) || len(b.asked) != 0 {
		t.Errorf("%v %v", err, b.asked)
	}
}

func TestHostFails(t *testing.T) {
	b := newBed(t)
	b.write("a.go", "x\n")
	sha := b.commit()
	answer := func(status int, header, value, body string) func(http.ResponseWriter, *http.Request) bool {
		return func(w http.ResponseWriter, _ *http.Request) bool {
			if header != "" {
				w.Header().Set(header, value)
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
			return true
		}
	}
	blobs := func(f func(http.ResponseWriter, *http.Request) bool) func(http.ResponseWriter, *http.Request) bool {
		return func(w http.ResponseWriter, r *http.Request) bool { return r.Method == "GET" && f(w, r) }
	}
	tries := 0
	for _, c := range []struct {
		name  string
		does  func(http.ResponseWriter, *http.Request) bool
		says  string // "" when it is read all the same
		asked int
	}{
		{"revoked", answer(401, "", "", `{"message":"Bad credentials"}`), "Bad credentials", 1},
		{"forbidden", answer(403, "", "", `{"message":"Resource protected by organization SAML enforcement"}`), "SAML", 1},
		{"hourly limit", answer(403, "X-RateLimit-Remaining", "0", `{}`), "used up", 1},
		{"asked too often", answer(429, "Retry-After", "60", `{}`), "in 60 seconds", 1},
		{"moved", answer(301, "Location", "https://evil.example/", ""), "not followed", 1},
		{"file moved", blobs(answer(302, "Location", "https://evil.example/", "")), "not followed", 2},
		{"revoked between", blobs(answer(404, "", "", `{"message":"Not Found"}`)), "Not Found", 2},
		{"another file", blobs(answer(200, "", "", "y\n")), "not the file", 2},
		{"a longer file", blobs(answer(200, "", "", strings.Repeat("y", 100))), "more than", 2},
		{"not GitHub", answer(200, "", "", "<html>"), "as GitHub does", 1},
		{"half an answer", answer(200, "", "", `{"data":{"repository":{"object":{"commit":"x","f0":null}}},"errors":[{"type":"SERVICE_UNAVAILABLE","path":["repository","object","f0"],"message":"timed out"}]}`), "timed out", 1},
		{"nothing about the file", answer(200, "", "", `{"data":{"repository":{"object":{"oid":"`+sha+`","commit":"`+sha+`","f0":null,"f1":null,"f2":null}}}}`), "did not say", 1},
		{"down", answer(502, "", "", ""), "502", 2},
		{"down once", func(w http.ResponseWriter, _ *http.Request) bool {
			tries++
			if tries == 1 {
				w.WriteHeader(502)
			}
			return tries == 1
		}, "", 3},
	} {
		b.asked, b.before = nil, c.does
		a, err := Read(context.Background(), Request{Repo: repoName, SHA: sha, File: "a.go"}, b.o)
		if c.says == "" && (err != nil || a.Text != "x\n") || c.says != "" && (!errors.Is(err, ErrNoAccess) || !strings.Contains(err.Error(), c.says)) || len(b.asked) != c.asked {
			t.Errorf("%s: %+v %v, asked %v", c.name, a, err, b.asked)
		}
		if err != nil && strings.Contains(err.Error(), "own-access") {
			t.Errorf("%s: the credential is in %v", c.name, err)
		}
	}
	b.before = nil
	if _, err := Read(context.Background(), Request{Repo: "github.com/acme/other", SHA: sha, File: "a.go"}, b.o); !errors.Is(err, ErrNoAccess) || !strings.Contains(err.Error(), "may not read") {
		t.Error(err)
	}
	if _, err := Read(context.Background(), Request{Repo: repoName, SHA: strings.Repeat("a", 40), File: "a.go"}, b.o); !errors.Is(err, ErrNoCommit) {
		t.Error(err)
	}
}

// Checkouts of other repositories do not answer for one, a fork's does, and
// one that lacks the file leaves it to the host.
func TestWhichCheckout(t *testing.T) {
	b := newBed(t)
	b.write("a.go", "x\n")
	sha := b.commit()
	read := func(repo string, o Options) string {
		o.Dirs = []string{b.dir}
		a, err := Read(context.Background(), Request{Repo: repo, SHA: sha, File: "a.go"}, o)
		if err != nil {
			return err.Error()
		}
		return a.Source
	}
	if got := read("github.com/acme/shop", Options{}); got != "local" {
		t.Error(got)
	}
	if got := read("github.com/acme/other", Options{}); !strings.Contains(got, "not turned on") {
		t.Error(got)
	}
	b.git("remote", "add", "upstream", "https://user:pw@github.com/Up/Stream.git")
	if got := read("github.com/up/stream", Options{}); got != "local" {
		t.Error(got)
	}
	// An alias that nobody has explained may be another host.
	b.git("remote", "set-url", "origin", "git@somewhere:acme/shop.git")
	if got := read("github.com/acme/shop", Options{}); !strings.Contains(got, "not turned on") {
		t.Error(got)
	}
	if got := read("github.com/acme/shop", Options{Hosts: map[string]string{"somewhere": "github.com"}}); got != "local" {
		t.Error(got)
	}
	b.git("remote", "set-url", "origin", "git@github.com:acme/shop.git")
	// Run from a hook, git has the folder of another repository in its
	// environment.
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "none"))
	near := Options{Dirs: []string{b.dir}}
	if a, err := Read(context.Background(), Request{Repo: repoName, SHA: sha, File: "a.go"}, near); err != nil || a.Source != "local" {
		t.Errorf("%+v %v", a, err)
	}
}

// A checkout that was cloned without its files: nothing is fetched behind
// the developer's back, the host is asked.
func TestCheckoutWithoutItsFiles(t *testing.T) {
	b := newBed(t)
	b.write("a.go", "x\n")
	sha := b.commit()
	oid := b.git("rev-parse", sha+":a.go")
	part := t.TempDir()
	if out, err := exec.Command("git", "clone", "-q", "--no-local", b.dir, part).CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	c := &bed{t: t, dir: part}
	c.git("remote", "set-url", "origin", "https://"+repoName)
	packs, _ := filepath.Glob(filepath.Join(part, ".git", "objects", "pack", "*.pack"))
	for _, p := range packs { // unpack, to take one object out
		data, _ := os.ReadFile(p)
		for _, ext := range []string{".pack", ".idx", ".rev"} {
			_ = os.Remove(strings.TrimSuffix(p, ".pack") + ext)
		}
		cmd := exec.Command("git", "-C", part, "unpack-objects", "-q")
		cmd.Stdin = strings.NewReader(string(data))
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(part, ".git", "objects", oid[:2], oid[2:])); err != nil {
		t.Fatal(err)
	}
	o := b.o
	o.Dirs = []string{part}
	a, err := Read(context.Background(), Request{Repo: repoName, SHA: sha, File: "a.go"}, o)
	if err != nil || a.Source != "github.com" || a.Text != "x\n" {
		t.Errorf("%+v %v", a, err)
	}
}

// A label above the lines that are asked for counts, from either side of a
// page.
func TestReadBelowALabel(t *testing.T) {
	b := newBed(t)
	b.write("notes.md", strings.Repeat("x\n", MaxLines-1)+"Password:\n\n  five golden\n  digits\n\nend\n")
	sha := b.commit()
	for lines, want := range map[string]int{"400-405": 2, "402-405": 2, "403": 1, "404": 0, "": 0} {
		a, err := b.both(sha, "notes.md", lines)
		if err != nil || a.Withheld != want || strings.Contains(a.Text, "golden") || strings.Contains(a.Text, "digits") {
			t.Errorf("%q: %+v %v", lines, a.Withheld, err)
		}
		if lines == "" {
			if a.Next != MaxLines+1 {
				t.Errorf("goes on at %d", a.Next)
			}
			if a, err = b.both(sha, "notes.md", "401-405"); err != nil || a.Withheld != 2 {
				t.Errorf("the next page: %+v %v", a, err)
			}
		}
	}
}

// The line end counts, and so does each byte of a letter.
func TestReadIsNeverLonger(t *testing.T) {
	full := strings.Repeat(strings.Repeat("x", 1999)+"\n", 20)
	for _, c := range []struct {
		text       string
		size, next int
	}{
		{full, maxOut, 0}, {full + "\n", maxOut, 21}, {full[1:] + "\n", maxOut, 0}, {full[1:] + "y\n", maxOut - 1, 21},
		{strings.Repeat(strings.Repeat("é", 999)+"x\n", 20), maxOut, 0}, {strings.Repeat(strings.Repeat("é", 1000)+"\n", 20), 19 * 2001, 20},
	} {
		var a Answer
		if err := a.cut(Request{File: "a.go"}, c.text); err != nil || len(a.Text) != c.size || a.Next != c.next || a.To != strings.Count(a.Text, "\n") {
			t.Errorf("%d bytes, to %d, next %d, want %d and %d (%v)", len(a.Text), a.To, a.Next, c.size, c.next, err)
		}
	}
}

// What a host says has to be about the commit that was asked for.
func TestReadOfAnotherCommit(t *testing.T) {
	b := newBed(t)
	b.write("a.go", "hello\n")
	sha := b.commit()
	other := strings.Repeat("b", 40)
	for what, c := range map[string]struct {
		oid, commit string
		ok          bool
	}{
		"the same": {`"` + sha + `"`, `"` + sha + `"`, true}, "another": {`"` + other + `"`, `"` + other + `"`, false}, "another object": {`"` + other + `"`, `"` + sha + `"`, false},
		"another commit": {`"` + sha + `"`, `"` + other + `"`, false}, "none": {"null", `"` + sha + `"`, false}, "no commit": {`"` + sha + `"`, "null", false}, "a number": {`"` + sha + `"`, "7", false},
		"shorter": {`"` + sha[:12] + `"`, `"` + sha[:12] + `"`, false},
	} {
		b.before = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet {
				return false
			}
			fmt.Fprintf(w, `{"data":{"repository":{"object":{"oid":%s,"commit":%s,"f0":{"mode":33188,"object":{"oid":"ce013625030ba8dba906f756967f9e9ca394464a","byteSize":6}},"f1":null,"f2":null}}},"errors":[{"type":"NOT_FOUND","path":["repository","object","f1"]},{"type":"NOT_FOUND","path":["repository","object","f2"]}]}`, c.oid, c.commit)
			return true
		}
		b.asked = nil
		a, err := Read(context.Background(), Request{Repo: repoName, SHA: sha, File: "a.go"}, b.o)
		if c.ok != (err == nil && a.Text == "hello\n") || !c.ok && (a.Text != "" || len(b.asked) != 1) {
			t.Errorf("%s: %+v %v, asked %v", what, a, err, b.asked)
		}
	}
}

// What a checkout keeps back in settings that are in no commit, it keeps
// back of every commit it has: the reader asks what the links ask.
func TestReadAsksTheCheckoutToo(t *testing.T) {
	b := newBed(t)
	files := []string{"a.go", "part/b.go", "part/deep/c.go", "part/notes.md", "my file.go"}
	for _, f := range files {
		b.write(f, "x\n")
	}
	sha := b.commit()
	for name, c := range map[string]struct{ file, text, held string }{
		"nothing":            {"", "", ""},
		"at the root":        {"prism.yaml", "sensitive_paths: \"my file.go\", part/deep/\n", "part/deep/c.go|my file.go"},
		"in a folder":        {"part/prism.yaml", "sensitive_paths: ['b.go', notes.md]\n", "part/b.go|part/notes.md"},
		"misnamed, unclear":  {"part/prism.yml", "sensitive-paths: x\n", "part/b.go|part/deep/c.go|part/notes.md"},
		"not read for sure":  {"part/deep/prism.yaml", "sensitive_paths: [c.go\n", "part/deep/c.go"},
		"a folder for it":    {"part/prism.yaml/x", "x", "part/b.go|part/deep/c.go|part/notes.md"},
		"above the checkout": {"../prism.yaml", "sensitive_paths: a.go\n", "a.go"},
	} {
		if c.file != "" {
			b.write(c.file, c.text)
		}
		var held []string
		for _, f := range files {
			b.asked = nil
			o := b.o
			o.Dirs = []string{b.dir}
			a, err := Read(context.Background(), Request{Repo: repoName, SHA: sha, File: f}, o)
			switch {
			case errors.Is(err, ErrHeld) && a.Text == "" && len(b.asked) == 0:
				held = append(held, f)
			case err != nil || a.Text != "x\n":
				t.Errorf("%s: %s: %+v %v, asked %v", name, f, a, err, b.asked)
			}
		}
		if got := strings.Join(held, "|"); got != c.held {
			t.Errorf("%s: held %q, want %q", name, got, c.held)
		}
		if c.file != "" {
			first, _, _ := strings.Cut(strings.TrimPrefix(c.file, "part/"), "/x")
			if strings.HasPrefix(c.file, "part/") {
				first = "part/" + first
			}
			if err := os.RemoveAll(filepath.Join(b.dir, filepath.FromSlash(first))); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// What a checkout of the repository keeps back it keeps back of a commit too
// that only the host has. The host is not asked for anything then.
func TestCheckoutWithoutTheCommitIsAskedToo(t *testing.T) {
	host := newBed(t)
	for _, f := range []string{"notes.md", "part/a.go", "part/data[1].json"} {
		host.write(f, "x\n")
	}
	sha := host.commit()
	settings := func(text string) func(b *bed) { return func(b *bed) { b.write("prism.yaml", text) } }
	remote := func(url string) func(b *bed) {
		return func(b *bed) {
			b.git("remote", "set-url", "origin", url)
			b.write("prism.yaml", "sensitive_paths: '*'\n")
		}
	}
	for name, c := range map[string]struct {
		local func(b *bed)
		held  string
	}{
		"nothing":            {func(*bed) {}, ""},
		"a name":             {settings("sensitive_paths: notes.md\n"), "notes.md"},
		"brackets":           {settings("sensitive_paths: \"part/data[1].json\"\n"), "part/data[1].json"},
		"not clear":          {settings("sensitive_paths: [notes.md\n"), "notes.md|part/a.go|part/data[1].json"},
		"in a folder":        {func(b *bed) { b.write("part/prism.yaml", "sensitive_paths: a.go\n") }, "part/a.go"},
		"above the checkout": {func(b *bed) { b.write("../prism.yaml", "sensitive_paths: a.go\n") }, "part/a.go"},
		"committed and gone": {func(b *bed) {
			b.write("part/prism.yaml", "port: 1\n")
			b.commit()
			if err := os.Remove(filepath.Join(b.dir, "part", "prism.yaml")); err != nil {
				t.Fatal(err)
			}
		}, "part/a.go|part/data[1].json"},
		// One repository, however its remote is written.
		"a port":              {remote("ssh://git@github.com:22/acme/shop.git"), "notes.md|part/a.go|part/data[1].json"},
		"the port of HTTPS":   {remote("ssh://git@ssh.github.com:443/acme/shop.git"), "notes.md|part/a.go|part/data[1].json"},
		"another user":        {remote("org-1@github.com:acme/shop.git"), "notes.md|part/a.go|part/data[1].json"},
		"other letters":       {remote("https://GitHub.com/Acme/Shop/"), "notes.md|part/a.go|part/data[1].json"},
		"a known alias":       {remote("git@work:acme/shop.git"), "notes.md|part/a.go|part/data[1].json"},
		"an alias and a port": {remote("ssh://git@work:22/acme/shop.git"), "notes.md|part/a.go|part/data[1].json"},
		"an alias":            {remote("git@somewhere:acme/shop.git"), "notes.md|part/a.go|part/data[1].json"},
		"rewritten by git":    {func(b *bed) { remote("gh:shop")(b); b.git("config", "url.git@github.com:acme/.insteadOf", "gh:") }, "notes.md|part/a.go|part/data[1].json"},
		"where it is pushed": {func(b *bed) {
			remote("https://git.example.org/a/b")(b)
			b.git("config", "remote.origin.pushurl", "https://github.com/acme/shop")
		}, "notes.md|part/a.go|part/data[1].json"},
		// Others have no say.
		"another repository":   {remote("https://github.com/acme/other.git"), ""},
		"the same on another":  {remote("https://git.example.org/acme/shop.git"), ""},
		"an alias of another":  {remote("git@home:acme/shop.git"), ""},
		"a server of one word": {remote("git@inhouse:acme/shop.git"), ""},
		"a folder of the name": {remote("/somewhere/acme/shop"), ""},
		"a folder at the top":  {remote("/acme/shop"), ""},
		"a folder of a drive":  {remote("C:/acme/shop"), ""},
	} {
		local := newBed(t)
		local.dir = filepath.Join(local.dir, "clone") // for settings above it
		if err := os.Mkdir(local.dir, 0o755); err != nil {
			t.Fatal(err)
		}
		local.git("init", "-q", "-b", "main")
		local.git("remote", "add", "origin", "git@github.com:acme/shop.git")
		local.write("part/other.go", "x\n")
		local.commit()
		c.local(local)
		for _, dirs := range [][]string{{local.dir}, {t.TempDir(), filepath.Join(local.dir, "part")}, {host.dir, local.dir}} {
			o := host.o
			o.Hosts = map[string]string{"github.com": "github.com", "work": "github.com", "home": "git.example.org", "inhouse": "inhouse"}
			o.Dirs = dirs
			var held []string
			for _, f := range []string{"notes.md", "part/a.go", "part/data[1].json"} {
				host.asked = nil
				a, err := Read(context.Background(), Request{Repo: repoName, SHA: sha, File: f}, o)
				switch {
				case errors.Is(err, ErrHeld) && a.Text == "" && len(host.asked) == 0:
					if held = append(held, f); !strings.Contains(err.Error(), "the checkout in ") {
						t.Errorf("%s: %s: which checkout it is: %v", name, f, err)
					}
				case err != nil || a.Text != "x\n" || (a.Source == "local") != (dirs[0] == host.dir):
					t.Errorf("%s: %s: %+v %v, asked %v", name, f, a, err, host.asked)
				}
			}
			if got := strings.Join(held, "|"); got != c.held {
				t.Errorf("%s, %d checkouts: held %q, want %q", name, len(dirs), got, c.held)
			}
		}
	}
}
