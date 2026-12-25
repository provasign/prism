package linkserver

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	groveeng "github.com/provasign/grove/pkg/grove"
)

// scanConsumers answers a ConsumersRequest the way the server did before the
// key index: by reading every repository's bundle from the backend. The
// indexed answers must equal it.
func scanConsumers(t *testing.T, s *Store, req ConsumersRequest, allow Allow) ConsumersResponse {
	t.Helper()
	exclude := map[string]bool{}
	for _, p := range req.ExcludePackages {
		exclude[p] = true
	}
	resp := ConsumersResponse{Repos: []RepoSites{}}
	for _, b := range scanCurrent(t, s, req.Refs, allow, &resp.Unreadable) {
		skip := false
		for _, p := range b.Packages {
			skip = skip || exclude[p.Ecosystem+":"+p.Name]
		}
		if skip {
			continue
		}
		resp.Searched++
		var sites []Site
		for _, k := range req.Keys {
			for _, r := range b.Refs {
				if r.Key == k {
					sites = append(sites, r)
				}
			}
		}
		if len(sites) == 0 {
			continue
		}
		sort.SliceStable(sites, func(i, j int) bool {
			if sites[i].File != sites[j].File {
				return sites[i].File < sites[j].File
			}
			return sites[i].Line < sites[j].Line
		})
		rs := RepoSites{Repo: b.Repo, SHA: b.SHA, Ref: b.Ref, Created: b.Created, Requires: pinFor(b, req.Keys, req.Packages), Sites: sites, Format: b.Format}
		if b.Format >= 2 {
			rs.Index, rs.Coverage = b.Index, b.Coverage
			rs.Dependencies, rs.Sites = answerDependencies(b.Dependencies, sites)
		}
		resp.Repos = append(resp.Repos, rs)
	}
	return resp
}

func scanDefine(t *testing.T, s *Store, key, name string, allow Allow) ([]RepoDefs, int) {
	t.Helper()
	out, hidden := []RepoDefs{}, 0
	for _, b := range scanCurrent(t, s, nil, allow, &hidden) {
		var defs []Def
		for _, d := range b.Defs {
			last := d.Name
			if j := strings.LastIndexByte(d.Name, '.'); j >= 0 {
				last = d.Name[j+1:]
			}
			if (key != "" && d.Key == key) || (key == "" && (d.Name == name || (last == name && last != d.Name))) {
				defs = append(defs, d)
			}
		}
		if len(defs) > 0 {
			out = append(out, RepoDefs{Repo: b.Repo, SHA: b.SHA, Ref: b.Ref, Defs: defs, Format: b.Format})
		}
	}
	return out, hidden
}

// scanCurrent reads, straight from the backend, the bundle a query answers
// from for every readable repository, in repository order.
func scanCurrent(t *testing.T, s *Store, want map[string]string, allow Allow, hidden *int) []Bundle {
	t.Helper()
	ctx := context.Background()
	keys, err := s.blob.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	var out []Bundle
	for _, k := range keys {
		if !strings.HasSuffix(k, "/refs.json") {
			continue
		}
		data, _, err := s.blob.Get(ctx, k, "")
		if err != nil {
			t.Fatal(err)
		}
		var refs refsFile
		if json.Unmarshal(data, &refs) != nil {
			t.Fatalf("refs %s unreadable", k)
		}
		if allow != nil && !allow(refs.Repo) {
			*hidden++
			continue
		}
		sha := ""
		if ref := want[refs.Repo]; ref != "" {
			if sha = refs.Refs[ref]; sha == "" {
				continue
			}
		}
		for _, def := range []string{"main", "master"} {
			if sha == "" {
				sha = refs.Refs[def]
			}
		}
		if sha == "" {
			sha = refs.Latest
		}
		if sha == "" {
			continue
		}
		bd, _, err := s.blob.Get(ctx, bundleKey(refs.Repo, sha), "")
		if err != nil {
			continue
		}
		var b Bundle
		if json.Unmarshal(bd, &b) == nil {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Repo < out[j].Repo })
	return out
}

const testKeys, testNames = 30, 12

func randomBundle(rng *rand.Rand, repo int, sha, ref string) Bundle {
	b := Bundle{Format: 1 + rng.Intn(2), Repo: fmt.Sprintf("example.org/g%d/r%02d", repo%3, repo), SHA: sha, Ref: ref,
		Created:  "2026-12-24T00:00:00Z",
		Packages: []groveeng.ManifestPackage{{Ecosystem: "go", Name: fmt.Sprintf("example.org/r%02d", repo)}},
		Requires: []Require{{Ecosystem: "go", Name: "example.org/lib", Version: fmt.Sprintf("v1.%d.0", rng.Intn(4))}}}
	for i, n := 0, rng.Intn(12); i < n; i++ {
		k := rng.Intn(testKeys)
		b.Refs = append(b.Refs, Site{Key: fmt.Sprintf("go:example.org/lib#K%d", k), File: fmt.Sprintf("f%d.go", rng.Intn(4)),
			From: "main", Line: 1 + rng.Intn(50), Text: fmt.Sprintf("lib.K%d()", k)})
	}
	for i, n := 0, rng.Intn(6); i < n; i++ {
		d := rng.Intn(testNames)
		b.Defs = append(b.Defs, Def{Key: fmt.Sprintf("go:example.org/r%02d#T%d.M%d", repo, d%3, d), Kind: "method",
			Name: fmt.Sprintf("T%d.M%d", d%3, d), Signature: "func()", File: "t.go", Line: 1 + i})
	}
	return b
}

// checkAgainstScan compares every indexed answer with a full scan.
func checkAgainstScan(t *testing.T, s *Store, step string) {
	t.Helper()
	ctx := context.Background()
	allows := map[string]Allow{
		"all":  nil,
		"g0g1": func(repo string) bool { return !strings.Contains(repo, "/g2/") },
		"none": func(string) bool { return false },
	}
	reqs := []ConsumersRequest{}
	for k := 0; k < testKeys; k++ {
		reqs = append(reqs, ConsumersRequest{Keys: []string{fmt.Sprintf("go:example.org/lib#K%d", k)}})
	}
	all := ConsumersRequest{Packages: []string{"go:example.org/lib"}}
	for k := 0; k < testKeys+3; k++ { // three keys nothing mentions
		all.Keys = append(all.Keys, fmt.Sprintf("go:example.org/lib#K%d", k))
	}
	reqs = append(reqs, all,
		ConsumersRequest{Keys: all.Keys, ExcludePackages: []string{"go:example.org/r03", "go:example.org/r07", "go:example.org/zz"}},
		ConsumersRequest{Keys: all.Keys, Refs: map[string]string{"example.org/g1/r01": "release", "example.org/g2/r02": "nosuch", "example.org/g0/r03": "main"},
			ExcludePackages: []string{"go:example.org/r04"}},
		ConsumersRequest{Keys: []string{"go:example.org/lib#Missing"}})
	for name, allow := range allows {
		for i, req := range reqs {
			got, want := s.ConsumersFor(ctx, req, allow), scanConsumers(t, s, req, allow)
			if !reflect.DeepEqual(got, want) {
				g, _ := json.Marshal(got)
				w, _ := json.Marshal(want)
				t.Fatalf("%s: consumers request %d (allow %s) differs from a full scan\n got: %s\nwant: %s", step, i, name, g, w)
			}
		}
		for d := 0; d < testNames+1; d++ {
			for _, q := range [][2]string{
				{fmt.Sprintf("go:example.org/r%02d#T%d.M%d", d, d%3, d), ""},
				{"", fmt.Sprintf("T%d.M%d", d%3, d)}, {"", fmt.Sprintf("M%d", d)}} {
				got, gh := s.DefineFor(ctx, q[0], q[1], allow)
				want, wh := scanDefine(t, s, q[0], q[1], allow)
				if !reflect.DeepEqual(got, want) || gh != wh {
					g, _ := json.Marshal(got)
					w, _ := json.Marshal(want)
					t.Fatalf("%s: define %q (allow %s) differs from a full scan (hidden %d, want %d)\n got: %s\nwant: %s", step, q, name, gh, wh, g, w)
				}
			}
		}
	}
}

// Every answer from the key index equals a full scan of the stored bundles:
// through uploads, new commits, other branches, a re-upload of the same
// commit, deletions, retention, a second replica, and a cache too small to
// hold more than one bundle.
func TestIndexedAnswersMatchAFullScan(t *testing.T) {
	for _, cache := range []int{0, 1} {
		t.Run(fmt.Sprintf("cache=%d", cache), func(t *testing.T) {
			ctx := context.Background()
			blob, _ := OpenFS(t.TempDir())
			s, err := OpenStore(ctx, blob, Options{Keep: 3, CacheBytes: cache})
			if err != nil {
				t.Fatal(err)
			}
			replica, _ := OpenStore(ctx, blob, Options{CacheBytes: cache})
			rng := rand.New(rand.NewSource(7))
			put := func(b Bundle) {
				t.Helper()
				if err := s.Put(b); err != nil {
					t.Fatal(err)
				}
			}
			branch := func(i int) string { return []string{"main", "main", "master", "dev", ""}[i%5] }
			for i := 0; i < 40; i++ {
				put(randomBundle(rng, i, fmt.Sprintf("a%039d", i), branch(i)))
			}
			checkAgainstScan(t, s, "first uploads")
			if err := replica.Refresh(ctx); err != nil {
				t.Fatal(err)
			}
			checkAgainstScan(t, replica, "replica after refresh")

			for i := 0; i < 40; i += 3 { // new commits
				put(randomBundle(rng, i, fmt.Sprintf("b%039d", i), branch(i)))
			}
			put(randomBundle(rng, 1, fmt.Sprintf("c%039d", 1), "release")) // another branch: main stays
			put(randomBundle(rng, 5, fmt.Sprintf("c%039d", 5), "main"))    // a dev-only repository gets a main
			checkAgainstScan(t, s, "new commits")

			put(randomBundle(rng, 2, fmt.Sprintf("a%039d", 2), branch(2))) // the same commit, other content
			checkAgainstScan(t, s, "same commit re-uploaded")

			for round := 0; round < 4; round++ { // past retention (keep 3)
				put(randomBundle(rng, 8, fmt.Sprintf("d%038d%d", 8, round), "main"))
			}
			if _, err := s.DeleteRepo(ctx, "example.org/g0/r09"); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteCommit(ctx, "example.org/g0/r06", fmt.Sprintf("b%039d", 6)); err != nil {
				t.Fatal(err)
			}
			checkAgainstScan(t, s, "after deletions")
			if err := replica.RefreshChanges(ctx); err != nil {
				t.Fatal(err)
			}
			replica.Warm(ctx)
			checkAgainstScan(t, replica, "replica after deletions")

			st := s.Stats()
			if st.Indexed == 0 || st.IndexKeys == 0 {
				t.Fatalf("nothing indexed: %+v", st)
			}
			if cache > 0 && st.CachedBundles > 1 {
				t.Fatalf("cache of %d byte(s) holds %d bundles", cache, st.CachedBundles)
			}
		})
	}
}

// The index is not left holding a repository's old keys: after every
// repository is deleted it is empty.
func TestIndexForgetsDeletedRepositories(t *testing.T) {
	ctx := context.Background()
	blob, _ := OpenFS(t.TempDir())
	s, _ := OpenStore(ctx, blob, Options{})
	rng := rand.New(rand.NewSource(3))
	var repos []string
	for i := 0; i < 25; i++ {
		b := randomBundle(rng, i, fmt.Sprintf("a%039d", i), "main")
		repos = append(repos, b.Repo)
		if err := s.Put(b); err != nil {
			t.Fatal(err)
		}
		if err := s.Put(randomBundle(rng, i, fmt.Sprintf("b%039d", i), "main")); err != nil {
			t.Fatal(err)
		}
		s.Warm(ctx)
	}
	if st := s.Stats(); st.Indexed != 25 {
		t.Fatalf("indexed %d repositories, want 25", st.Indexed)
	}
	for _, r := range repos {
		if _, err := s.DeleteRepo(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if st := s.Stats(); st.Indexed != 0 || st.IndexKeys != 0 || st.CachedBundles != 0 || st.CachedBytes != 0 {
		t.Fatalf("after deleting everything: %+v", st)
	}
}

// countingBlob counts whole-bundle reads, and ranged reads with their bytes.
type countingBlob struct {
	Blob
	bundles, ranges, rangeBytes atomic.Int64
}

func (c *countingBlob) Get(ctx context.Context, key, tag string) ([]byte, string, error) {
	if strings.HasSuffix(key, ".json") && !strings.HasSuffix(key, "/refs.json") {
		c.bundles.Add(1)
	}
	return c.Blob.Get(ctx, key, tag)
}

func (c *countingBlob) GetRange(ctx context.Context, key string, off, n int64) ([]byte, error) {
	c.ranges.Add(1)
	c.rangeBytes.Add(n)
	return c.Blob.GetRange(ctx, key, off, n)
}

// A query reads no bundle: for each repository that mentions the key it
// reads the key's range and the bundle's head from the keyed object, however
// many repositories are stored and however large their bundles are.
func TestQueryReadsOnlyRepositoriesWithHits(t *testing.T) {
	ctx := context.Background()
	fs, _ := OpenFS(t.TempDir())
	blob := &countingBlob{Blob: fs}
	s, _ := OpenStore(ctx, blob, Options{CacheBytes: 1})
	for i := 0; i < 200; i++ {
		b := Bundle{Format: 1, Repo: fmt.Sprintf("example.org/r%03d", i), SHA: "c1", Ref: "main",
			Refs: []Site{{Key: fmt.Sprintf("go:example.org/lib#Only%d", i), File: "a.go", Line: 1}}}
		for d := 0; d < 200; d++ { // bulk the query must not read
			b.Defs = append(b.Defs, Def{Key: fmt.Sprintf("go:example.org/r%03d#F%d", i, d), Kind: "function",
				Name: fmt.Sprintf("F%d", d), Signature: "func F()", File: "f.go", Line: d + 1})
		}
		if i%100 == 7 {
			b.Refs = append(b.Refs, Site{Key: "go:example.org/lib#Shared", File: "b.go", Line: 2})
		}
		if err := s.Put(b); err != nil {
			t.Fatal(err)
		}
	}
	// One repository also has a release branch, and uses forty keys.
	rel := Bundle{Format: 1, Repo: "example.org/r007", SHA: "c2", Ref: "release"}
	var forty []string
	for k := 0; k < 40; k++ {
		forty = append(forty, fmt.Sprintf("go:example.org/lib#Many%d", k))
		rel.Refs = append(rel.Refs, Site{Key: forty[k], File: "m.go", Line: k + 1})
	}
	if err := s.Put(rel); err != nil {
		t.Fatal(err)
	}
	// A second server on the same store: nothing in memory from uploads.
	s, _ = OpenStore(ctx, blob, Options{CacheBytes: 1})
	s.Warm(ctx)
	branch := ConsumersRequest{Keys: forty, Refs: map[string]string{"example.org/r007": "release"}}
	if resp := s.ConsumersFor(ctx, branch, nil); len(resp.Repos) != 1 || len(resp.Repos[0].Sites) != 40 || resp.Repos[0].SHA != "c2" {
		t.Fatalf("forty keys on another branch: %+v", resp)
	}
	if resp := s.ConsumersFor(ctx, ConsumersRequest{Keys: forty}, nil); len(resp.Repos) != 0 {
		t.Fatalf("the default branch does not use those keys: %+v", resp.Repos)
	}
	if n := blob.bundles.Load(); n != 0 {
		t.Fatalf("a query for another branch, naming forty keys, read %d whole bundles", n)
	}
	blob.bundles.Store(0)
	blob.ranges.Store(0)
	blob.rangeBytes.Store(0)
	resp := s.ConsumersFor(ctx, ConsumersRequest{Keys: []string{"go:example.org/lib#Shared"}}, nil)
	if len(resp.Repos) != 2 || resp.Searched != 200 {
		t.Fatalf("answer: %d repositories of %d searched, want 2 of 200", len(resp.Repos), resp.Searched)
	}
	if n := blob.bundles.Load(); n != 0 {
		t.Fatalf("the query read %d whole bundles", n)
	}
	if n, bytes := blob.ranges.Load(), blob.rangeBytes.Load(); n != 4 || bytes > 2000 {
		t.Fatalf("the query made %d ranged reads of %d bytes; want 4 (sites and head of 2 repositories), small", n, bytes)
	}
	defs, _ := s.DefineFor(ctx, "", "F17", nil)
	if len(defs) != 200 {
		t.Fatalf("define by name: %d repositories, want 200", len(defs))
	}
	if n := blob.bundles.Load(); n != 0 {
		t.Fatalf("define read %d whole bundles", n)
	}
	blob.ranges.Store(0)
	if resp := s.ConsumersFor(ctx, ConsumersRequest{Keys: []string{"go:example.org/lib#Nobody"}}, nil); len(resp.Repos) != 0 || resp.Searched != 200 {
		t.Fatalf("answer for an unused key: %+v", resp)
	}
	if n := blob.ranges.Load() + blob.bundles.Load(); n != 0 {
		t.Fatalf("a key nothing mentions made %d reads", n)
	}
}

// Queries stay correct while uploads move the catalog under them.
func TestQueriesDuringUploads(t *testing.T) {
	ctx := context.Background()
	blob, _ := OpenFS(t.TempDir())
	s, _ := OpenStore(ctx, blob, Options{CacheBytes: 4096})
	// Repositories 0..19 always mention Stable; the churn rewrites 20..39.
	for i := 0; i < 40; i++ {
		b := Bundle{Format: 1, Repo: fmt.Sprintf("example.org/r%02d", i), SHA: "c0", Ref: "main"}
		if i < 20 {
			b.Refs = []Site{{Key: "go:example.org/lib#Stable", File: "a.go", Line: 1}}
		}
		if err := s.Put(b); err != nil {
			t.Fatal(err)
		}
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for n := 1; ; n++ {
			select {
			case <-stop:
				return
			default:
			}
			i := 20 + n%20
			_ = s.Put(Bundle{Format: 1, Repo: fmt.Sprintf("example.org/r%02d", i), SHA: fmt.Sprintf("c%d", n), Ref: "main",
				Refs: []Site{{Key: fmt.Sprintf("go:example.org/lib#Churn%d", n%5), File: "a.go", Line: n}}})
		}
	}()
	for q := 0; q < 300; q++ {
		resp := s.ConsumersFor(ctx, ConsumersRequest{Keys: []string{"go:example.org/lib#Stable"}}, nil)
		if len(resp.Repos) != 20 {
			close(stop)
			wg.Wait()
			t.Fatalf("query %d: %d repositories mention Stable, want 20", q, len(resp.Repos))
		}
	}
	close(stop)
	wg.Wait()
	checkStable := s.ConsumersFor(ctx, ConsumersRequest{Keys: []string{"go:example.org/lib#Stable"}}, nil)
	if checkStable.Searched != 40 {
		t.Fatalf("searched %d, want 40", checkStable.Searched)
	}
}

// "*" stays inside one path segment; "**" covers subgroups. A pattern that
// worked before means the same now.
func TestRepositoryPatterns(t *testing.T) {
	for _, c := range []struct {
		pattern, repo string
		want          bool
	}{
		{"*", "gitlab.com/acme/payments/api", true},
		{"gitlab.com/acme/*", "gitlab.com/acme/app", true},
		{"gitlab.com/acme/*", "gitlab.com/acme/payments/api", false},
		{"gitlab.com/acme/**", "gitlab.com/acme/app", true},
		{"gitlab.com/acme/**", "gitlab.com/acme/payments/api", true},
		{"gitlab.com/acme/**", "gitlab.com/acme/payments/core/ledger", true},
		{"gitlab.com/acme/**", "gitlab.com/acme", false},
		{"gitlab.com/acme/**", "gitlab.com/acmeco/app", false},
		{"gitlab.com/acme/**", "gitlab.com/other/app", false},
		{"gitlab.com/acme/**/api", "gitlab.com/acme/payments/api", true},
		{"gitlab.com/acme/**/api", "gitlab.com/acme/payments/core/api", true},
		{"gitlab.com/acme/**/api", "gitlab.com/acme/api", false},
		{"gitlab.com/acme/**/api", "gitlab.com/acme/payments/web", false},
		{"gitlab.com/*/pay-*", "gitlab.com/acme/pay-core", true},
		{"gitlab.com/acme/pay-*/**", "gitlab.com/acme/pay-core/api", true},
		{"gitlab.com/acme/pay-*/**", "gitlab.com/acme/ledger/api", false},
	} {
		if got := matchAny([]string{c.pattern}, c.repo); got != c.want {
			t.Errorf("pattern %q, repository %q: %v, want %v", c.pattern, c.repo, got, c.want)
		}
	}
}

// A keyed object that is gone or damaged is not an error: the answer comes
// from the bundle, and a restart writes the keyed object again.
func TestAnswersSurviveALostKeyedObject(t *testing.T) {
	ctx := context.Background()
	fs, _ := OpenFS(t.TempDir())
	s, _ := OpenStore(ctx, fs, Options{})
	rng := rand.New(rand.NewSource(11))
	for i := 0; i < 12; i++ {
		if err := s.Put(randomBundle(rng, i, fmt.Sprintf("a%039d", i), "main")); err != nil {
			t.Fatal(err)
		}
	}
	keyed := func() []string {
		all, _ := fs.List(ctx, "")
		var out []string
		for _, k := range all {
			if strings.HasSuffix(k, ".keys") {
				out = append(out, k)
			}
		}
		return out
	}
	objs := keyed()
	if len(objs) != 12 {
		t.Fatalf("%d keyed objects for 12 uploads: %v", len(objs), objs)
	}
	for i, k := range objs {
		switch i % 3 {
		case 0:
			_ = fs.Delete(ctx, k)
		case 1:
			_ = fs.Put(ctx, k, []byte("PLK1 not a table"))
		}
	}
	checkAgainstScan(t, s, "keyed objects lost under a running server")
	restarted, _ := OpenStore(ctx, fs, Options{})
	checkAgainstScan(t, restarted, "after a restart")
	if _, _, problems, err := restarted.Check(ctx); err != nil || len(problems) > 0 {
		t.Fatalf("check: %v %v", problems, err)
	}
	// Retention and deletion take the keyed objects with the bundles.
	if _, err := s.DeleteRepo(ctx, "example.org/g0/r00"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCommit(ctx, "example.org/g1/r01", fmt.Sprintf("a%039d", 1)); err != nil {
		t.Fatal(err)
	}
	for _, k := range keyed() {
		if strings.Contains(k, "~r00/") || strings.Contains(k, "~r01/") {
			t.Fatalf("keyed object left behind: %s", k)
		}
	}
}

// Two keys with one hash share a range; each query still gets only its own.
func TestKeyedObjectRoundTrip(t *testing.T) {
	ix := parseBundle([]byte(`{"format":2,"repo":"example.org/app","sha":"c1","ref":"main","created":"2026-12-24T00:00:00Z",
	  "requires":[{"ecosystem":"go","name":"example.org/lib","version":"v1.0.0"}],
	  "refs":[{"key":"go:example.org/lib#A","file":"b.go","from":"f","line":2},{"key":"go:example.org/lib#B","file":"a.go","from":"g","line":9},
	          {"key":"go:example.org/lib#A","file":"a.go","from":"f","line":1}],
	  "defs":[{"key":"go:example.org/app#T.M","kind":"method","name":"T.M","file":"t.go","line":3},
	          {"key":"go:example.org/app#M","kind":"function","name":"M","file":"m.go","line":1}]}`))
	obj, tab := buildKeys(ix)
	got, head, err := readKeys(obj)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, tab) {
		t.Fatalf("table read back differs:\n%+v\n%+v", got, tab)
	}
	if head.Repo != "example.org/app" || len(head.Requires) != 1 || head.Refs != nil || head.Defs != nil {
		t.Fatalf("head: %+v", head)
	}
	off, n, ok := tab.find(keyHash(kindName, "M"))
	if !ok {
		t.Fatal("name M not in the table")
	}
	var defs []Def
	if err := json.Unmarshal(obj[off:off+n], &defs); err != nil || len(defs) != 2 {
		t.Fatalf("declarations named M: %s %v", obj[off:off+n], err)
	}
	if _, _, ok := tab.find(keyHash(kindRef, "go:example.org/lib#C")); ok {
		t.Fatal("a key the bundle does not mention is in the table")
	}
	for _, cut := range []int{0, 3, 11, len(obj) / 2} {
		if _, _, err := readKeys(obj[:cut]); err == nil && cut < int(tab.headOff+tab.headLen) {
			t.Fatalf("a keyed object cut at %d bytes was accepted", cut)
		}
	}
}
