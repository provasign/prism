package parts

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func workspaceStatus(t *testing.T, s *Store, key, state string) Freshness {
	t.Helper()
	f, err := s.SourceStatus(t.Context(), key)
	must(t, err)
	if f.State != state {
		t.Fatalf("want %s, got %+v", state, f)
	}
	return f
}

func TestWorkspaceWithoutStamps(t *testing.T) {
	s, dir := setup(t)
	write(t, dir, "app.py", "def one(): pass\n")
	r := update(t, s, dir, Options{})
	inv, err := scan(t.Context(), dir, Options{})
	must(t, err)
	inv.stamps = nil
	inv.watch.Paths["."] = stamp{}
	resolved, err := s.sourceDir(dir)
	must(t, err)
	s.saveCache(inv, r.Snapshot, resolved)
	workspaceStatus(t, s, "", "current")
	write(t, dir, "app.py", "def two(): pass\n")
	stale := workspaceStatus(t, s, "", "stale")
	if !reflect.DeepEqual(stale.Paths, &ChangePaths{Modified: []string{"app.py"}}) {
		t.Fatal(stale.Paths)
	}
}

func TestWorkspaceFreshness(t *testing.T) {
	ctx := t.Context()
	s, dir := setup(t)
	workspaceStatus(t, s, "", "unindexed")
	const api = "api/service.go"
	const before = "package api\nfunc Run() { }\n"
	const after = "package api\nfunc Use() { }\n"
	write(t, dir, api, before)
	write(t, dir, "app/other.py", "def other(): pass\n")
	write(t, dir, ".prismignore", "ignored/\n")
	must(t, os.Mkdir(filepath.Join(dir, "empty"), 0700))
	first := update(t, s, dir, Options{})
	initial := workspaceStatus(t, s, "", "current")
	if initial.IndexedAt == "" || initial.Changes != nil {
		t.Fatal(initial)
	}
	key := first.Snapshot
	query := func(hits []string, scope string, text bool, want string) {
		t.Helper()
		f := s.QueryFreshness(ctx, key, hits, scope, text)
		if f.QueryImpact != want || f.Paths != nil || f.IndexedAt != "" {
			t.Fatal(f)
		}
	}
	query(nil, "", false, "none")
	info, err := os.Stat(filepath.Join(dir, api))
	must(t, err)
	write(t, dir, api, after)
	must(t, os.Chtimes(filepath.Join(dir, api), info.ModTime(), info.ModTime()))
	query([]string{api}, "", false, "direct")
	query([]string{"app/other.py"}, "", false, "possible")
	query(nil, "app", true, "unlikely")
	changed := workspaceStatus(t, s, "", "stale")
	if !reflect.DeepEqual(changed.Paths, &ChangePaths{Modified: []string{api}}) {
		t.Fatal(changed.Paths)
	}
	write(t, dir, api, before)
	workspaceStatus(t, s, "", "current")
	write(t, dir, api, after)
	write(t, dir, "ignored/blocked.py", "def private(): pass\n")
	write(t, dir, "empty/new.py", "def new(): pass\n")
	write(t, dir, "empty/unsafe.py", "password = \"secret-value\"\n")
	must(t, os.Remove(filepath.Join(dir, "app/other.py")))
	f := workspaceStatus(t, s, "", "stale")
	if *f.Changes != (ChangeCounts{1, 1, 1}) || !reflect.DeepEqual(f.Paths, &ChangePaths{Modified: []string{api}, Added: []string{"empty/new.py"}, Deleted: []string{"app/other.py"}}) {
		t.Fatal(f.Changes, f.Paths)
	}
	query(nil, "", false, "possible")
	got, err := s.Query(ctx, "", "Run", "")
	must(t, err)
	if got.Snapshot != key || len(got.Declarations) != 1 {
		t.Fatal("reading freshness changed the pinned index")
	}
	second := update(t, s, dir, Options{})
	if second.Snapshot == key {
		t.Fatal("missing update")
	}
	workspaceStatus(t, s, "", "current")
	if old := workspaceStatus(t, s, key, "unknown"); old.IndexedAt != initial.IndexedAt || old.Reason != "no-matching-scan" {
		t.Fatal(old)
	}
	write(t, dir, "empty/unsafe.py", "def admitted(): pass\n")
	if got := workspaceStatus(t, s, "", "stale"); !reflect.DeepEqual(got.Paths.Added, []string{"empty/unsafe.py"}) {
		t.Fatal(got.Paths)
	}
	write(t, dir, ".prismignore", "empty/\n")
	if f := workspaceStatus(t, s, "", "stale"); f.Reason != "screening-policy" || f.Paths != nil {
		t.Fatal(f)
	}
}

func TestWorkspaceUnavailable(t *testing.T) {
	ctx := t.Context()
	s, dir := setup(t)
	write(t, dir, "a.py", "def x(): pass\n")
	before := update(t, s, dir, Options{})
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if f := s.QueryFreshness(cancelled, before.Snapshot, nil, "", false); f.State != "unknown" {
		t.Fatal(f)
	}
	write(t, s.dir, "scan-cache", "bad")
	workspaceStatus(t, s, "", "unknown")
	if update(t, s, dir, Options{}).Mode != "reuse" {
		t.Fatal("cache repair changed the snapshot")
	}
	workspaceStatus(t, s, "", "current")
	must(t, os.Rename(dir, dir+".gone"))
	t.Cleanup(func() { _ = os.Rename(dir+".gone", dir) })
	workspaceStatus(t, s, "", "unknown")
	q, err := s.Query(ctx, "", "x", "")
	must(t, err)
	if len(q.Declarations) != 1 {
		t.Fatal(q)
	}
}

func TestWorkspaceVirtualEnvironment(t *testing.T) {
	s, dir := setup(t)
	write(t, dir, "main.py", "def main(): pass\n")
	write(t, dir, "module/src/lib.py", "def inside(): pass\n")
	const marker = "module/pyvenv.cfg"
	write(t, dir, marker, "home = /usr/local/bin\n")
	update(t, s, dir, Options{})
	workspaceStatus(t, s, "", "current")
	must(t, os.Remove(filepath.Join(dir, marker)))
	got := workspaceStatus(t, s, "", "stale")
	if !reflect.DeepEqual(got.Paths, &ChangePaths{Added: []string{"module/src/lib.py"}}) {
		t.Fatalf("removed marker %+v", got.Paths)
	}
	update(t, s, dir, Options{})
	write(t, dir, marker, "home = /usr/local/bin\n")
	got = workspaceStatus(t, s, "", "stale")
	if !reflect.DeepEqual(got.Paths, &ChangePaths{Deleted: []string{"module/src/lib.py"}}) {
		t.Fatalf("added marker %+v", got.Paths)
	}
}

func TestWorkspaceDiscovery(t *testing.T) {
	s, dir := setup(t)
	write(t, dir, "module/.gitignore", "generated/\n")
	write(t, dir, "module/src/kept.py", "def kept(): pass\n")
	write(t, dir, "module/tmp/removed.py", "def removed(): pass\n")
	write(t, dir, "module/generated/dev.py", "def generated(): pass\n")
	write(t, dir, "second/changed.py", "def prior(): pass\n")
	update(t, s, dir, Options{})
	write(t, dir, "module/generated/more.py", "def ignored(): pass\n")
	workspaceStatus(t, s, "", "current")
	write(t, dir, "module/src/new/fresh.py", "def fresh(): pass\n")
	write(t, dir, "second/temp.py", "def updated(): pass\n")
	must(t, os.Rename(filepath.Join(dir, "second/temp.py"), filepath.Join(dir, "second/changed.py")))
	must(t, os.Rename(filepath.Join(dir, "module/tmp/removed.py"), filepath.Join(dir, "module/moved.py")))
	got := workspaceStatus(t, s, "", "stale")
	want := &ChangePaths{Modified: []string{"second/changed.py"}, Added: []string{"module/moved.py", "module/src/new/fresh.py"}, Deleted: []string{"module/tmp/removed.py"}}
	if !reflect.DeepEqual(got.Paths, want) {
		t.Fatalf("nested comparison %+v", got.Paths)
	}
	update(t, s, dir, Options{})
	write(t, dir, "module/.gitignore", "src/\n")
	got = workspaceStatus(t, s, "", "stale")
	if !reflect.DeepEqual(got.Paths.Added, []string{"module/generated/dev.py", "module/generated/more.py"}) || !reflect.DeepEqual(got.Paths.Deleted, []string{"module/src/kept.py", "module/src/new/fresh.py"}) {
		t.Fatalf("ignore comparison %+v", got.Paths)
	}
}

func TestGitWorkspaceIdentity(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	s, dir := setup(t)
	// A disposable fake ref database exercises Git's real ref parser.
	// No checkout, branch operation, commit, or contact with a remote.
	must(t, os.MkdirAll(filepath.Join(dir, ".git", "objects"), 0700))
	must(t, os.MkdirAll(filepath.Join(dir, ".git", "refs", "heads"), 0700))
	write(t, dir, ".git/HEAD", "ref: refs/heads/main\n")
	write(t, dir, "a.py", "def x(): pass\n")
	one := update(t, s, dir, Options{})
	f := workspaceStatus(t, s, "", "current")
	if f.Indexed == nil || !f.Indexed.Unborn || f.Indexed.Branch != "main" {
		t.Fatal(f.Indexed)
	}
	const privateBranch = "internal-demo-only"
	hash := strings.Repeat("a", 40)
	write(t, dir, ".git/refs/heads/main", hash+"\n")
	write(t, dir, ".git/refs/heads/"+privateBranch, hash+"\n")
	if got := update(t, s, dir, Options{}); got.Snapshot != one.Snapshot {
		t.Fatal(got)
	}
	write(t, dir, ".git/HEAD", "ref: refs/heads/"+privateBranch+"\n")
	f = workspaceStatus(t, s, "", "current")
	if f.Indexed == nil || f.Head == nil || f.Indexed.Branch != "main" || f.Head.Branch != privateBranch || f.Indexed.Commit != hash || f.Head.Commit != hash {
		t.Fatal(f.Indexed, f.Head)
	}
	if got := update(t, s, dir, Options{}); got.Snapshot != one.Snapshot || got.Mode != "reuse" {
		t.Fatal(got)
	}
	write(t, dir, ".git/HEAD", hash+"\n")
	f = workspaceStatus(t, s, "", "current")
	if f.Indexed == nil || f.Indexed.Branch != privateBranch || f.Head == nil || !f.Head.Detached || f.Head.Commit != hash {
		t.Fatal(f.Indexed, f.Head)
	}
	mirror, _ := setup(t)
	_, err := s.Sync(t.Context(), mirror, "")
	must(t, err)
	local := workspaceStatus(t, mirror, "", "unknown")
	if local.Indexed != nil || local.Head != nil {
		t.Fatal("replica probed builder checkout")
	}
	stage, tr := staged(t, s, "demo", "", "")
	dest := newReceiver(t, "demo", "")
	_, err = dest.Receive(t.Context(), stage.dir, "demo", 1)
	must(t, err)
	reader, err := dest.Published(t.Context(), "demo", tr.Snapshot)
	must(t, err)
	reported := workspaceStatus(t, reader, "", "unknown")
	if reported.Indexed != nil || reported.Head != nil {
		t.Fatal("private Git metadata replicated")
	}
	for _, db := range []*Store{stage, mirror} {
		files, err := os.ReadDir(db.dir)
		must(t, err)
		for _, e := range files {
			if e.IsDir() {
				t.Fatal("unexpected replicated directory")
			}
			b, err := os.ReadFile(filepath.Join(db.dir, e.Name()))
			must(t, err)
			if bytes.Contains(b, []byte(privateBranch)) {
				t.Fatal("branch leaked")
			}
		}
	}
	write(t, dir, "a.py", "def y(): pass\n")
	update(t, s, dir, Options{})
	old := workspaceStatus(t, s, one.Snapshot, "unknown")
	b, err := json.Marshal(old)
	must(t, err)
	if !bytes.Contains(b, []byte(privateBranch)) {
		t.Fatal("historical Git context lost")
	}
}
