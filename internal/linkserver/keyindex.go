package linkserver

import (
	"context"
	"sort"
)

// A query used to read every repository's bundle, so the server held all of
// them in memory. The key index says which repositories mention a key, so a
// query reads only those, and the bundle cache can be bounded.
//
// It indexes each repository's default commit (main, else master, else the
// latest upload): the one Prism's commands ask about. A query that names
// another branch for a repository reads that bundle directly.
//
// The index holds 64-bit hashes, not keys. A collision makes a query read
// one bundle that turns out to have no match; the answer is always taken
// from the bundle itself.

const multiFlag = 1 << 31

// keyIndex maps a key hash to the repositories that mention it. Most keys
// are mentioned by one repository, whose id is stored inline; the rest
// point at a list.
type keyIndex struct {
	one   map[uint64]uint32 // hash -> repository id, or multiFlag|slot
	multi [][]uint32
	free  []uint32
}

// add records that repository id mentions h. A repository is added once
// per hash: its summary lists each hash once, and the old summary is
// removed before a new one is added. Lists are kept sorted, so a name that
// every repository declares ("main", "get") costs a binary search and one
// move per change, not a scan.
func (x *keyIndex) add(h uint64, id uint32) {
	v, ok := x.one[h]
	switch {
	case !ok:
		x.one[h] = id
	case v&multiFlag == 0:
		if v == id {
			return
		}
		pair := []uint32{v, id}
		if id < v {
			pair[0], pair[1] = id, v
		}
		var slot uint32
		if n := len(x.free); n > 0 {
			slot, x.free = x.free[n-1], x.free[:n-1]
			x.multi[slot] = pair
		} else {
			slot = uint32(len(x.multi))
			x.multi = append(x.multi, pair)
		}
		x.one[h] = multiFlag | slot
	default:
		slot := v &^ multiFlag
		list := x.multi[slot]
		i := sort.Search(len(list), func(i int) bool { return list[i] >= id })
		if i < len(list) && list[i] == id {
			return
		}
		list = append(list, 0)
		copy(list[i+1:], list[i:])
		list[i] = id
		x.multi[slot] = list
	}
}

func (x *keyIndex) remove(h uint64, id uint32) {
	v, ok := x.one[h]
	switch {
	case !ok:
	case v&multiFlag == 0:
		if v == id {
			delete(x.one, h)
		}
	default:
		slot := v &^ multiFlag
		list := x.multi[slot]
		i := sort.Search(len(list), func(i int) bool { return list[i] >= id })
		if i == len(list) || list[i] != id {
			return
		}
		list = append(list[:i], list[i+1:]...)
		if len(list) == 1 {
			x.one[h] = list[0]
			x.multi[slot] = nil
			x.free = append(x.free, slot)
			return
		}
		x.multi[slot] = list
	}
}

// each calls fn with every repository id that mentions h.
func (x *keyIndex) each(h uint64, fn func(id uint32)) {
	v, ok := x.one[h]
	switch {
	case !ok:
	case v&multiFlag == 0:
		fn(v)
	default:
		for _, id := range x.multi[v&^multiFlag] {
			fn(id)
		}
	}
}

// Kinds of indexed key. A reference key and a declaration key are the same
// string, so the kind is mixed into the hash.
const (
	kindRef  uint64 = 0x9e3779b97f4a7c15
	kindDef  uint64 = 0xc2b2ae3d27d4eb4f
	kindName uint64 = 0x165667b19e3779f9
)

// summary is what the server keeps of a repository's default bundle when
// the bundle itself is not in memory.
type summary struct {
	hashes   []uint64 // sorted, distinct: every key and name the bundle mentions
	packages []string // "ecosystem:name" the repository declares
	repo     string   // as the bundle names itself
	sha, ref string
	format   int // the bundle's format: below 3 it has no boundaries
	// The bundle's keyed object (keys.go), when it has one: tab locates
	// each hash's items in the object named keys.
	tab         *keyTable
	keys        string
	retryHeader bool // using the bundle after a transient index read failure
}

func (sm *summary) has(h uint64) bool {
	i := sort.Search(len(sm.hashes), func(i int) bool { return sm.hashes[i] >= h })
	return i < len(sm.hashes) && sm.hashes[i] == h
}

func (sm *summary) excluded(exclude map[string]bool) bool {
	if len(exclude) == 0 {
		return false
	}
	for _, p := range sm.packages {
		if exclude[p] {
			return true
		}
	}
	return false
}

// summarise describes a bundle; tab and keys are its keyed object, nil
// and "" when it has none.
func summarise(head *Bundle, tab *keyTable, keys string, ix *indexed) *summary {
	sm := &summary{repo: head.Repo, sha: head.SHA, ref: head.Ref, format: head.Format, tab: tab, keys: keys}
	for _, p := range head.Packages {
		sm.packages = append(sm.packages, p.Ecosystem+":"+p.Name)
	}
	if tab != nil {
		sm.hashes = tab.hashes
		return sm
	}
	sm.hashes = make([]uint64, 0, len(ix.byKey)+len(ix.defs)+len(ix.byName))
	for k := range ix.byKey {
		sm.hashes = append(sm.hashes, keyHash(kindRef, k))
	}
	for k := range ix.defs {
		sm.hashes = append(sm.hashes, keyHash(kindDef, k))
	}
	for k := range ix.byName {
		sm.hashes = append(sm.hashes, keyHash(kindName, k))
	}
	sort.Slice(sm.hashes, func(i, j int) bool { return sm.hashes[i] < sm.hashes[j] })
	out := sm.hashes[:0]
	for i, h := range sm.hashes {
		if i == 0 || h != sm.hashes[i-1] {
			out = append(out, h)
		}
	}
	sm.hashes = out
	return sm
}

// readSummary builds the summary of e's default bundle: from its keyed
// object when the refs name one and it is there, else from the bundle.
func (s *Store) readSummary(ctx context.Context, e *repoEntry) *summary {
	sha := defaultSHA(e.refs)
	retry := false
	if dg := e.refs.Digests[sha]; dg != "" {
		kk := keysKey(e.slug, sha, dg)
		tab, head, err := s.keysStart(ctx, kk)
		if err == nil && head.Repo == e.refs.Repo && head.SHA == sha {
			return summarise(head, tab, kk, nil)
		}
		retry = err != nil && !badIndex(err)
	}
	ix := s.load(ctx, e.cur)
	if ix == nil {
		return nil
	}
	// Readers never write storage. Warm repairs the index under a lease.
	if !retry {
		s.requestRepair(e.cur, sha)
	}
	sm := summarise(&ix.bundle, nil, "", ix)
	sm.retryHeader = retry
	return sm
}

// defaultKey is the object key of the bundle a query reads for a
// repository unless it names a branch: main, else master, else the most
// recent upload. "" when nothing is uploaded.
func defaultKey(sl string, refs refsFile) string {
	if sha := defaultSHA(refs); sha != "" {
		return refs.bundle(sl, sha)
	}
	return ""
}

func defaultSHA(refs refsFile) string {
	sha := refs.Refs["main"]
	if sha == "" {
		sha = refs.Refs["master"]
	}
	if sha == "" {
		sha = refs.Latest
	}
	return sha
}

// liveKeys are the object keys of the bundles a repository's refs point at:
// the only ones a query reads, so the only ones that can be cached.
func liveKeys(sl string, refs refsFile) map[string]bool {
	live := map[string]bool{}
	for _, sha := range refs.Refs {
		live[refs.bundle(sl, sha)] = true
	}
	if refs.Latest != "" {
		live[refs.bundle(sl, refs.Latest)] = true
	}
	return live
}

// setEntryLocked replaces a repository's catalog entry. The summary and the
// cached bundle of the default commit are kept when keep is set and that
// commit and its stored bundle are unchanged. An upload through this
// replica passes keep false; another replica's upload of the same commit
// shows as a changed digest. Cached bundles the new refs no longer point at
// are dropped.
func (s *Store) setEntryLocked(sl string, refs refsFile, etag string, keep bool) {
	id, ok := s.ids[sl]
	if !ok {
		id = uint32(len(s.slugs))
		s.ids[sl] = id
		s.slugs = append(s.slugs, sl)
		s.byID = append(s.byID, nil)
	}
	e := &repoEntry{slug: sl, id: id, refs: refs, etag: etag, cur: defaultKey(sl, refs)}
	old := s.repos[sl]
	if old != nil {
		sha := defaultSHA(refs)
		same := keep && old.cur == e.cur && old.refs.Digests[sha] == refs.Digests[sha]
		if !same && old.cur == e.cur {
			s.uncacheLocked(e.cur)
		}
		if sm := old.sum.Load(); sm != nil {
			if same {
				e.sum.Store(sm)
			} else {
				s.unindexLocked(sm, id)
			}
		}
		live := liveKeys(sl, refs)
		for k := range liveKeys(sl, old.refs) {
			if !live[k] {
				s.uncacheLocked(k)
			}
		}
	}
	s.repos[sl] = e
	s.byID[id] = e
	// The sorted list is replaced, never edited. A repository that keeps
	// its name keeps its place; anything else rebuilds the list at the
	// next read.
	if i, found := s.listIndex(old); found && old.refs.Repo == refs.Repo {
		l := make([]*repoEntry, len(s.list))
		copy(l, s.list)
		l[i] = e
		s.list = l
	} else {
		s.listOK = false
	}
}

// listIndex finds an entry in the sorted list.
func (s *Store) listIndex(e *repoEntry) (int, bool) {
	if e == nil || !s.listOK {
		return 0, false
	}
	i := sort.Search(len(s.list), func(i int) bool { return !entryLess(s.list[i], e) })
	return i, i < len(s.list) && s.list[i] == e
}

func entryLess(a, b *repoEntry) bool {
	if a.refs.Repo != b.refs.Repo {
		return a.refs.Repo < b.refs.Repo
	}
	return a.slug < b.slug
}

func (s *Store) dropEntryLocked(sl string) {
	old := s.repos[sl]
	if old == nil {
		return
	}
	if sm := old.sum.Load(); sm != nil {
		s.unindexLocked(sm, old.id)
	}
	for k := range liveKeys(sl, old.refs) {
		s.uncacheLocked(k)
	}
	delete(s.repos, sl)
	s.byID[old.id] = nil
	s.listOK = false
}

func (s *Store) unindexLocked(sm *summary, id uint32) {
	for _, h := range sm.hashes {
		s.idx.remove(h, id)
	}
	s.indexed--
}

// entries returns the catalog sorted by repository name and the number of
// repository ids handed out. The slice is replaced, never edited, so a
// caller may read it without the lock.
func (s *Store) entries() ([]*repoEntry, int) {
	s.mu.RLock()
	if s.listOK {
		l, n := s.list, len(s.slugs)
		s.mu.RUnlock()
		return l, n
	}
	s.mu.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.listOK {
		l := make([]*repoEntry, 0, len(s.repos))
		for _, e := range s.repos {
			l = append(l, e)
		}
		sort.Slice(l, func(i, j int) bool { return entryLess(l[i], l[j]) })
		s.list, s.listOK = l, true
	}
	return s.list, len(s.slugs)
}

// summaryOf returns the summary of e's default bundle, reading the bundle
// and indexing it the first time. nil when there is no readable bundle.
// When e has been replaced in the catalog the summary is returned but not
// indexed.
func (s *Store) summaryOf(ctx context.Context, e *repoEntry) *summary {
	if sm := e.sum.Load(); sm != nil {
		return sm
	}
	if e.cur == "" {
		return nil
	}
	e.once.Lock()
	defer e.once.Unlock()
	if sm := e.sum.Load(); sm != nil {
		return sm
	}
	sm := s.readSummary(ctx, e)
	if sm == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byID[e.id] != e || e.sum.Load() != nil {
		return sm
	}
	s.indexLocked(e, sm)
	return sm
}

func (s *Store) indexLocked(e *repoEntry, sm *summary) {
	for _, h := range sm.hashes {
		s.idx.add(h, e.id)
	}
	s.indexed++
	e.sum.Store(sm)
}

// pick is one bundle a query must read.
type pick struct {
	repo string
	key  string   // the bundle's object key
	sm   *summary // of that bundle; nil for a branch that is not indexed
	keys string   // for such a branch, its keyed object, "" when unknown
}

// Query states of a repository, by id.
const (
	stNone  uint8 = iota // not considered
	stAsk                // considered: ask the index
	stHit                // mentions a key
	stStale              // replaced in the catalog while the query ran
)

// candidates returns the default bundles that may mention one of hashes,
// in repository order, among the repositories allow permits and exclude
// does not skip. direct lists the bundles of repositories for which want
// names another branch: those are not indexed and must be read.
//
// searched counts the repositories whose default bundle was considered,
// and hidden those allow refused.
//
// The answer describes the catalog as it was when the query read it. A
// repository replaced by an upload meanwhile is no longer in the index, so
// it is answered from its own summary.
func (s *Store) candidates(ctx context.Context, want map[string]string, allow Allow, exclude map[string]bool,
	hashes []uint64) (out, direct []pick, searched, hidden int, formats [FormatVersion + 1]int) {
	list, ids := s.entries()
	state := make([]uint8, ids)
	for _, e := range list {
		if allow != nil && !allow(e.refs.Repo) {
			hidden++
			continue
		}
		if ref := want[e.refs.Repo]; ref != "" {
			sha := e.refs.Refs[ref]
			if sha == "" {
				continue // asked for a branch this repository never uploaded
			}
			if k := e.refs.bundle(e.slug, sha); k != e.cur {
				p := pick{repo: e.refs.Repo, key: k}
				if dg := e.refs.Digests[sha]; dg != "" {
					p.keys = keysKey(e.slug, sha, dg)
				}
				direct = append(direct, p)
				continue
			}
		}
		sm := s.summaryOf(ctx, e)
		if sm == nil || sm.excluded(exclude) {
			continue
		}
		searched++
		if sm.format >= 0 && sm.format <= FormatVersion {
			formats[sm.format]++ // how many searched uploads are in each format
		}
		state[e.id] = stAsk
	}
	var staleSums map[uint32]*summary
	for _, e := range s.mark(list, hashes, state) {
		sm := s.summaryOf(ctx, e)
		for _, h := range hashes {
			if sm != nil && sm.has(h) {
				state[e.id] = stHit
				if staleSums == nil {
					staleSums = map[uint32]*summary{}
				}
				staleSums[e.id] = sm
				break
			}
		}
	}
	for _, e := range list {
		if state[e.id] == stHit {
			sm := staleSums[e.id]
			if sm == nil {
				sm = e.sum.Load()
			}
			out = append(out, pick{repo: e.refs.Repo, key: e.cur, sm: sm})
		}
	}
	return out, direct, searched, hidden, formats
}

// mark sets the state of every considered repository the index lists under
// one of hashes to stHit. It returns the considered entries that are no
// longer the catalog's: the index does not describe those.
func (s *Store) mark(list []*repoEntry, hashes []uint64, state []uint8) (stale []*repoEntry) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, e := range list {
		if state[e.id] == stAsk && s.byID[e.id] != e {
			state[e.id] = stStale
			stale = append(stale, e)
		}
	}
	for _, h := range hashes {
		s.idx.each(h, func(id uint32) {
			if int(id) < len(state) && state[id] == stAsk {
				state[id] = stHit
			}
		})
	}
	return stale
}

// evictLocked drops the least recently used bundles until the cache is
// under nine tenths of its limit. keep is never dropped.
func (s *Store) evictLocked(keep string) {
	if s.cacheBytes <= 0 || s.cached <= s.cacheBytes {
		return
	}
	type aged struct {
		key  string
		used int64
	}
	all := make([]aged, 0, len(s.bundles))
	for k, ix := range s.bundles {
		if k != keep {
			all = append(all, aged{k, ix.used.Load()})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].used < all[j].used })
	target := s.cacheBytes / 10 * 9
	for _, a := range all {
		if s.cached <= target {
			break
		}
		s.uncacheLocked(a.key)
	}
}

func (s *Store) uncacheLocked(key string) {
	if ix := s.bundles[key]; ix != nil {
		s.cached -= ix.size
		delete(s.bundles, key)
	}
}
