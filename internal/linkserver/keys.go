package linkserver

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
)

// A keyed object is a second form of a bundle, stored beside it, in which
// everything said about one key is one byte range. A query that hits a
// repository reads that range from the store instead of the whole bundle,
// so the server needs neither the bundle in memory nor a disk of its own.
//
//	"PLK1" | n uint32 | headLen uint32 | size uint32
//	n x (hash uint64, offset uint32)      sorted by hash
//	head     the bundle as JSON, without refs and defs
//	items    per hash, a JSON array: the sites of a reference key, or the
//	         declarations of a key or a name
//
// Offsets are from the start of the object; an entry ends where the next
// begins, the last at size, the object's length. Numbers are little-endian. The object's name carries a digest of
// the bundle it was built from, so it never changes once written: a commit
// uploaded again with other content gets a new object.

const (
	keysMagic  = "PLK1"
	keysHeader = 16
)

// maxKeyRanges is how many ranges a query reads from one keyed object
// before it reads the whole bundle instead.
const maxKeyRanges = 64

// keysGuess is how much of a keyed object the server reads to get its
// table and head in one request.
const keysGuess = 64 << 10

// maxStoreReads is how many ranged reads one server has in flight.
const maxStoreReads = 256

// keyHash is FNV-1a with the kind mixed in. It must not change: it is
// stored. A collision puts two keys' items in one range; readers keep the
// items whose own key or name matches.
func keyHash(kind uint64, v string) uint64 {
	h := uint64(14695981039346656037)
	for i := 0; i < len(v); i++ {
		h ^= uint64(v[i])
		h *= 1099511628211
	}
	return h ^ kind
}

func keysKey(sl, sha, digest string) string {
	d := strings.Trim(digest, `"`)
	if len(d) > 16 && len(d) != 64 {
		d = d[:16]
	}
	return sl + "/" + slug(sha) + "." + slug(d) + ".keys"
}

// besideCommit reports whether an object name (within a repository) is of
// an object kept beside a commit's bundle, its keyed object or the
// fingerprints of its parts, and the slug of its commit.
func besideCommit(name string) (string, bool) {
	base, ok := strings.CutSuffix(name, ".keys")
	if !ok {
		if base, ok = strings.CutSuffix(name, partsSuffix); !ok {
			return "", false
		}
	}
	if i := strings.LastIndexByte(base, '.'); i > 0 {
		return base[:i], true
	}
	return base, true
}

// keyTable locates each hash's items in a keyed object.
type keyTable struct {
	hashes           []uint64 // sorted, distinct
	offs             []uint32
	end              uint32
	headOff, headLen uint32
}

func (t *keyTable) find(h uint64) (off, n int64, ok bool) {
	i := sort.Search(len(t.hashes), func(i int) bool { return t.hashes[i] >= h })
	if i == len(t.hashes) || t.hashes[i] != h {
		return 0, 0, false
	}
	end := t.end
	if i+1 < len(t.offs) {
		end = t.offs[i+1]
	}
	return int64(t.offs[i]), int64(end - t.offs[i]), true
}

// buildKeys writes the keyed object of a parsed bundle. nil when the
// bundle is too large for 32-bit offsets.
func buildKeys(ix *indexed) ([]byte, *keyTable) {
	type group struct {
		sites, defs []int32
	}
	groups := map[uint64]*group{}
	at := func(h uint64) *group {
		g := groups[h]
		if g == nil {
			g = &group{}
			groups[h] = g
		}
		return g
	}
	for k, pos := range ix.byKey {
		g := at(keyHash(kindRef, k))
		g.sites = append(g.sites, pos...)
	}
	for k, pos := range ix.defs {
		g := at(keyHash(kindDef, k))
		g.defs = append(g.defs, pos...)
	}
	for k, pos := range ix.byName {
		g := at(keyHash(kindName, k))
		g.defs = append(g.defs, pos...)
	}
	t := &keyTable{hashes: make([]uint64, 0, len(groups))}
	for h := range groups {
		t.hashes = append(t.hashes, h)
	}
	sort.Slice(t.hashes, func(i, j int) bool { return t.hashes[i] < t.hashes[j] })

	head := ix.bundle
	head.Refs, head.Defs = nil, nil
	headJSON, err := plainJSON(head)
	if err != nil {
		return nil, nil
	}
	// A declaration is written up to three times, under its key and its
	// names; a site once, so its text is not kept.
	defJSON := make([][]byte, len(ix.bundle.Defs))
	var out bytes.Buffer
	// About what it takes, so that it is not copied as it grows.
	out.Grow(ix.size*9/4 + 12*len(t.hashes))
	out.WriteString(keysMagic)
	var word [8]byte
	binary.LittleEndian.PutUint32(word[:4], uint32(len(t.hashes)))
	out.Write(word[:4])
	binary.LittleEndian.PutUint32(word[:4], uint32(len(headJSON)))
	out.Write(word[:4])
	out.Write(word[4:]) // size, set below
	tableAt := out.Len()
	out.Write(make([]byte, 12*len(t.hashes)))
	t.headOff, t.headLen = uint32(out.Len()), uint32(len(headJSON))
	out.Write(headJSON)
	t.offs = make([]uint32, len(t.hashes))
	for i, h := range t.hashes {
		if out.Len() > math.MaxUint32-(1<<20) {
			return nil, nil
		}
		t.offs[i] = uint32(out.Len())
		g := groups[h]
		// Positions in the bundle's order, each once: two keys with one
		// hash, or a name equal to its own last segment, repeat none.
		sort.Slice(g.sites, func(a, b int) bool { return g.sites[a] < g.sites[b] })
		sort.Slice(g.defs, func(a, b int) bool { return g.defs[a] < g.defs[b] })
		out.WriteByte('[')
		first := true
		write := func(pos []int32, cache [][]byte, item func(int32) any) {
			for j, p := range pos {
				if j > 0 && pos[j-1] == p {
					continue
				}
				var text []byte
				if cache != nil {
					text = cache[p]
				}
				if text == nil {
					text, _ = plainJSON(item(p))
					if cache != nil {
						cache[p] = text
					}
				}
				if !first {
					out.WriteByte(',')
				}
				first = false
				out.Write(text)
			}
		}
		write(g.sites, nil, func(p int32) any { return ix.bundle.Refs[p] })
		write(g.defs, defJSON, func(p int32) any { return ix.bundle.Defs[p] })
		out.WriteByte(']')
	}
	if out.Len() > math.MaxUint32-(1<<20) {
		return nil, nil
	}
	t.end = uint32(out.Len())
	obj := out.Bytes()
	binary.LittleEndian.PutUint32(obj[12:], t.end)
	for i, h := range t.hashes {
		binary.LittleEndian.PutUint64(obj[tableAt+12*i:], h)
		binary.LittleEndian.PutUint32(obj[tableAt+12*i+8:], t.offs[i])
	}
	return obj, t
}

var errNotKeys = errors.New("not a keyed object")

// keysPrefix reads a keyed object's header: how many bytes its table and
// head take after the header, and the object's length.
func keysPrefix(hdr []byte) (rest, size int64, err error) {
	if len(hdr) < keysHeader || string(hdr[:4]) != keysMagic {
		return 0, 0, errNotKeys
	}
	n := int64(binary.LittleEndian.Uint32(hdr[4:]))
	headLen := int64(binary.LittleEndian.Uint32(hdr[8:]))
	size = int64(binary.LittleEndian.Uint32(hdr[12:]))
	rest = 12*n + headLen
	if keysHeader+rest > size {
		return 0, 0, errNotKeys
	}
	return rest, size, nil
}

// readKeys reads the table and head of a keyed object. obj is the whole
// object, or its start up to the end of the head.
func readKeys(obj []byte) (*keyTable, *Bundle, error) {
	bad := errNotKeys
	rest, size, err := keysPrefix(obj)
	if err != nil || int64(len(obj)) < keysHeader+rest || int64(len(obj)) > size {
		return nil, nil, bad
	}
	n := int(binary.LittleEndian.Uint32(obj[4:]))
	headLen := int(binary.LittleEndian.Uint32(obj[8:]))
	headOff := keysHeader + 12*n
	t := &keyTable{hashes: make([]uint64, n), offs: make([]uint32, n), end: uint32(size),
		headOff: uint32(headOff), headLen: uint32(headLen)}
	prev := uint32(headOff + headLen)
	for i := 0; i < n; i++ {
		t.hashes[i] = binary.LittleEndian.Uint64(obj[keysHeader+12*i:])
		t.offs[i] = binary.LittleEndian.Uint32(obj[keysHeader+12*i+8:])
		if t.offs[i] < prev || int64(t.offs[i]) > size || (i > 0 && t.hashes[i] <= t.hashes[i-1]) {
			return nil, nil, bad
		}
		prev = t.offs[i]
	}
	var head Bundle
	if err := json.Unmarshal(obj[headOff:headOff+headLen], &head); err != nil {
		return nil, nil, bad
	}
	return t, &head, nil
}

// rangeCache keeps recently read ranges, up to a number of bytes.
type rangeCache struct {
	mu    sync.Mutex
	max   int
	size  int
	tick  int64
	items map[string]*cachedRange
}

type cachedRange struct {
	data []byte
	used int64
}

func (c *rangeCache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.items[key]
	if r == nil {
		return nil, false
	}
	c.tick++
	r.used = c.tick
	return r.data, true
}

func (c *rangeCache) put(key string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.max > 0 && len(data) > c.max {
		return // it would push out everything and still not fit
	}
	if c.items == nil {
		c.items = map[string]*cachedRange{}
	}
	if old := c.items[key]; old != nil {
		c.size -= len(old.data)
	}
	c.tick++
	c.items[key] = &cachedRange{data: data, used: c.tick}
	c.size += len(data)
	if c.max <= 0 || c.size <= c.max {
		return
	}
	type aged struct {
		key  string
		used int64
	}
	all := make([]aged, 0, len(c.items))
	for k, r := range c.items {
		if k != key {
			all = append(all, aged{k, r.used})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].used < all[j].used })
	for _, a := range all {
		if c.size <= c.max/10*9 {
			break
		}
		c.size -= len(c.items[a.key].data)
		delete(c.items, a.key)
	}
}

func (c *rangeCache) stats() (n, size int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items), c.size
}

var errStaleKeys = errors.New("keyed object is missing or shorter than its table says")

// Storage failures and cancelled requests tell us nothing about the index.
func badIndex(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, errStaleKeys) || errors.Is(err, errNotKeys)
}

// readRange reads one range of a keyed object, from the cache when it is
// there.
func (s *Store) readRange(ctx context.Context, key string, off, n int64) ([]byte, error) {
	if n <= 0 {
		return nil, nil
	}
	ck := key + "@" + strconvItoa(off)
	if data, ok := s.ranges.get(ck); ok {
		return data, nil
	}
	s.reads <- struct{}{}
	data, err := s.blob.GetRange(ctx, key, off, n)
	<-s.reads
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != n {
		return nil, errStaleKeys
	}
	s.ranges.put(ck, data)
	return data, nil
}

func strconvItoa(v int64) string {
	var b [20]byte
	i := len(b)
	for {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
		if v == 0 {
			break
		}
	}
	return string(b[i:])
}

// keyedSites reads the sites of keys from a repository's keyed object.
// use is false when the bundle itself should be read instead: there is no
// keyed object, it cannot be read, or the query touches too many ranges.
func (s *Store) keyedSites(ctx context.Context, sm *summary, keys []string) (sites []Site, use bool) {
	if sm == nil || sm.tab == nil {
		return nil, false
	}
	type span struct {
		key    string
		off, n int64
	}
	var spans []span
	for _, k := range keys {
		if off, n, ok := sm.tab.find(keyHash(kindRef, k)); ok {
			if len(spans) == maxKeyRanges {
				return nil, false
			}
			spans = append(spans, span{k, off, n})
		}
	}
	parts := make([][]Site, len(spans))
	failed := make([]bool, len(spans))
	inParallel(len(spans), func(i int) {
		data, err := s.readRange(ctx, sm.keys, spans[i].off, spans[i].n)
		if err == nil && json.Unmarshal(data, &parts[i]) != nil {
			err = errNotKeys
		}
		if err != nil {
			failed[i] = true
			if badIndex(err) {
				s.requestRepair(sm.keys, sm.sha)
			}
		}
	})
	for i, sp := range spans {
		if failed[i] {
			return nil, false
		}
		for _, st := range parts[i] {
			if st.Key == sp.key {
				sites = append(sites, st)
			}
		}
	}
	return sites, true
}

// keysStart reads the table and head of a keyed object, which are at its
// start: one read for most, a second when they pass keysGuess.
func (s *Store) keysStart(ctx context.Context, keys string) (*keyTable, *Bundle, error) {
	start, err := s.blob.GetRange(ctx, keys, 0, keysGuess)
	if err != nil {
		return nil, nil, err
	}
	rest, _, err := keysPrefix(start)
	if err != nil {
		return nil, nil, err
	}
	if need := keysHeader + rest; int64(len(start)) < need {
		more, err := s.blob.GetRange(ctx, keys, int64(len(start)), need-int64(len(start)))
		if err != nil {
			return nil, nil, err
		}
		if int64(len(start)+len(more)) != need {
			return nil, nil, errStaleKeys
		}
		start = append(start, more...)
	} else {
		start = start[:need]
	}
	return readKeys(start)
}

// keyedSummary describes a stored bundle from the start of its keyed
// object, without reading the bundle: for a commit the server does not
// index, such as another branch's. nil when it has no keyed object.
func (s *Store) keyedSummary(ctx context.Context, keys string) (*summary, error) {
	if keys == "" {
		return nil, errNotKeys
	}
	hdr, err := s.readRange(ctx, keys, 0, keysHeader)
	if err != nil {
		return nil, err
	}
	rest, _, err := keysPrefix(hdr)
	if err != nil {
		return nil, err
	}
	body, err := s.readRange(ctx, keys, keysHeader, rest)
	if err != nil {
		return nil, err
	}
	tab, head, err := readKeys(append(append(make([]byte, 0, keysHeader+len(body)), hdr...), body...))
	if err != nil {
		return nil, err
	}
	return summarise(head, tab, keys, nil), nil
}

// keyedHead reads the bundle's fields other than refs and defs.
func (s *Store) keyedHead(ctx context.Context, sm *summary) (*Bundle, bool) {
	if sm.tab.headLen > smallObject {
		leave, err := s.bigLoads.enter(ctx, 1)
		if err != nil {
			return nil, false
		}
		defer leave()
	}
	data, err := s.readRange(ctx, sm.keys, int64(sm.tab.headOff), int64(sm.tab.headLen))
	if err != nil {
		if badIndex(err) {
			s.requestRepair(sm.keys, sm.sha)
		}
		return nil, false
	}
	var head Bundle
	if json.Unmarshal(data, &head) != nil {
		s.requestRepair(sm.keys, sm.sha)
		return nil, false
	}
	return &head, true
}

// keyedDefs reads the declarations of key, or of name when key is "".
func (s *Store) keyedDefs(ctx context.Context, sm *summary, key, name string) (defs []Def, use bool) {
	if sm == nil || sm.tab == nil {
		return nil, false
	}
	h := keyHash(kindDef, key)
	if key == "" {
		h = keyHash(kindName, name)
	}
	off, n, ok := sm.tab.find(h)
	if !ok {
		return nil, true
	}
	data, err := s.readRange(ctx, sm.keys, off, n)
	if err != nil {
		if badIndex(err) {
			s.requestRepair(sm.keys, sm.sha)
		}
		return nil, false
	}
	var got []Def
	if json.Unmarshal(data, &got) != nil {
		s.requestRepair(sm.keys, sm.sha)
		return nil, false
	}
	for _, d := range got {
		if key != "" {
			if d.Key == key {
				defs = append(defs, d)
			}
			continue
		}
		last := d.Name
		if j := strings.LastIndexByte(d.Name, '.'); j >= 0 {
			last = d.Name[j+1:]
		}
		if d.Name == name || last == name {
			defs = append(defs, d)
		}
	}
	return defs, true
}

// inParallel runs fn(0..n-1), thirty-two at a time.
func inParallel(n int, fn func(i int)) {
	if n <= 1 {
		for i := 0; i < n; i++ {
			fn(i)
		}
		return
	}
	sem := make(chan struct{}, 32)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		sem <- struct{}{}
		wg.Add(1)
		go func(i int) {
			defer func() { <-sem; wg.Done() }()
			fn(i)
		}(i)
	}
	wg.Wait()
}
