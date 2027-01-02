package parts

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"

	"github.com/provasign/grove/pkg/backend"
)

// Bloom filters are routing hints only. All results are checked against a
// real symbol or edge in the pinned snapshot. False positives cost one read.
type filter []byte

func newFilter(n int) filter { return make(filter, max(32, n*2)) }
func (b filter) probe(k string, add bool) bool {
	h := sha256.Sum256([]byte(k))
	for off := 0; off < 24; off += 4 {
		i := int(binary.LittleEndian.Uint32(h[off:])) % (8 * len(b))
		bit := byte(1) << uint(i%8)
		if add {
			b[i/8] |= bit
		} else if b[i/8]&bit == 0 {
			return false
		}
	}
	return true
}

type record struct {
	Source          source
	Symbols         []backend.Symbol
	JavaPackageHint string
}
type unit struct {
	Files []record
	Links []backend.Edge
}
type state map[string]*unit

// The graph resolver needs exact Grove IDs. On disk use a stable endpoint
// token so changing a callee's blob alone does not rewrite every caller.
func token(s backend.Symbol) string {
	if s.BlobSHA != "" {
		if i := strings.LastIndex(s.ID, "@"+s.BlobSHA); i >= 0 {
			return "sym:" + s.ID[:i] + s.ID[i+1+len(s.BlobSHA):]
		}
	}
	return "id:" + s.ID
}

type dictionary struct {
	owner          map[string]string
	encode, decode map[string]string
}

// Grove's cached ordinals refer to file, start line and then ID. Sort
// pointers to files first so large symbol records only move within a file.
func (st state) orderedSymbols() ([]backend.Symbol, error) {
	var files []*record
	n := 0
	for _, part := range st {
		for i := range part.Files {
			f := &part.Files[i]
			files = append(files, f)
			n += len(f.Symbols)
		}
	}
	slices.SortFunc(files, func(a, b *record) int { return strings.Compare(a.Source.Path, b.Source.Path) })
	syms := make([]backend.Symbol, 0, n)
	for i, f := range files {
		if i > 0 && files[i-1].Source.Path == f.Source.Path {
			return nil, fmt.Errorf("duplicate file file:%s", f.Source.Path)
		}
		start := len(syms)
		for j := range f.Symbols {
			if f.Symbols[j].FilePath != f.Source.Path {
				return nil, fmt.Errorf("invalid or duplicate symbol %q", f.Symbols[j].ID)
			}
		}
		syms = append(syms, f.Symbols...)
		if f.JavaPackageHint != "" && start < len(syms) {
			syms[start].Imports = append(slices.Clone(syms[start].Imports), f.JavaPackageHint)
		}
		slices.SortFunc(syms[start:], func(a, b backend.Symbol) int {
			if c := cmp.Compare(a.Span.Start, b.Span.Start); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
	}
	return syms, nil
}

func (st state) symbols() ([]backend.Symbol, dictionary, error) {
	syms, err := st.orderedSymbols()
	if err != nil {
		return nil, dictionary{}, err
	}
	n := len(syms)
	d := dictionary{make(map[string]string, n), make(map[string]string, n), make(map[string]string, n)}
	for part, u := range st {
		for _, f := range u.Files {
			key := "file:" + f.Source.Path
			if _, ok := d.owner[key]; ok {
				return nil, d, fmt.Errorf("duplicate file %s", key)
			}
			d.owner[key] = part
			for _, s := range f.Symbols {
				k := token(s)
				if d.owner[s.ID] != "" || d.decode[k] != "" {
					return nil, d, fmt.Errorf("invalid or duplicate symbol %q", s.ID)
				}
				d.owner[s.ID] = part
				d.encode[s.ID] = k
				d.decode[k] = s.ID
			}
		}
	}
	return syms, d, nil
}
func (d dictionary) stable(id string) string {
	if k, ok := d.encode[id]; ok {
		return k
	}
	return "raw:" + id
}
func (d dictionary) expand(k string) (string, error) {
	if id, ok := strings.CutPrefix(k, "raw:"); ok {
		return id, nil
	}
	if id, ok := d.decode[k]; ok {
		return id, nil
	}
	return "", fmt.Errorf("dangling endpoint %q", k)
}
func (st state) edges(d dictionary) ([]backend.Edge, error) {
	var all []backend.Edge
	for name, u := range st {
		for _, e := range u.Links {
			var err error
			if e.From, err = d.expand(e.From); err != nil {
				return nil, err
			}
			if e.To, err = d.expand(e.To); err != nil {
				return nil, err
			}
			if d.owner[e.From] != name {
				return nil, fmt.Errorf("wrong edge owner %q", e.From)
			}
			all = append(all, e)
		}
	}
	slices.SortFunc(all, edgeOrder)
	return all, nil
}
func edgeOrder(a, b backend.Edge) int {
	if c := strings.Compare(a.From, b.From); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Type, b.Type); c != 0 {
		return c
	}
	return strings.Compare(a.To, b.To)
}
func (st state) install(edges []backend.Edge, d dictionary) error {
	// Keep inferred package visibility out of the published import graph.
	hints := map[string]string{}
	for _, u := range st {
		for _, f := range u.Files {
			if f.JavaPackageHint != "" {
				hints["file:"+f.Source.Path] = "import:" + f.JavaPackageHint
			}
		}
	}
	for _, e := range edges {
		if e.Type == "imports" && hints[e.From] == e.To {
			continue
		}
		u := st[d.owner[e.From]]
		if u == nil {
			return fmt.Errorf("no source owner for edge %s", e.From)
		}
		e.From = d.stable(e.From)
		e.To = d.stable(e.To)
		u.Links = append(u.Links, e)
	}
	for _, u := range st {
		slices.SortFunc(u.Links, edgeOrder)
	}
	return nil
}

func editPolicy() backend.EditPolicy {
	return backend.EditPolicy{Identity: token, BodyCompatible: backend.BodyCompatible}
}
