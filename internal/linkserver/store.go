package linkserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Store keeps one bundle per repository and commit, and a small refs object
// per repository mapping each branch to the commit last uploaded from it.
// A commit's bundle never changes meaning; only refs move.
//
// Queries are answered from memory: the catalog of every repository's refs
// is loaded at open and refreshed (Refresh, or Run in the background). A key
// index (keyindex.go) says which repositories mention a key, so a query
// reads only those bundles, and the bundles read are cached by commit up to
// Options.CacheBytes. A replica sees its own uploads at once and other
// replicas' after the next refresh.
type Store struct {
	blob       Blob
	keep       int
	cacheBytes int
	tick       atomic.Int64  // cache use clock
	ranges     rangeCache    // ranges read from keyed objects (keys.go)
	reads      chan struct{} // bounds ranged reads in flight

	storageDown atomic.Bool // health.go

	mu      sync.RWMutex
	repos   map[string]*repoEntry // slug -> refs
	bundles map[string]*indexed   // object key -> parsed bundle
	cached  int                   // stored size of the bundles in memory
	// The catalog as a sorted list, replaced when it changes.
	list   []*repoEntry
	listOK bool
	// Repository ids for the key index: never reused for another slug.
	// byID is the catalog by id, nil for a deleted repository.
	ids     map[string]uint32
	slugs   []string
	byID    []*repoEntry
	idx     keyIndex
	indexed int // repositories whose default bundle is in the index

	// Change log state (refresh.go).
	fullEvery time.Duration
	logMu     sync.Mutex
	logSeen   map[string]bool
	lastFull  time.Time

	// refsMu serialises refs edits inside this process, so one replica is
	// safe even on a store without conditional writes; across replicas,
	// compare-and-swap on the store does it.
	refsMu sync.Map // slug -> *sync.Mutex
}

func (s *Store) lockRefs(repo string) func() {
	m, _ := s.refsMu.LoadOrStore(slug(repo), &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// repoEntry is one repository in the catalog. It is replaced, not edited,
// when its refs change; only sum is set later.
type repoEntry struct {
	slug string
	id   uint32
	refs refsFile
	etag string
	cur  string                  // object key of the default bundle, "" when none
	sum  atomic.Pointer[summary] // of cur, once read
	once sync.Mutex              // one reader builds sum; the others wait for it
}

// indexed is a parsed bundle with lookup maps holding positions in its
// Refs and Defs, not copies: a 1,000-repository store held each site three
// times before (2.7 GB for 198 MB of bundles in the load test).
type indexed struct {
	size   int
	digest string       // of the stored bytes
	used   atomic.Int64 // cache use clock at the last read
	bundle Bundle
	byKey  map[string][]int32 // site key -> Refs positions
	defs   map[string][]int32 // declaration key -> Defs positions
	byName map[string][]int32 // qualified name, and its last segment -> Defs positions
}

func (ix *indexed) sites(key string) []Site {
	pos := ix.byKey[key]
	out := make([]Site, len(pos))
	for i, p := range pos {
		out[i] = ix.bundle.Refs[p]
	}
	return out
}

func (ix *indexed) defsAt(pos []int32) []Def {
	out := make([]Def, len(pos))
	for i, p := range pos {
		out[i] = ix.bundle.Defs[p]
	}
	return out
}

// Options tune a Store.
type Options struct {
	// Keep is how many commits per repository retention keeps, newest
	// first; commits a branch points at are always kept. 0 keeps all.
	Keep int
	// FullRefresh is how often Run re-reads every repository's refs; in
	// between it reads only the repositories the change log names.
	// 0 means 10 minutes.
	FullRefresh time.Duration
	// CacheBytes caps the bundles held in memory, by their stored size.
	// Memory in use is several times that (about 3 to 4.5 times in the
	// load test). 0 means no cap.
	CacheBytes int
}

// DefaultKeep is the retention default: 20 commits per repository.
const DefaultKeep = 20

// Open returns a store on a filesystem directory, creating it, with the
// default retention.
func Open(dir string) (*Store, error) {
	b, err := OpenFS(dir)
	if err != nil {
		return nil, err
	}
	return OpenStore(context.Background(), b, Options{Keep: DefaultKeep})
}

// OpenStore returns a store on any backend and loads its catalog.
func OpenStore(ctx context.Context, b Blob, o Options) (*Store, error) {
	// The limit is shared: a quarter for whole bundles, which take about
	// four times their stored size in memory, the rest for ranges.
	bundleCap, rangeCap := o.CacheBytes/4, o.CacheBytes-o.CacheBytes/4
	if o.CacheBytes > 0 && bundleCap == 0 {
		bundleCap = 1
	}
	s := &Store{blob: b, keep: o.Keep, cacheBytes: bundleCap, ranges: rangeCache{max: rangeCap}, reads: make(chan struct{}, maxStoreReads),
		repos: map[string]*repoEntry{}, bundles: map[string]*indexed{}, ids: map[string]uint32{},
		fullEvery: o.FullRefresh, logSeen: map[string]bool{},
		idx: keyIndex{one: map[uint64]uint32{}}}
	if err := s.Refresh(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func slug(repo string) string {
	var b strings.Builder
	for _, r := range repo {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('~')
		}
	}
	return b.String()
}

func refsKey(repo string) string        { return slug(repo) + "/refs.json" }
func bundleKey(repo, sha string) string { return slug(repo) + "/" + slug(sha) + ".json" }

type refsFile struct {
	Repo   string            `json:"repo"`
	Refs   map[string]string `json:"refs"`   // branch -> sha
	Latest string            `json:"latest"` // sha of the most recent upload
	// History lists uploaded commits, newest first; retention trims it.
	History []string `json:"history,omitempty"`
	// Digests holds, per commit in History, a digest of the bundle as last
	// uploaded. A commit can be uploaded again with other content (the
	// pipeline re-run with a newer Prism); the digest is how another
	// replica learns that the bundle it holds is no longer the stored one.
	Digests map[string]string `json:"digests,omitempty"`
}

// Describe names the backend and the number of repositories.
func (s *Store) Describe() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return fmt.Sprintf("%d repositories in %s", len(s.repos), s.blob.Describe())
}

// Warm indexes every repository's default bundle that is not yet in the
// key index, sixty-four at a time, so the first queries after a start or a
// refresh do not wait on the backend. It reads the start of each bundle's
// keyed object; a bundle without one is read whole and gets one.
func (s *Store) Warm(ctx context.Context) {
	list, _ := s.entries()
	sem := make(chan struct{}, 64)
	var wg sync.WaitGroup
	for _, e := range list {
		if ctx.Err() != nil {
			break
		}
		if e.cur == "" || e.sum.Load() != nil {
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(e *repoEntry) {
			defer func() { <-sem; wg.Done() }()
			s.summaryOf(ctx, e)
		}(e)
	}
	wg.Wait()
}

// Put stores a bundle and moves its branch to it. The refs update is a
// compare-and-swap, retried when another writer moved them first.
func (s *Store) Put(b Bundle) error { return s.PutContext(context.Background(), b) }

// PutContext is Put with a context.
func (s *Store) PutContext(ctx context.Context, b Bundle) error {
	if b.Repo == "" || b.SHA == "" {
		return errors.New("bundle needs repo and sha")
	}
	if b.Dirty {
		return errors.New("bundle was exported from a tree with uncommitted changes; its sha does not describe it")
	}
	if b.Format > FormatVersion {
		return fmt.Errorf("bundle format %d is newer than this server accepts (up to %d); upgrade the link server", b.Format, FormatVersion)
	}
	if err := b.validate(); err != nil {
		return err
	}
	if slug(b.Repo)+"/" == logPrefix {
		return fmt.Errorf("repository name %q is reserved", b.Repo)
	}
	key := bundleKey(b.Repo, b.SHA)
	if b.Ref == "" {
		// A detached-HEAD upload (most CI checkouts) of a commit already
		// stored from a branch keeps that branch: the commit is the same,
		// and answers name the branch they come from.
		if data, _, err := s.blob.Get(ctx, key, ""); err == nil {
			var prev struct {
				Ref string `json:"ref"`
			}
			if json.Unmarshal(data, &prev) == nil {
				b.Ref = prev.Ref
			}
		}
	}
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	// The bundle and its keyed object are written together, both before
	// refs: once refs name this upload's digest, readers look for the keyed
	// object. It is named by that digest, so writing it disturbs no reader
	// of an earlier upload of the same commit.
	ix := indexBundle(b, data)
	b.Refs, b.Defs = nil, nil // ix has them; the rest of b is small
	var sm *summary
	keyed := make(chan error, 1)
	keyed <- nil
	if ix != nil {
		if obj, tab := buildKeys(ix); obj != nil {
			kk := keysKey(b.Repo, b.SHA, ix.digest)
			<-keyed
			go func() { keyed <- s.blob.Put(ctx, kk, obj) }()
			sm = summarise(&ix.bundle, tab, kk, nil)
		} else {
			sm = summarise(&ix.bundle, nil, "", ix)
		}
	}
	err = s.blob.Put(ctx, key, data)
	if kerr := <-keyed; err == nil {
		err = kerr
	}
	if err != nil {
		return err
	}
	var refs refsFile
	var etag, prevDigest string
	unlock, locked := s.lockRefs(b.Repo), true
	defer func() {
		if locked {
			unlock()
		}
	}()
	for attempt := 0; ; attempt++ {
		cur, tag, err := s.blob.Get(ctx, refsKey(b.Repo), "")
		refs = refsFile{}
		switch {
		case errors.Is(err, ErrNotFound):
			tag = ""
		case err != nil:
			return err
		default:
			if json.Unmarshal(cur, &refs) != nil {
				return fmt.Errorf("refs for %s are unreadable; run prism link-server check", b.Repo)
			}
			if refs.Repo != "" && refs.Repo != b.Repo {
				return fmt.Errorf("repository name %q is stored under the same key as %q; rename one with --repo", b.Repo, refs.Repo)
			}
		}
		refs.Repo = b.Repo
		if refs.Refs == nil {
			refs.Refs = map[string]string{}
		}
		if b.Ref != "" {
			refs.Refs[b.Ref] = b.SHA
		}
		refs.Latest = b.SHA
		refs.History = append([]string{b.SHA}, without(refs.History, b.SHA)...)
		if refs.Digests == nil {
			refs.Digests = map[string]string{}
		}
		prevDigest = refs.Digests[b.SHA]
		refs.Digests[b.SHA] = etagOf(data)
		out, _ := json.MarshalIndent(refs, "", "  ")
		etag, err = s.blob.PutIf(ctx, refsKey(b.Repo), out, tag)
		if err == nil {
			break
		}
		if !errors.Is(err, ErrConflict) || attempt >= 20 {
			return err
		}
		time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
	}
	// The bundle is in hand: index it now, so the first query after an
	// upload does not read it back. An upload of another branch leaves the
	// default commit's summary alone. The bundle itself is kept in memory
	// only when it has no keyed object to answer from.
	s.mu.Lock()
	s.uncacheLocked(key)
	s.setEntryLocked(slug(b.Repo), refs, etag, key != defaultKey(refs))
	if e := s.repos[slug(b.Repo)]; ix != nil {
		if sm.tab == nil {
			ix.used.Store(s.tick.Add(1))
			s.bundles[key] = ix
			s.cached += ix.size
			s.evictLocked(key)
		}
		if e.cur == key && e.sum.Load() == nil {
			s.indexLocked(e, sm)
		}
	}
	s.mu.Unlock()
	s.note(ctx, slug(b.Repo))
	if prevDigest != "" && prevDigest != etagOf(data) {
		// The commit was uploaded before with other content. A replica
		// still answering from that keyed object falls back to the bundle.
		_ = s.blob.Delete(ctx, keysKey(b.Repo, b.SHA, prevDigest))
	}
	unlock() // retention edits refs under the same lock
	locked = false
	if s.keep > 0 {
		if _, err := s.prune(ctx, b.Repo, s.keep, false); err != nil {
			return fmt.Errorf("stored, but retention failed: %w", err)
		}
	}
	return nil
}

func without(list []string, x string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}

// refsOf returns a repository's refs from the catalog.
func (s *Store) refsOf(repo string) refsFile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if e := s.repos[slug(repo)]; e != nil {
		return e.refs
	}
	return refsFile{}
}

// Prune deletes a repository's commits beyond the newest keep that no
// branch points at, and returns the commits it deleted. Bundles stored
// before history was recorded (v1.3.x) are listed from the backend and
// counted as oldest.
func (s *Store) Prune(ctx context.Context, repo string, keep int) ([]string, error) {
	return s.prune(ctx, repo, keep, true)
}

// prune is Prune; unlisted says whether bundles the history does not name
// go too. After an upload they must not: another upload's bundle is stored
// before its history entry is, by this replica or by another, and looks the
// same until then.
func (s *Store) prune(ctx context.Context, repo string, keep int, unlisted bool) ([]string, error) {
	if keep <= 0 {
		return nil, nil
	}
	refs := s.refsOf(repo)
	if refs.Repo == "" {
		return nil, fmt.Errorf("no repository %q", repo)
	}
	pinned := map[string]bool{}
	for _, sha := range refs.Refs {
		pinned[sha] = true
	}
	pinned[refs.Latest] = true
	order := append([]string{}, refs.History...)
	inHistory := map[string]bool{}
	for _, sha := range order {
		inHistory[sha] = true
	}
	keys, err := s.blob.List(ctx, slug(repo)+"/")
	if err != nil {
		return nil, err
	}
	keyed := map[string][]string{} // commit slug -> its keyed objects
	for _, k := range keys {
		name := strings.TrimPrefix(k, slug(repo)+"/")
		if c, ok := keysOfCommit(name); ok {
			keyed[c] = append(keyed[c], k)
		}
		if name == "refs.json" || !strings.HasSuffix(name, ".json") {
			continue
		}
		if sha := strings.TrimSuffix(name, ".json"); unlisted && !inHistory[sha] {
			order = append(order, sha) // pre-history bundle: oldest
		}
	}
	var deleted []string
	kept := 0
	for _, sha := range order {
		if pinned[sha] {
			continue
		}
		if kept < keep-countPinned(pinned) {
			kept++
			continue
		}
		if err := s.blob.Delete(ctx, bundleKey(repo, sha)); err != nil {
			return deleted, err
		}
		for _, k := range keyed[slug(sha)] {
			_ = s.blob.Delete(ctx, k)
		}
		deleted = append(deleted, sha)
	}
	if len(deleted) > 0 {
		if err := s.editRefs(ctx, repo, func(r *refsFile) {
			for _, sha := range deleted {
				r.History = without(r.History, sha)
				delete(r.Digests, sha)
			}
		}); err != nil {
			return deleted, err
		}
	}
	return deleted, nil
}

func countPinned(p map[string]bool) int {
	n := 0
	for sha := range p {
		if sha != "" {
			n++
		}
	}
	return n
}

// editRefs applies fn to a repository's refs with compare-and-swap.
func (s *Store) editRefs(ctx context.Context, repo string, fn func(*refsFile)) error {
	defer s.lockRefs(repo)()
	for attempt := 0; ; attempt++ {
		cur, tag, err := s.blob.Get(ctx, refsKey(repo), "")
		if err != nil {
			return err
		}
		var r refsFile
		if err := json.Unmarshal(cur, &r); err != nil {
			return err
		}
		fn(&r)
		out, _ := json.MarshalIndent(r, "", "  ")
		etag, err := s.blob.PutIf(ctx, refsKey(repo), out, tag)
		if err == nil {
			s.mu.Lock()
			s.setEntryLocked(slug(repo), r, etag, true)
			s.mu.Unlock()
			s.note(ctx, slug(repo))
			return nil
		}
		if !errors.Is(err, ErrConflict) || attempt >= 20 {
			return err
		}
		time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
	}
}

// DeleteRepo removes everything stored for a repository.
func (s *Store) DeleteRepo(ctx context.Context, repo string) (int, error) {
	keys, err := s.blob.List(ctx, slug(repo)+"/")
	if err != nil {
		return 0, err
	}
	if len(keys) == 0 {
		return 0, fmt.Errorf("no repository %q", repo)
	}
	// refs last, so a crash leaves a repository that still lists commits.
	sort.SliceStable(keys, func(i, j int) bool {
		return !strings.HasSuffix(keys[i], "/refs.json") && strings.HasSuffix(keys[j], "/refs.json")
	})
	for _, k := range keys {
		if err := s.blob.Delete(ctx, k); err != nil {
			return 0, err
		}
	}
	s.mu.Lock()
	s.dropEntryLocked(slug(repo))
	s.mu.Unlock()
	s.note(ctx, slug(repo))
	return len(keys), nil
}

// DeleteCommit removes one commit's bundle. Branches that pointed at it
// are removed too, so answers fall back to the repository's other branches
// or its latest remaining upload.
func (s *Store) DeleteCommit(ctx context.Context, repo, sha string) error {
	if _, _, err := s.blob.Get(ctx, bundleKey(repo, sha), ""); err != nil {
		return fmt.Errorf("no commit %s in %q", sha, repo)
	}
	if err := s.editRefs(ctx, repo, func(r *refsFile) {
		for ref, v := range r.Refs {
			if v == sha {
				delete(r.Refs, ref)
			}
		}
		r.History = without(r.History, sha)
		delete(r.Digests, sha)
		if r.Latest == sha {
			r.Latest = ""
			if len(r.History) > 0 {
				r.Latest = r.History[0]
			}
		}
	}); err != nil {
		return err
	}
	if keys, err := s.blob.List(ctx, slug(repo)+"/"); err == nil {
		for _, k := range keys {
			if c, ok := keysOfCommit(strings.TrimPrefix(k, slug(repo)+"/")); ok && c == slug(sha) {
				_ = s.blob.Delete(ctx, k)
			}
		}
	}
	return s.blob.Delete(ctx, bundleKey(repo, sha))
}

// Problem is one integrity finding from Check.
type Problem struct {
	Repo, Key, Issue string
}

// Check reads every stored object and reports refs that point at missing
// or unreadable bundles, unreadable refs, and bundles stored under the
// wrong repository.
func (s *Store) Check(ctx context.Context) (repos, bundles int, problems []Problem, err error) {
	keys, err := s.blob.List(ctx, "")
	if err != nil {
		return 0, 0, nil, err
	}
	byRepo := map[string][]string{}
	for _, k := range keys {
		if strings.HasPrefix(k, logPrefix) {
			continue
		}
		sl, name, ok := strings.Cut(k, "/")
		if !ok || strings.Contains(name, "/") {
			problems = append(problems, Problem{Key: k, Issue: "object outside the store layout"})
			continue
		}
		byRepo[sl] = append(byRepo[sl], name)
	}
	for sl, names := range byRepo {
		data, _, gerr := s.blob.Get(ctx, sl+"/refs.json", "")
		var r refsFile
		if gerr != nil || json.Unmarshal(data, &r) != nil || r.Repo == "" {
			problems = append(problems, Problem{Key: sl + "/refs.json", Issue: "refs missing or unreadable"})
			continue
		}
		repos++
		stored := map[string]bool{}
		for _, n := range names {
			if _, keyed := keysOfCommit(n); keyed || n == "refs.json" {
				continue
			}
			bundles++
			sha := strings.TrimSuffix(n, ".json")
			stored[sha] = true
			bd, _, berr := s.blob.Get(ctx, sl+"/"+n, "")
			var b Bundle
			switch {
			case berr != nil || json.Unmarshal(bd, &b) != nil:
				problems = append(problems, Problem{Repo: r.Repo, Key: sl + "/" + n, Issue: "bundle unreadable"})
			case b.Repo != r.Repo || slug(b.SHA) != sha:
				problems = append(problems, Problem{Repo: r.Repo, Key: sl + "/" + n, Issue: fmt.Sprintf("bundle is %s@%s", b.Repo, b.SHA)})
			}
		}
		for ref, sha := range r.Refs {
			if !stored[slug(sha)] {
				problems = append(problems, Problem{Repo: r.Repo, Key: sl + "/refs.json", Issue: fmt.Sprintf("branch %s points at missing commit %s", ref, sha)})
			}
		}
		if r.Latest != "" && !stored[slug(r.Latest)] {
			problems = append(problems, Problem{Repo: r.Repo, Key: sl + "/refs.json", Issue: "latest points at missing commit " + r.Latest})
		}
	}
	sort.Slice(problems, func(i, j int) bool { return problems[i].Key < problems[j].Key })
	return repos, bundles, problems, nil
}

// Copy copies every object from src to dst: backup, restore, and moving a
// store between backends. It returns the number of objects copied.
func Copy(ctx context.Context, src, dst Blob) (int, error) {
	keys, err := src.List(ctx, "")
	if err != nil {
		return 0, err
	}
	// Bundles before refs, so a partial copy never has refs pointing at
	// commits it lacks.
	sort.SliceStable(keys, func(i, j int) bool {
		return !strings.HasSuffix(keys[i], "/refs.json") && strings.HasSuffix(keys[j], "/refs.json")
	})
	n := 0
	for _, k := range keys {
		if strings.HasPrefix(k, logPrefix) {
			continue // change markers describe the source's recent uploads, not its content
		}
		data, _, err := src.Get(ctx, k, "")
		if err != nil {
			return n, fmt.Errorf("%s: %w", k, err)
		}
		if err := dst.Put(ctx, k, data); err != nil {
			return n, fmt.Errorf("%s: %w", k, err)
		}
		n++
	}
	return n, nil
}

// Stats is what the metrics endpoint reports about the store.
type Stats struct {
	Repositories, CachedBundles, CachedBytes int
	// Indexed is how many repositories' default bundles are in the key
	// index, and IndexKeys how many distinct keys and names it holds.
	Indexed, IndexKeys int
}

func (s *Store) Stats() Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ranged := s.ranges.stats()
	return Stats{Repositories: len(s.repos), CachedBundles: len(s.bundles), CachedBytes: s.cached + ranged,
		Indexed: s.indexed, IndexKeys: len(s.idx.one)}
}

// Allow reports whether a caller may read a repository; nil allows all.
type Allow func(repo string) bool

func (s *Store) load(ctx context.Context, key string) *indexed {
	s.mu.RLock()
	ix := s.bundles[key]
	s.mu.RUnlock()
	if ix != nil {
		ix.used.Store(s.tick.Add(1))
		return ix
	}
	data, _, err := s.blob.Get(ctx, key, "")
	if err != nil {
		noteReadError(ctx, err)
		return nil
	}
	if ix = parseBundle(data); ix == nil {
		return nil
	}
	ix.used.Store(s.tick.Add(1))
	s.mu.Lock()
	if have := s.bundles[key]; have != nil {
		s.mu.Unlock()
		return have // another query read it first
	}
	s.bundles[key] = ix
	s.cached += ix.size
	s.evictLocked(key)
	s.mu.Unlock()
	return ix
}

// parseBundle reads a stored bundle and builds its lookup maps; nil when
// it is not a bundle.
func parseBundle(data []byte) *indexed {
	var b Bundle
	if json.Unmarshal(data, &b) != nil {
		return nil
	}
	return indexBundle(b, data)
}

// indexBundle is parseBundle for a bundle in hand; data is its JSON.
func indexBundle(b Bundle, data []byte) *indexed {
	ix := &indexed{size: len(data), digest: etagOf(data), bundle: b, byKey: map[string][]int32{}, defs: map[string][]int32{}, byName: map[string][]int32{}}
	// Repeated strings (keys, files, enclosing symbols) share one copy.
	intern := map[string]string{}
	in := func(v string) string {
		if c, ok := intern[v]; ok {
			return c
		}
		intern[v] = v
		return v
	}
	for i := range ix.bundle.Refs {
		r := &ix.bundle.Refs[i]
		r.Key, r.File, r.From = in(r.Key), in(r.File), in(r.From)
		ix.byKey[r.Key] = append(ix.byKey[r.Key], int32(i))
	}
	for i := range ix.bundle.Defs {
		d := &ix.bundle.Defs[i]
		d.File, d.Kind = in(d.File), in(d.Kind)
		ix.defs[d.Key] = append(ix.defs[d.Key], int32(i))
		ix.byName[d.Name] = append(ix.byName[d.Name], int32(i))
		if j := strings.LastIndexByte(d.Name, '.'); j >= 0 {
			ix.byName[d.Name[j+1:]] = append(ix.byName[d.Name[j+1:]], int32(i))
		}
	}
	return ix
}

// ConsumersRequest asks who references keys.
type ConsumersRequest struct {
	Keys []string `json:"keys"`
	// ExcludePackages: "ecosystem:name" of packages the asker already
	// covers locally (its own, and its linked checkouts'). A repository
	// declaring one is skipped, so a site is not reported twice.
	ExcludePackages []string `json:"excludePackages,omitempty"`
	// Refs picks a branch per repository; others use their default.
	Refs map[string]string `json:"refs,omitempty"`
	// Packages are the asker's own packages ("ecosystem:name", as its
	// manifests declare them). A consumer's requirement on one of them is
	// its pin, also where the symbol key's package and the manifest's
	// artifact are named differently (jvm:com.acme.lib vs maven:com.acme:lib).
	Packages []string `json:"packages,omitempty"`
}

// RepoSites is one repository's answer.
type RepoSites struct {
	Repo     string `json:"repo"`
	SHA      string `json:"sha"`
	Ref      string `json:"ref,omitempty"`
	Created  string `json:"created"`
	Requires string `json:"requires,omitempty"` // the pin on the asked-about package, as written
	Sites    []Site `json:"sites"`
	// Format is the bundle format of the upload. A site of an upload
	// below 5 has no Reached, whatever leads to it.
	Format int `json:"format,omitempty"`
	// Format 2 bundles: the dependency instances the sites go to (a
	// site's Dep is 1-based into this list, not the bundle's), the index
	// snapshot and the repository's reference-site coverage. Absent for
	// format 0 and 1: Requires is then all that is known.
	Dependencies []Dependency   `json:"dependencies,omitempty"`
	Index        *IndexIdentity `json:"index,omitempty"`
	Coverage     []Coverage     `json:"coverage,omitempty"`
}

// ConsumersResponse lists the repositories that reference the keys, and how
// many repositories were searched, so "none found" is distinguishable from
// "none uploaded". Unreadable counts repositories the caller's credential
// may not read: they were not searched, and the answer is incomplete.
type ConsumersResponse struct {
	Repos      []RepoSites `json:"repos"`
	Searched   int         `json:"searched"`
	Unreadable int         `json:"unreadable,omitempty"`
	// Boundaries is set when the request names a boundary key.
	Boundaries *BoundaryCoverage `json:"boundaries,omitempty"`
}

// BoundaryCoverage says how far an answer about a boundary key reaches. A
// server from before format 3 does not send it, and holds no boundaries.
type BoundaryCoverage struct {
	// Without counts the searched repositories whose upload is in a
	// format from before the asked kind of boundary was recorded (below 3
	// for HTTP, below 4 for gRPC): they cannot answer.
	Without int `json:"without"`
}

// Consumers answers a ConsumersRequest from every stored repository.
func (s *Store) Consumers(req ConsumersRequest) ConsumersResponse {
	return s.ConsumersFor(context.Background(), req, nil)
}

// ConsumersFor answers from the repositories allow permits.
func (s *Store) ConsumersFor(ctx context.Context, req ConsumersRequest, allow Allow) ConsumersResponse {
	exclude := map[string]bool{}
	for _, p := range req.ExcludePackages {
		exclude[p] = true
	}
	resp := ConsumersResponse{Repos: []RepoSites{}}
	hashes := make([]uint64, len(req.Keys))
	for i, k := range req.Keys {
		hashes[i] = keyHash(kindRef, k)
	}
	picks, direct, searched, hidden, formats := s.candidates(ctx, req.Refs, allow, exclude, hashes)
	resp.Searched, resp.Unreadable = searched, hidden
	// The newest format a requested key needs: an upload in an older one
	// was made before that kind of boundary was recorded.
	need := 0
	for _, k := range req.Keys {
		if f := keyFormat(k); f > need {
			need = f
		}
	}
	if need > 0 {
		resp.Boundaries = &BoundaryCoverage{}
		for f := 0; f < need && f < len(formats); f++ {
			resp.Boundaries.Without += formats[f]
		}
	}
	count := func(format int) {
		resp.Searched++
		if format < need && resp.Boundaries != nil {
			resp.Boundaries.Without++
		}
	}
	// A repository asked about on another branch is not in the index.
direct:
	for _, p := range direct {
		if p.sm = s.keyedSummary(ctx, p.keys); p.sm != nil {
			if p.sm.excluded(exclude) {
				continue
			}
			count(p.sm.format)
			for _, h := range hashes {
				if p.sm.has(h) {
					picks = append(picks, p)
					break
				}
			}
			continue
		}
		ix := s.load(ctx, p.key)
		if ix == nil {
			continue
		}
		for _, pkg := range ix.bundle.Packages {
			if exclude[pkg.Ecosystem+":"+pkg.Name] {
				continue direct
			}
		}
		count(ix.bundle.Format)
		picks = append(picks, p)
	}
	if len(direct) > 0 {
		sort.SliceStable(picks, func(i, j int) bool { return picks[i].repo < picks[j].repo })
	}
	answers := make([]*RepoSites, len(picks))
	inParallel(len(picks), func(i int) { answers[i] = s.repoSites(ctx, picks[i], req) })
	for _, rs := range answers {
		if rs != nil {
			resp.Repos = append(resp.Repos, *rs)
		}
	}
	return resp
}

// repoSites is one repository's answer to req, nil when it has no site.
// It reads the matching ranges of the bundle's keyed object, or the bundle
// when that is not possible.
func (s *Store) repoSites(ctx context.Context, p pick, req ConsumersRequest) *RepoSites {
	var head *Bundle
	sites, keyed := s.keyedSites(ctx, p.sm, req.Keys)
	if keyed && len(sites) == 0 {
		return nil // the hash matched another key
	}
	if keyed {
		head, keyed = s.keyedHead(ctx, p.sm)
	}
	if !keyed {
		ix := s.load(ctx, p.key)
		if ix == nil {
			return nil
		}
		head, sites = &ix.bundle, nil
		for _, k := range req.Keys {
			sites = append(sites, ix.sites(k)...)
		}
		if len(sites) == 0 {
			return nil
		}
	}
	sites = expandSites(sites)
	sort.SliceStable(sites, func(i, j int) bool {
		if sites[i].File != sites[j].File {
			return sites[i].File < sites[j].File
		}
		return sites[i].Line < sites[j].Line
	})
	rs := &RepoSites{
		Repo: head.Repo, SHA: head.SHA, Ref: head.Ref, Created: head.Created,
		Requires: pinFor(*head, req.Keys, req.Packages), Sites: sites, Format: head.Format,
	}
	if head.Format >= 2 {
		rs.Index, rs.Coverage = head.Index, head.Coverage
		rs.Dependencies, rs.Sites = answerDependencies(head.Dependencies, sites)
	}
	return rs
}

// answerDependencies re-indexes sites' instances into the list of those
// they use, so an answer carries only what it names.
func answerDependencies(all []Dependency, sites []Site) ([]Dependency, []Site) {
	var out []Dependency
	pos := map[int]int{}
	for i := range sites {
		d := sites[i].Dep
		if d <= 0 || d > len(all) {
			sites[i].Dep = 0
			continue
		}
		p, ok := pos[d]
		if !ok {
			out = append(out, all[d-1])
			p = len(out)
			pos[d] = p
		}
		sites[i].Dep = p
	}
	return out, sites
}

func pinFor(b Bundle, keys, askerPackages []string) string {
	own := map[string]bool{}
	for _, p := range askerPackages {
		own[p] = true
	}
	// The longest matching module path provides a Go package
	// (example.com/a/b over example.com/a), whichever is listed first.
	best := -1
	for i, req := range b.Requires {
		match := own[req.Ecosystem+":"+req.Name]
		for _, k := range keys {
			eco, rest, _ := strings.Cut(k, ":")
			pkg, _, _ := strings.Cut(rest, "#")
			if eco == req.Ecosystem && (pkg == req.Name || (eco == "go" && strings.HasPrefix(pkg, req.Name+"/"))) {
				match = true
			}
		}
		if match && (best < 0 || len(req.Name) > len(b.Requires[best].Name)) {
			best = i
		}
	}
	if best < 0 {
		return ""
	}
	req := b.Requires[best]
	pin := strings.TrimSpace(req.Name + " " + req.Version)
	if req.Local {
		pin += ", built against a local checkout when uploaded"
	}
	return pin
}

// RepoDefs is where one repository declares a key.
type RepoDefs struct {
	Repo string `json:"repo"`
	SHA  string `json:"sha"`
	Ref  string `json:"ref,omitempty"`
	Defs []Def  `json:"defs"`
	// Format is the bundle format of the upload. A served boundary of an
	// upload below 5 has no Reaches, whatever its handler calls.
	Format int `json:"format,omitempty"`
}

// Define returns the declarations of key across repositories.
func (s *Store) Define(key string) []RepoDefs {
	out, _ := s.DefineFor(context.Background(), key, "", nil)
	return out
}

// DefineName returns the declarations whose qualified name, or last name
// segment, is name: for a caller that has a name but no package for it.
func (s *Store) DefineName(name string) []RepoDefs {
	out, _ := s.DefineFor(context.Background(), "", name, nil)
	return out
}

// DefineFor answers Define (key) or DefineName (name) from the
// repositories allow permits, and counts those it hid.
func (s *Store) DefineFor(ctx context.Context, key, name string, allow Allow) ([]RepoDefs, int) {
	h := keyHash(kindDef, key)
	if key == "" {
		h = keyHash(kindName, name)
	}
	picks, _, _, hidden, _ := s.candidates(ctx, nil, allow, nil, []uint64{h})
	answers := make([]*RepoDefs, len(picks))
	inParallel(len(picks), func(i int) {
		p := picks[i]
		if defs, keyed := s.keyedDefs(ctx, p.sm, key, name); keyed {
			if len(defs) > 0 {
				answers[i] = &RepoDefs{Repo: p.sm.repo, SHA: p.sm.sha, Ref: p.sm.ref, Defs: defs, Format: p.sm.format}
			}
			return
		}
		ix := s.load(ctx, p.key)
		if ix == nil {
			return
		}
		pos := ix.defs[key]
		if key == "" {
			pos = ix.byName[name]
		}
		if defs := ix.defsAt(pos); len(defs) > 0 {
			answers[i] = &RepoDefs{Repo: ix.bundle.Repo, SHA: ix.bundle.SHA, Ref: ix.bundle.Ref, Defs: defs, Format: ix.bundle.Format}
		}
	})
	out := []RepoDefs{}
	for _, rd := range answers {
		if rd != nil {
			out = append(out, *rd)
		}
	}
	return out, hidden
}
