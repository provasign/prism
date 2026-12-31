package linkserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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
	bigLoads   gate          // whole bundles over smallObject being read
	answers    gate          // large answers in the works, by stored size (answers.go)
	expansions gate          // folded sites being written out, by size

	storageDown atomic.Bool // health.go
	damaged     sync.Map    // object keys found missing or unreadable, for the log
	badRefs     sync.Map    // places whose refs are unreadable and were never read
	// Log receives what the store finds wrong with itself; nil discards.
	Log *slog.Logger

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
	refsMu sync.Map // place -> *sync.Mutex; lockRefs

	repairs   sync.Map    // repairTarget -> repairJob
	repairing atomic.Bool // one bounded repair pass per store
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
		bigLoads: gate{max: maxBigLoads}, answers: gate{max: maxAnswer}, expansions: gate{max: maxAnswer},
		repos: map[string]*repoEntry{}, bundles: map[string]*indexed{}, ids: map[string]uint32{},
		fullEvery: o.FullRefresh, logSeen: map[string]bool{},
		idx: keyIndex{one: map[uint64]uint32{}}}
	if err := s.Refresh(ctx); err != nil {
		return nil, err
	}
	return s, nil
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
	s.warmSummaries(ctx)
	s.repairPending(ctx)
}

func (s *Store) warmSummaries(ctx context.Context) {
	list, _ := s.entries()
	sem := make(chan struct{}, 64)
	var wg sync.WaitGroup
	for _, e := range list {
		if ctx.Err() != nil {
			break
		}
		sm := e.sum.Load()
		if e.cur == "" || sm != nil && !sm.retryHeader {
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(e *repoEntry) {
			defer func() { <-sem; wg.Done() }()
			if sm != nil {
				s.retryHeader(ctx, e)
				return
			}
			s.summaryOf(ctx, e)
		}(e)
	}
	wg.Wait()
}

// Problem is one integrity finding from Check.
type Problem struct {
	Repo, Key, Issue string
}

// Check reads published bundles and reports refs that point at missing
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
		if r.leaving() {
			problems = append(problems, Problem{Repo: r.Repo, Key: sl + "/refs.json", Issue: "the repository is being deleted; if nothing is deleting it now, delete it again"})
			continue
		}
		for c, m := range r.Removing {
			if !m.live() {
				problems = append(problems, Problem{Repo: r.Repo, Key: sl + "/refs.json", Issue: fmt.Sprintf("the deletion of commit %s was not finished; prune finishes it", c)})
			}
		}
		repos++
		stored := map[string]bool{}
		for _, n := range names {
			if _, beside := besideCommit(n); beside || n == "refs.json" {
				continue
			}
			sha, ok := objectCommit(n)
			if !ok {
				problems = append(problems, Problem{Repo: r.Repo, Key: sl + "/" + n, Issue: "unknown object"})
				continue
			}
			if r.bundle(sl, sha) != sl+"/"+n || !r.names(sha) && (len(r.History) > 0 || strings.Contains(n, "=")) {
				continue // staged or superseded
			}
			bundles++
			stored[sha] = true
			bd, _, berr := s.blob.Get(ctx, sl+"/"+n, "")
			var b Bundle
			switch {
			case berr != nil || json.Unmarshal(bd, &b) != nil:
				problems = append(problems, Problem{Repo: r.Repo, Key: sl + "/" + n, Issue: "bundle unreadable"})
			case b.Repo != r.Repo || slug(b.SHA) != sha:
				problems = append(problems, Problem{Repo: r.Repo, Key: sl + "/" + n, Issue: fmt.Sprintf("bundle is %s@%s", b.Repo, b.SHA)})
			case !matchesDigest(bd, r.Digests[sha]):
				problems = append(problems, Problem{Repo: r.Repo, Key: sl + "/" + n, Issue: "bundle digest mismatch"})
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
		for _, sha := range r.History {
			if !stored[slug(sha)] {
				problems = append(problems, Problem{Repo: r.Repo, Key: r.bundle(sl, sha), Issue: "history points at missing commit " + sha})
			}
		}
	}
	sort.Slice(problems, func(i, j int) bool { return problems[i].Key < problems[j].Key })
	return repos, bundles, problems, nil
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
	data, leave, err := s.readBundle(ctx, key)
	if err != nil {
		noteReadError(ctx, key, err)
		return nil
	}
	defer leave()
	if ix = parseBundle(data); ix == nil {
		noteReadError(ctx, key, errNotABundle)
		return nil
	}
	if _, name, ok := strings.Cut(key, "/"); ok && strings.Contains(name, "=") && name != strings.TrimPrefix(objectKey("", ix.bundle.SHA, ix.digest), "/") {
		noteReadError(ctx, key, errNotABundle)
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

var errNotABundle = errors.New("the stored object is not a bundle")

// smallObject is the size up to which a bundle is read without waiting.
const smallObject = 1 << 20

// maxBigLoads is how many larger ones are read and parsed at once: each
// takes several times its size while it is.
const maxBigLoads = 2

// readBundle reads a stored bundle. leave is to be called when it is parsed.
func (s *Store) readBundle(ctx context.Context, key string) (data []byte, leave func(), err error) {
	data, err = s.blob.GetRange(ctx, key, 0, smallObject)
	if err != nil || len(data) < smallObject {
		return data, func() {}, err
	}
	if leave, err = s.bigLoads.enter(ctx, 1); err != nil {
		return nil, nil, err
	}
	if data, _, err = s.blob.Get(ctx, key, ""); err != nil {
		leave()
		return nil, nil, err
	}
	return data, leave, nil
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
	ix := &indexed{size: len(data), digest: bundleDigest(data), bundle: b, byKey: map[string][]int32{}, defs: map[string][]int32{}, byName: map[string][]int32{}}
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
	// Folded says the asker reads Site.Also: the sites of a heavily used
	// symbol are then sent as they are stored, one record per file, instead
	// of one per line.
	Folded bool `json:"folded,omitempty"`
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
	// Damaged is how many of the Unreadable are so because the server's
	// storage does not have what they uploaded.
	Damaged int `json:"damaged,omitempty"`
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
func (s *Store) ConsumersFor(ctx context.Context, req ConsumersRequest, allow Allow) (resp ConsumersResponse) {
	req.Keys = distinct(req.Keys)
	damaged := s.settled(ctx, func(ctx context.Context) { resp = s.consumers(ctx, req, allow) })
	resp.Damaged = damaged
	resp.Unreadable += damaged
	return resp
}

func (s *Store) consumers(ctx context.Context, req ConsumersRequest, allow Allow) ConsumersResponse {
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
		var err error
		p.sm, err = s.keyedSummary(ctx, p.keys)
		_, name, _ := strings.Cut(p.key, "/")
		sha, _ := objectCommit(name)
		if p.sm != nil && p.sm.repo == p.repo && p.sm.sha == sha {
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
		p.sm = nil
		ix := s.load(ctx, p.key)
		if ix == nil {
			continue
		}
		if err == nil || badIndex(err) {
			s.requestRepair(p.key, ix.bundle.SHA)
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
	var size int64
	for _, p := range picks {
		size += p.storedSize(hashes)
	}
	if !admitAnswer(ctx, s, size) {
		return resp
	}
	answers := make([]repoAnswer, len(picks))
	inParallel(len(picks), func(i int) { answers[i] = s.sitesIn(ctx, picks[i], req) })
	for _, a := range answers {
		if a.lost {
			resp.Searched-- // counted by its summary, and then not there
		} else if a.found {
			resp.Repos = append(resp.Repos, a.RepoSites)
		}
	}
	if !req.Folded && admitExpansion(ctx, s, resp.Repos) {
		for i := range resp.Repos {
			resp.Repos[i].expand()
		}
	}
	return resp
}

// repoAnswer is what one repository has to say to a request.
type repoAnswer struct {
	RepoSites
	found bool // it has a site
	lost  bool // the bundle could not be read
}

// sitesIn reads one repository's answer to req: the matching ranges of
// the bundle's keyed object, or the bundle when that is not possible. What it
// returns holds on to neither.
func (s *Store) sitesIn(ctx context.Context, p pick, req ConsumersRequest) repoAnswer {
	sites, keyed := s.keyedSites(ctx, p.sm, req.Keys)
	if keyed && len(sites) == 0 {
		return repoAnswer{} // the hash matched another key
	}
	if keyed {
		if head, ok := s.keyedHead(ctx, p.sm); ok {
			return repoAnswer{RepoSites: answerOf(head, sites, req), found: true}
		}
	}
	ix := s.load(ctx, p.key)
	if ix == nil {
		return repoAnswer{lost: true}
	}
	sites = nil
	for _, k := range req.Keys {
		sites = append(sites, ix.sites(k)...)
	}
	if len(sites) == 0 {
		return repoAnswer{}
	}
	return repoAnswer{RepoSites: answerOf(&ix.bundle, sites, req), found: true}
}

func answerOf(head *Bundle, sites []Site, req ConsumersRequest) RepoSites {
	sortSites(sites)
	rs := RepoSites{
		Repo: head.Repo, SHA: head.SHA, Ref: head.Ref, Created: head.Created,
		Requires: pinFor(*head, req.Keys, req.Packages), Sites: sites, Format: head.Format,
	}
	if head.Format >= 2 {
		rs.Index, rs.Coverage = head.Index, head.Coverage
		rs.Dependencies, rs.Sites = answerDependencies(head.Dependencies, sites)
	}
	return rs
}

// expand writes folded sites out, one for each line.
func (rs *RepoSites) expand() {
	if sites := expandSites(rs.Sites); len(sites) > len(rs.Sites) {
		sortSites(sites)
		rs.Sites = sites
	}
}

func sortSites(sites []Site) {
	sort.SliceStable(sites, func(i, j int) bool {
		if sites[i].File != sites[j].File {
			return sites[i].File < sites[j].File
		}
		return sites[i].Line < sites[j].Line
	})
}

func distinct(list []string) []string {
	seen := make(map[string]bool, len(list))
	out := make([]string, 0, len(list))
	for _, v := range list {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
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
	out, _, _ := s.DefineFor(context.Background(), key, "", nil)
	return out
}

// DefineName returns the declarations whose qualified name, or last name
// segment, is name: for a caller that has a name but no package for it.
func (s *Store) DefineName(name string) []RepoDefs {
	out, _, _ := s.DefineFor(context.Background(), "", name, nil)
	return out
}

// DefineFor answers Define (key) or DefineName (name) from the
// repositories allow permits. unreadable counts those not searched: hidden
// by allow, and the damaged ones, whose upload the storage does not have.
func (s *Store) DefineFor(ctx context.Context, key, name string, allow Allow) (out []RepoDefs, unreadable, damaged int) {
	a := s.defineAll(ctx, []defQuery{{key, name}}, allow)[0]
	return a.Repos, a.Unreadable, a.Damaged
}

// DefineMany is DefineFor for several keys.
func (s *Store) DefineMany(ctx context.Context, keys []string, allow Allow) map[string]DefineAnswer {
	keys = distinct(keys)
	queries := make([]defQuery, len(keys))
	for i, k := range keys {
		queries[i].key = k
	}
	out := make(map[string]DefineAnswer, len(keys))
	for i, a := range s.defineAll(ctx, queries, allow) {
		out[keys[i]] = a
	}
	return out
}

type defQuery struct{ key, name string } // by name when key is ""

func (q defQuery) hash() uint64 {
	if q.key == "" {
		return keyHash(kindName, q.name)
	}
	return keyHash(kindDef, q.key)
}

func (s *Store) defineAll(ctx context.Context, queries []defQuery, allow Allow) []DefineAnswer {
	out := make([]DefineAnswer, len(queries))
	damaged := s.settled(ctx, func(ctx context.Context) {
		picks := make([][]pick, len(queries))
		var size int64
		for i, q := range queries {
			if ctx.Err() != nil {
				return
			}
			h := []uint64{q.hash()}
			picks[i], _, _, out[i].Unreadable, _ = s.candidates(ctx, nil, allow, nil, h)
			for _, p := range picks[i] {
				size += p.storedSize(h)
			}
		}
		if !admitAnswer(ctx, s, size) {
			return
		}
		for i, q := range queries {
			if ctx.Err() != nil {
				return
			}
			out[i].Repos = s.define(ctx, q.key, q.name, picks[i])
		}
	})
	for i := range out {
		if out[i].Repos == nil {
			out[i].Repos = []RepoDefs{}
		}
		out[i].Damaged = damaged
		out[i].Unreadable += damaged
	}
	return out
}

func (s *Store) define(ctx context.Context, key, name string, picks []pick) []RepoDefs {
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
	return out
}
