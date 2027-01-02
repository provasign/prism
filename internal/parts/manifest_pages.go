package parts

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
)

// A v3 root describes a byte-exact logical manifest. This changes storage and
// replication only. Query routing and verification see the original data.
const (
	pagedFormat = 3
	inlineLimit = 64 << 10
	minPage     = 2 << 10
	maxPage     = 32 << 10
)

type manifestRoot struct {
	Format int
	Size   int
	Pages  []string
}

// Deterministic Gear table. The rolling value selects cut points only.
// The store's ordinary SHA-256 checks cover the pages and ordered root.
var gear = func() [256]uint64 {
	var t [256]uint64
	for i := range t {
		h := sha256.Sum256([]byte{byte(i)})
		t[i] = binary.LittleEndian.Uint64(h[:])
	}
	return t
}()

// Keep boundaries near the same content after an insertion. The low 13
// bits depend only on the preceding 13 bytes. Bound both page sizes and
// the number of file opens, including for highly repetitive manifests.
func manifestPages(b []byte) [][]byte {
	var pages [][]byte
	var h uint64
	start := 0
	for i, c := range b {
		h = (h << 1) + gear[c]
		n := i + 1 - start
		if n >= minPage && (h&8191 == 0 || n == maxPage) {
			pages = append(pages, b[start:i+1])
			start = i + 1
		}
	}
	if start < len(b) {
		pages = append(pages, b[start:])
	}
	return pages
}

func (s *Store) putManifest(m Manifest) (string, error) {
	return encodeManifest(m, s.put)
}

func encodeManifest(m Manifest, put func([]byte) (string, error)) (string, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	if len(b) <= inlineLimit {
		return put(b)
	}
	root := manifestRoot{Format: pagedFormat, Size: len(b)}
	for _, page := range manifestPages(b) {
		id, err := put(page)
		if err != nil {
			return "", err
		}
		root.Pages = append(root.Pages, id)
	}
	data, err := json.Marshal(root)
	if err != nil {
		return "", err
	}
	return put(data)
}

func (s *Store) readManifest(b []byte, required map[string]bool) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return m, err
	}
	if m.Format != pagedFormat {
		return m, nil
	}
	var root manifestRoot
	if err := json.Unmarshal(b, &root); err != nil {
		return Manifest{}, err
	}
	invalid := errors.New("malformed paged manifest")
	if root.Size <= inlineLimit || len(root.Pages) == 0 || len(root.Pages) > (root.Size-1)/minPage+1 || len(root.Pages) < (root.Size-1)/maxPage+1 {
		return Manifest{}, invalid
	}
	// Never allocate from the declared size before checking actual bytes.
	var data []byte
	for i, id := range root.Pages {
		page, err := s.read(id)
		if err != nil {
			return Manifest{}, err
		}
		if len(page) == 0 || len(page) > maxPage || (len(page) < minPage && i < len(root.Pages)-1) || len(page) > root.Size-len(data) {
			return Manifest{}, invalid
		}
		if required != nil {
			required[id] = true
		}
		data = append(data, page...)
	}
	if len(data) != root.Size {
		return Manifest{}, invalid
	}
	var inner Manifest
	if err := json.Unmarshal(data, &inner); err != nil {
		return Manifest{}, err
	}
	if inner.Format != format {
		return Manifest{}, errors.New("incompatible snapshot, rebuild in a new store with screening enabled")
	}
	return inner, nil
}
