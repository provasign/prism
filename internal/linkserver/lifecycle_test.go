package linkserver

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const libF = "go:example.org/lib#F"

func oneUse(repo, sha, ref string) Bundle {
	return Bundle{Format: FormatVersion, Repo: repo, SHA: sha, Ref: ref, Refs: []Site{{Key: libF, File: "a.go", Line: 1, Text: "lib.F() // " + sha}}}
}

func mustStore(t *testing.T, b Blob, o Options) *Store {
	t.Helper()
	s, err := OpenStore(context.Background(), b, o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustPut(t *testing.T, s *Store, b Bundle) {
	t.Helper()
	if err := s.Put(b); err != nil {
		t.Fatalf("%s@%s: %v", b.Repo, b.SHA, err)
	}
}

// users is what a server answers about libF: "repo@commit" of each.
func users(s *Store) string {
	var out []string
	for _, r := range s.Consumers(ConsumersRequest{Keys: []string{libF}}).Repos {
		out = append(out, r.Repo+"@"+r.SHA)
	}
	return strings.Join(out, " ")
}

func sound(t *testing.T, s *Store) {
	t.Helper()
	_, _, problems, err := s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Errorf("%s: %s", p.Key, p.Issue)
	}
}

// onceBlob runs a function once, before or after the first use of a key.
type onceBlob struct {
	Blob
	mu     sync.Mutex
	before map[string]func() // "GET key", "SWAP key", "DEL key", "LIST prefix"
	after  map[string]func()
}

func (b *onceBlob) run(m map[string]func(), what string) {
	b.mu.Lock()
	fn := m[what]
	delete(m, what)
	b.mu.Unlock()
	if fn != nil {
		fn()
	}
}
func (b *onceBlob) Get(ctx context.Context, k, e string) ([]byte, string, error) {
	b.run(b.before, "GET "+k)
	d, tag, err := b.Blob.Get(ctx, k, e)
	b.run(b.after, "GET "+k)
	return d, tag, err
}
func (b *onceBlob) PutIf(ctx context.Context, k string, d []byte, e string) (string, error) {
	b.run(b.before, "SWAP "+k)
	return b.Blob.PutIf(ctx, k, d, e)
}
func (b *onceBlob) Delete(ctx context.Context, k string) error {
	b.run(b.before, "DEL "+k)
	return b.Blob.Delete(ctx, k)
}
func (b *onceBlob) List(ctx context.Context, p string) ([]string, error) {
	k, err := b.Blob.List(ctx, p)
	b.run(b.after, "LIST "+p)
	return k, err
}

// A replica that has not seen the newest upload, or the prune command
// started before it, decided from what it knew and deleted that upload.
func TestPruneFromAnOldCatalogKeepsTheNewest(t *testing.T) {
	ctx := context.Background()
	fs := mustFS(t)
	writer := mustStore(t, fs, Options{})
	for i := range 4 {
		mustPut(t, writer, oneUse("x/app", fmt.Sprint("c", i), "main"))
	}
	old := mustStore(t, fs, Options{})
	mustPut(t, writer, oneUse("x/app", "new", "main"))
	gone, err := old.Prune(ctx, "x/app", 3)
	if err != nil || fmt.Sprint(gone) != "[c1 c0]" {
		t.Fatalf("deleted %v, %v", gone, err)
	}
	if err := writer.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if a, b := users(old), users(writer); a != "x/app@new" || b != a {
		t.Errorf("answers after it: %q, %q", a, b)
	}
	sound(t, old)
}

// An upload crossing a removal of the same commit, at each point where they
// can meet.
func TestAnUploadCrossingARemovalIsWhole(t *testing.T) {
	ctx := context.Background()
	refs := refsKey("x~app")
	for _, tc := range []struct{ name, when string }{
		{"before the upload's swap", "SWAP " + refs},
		{"while the removal deletes", ""},
	} {
		for _, whole := range []bool{false, true} {
			fs := mustFS(t)
			hook := &onceBlob{Blob: fs, before: map[string]func(){}, after: map[string]func(){}}
			up, rm := mustStore(t, fs, Options{}), mustStore(t, fs, Options{})
			remove := func() {
				var err error
				if whole {
					_, err = rm.DeleteRepo(ctx, "x/app")
				} else {
					err = rm.DeleteCommit(ctx, "x/app", "old")
				}
				if err != nil {
					t.Errorf("%s, whole %v: %v", tc.name, whole, err)
				}
			}
			mustPut(t, up, oneUse("x/app", "old", "main"))
			mustPut(t, up, oneUse("x/app", "other", "dev"))
			bundle := up.refsOf("x/app").bundle("x~app", "old")
			if tc.when != "" {
				up.blob = hook
				hook.before[tc.when] = remove
				mustPut(t, up, oneUse("x/app", "old", "main"))
			} else {
				rm.blob = hook
				done := make(chan error)
				hook.before["DEL "+bundle] = func() {
					go func() { done <- up.Put(oneUse("x/app", "old", "main")) }()
					time.Sleep(50 * time.Millisecond) // it finds the mark, and waits
				}
				remove()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			fresh := mustStore(t, fs, Options{})
			if a, b := users(up), users(fresh); a != "x/app@old" || b != a {
				t.Errorf("%s, whole %v: answers %q, %q", tc.name, whole, a, b)
			}
			sound(t, fresh)
		}
	}
}

// A repository created and deleted between the writing of a first upload's
// objects and its refs leaves no trace the upload could see.
func TestAFirstUploadCrossingAWholeLife(t *testing.T) {
	fs := mustFS(t)
	hook := &onceBlob{Blob: fs, before: map[string]func(){}, after: map[string]func(){}}
	s, other := mustStore(t, hook, Options{}), mustStore(t, fs, Options{})
	hook.before["SWAP "+refsKey("x~app")] = func() {
		mustPut(t, other, oneUse("x/app", "c0", "main"))
		if _, err := other.DeleteRepo(context.Background(), "x/app"); err != nil {
			t.Error(err)
		}
	}
	mustPut(t, s, oneUse("x/app", "c1", "main"))
	sound(t, s)
	if got := users(mustStore(t, fs, Options{})); got != "x/app@c1" {
		t.Errorf("answers %q", got)
	}
}

// A removal whose process died: its mark is in nobody's way for good, and
// what it left is removed by the next one.
func TestARemovalThatDied(t *testing.T) {
	ctx := context.Background()
	fs := mustFS(t)
	s := mustStore(t, fs, Options{Keep: 5})
	for _, c := range []string{"c0", "c1", "c2"} {
		mustPut(t, s, oneUse("x/app", c, "main"))
	}
	dead := removal{By: "gone", At: time.Now().Add(-2 * removalLease).UnixMilli()}
	edit := func(fn func(*refsFile)) {
		t.Helper()
		if err := s.editRefs(ctx, "x~app", func(r *refsFile) error { fn(r); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	edit(func(r *refsFile) {
		r.Removing, r.History = map[string]removal{"c0": dead, "c1": dead}, []string{"c2"}
	})
	if _, _, problems, _ := s.Check(ctx); len(problems) != 2 || !strings.Contains(problems[0].Issue, "not finished") {
		t.Errorf("check: %+v", problems)
	}
	mustPut(t, s, oneUse("x/app", "c1", "main"))
	keys, _ := fs.List(ctx, "x~app/")
	if r, _, _ := s.readRefs(ctx, "x~app"); len(r.Removing) != 0 || users(s) != "x/app@c1" || strings.Contains(fmt.Sprint(keys), "/c0") {
		t.Errorf("marks left %v, answers %q, stored %v", r.Removing, users(s), keys)
	}
	sound(t, s)

	whole := func(r *refsFile) {
		*r = refsFile{Repo: "x/app", Removing: map[string]removal{wholeRepo: dead}}
	}
	edit(whole)
	if got := users(s); got != "" {
		t.Errorf("a repository half deleted is answered from: %q", got)
	}
	if _, _, problems, _ := s.Check(ctx); len(problems) != 1 || !strings.Contains(problems[0].Issue, "being deleted") {
		t.Errorf("check: %+v", problems)
	}
	// An upload starts it over, and what the removal left goes.
	mustPut(t, s, oneUse("x/app", "c9", "main"))
	keys, _ = fs.List(ctx, "x~app/")
	if len(keys) != 3 || users(s) != "x/app@c9" {
		t.Errorf("after an upload: %v, answers %q", keys, users(s))
	}
	edit(whole)
	if _, err := s.DeleteRepo(ctx, "x/app"); err != nil {
		t.Errorf("deleting it again: %v", err)
	}
	if keys, _ := fs.List(ctx, "x~app/"); len(keys) != 0 {
		t.Errorf("left: %v", keys)
	}
}

// Two removals of one commit used to share a mark: the first to finish
// dropped it, an upload went ahead, and the other deleted what it had stored.
func TestTwoRemovalsAndAnUpload(t *testing.T) {
	ctx := context.Background()
	for _, second := range []string{"commit", "prune", "repository"} {
		fs := mustFS(t)
		seed := mustStore(t, fs, Options{})
		mustPut(t, seed, oneUse("x/app", "old", "main"))
		mustPut(t, seed, oneUse("x/app", "other", "dev"))
		hook := &onceBlob{Blob: fs, before: map[string]func(){}, after: map[string]func(){}}
		slow, fast, up := mustStore(t, hook, Options{}), mustStore(t, fs, Options{}), mustStore(t, fs, Options{})
		at, goOn, done := make(chan bool), make(chan bool), make(chan error, 3)
		hook.before["DEL "+seed.refsOf("x/app").bundle("x~app", "old")] = func() { at <- true; <-goOn }
		go func() { done <- slow.DeleteCommit(ctx, "x/app", "old") }()
		<-at
		if _, err := fast.Prune(ctx, "x/app", 1); err != nil {
			t.Fatal(err)
		}
		go func() {
			switch second {
			case "commit":
				if err := fast.DeleteCommit(ctx, "x/app", "old"); err != nil && !strings.HasPrefix(err.Error(), "no commit ") {
					done <- err
					return
				}
			case "repository":
				if _, err := fast.DeleteRepo(ctx, "x/app"); err != nil {
					done <- err
					return
				}
			}
			done <- up.Put(oneUse("x/app", "old", "main"))
		}()
		time.Sleep(150 * time.Millisecond) // it waits for the first
		goOn <- true
		for range 2 {
			if err := <-done; err != nil {
				t.Errorf("%s: %v", second, err)
			}
		}
		fresh := mustStore(t, fs, Options{})
		sound(t, fresh)
		if got := users(fresh); got != "x/app@old" {
			t.Errorf("%s: answers %q", second, got)
		}
	}
}

func shortLease(t *testing.T, lease, wait time.Duration) {
	l, w := removalLease, removalWait
	removalLease, removalWait = lease, wait
	t.Cleanup(func() { removalLease, removalWait = l, w })
}

// A removal that stood still for longer than its lease does not go on with
// what was uploaded since.
func TestARemovalThatWakesUpLate(t *testing.T) {
	ctx := context.Background()
	for _, whole := range []bool{false, true} {
		// No step here waits for time to pass: a slow machine changes nothing.
		shortLease(t, time.Hour, 100*time.Millisecond)
		fs := mustFS(t)
		hook := &onceBlob{Blob: fs, before: map[string]func(){}, after: map[string]func(){}}
		late, s := mustStore(t, hook, Options{}), mustStore(t, fs, Options{})
		mustPut(t, s, oneUse("x/app", "c1", "main"))
		hook.after["LIST x~app/"] = func() {
			if err := s.Put(oneUse("x/app", "c1", "main")); !errors.Is(err, errBusy) {
				t.Errorf("an upload while the mark counts: %v", err)
			}
			if err := s.editMarks(ctx, "x~app", func(r *refsFile) error {
				if len(r.Removing) == 0 {
					t.Error("no mark to let expire")
				}
				for k, m := range r.Removing {
					m.At -= 2 * removalLease.Milliseconds()
					r.Removing[k] = m
				}
				return nil
			}); err != nil {
				t.Error(err)
			}
			mustPut(t, s, oneUse("x/app", "c1", "main"))
			removalLease = time.Nanosecond // the removal finds that it is late
		}
		var err error
		if whole {
			_, err = late.DeleteRepo(ctx, "x/app")
		} else {
			err = late.DeleteCommit(ctx, "x/app", "c1")
		}
		if !errors.Is(err, errOvertaken) {
			t.Errorf("whole %v: %v", whole, err)
		}
		fresh := mustStore(t, fs, Options{})
		sound(t, fresh)
		if got := users(fresh); got != "x/app@c1" {
			t.Errorf("whole %v: answers %q", whole, got)
		}
	}
}

// noDelete fails to delete while broken is set.
type noDelete struct {
	Blob
	broken bool
}

func (b *noDelete) Delete(ctx context.Context, k string) error {
	if b.broken && !strings.HasPrefix(k, logPrefix) {
		return errBroken
	}
	return b.Blob.Delete(ctx, k)
}

// What a removal could not delete is deleted by the next retention, and a
// repository whose deletion failed can be deleted again at once.
func TestAFailedRemovalIsFinishedLater(t *testing.T) {
	ctx := context.Background()
	fs := &noDelete{Blob: mustFS(t)}
	s := mustStore(t, fs, Options{Keep: 2})
	for i := range 3 {
		mustPut(t, s, oneUse("x/app", fmt.Sprint("a", i), "main"))
	}
	fs.broken = true
	if err := s.Put(oneUse("x/app", "b", "main")); err == nil {
		t.Error("retention failed and nobody was told")
	}
	fs.broken = false
	mustPut(t, s, oneUse("x/app", "c", "main"))
	keys, _ := fs.List(ctx, "x~app/")
	if len(keys) != 5 { // refs, and two commits of two objects
		t.Errorf("stored: %v", keys)
	}
	sound(t, s)
	fs.broken = true
	if _, err := s.DeleteRepo(ctx, "x/app"); !errors.Is(err, errBroken) {
		t.Errorf("a deletion that fails: %v", err)
	}
	fs.broken = false
	if _, err := s.DeleteRepo(ctx, "x/app"); err != nil {
		t.Errorf("again: %v", err)
	}
}

// One commit uploaded with two contents at once: the one acknowledged last
// is the one stored.
func TestOneCommitWithTwoContents(t *testing.T) {
	fs := mustFS(t)
	hook := &onceBlob{Blob: fs, before: map[string]func(){}, after: map[string]func(){}}
	one, two := mustStore(t, hook, Options{}), mustStore(t, fs, Options{})
	a, b := oneUse("x/app", "c1", "main"), oneUse("x/app", "c1", "main")
	b.Refs = []Site{{Key: libF, File: "b.go"}}
	mustPut(t, two, a)
	hook.before["SWAP "+refsKey("x~app")] = func() { mustPut(t, two, b) }
	mustPut(t, one, a)
	for _, whole := range []bool{false, true} {
		s := mustStore(t, fs, Options{})
		if whole { // from the bundle, as if it had no keyed object
			keys, _ := fs.List(context.Background(), "x~app/")
			for _, k := range keys {
				if strings.HasSuffix(k, ".keys") {
					_ = fs.Delete(context.Background(), k)
				}
			}
		}
		r := s.Consumers(ConsumersRequest{Keys: []string{libF}})
		if len(r.Repos) != 1 || r.Repos[0].Sites[0].File != "a.go" {
			t.Errorf("whole %v: %+v", whole, r)
		}
	}
}

func TestRefsThatWereNeverReadableAreCounted(t *testing.T) {
	ctx := context.Background()
	fs := mustFS(t)
	s := mustStore(t, fs, Options{})
	mustPut(t, s, oneUse("x/app", "c1", "main"))
	mustPut(t, s, oneUse("x/b", "c1", "main"))
	good, _, _ := fs.Get(ctx, "x~app/refs.json", "")
	_ = fs.Put(ctx, "x~app/refs.json", []byte("{"))
	fresh := mustStore(t, fs, Options{})
	count := func() int { return fresh.Consumers(ConsumersRequest{Keys: []string{libF}}).Damaged }
	if n := count(); n != 1 {
		t.Errorf("%d damaged, want 1", n)
	}
	if err := fresh.Put(oneUse("x/app", "c2", "main")); err == nil {
		t.Error("an upload replaced refs nobody could read")
	}
	_ = fs.Put(ctx, "x~app/refs.json", good)
	_ = fresh.Refresh(ctx)
	if n := count(); n != 0 || users(fresh) != "x/app@c1 x/b@c1" {
		t.Errorf("after they are put right: %d damaged, answers %q", n, users(fresh))
	}
}

// A commit whose bundle is lost can be deleted, which is how refs that name
// it are put right.
func TestALostCommitCanBeDeleted(t *testing.T) {
	ctx := context.Background()
	s := mustStore(t, mustFS(t), Options{})
	mustPut(t, s, oneUse("x/app", "c1", "main"))
	mustPut(t, s, oneUse("x/app", "c2", "main"))
	_ = s.blob.Delete(ctx, s.refsOf("x/app").bundle("x~app", "c2"))
	if err := s.DeleteCommit(ctx, "x/app", "c2"); err != nil {
		t.Fatal(err)
	}
	sound(t, s)
	if err := s.DeleteCommit(ctx, "x/app", "c9"); err == nil || !strings.HasPrefix(err.Error(), "no commit ") {
		t.Errorf("a commit never uploaded: %v", err)
	}
}

// The re-run of an old pipeline on a detached checkout moved main back.
func TestADetachedUploadLeavesABranchThatMovedOn(t *testing.T) {
	s := mustStore(t, mustFS(t), Options{})
	mustPut(t, s, oneUse("x/app", "c1", "main"))
	mustPut(t, s, oneUse("x/app", "c2", "main"))
	mustPut(t, s, oneUse("x/app", "c1", ""))
	if got := users(s); got != "x/app@c2" {
		t.Errorf("answers %q, want main where it was", got)
	}
}

// Nor does it when the branch moves while the upload is stored.
func TestADetachedUploadCrossingItsBranch(t *testing.T) {
	fs := mustFS(t)
	hook := &onceBlob{Blob: fs, before: map[string]func(){}, after: map[string]func(){}}
	a, b := mustStore(t, hook, Options{}), mustStore(t, fs, Options{})
	mustPut(t, b, oneUse("x/app", "c1", "main"))
	hook.before["SWAP "+refsKey("x~app")] = func() { mustPut(t, b, oneUse("x/app", "c2", "main")) }
	mustPut(t, a, oneUse("x/app", "c1", ""))
	if got := users(mustStore(t, fs, Options{})); got != "x/app@c2" {
		t.Errorf("answers %q", got)
	}
}

// Of two names of one form, the first one's refs are unreadable: the second
// is found all the same, and deleting it leaves the first alone.
func TestANeighbourWithUnreadableRefs(t *testing.T) {
	ctx := context.Background()
	fs := mustFS(t)
	s := mustStore(t, fs, Options{})
	first, second := "host/kim/app", "host:kim/app"
	mustPut(t, s, oneUse(first, "c1", "main"))
	mustPut(t, s, oneUse(second, "c2", "main"))
	_ = fs.Put(ctx, refsKey(slug(first)), []byte("{"))
	mustPut(t, s, oneUse(second, "c3", "main"))
	if _, err := s.DeleteRepo(ctx, second); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteRepo(ctx, second); !errors.Is(err, errGone) {
		t.Errorf("deleting it again: %v", err)
	}
	if _, _, err := fs.Get(ctx, s.refsOf(first).bundle(slug(first), "c1"), ""); err != nil {
		t.Fatalf("the bundle of the first: %v", err)
	}
	// Deleted and uploaded again, the first is in order at once.
	s = mustStore(t, fs, Options{})
	if _, err := s.DeleteRepo(ctx, first); err != nil {
		t.Fatal(err)
	}
	mustPut(t, s, oneUse(first, "c4", "main"))
	if r := s.Consumers(ConsumersRequest{Keys: []string{libF}}); len(r.Repos) != 1 || r.Damaged != 0 {
		t.Errorf("%d repositories, %d damaged", len(r.Repos), r.Damaged)
	}
}

func TestPruningAllPassesOverOneThatIsGone(t *testing.T) {
	ctx := context.Background()
	fs := mustFS(t)
	a, b := mustStore(t, fs, Options{}), mustStore(t, fs, Options{})
	for _, r := range []string{"x/a", "x/b", "x/c"} {
		mustPut(t, a, oneUse(r, "c1", "main"))
		mustPut(t, a, oneUse(r, "c2", "main"))
	}
	_ = b.Refresh(ctx)
	if _, err := a.DeleteRepo(ctx, "x/a"); err != nil {
		t.Fatal(err)
	}
	code, out := ask(b.Handler(""), "", "/link/prune", `{"keep":1}`)
	if code != 200 || !strings.Contains(out, `"x/b":["c1"]`) || !strings.Contains(out, `"x/c":["c1"]`) {
		t.Errorf("%d %s", code, out)
	}
}

func TestRefreshKeepsAnUploadMadeMeanwhile(t *testing.T) {
	ctx := context.Background()
	fs := mustFS(t)
	hook := &onceBlob{Blob: fs, before: map[string]func(){}, after: map[string]func(){}}
	s := mustStore(t, hook, Options{})
	mustPut(t, s, oneUse("x/old", "c1", "main"))
	hook.after["LIST "] = func() { mustPut(t, s, oneUse("x/new", "c1", "main")) }
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if got := users(s); got != "x/new@c1 x/old@c1" {
		t.Errorf("a new repository during a refresh: %q", got)
	}
	// One that changes while its refs are read again.
	done := make(chan error, 1)
	hook.after["GET "+refsKey("x~old")] = func() {
		go func() { done <- s.Put(oneUse("x/old", "c2", "main")) }()
		time.Sleep(50 * time.Millisecond)
	}
	mustPut(t, mustStore(t, fs, Options{}), oneUse("x/old", "d1", "dev"))
	if err := s.RefreshChanges(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := users(s); got != "x/new@c1 x/old@c2" {
		t.Errorf("an upload during a reread: %q", got)
	}
}

func TestNamesDoNotShareAPlace(t *testing.T) {
	ctx := context.Background()
	s := mustStore(t, mustFS(t), Options{})
	names := []string{"git.example/acme/pay/api", "git.example/acme/pay~api", "git.example/acme/pay:api", "git.example/acme~pay/api", "git.example:7999/~kim/app", "git.example:7999/~kim:app"}
	for i, n := range names {
		mustPut(t, s, oneUse(n, fmt.Sprint("c", i), "main"))
	}
	fresh := mustStore(t, s.blob, Options{})
	for _, st := range []*Store{s, fresh} {
		if got := len(strings.Fields(users(st))); got != len(names) {
			t.Errorf("%d of %d repositories: %s", got, len(names), users(st))
		}
	}
	sound(t, s)
	if _, err := s.DeleteRepo(ctx, names[1]); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Prune(ctx, names[4], 1); err != nil || len(n) != 0 {
		t.Errorf("prune: %v %v", n, err)
	}
	if got := users(s); strings.Contains(got, names[1]+"@") || !strings.Contains(got, names[0]+"@c0") {
		t.Errorf("after deleting %s: %s", names[1], got)
	}
	for _, b := range []Bundle{oneUse("x/app", "refs", "main"), oneUse("x/app", "REFS", ""), oneUse("x/app", "a/b", ""), oneUse("..", "c", ""), oneUse(".", "c", ""), oneUse("/log", "c", "")} {
		if err := s.Put(b); err == nil || !isClientError(err) {
			t.Errorf("%s@%s: %v, want it refused", b.Repo, b.SHA, err)
		}
	}
}

// Two names of one form: the first has the place both would have had before
// v2.26, which an older replica finds too, and the other one of its own. It
// keeps that when the first is gone.
func TestAPlaceThatIsTaken(t *testing.T) {
	ctx := context.Background()
	fs := mustFS(t)
	s := mustStore(t, fs, Options{})
	first, second := "host:kim/app", "host/kim/app"
	mustPut(t, s, oneUse(first, "c1", "main"))
	mustPut(t, s, oneUse(second, "c1", "main"))
	for name, want := range map[string]string{first: slug(first), second: ownSlug(second)} {
		if sl, _, err := s.place(ctx, name); err != nil || sl != want {
			t.Errorf("%s is at %s, want %s (%v)", name, sl, want, err)
		}
	}
	if data, _, _ := fs.Get(ctx, s.refsOf(first).bundle(slug(first), "c1"), ""); !strings.Contains(string(data), first) {
		t.Errorf("the bundle of the first was overwritten: %s", data)
	}
	if _, err := s.DeleteRepo(ctx, first); err != nil {
		t.Fatal(err)
	}
	mustPut(t, s, oneUse(second, "c2", "main"))
	if got := users(mustStore(t, fs, Options{})); got != second+"@c2" {
		t.Errorf("answers %q", got)
	}
	sound(t, s)
}

func TestStorageThatIsAwaySaysNothing(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "store")
	fs, err := OpenFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := mustStore(t, fs, Options{})
	mustPut(t, s, oneUse("x/app", "c1", "main"))
	failed := func() bool {
		c, r, done := startReading(ctx)
		defer done()
		s.ConsumersFor(c, ConsumersRequest{Keys: []string{libF}}, nil)
		return r.first.Load() != nil
	}
	if err := os.Rename(dir, dir+".gone"); err != nil {
		t.Skip("cannot move an open store here:", err)
	}
	for _, where := range []string{"no directory", "an empty directory"} { // below a volume that is not mounted
		if !failed() {
			t.Errorf("%s: the question was answered", where)
		}
		if err := s.Refresh(ctx); err == nil {
			t.Errorf("%s: a refresh took the repositories for deleted", where)
		}
		for _, repo := range []string{"x/app", "x/new"} {
			if err := s.Put(oneUse(repo, "c2", "main")); err == nil {
				t.Errorf("%s: an upload of %s started a second store", where, repo)
			}
		}
		if n := s.Stats().Repositories; n != 1 {
			t.Errorf("%s: %d repositories left in the catalog", where, n)
		}
		_ = os.RemoveAll(dir)
		_ = os.MkdirAll(dir, 0o700)
	}
	_ = os.RemoveAll(dir)
	if err := os.Rename(dir+".gone", dir); err != nil {
		t.Fatal(err)
	}
	if failed() || users(s) != "x/app@c1" {
		t.Errorf("after it is back: %q", users(s))
	}
}

func TestAnAnswerCountsWhatIsDamaged(t *testing.T) {
	ctx := context.Background()
	for _, how := range []string{"missing", "not a bundle"} {
		fs := mustFS(t)
		s := mustStore(t, fs, Options{})
		mustPut(t, s, oneUse("x/app", "c1", "main"))
		mustPut(t, s, oneUse("x/fine", "c1", "main"))
		keys, _ := fs.List(ctx, "x~app/")
		for _, k := range keys {
			switch {
			case strings.HasSuffix(k, ".keys"):
				_ = fs.Delete(ctx, k)
			case k == s.refsOf("x/app").bundle("x~app", "c1") && how == "missing":
				_ = fs.Delete(ctx, k)
			case k == s.refsOf("x/app").bundle("x~app", "c1"):
				_ = fs.Put(ctx, k, []byte("{"))
			}
		}
		for i, st := range []*Store{s, mustStore(t, fs, Options{})} {
			r := st.Consumers(ConsumersRequest{Keys: []string{libF}})
			if len(r.Repos) != 1 || r.Searched != 1 || r.Damaged != 1 || r.Unreadable != 1 {
				t.Errorf("%s, server %d: %d repositories, %d searched, %d damaged, %d unreadable", how, i, len(r.Repos), r.Searched, r.Damaged, r.Unreadable)
			}
		}
	}
}

// A replica that has not heard that the commit it answers from is gone looks
// again, and answers from the one that replaced it.
func TestAnAnswerFromAnOldCatalog(t *testing.T) {
	ctx := context.Background()
	fs := mustFS(t)
	writer := mustStore(t, fs, Options{Keep: 1})
	mustPut(t, writer, oneUse("x/app", "c1", "main"))
	mustPut(t, writer, oneUse("x/gone", "c1", "main"))
	reader := mustStore(t, fs, Options{})
	mustPut(t, writer, oneUse("x/app", "c2", "main"))
	if _, err := writer.DeleteRepo(ctx, "x/gone"); err != nil {
		t.Fatal(err)
	}
	r := reader.Consumers(ConsumersRequest{Keys: []string{libF}})
	if len(r.Repos) != 1 || r.Repos[0].SHA != "c2" || r.Unreadable != 0 || r.Searched != 1 {
		t.Errorf("%+v", r)
	}
}

func TestBackupOfAStoreInUse(t *testing.T) {
	ctx := context.Background()
	fs := mustFS(t)
	s := mustStore(t, fs, Options{Keep: 2})
	for _, r := range []string{"x/a", "x/b", "x/c"} {
		mustPut(t, s, oneUse(r, "c1", "main"))
	}
	hook := &onceBlob{Blob: fs, before: map[string]func(){}, after: map[string]func(){}}
	hook.after["LIST "] = func() {
		for i := 2; i < 6; i++ {
			mustPut(t, s, oneUse("x/a", fmt.Sprint("c", i), "main"))
		}
	}
	hook.after["GET "+refsKey("x~b")] = func() {
		for i := 2; i < 6; i++ {
			mustPut(t, s, oneUse("x/b", fmt.Sprint("c", i), "main"))
		}
	}
	// Left by an upload that was cut short, and by somebody else.
	_ = fs.Put(ctx, "x~cut/c1.json", []byte("{}"))
	_ = fs.Put(ctx, "README", []byte("links"))
	hook.before["GET "+refsKey("x~c")] = func() {
		if _, err := s.DeleteRepo(ctx, "x/c"); err != nil {
			t.Error(err)
		}
	}
	dst := mustFS(t)
	if _, err := Copy(ctx, hook, dst); err != nil {
		t.Fatal(err)
	}
	b := mustStore(t, dst, Options{})
	if _, _, p, _ := b.Check(ctx); len(p) != 2 || p[0].Key != "README" || p[1].Key != "x~cut/refs.json" {
		t.Errorf("check of the backup: %+v", p)
	}
	if got := users(b); got != "x/a@c5 x/b@c5" {
		t.Errorf("the backup answers %q", got)
	}
	// What the source lacks is said, and the rest is copied.
	missing := s.refsOf("x/a").bundle("x~a", "c5")
	_ = fs.Delete(ctx, missing)
	dst = mustFS(t)
	if _, err := Copy(ctx, fs, dst); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("a damaged source: %v", err)
	}
	if got := users(mustStore(t, dst, Options{})); !strings.Contains(got, "x/b@c5") {
		t.Errorf("its backup answers %q", got)
	}
}

// slowBlob makes every step take a moment, a different one each time.
type slowBlob struct {
	Blob
	mu  sync.Mutex
	rng *rand.Rand
}

func (b *slowBlob) nap() {
	b.mu.Lock()
	d := time.Duration(b.rng.Intn(1500)) * time.Microsecond
	b.mu.Unlock()
	time.Sleep(d)
}
func (b *slowBlob) Get(ctx context.Context, k, e string) ([]byte, string, error) {
	b.nap()
	defer b.nap()
	return b.Blob.Get(ctx, k, e)
}
func (b *slowBlob) Put(ctx context.Context, k string, d []byte) error {
	b.nap()
	defer b.nap()
	return b.Blob.Put(ctx, k, d)
}
func (b *slowBlob) PutIf(ctx context.Context, k string, d []byte, e string) (string, error) {
	b.nap()
	defer b.nap()
	return b.Blob.PutIf(ctx, k, d, e)
}
func (b *slowBlob) Delete(ctx context.Context, k string) error {
	b.nap()
	defer b.nap()
	return b.Blob.Delete(ctx, k)
}
func (b *slowBlob) List(ctx context.Context, p string) ([]string, error) {
	b.nap()
	defer b.nap()
	return b.Blob.List(ctx, p)
}

// Replicas that upload, prune, delete and refresh at once, on storage with
// delays, leave a store in which everything named is there, and answer from
// the last upload of each branch.
func TestReplicasInEachOthersWay(t *testing.T) {
	rounds := 3
	if v := os.Getenv("LINK_STRESS"); v != "" {
		fmt.Sscan(v, &rounds)
	}
	for seed := range rounds {
		replicasRound(t, mustFS(t), int64(seed))
		if t.Failed() {
			t.Fatalf("seed %d", seed)
		}
	}
}

// serverContract is what a store on a real storage server must do. gone is
// the same server with a bucket that is not there.
func serverContract(t *testing.T, b, gone Blob) {
	t.Helper()
	blobContract(t, b)
	// Two replicas on one bucket: each sees the other's upload after a
	// refresh, and concurrent uploads to one repository lose no branch.
	replicaContract(t, mustStore(t, b, Options{Keep: 5}), mustStore(t, b, Options{Keep: 5}))
	for seed := range 3 {
		replicasRound(t, b, int64(seed))
	}
	s := mustStore(t, b, Options{})
	s.blob = gone
	if s.present(context.Background()) == nil {
		t.Error("a bucket that is gone passes for an empty one")
	}
}

func replicasRound(t *testing.T, fs Blob, seed int64) {
	ctx := context.Background()
	var stores []*Store
	for i := range 3 {
		stores = append(stores, mustStore(t, &slowBlob{Blob: fs, rng: rand.New(rand.NewSource(seed*10 + int64(i)))}, Options{Keep: 3}))
	}
	repos := []string{"x/a", "x/b"}
	var wg sync.WaitGroup
	for w := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed*100 + int64(w)))
			s := stores[w%3]
			for range 12 {
				repo := repos[rng.Intn(2)]
				sha := fmt.Sprint("c", rng.Intn(6)) // the same commits again and again
				var err error
				op := rng.Intn(10)
				switch op {
				case 0:
					_, err = s.Prune(ctx, repo, 1+rng.Intn(2))
				case 1:
					err = s.DeleteCommit(ctx, repo, sha)
				case 2:
					_, err = s.DeleteRepo(ctx, repo)
				case 3:
					err = s.Refresh(ctx)
				case 4:
					err = s.RefreshChanges(ctx)
				case 5:
					dst := mustFS(t)
					if _, err = Copy(ctx, s.blob, dst); err == nil {
						sound(t, mustStore(t, dst, Options{}))
					}
				default:
					err = s.Put(oneUse(repo, sha, fmt.Sprint("b", rng.Intn(3))))
				}
				if err != nil && !strings.HasPrefix(err.Error(), "no repository ") && !strings.HasPrefix(err.Error(), "no commit ") {
					if op > 2 || !errors.Is(err, errBusy) { // a removal may meet another
						t.Errorf("worker %d, operation %d: %v", w, op, err)
					}
				}
			}
		}()
	}
	wg.Wait()
	sound(t, stores[0])
	for _, repo := range repos {
		mustPut(t, stores[1], oneUse(repo, "last", "main"))
	}
	for i, s := range stores {
		if err := s.RefreshChanges(ctx); err != nil {
			t.Fatal(err)
		}
		if got := users(s); got != "x/a@last x/b@last" {
			t.Errorf("replica %d answers %q", i, got)
		}
	}
}
