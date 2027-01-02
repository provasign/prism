package parts

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/gob"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A page is disposable. Its key is the digest of the exact, immutable facts
// it projects. The checksum binds both the digest and the encoded page.
// Never publish these records as facts or use them for clean verification.
type declarationPage struct {
	Files         []record
	Names         filter
	SharedImports []bool
}

type projection struct {
	part  Part
	names filter
}

const pagePrefix = "declarations-v2-"

func compact(files []record) *declarationPage {
	p := &declarationPage{Files: slices.Clone(files)}
	names := map[string]bool{}
	useful := false
	for i, f := range files {
		list := slices.Clone(f.Symbols)
		p.Files[i].Symbols = list
		shared := len(list) > 1 && len(list[0].Imports) > 0
		for j := 1; shared && j < len(list); j++ {
			shared = slices.Equal(list[0].Imports, list[j].Imports)
		}
		p.SharedImports = append(p.SharedImports, shared)
		for j := range list {
			d := &list[j]
			if shared && j > 0 {
				d.Imports = nil
			}
			if d.FilePath == f.Source.Path {
				d.FilePath = ""
			}
			if d.BlobSHA == f.Source.Hash {
				d.BlobSHA = ""
			}
			// The full declaration, source and signature remain available to
			// inference. Only local call inputs are deferred for these languages.
			switch d.Language {
			case "java", "go", "typescript", "tsx", "javascript":
			default:
				continue
			}
			if d.Kind != "method" && d.Kind != "function" && d.Kind != "constructor" {
				continue
			}
			if d.Language == "java" {
				for _, site := range d.CallSites {
					addName(names, site.Callee)
				}
				for _, site := range d.AttrSites {
					addName(names, site.Callee)
				}
			}
			if len(d.CallSites)+len(d.AttrSites) > 0 {
				useful = true
			}
			d.CallSites = nil
			d.AttrSites = nil
			d.Docstring = ""
			d.TokenEstimate = 0
		}
	}
	if !useful {
		return nil
	}
	p.Names = newFilter(len(names))
	for name := range names {
		p.Names.probe(name, true)
	}
	return p
}

func addName(names map[string]bool, callee string) {
	for segment := range strings.SplitSeq(callee, ".") {
		names[strings.ToLower(segment)] = true
	}
}

func (s *Store) savePage(key string, files []record) error {
	page := compact(files)
	if page == nil {
		return nil
	}
	var buf bytes.Buffer
	buf.WriteString(key)
	z, err := flate.NewWriter(&buf, flate.BestSpeed)
	if err != nil {
		return err
	}
	if err = gob.NewEncoder(z).Encode(page); err != nil {
		return err
	}
	if err = z.Close(); err != nil {
		return err
	}
	return s.atomic(pagePrefix+key, append([]byte(digest(buf.Bytes())), buf.Bytes()...))
}

func (s *Store) page(key string) *declarationPage {
	if !valid(key) {
		return nil
	}
	b, e := os.ReadFile(filepath.Join(s.dir, pagePrefix+key))
	if e != nil || len(b) <= 128 || string(b[64:128]) != key || digest(b[64:]) != string(b[:64]) {
		return nil
	}
	z := flate.NewReader(bytes.NewReader(b[128:]))
	defer z.Close()
	var p declarationPage
	if gob.NewDecoder(z).Decode(&p) != nil || len(p.Names) == 0 || len(p.SharedImports) != len(p.Files) {
		return nil
	}
	for i, f := range p.Files {
		for j := range f.Symbols {
			d := &f.Symbols[j]
			if d.FilePath == "" {
				d.FilePath = f.Source.Path
			}
			if d.BlobSHA == "" {
				d.BlobSHA = f.Source.Hash
			}
			if p.SharedImports[i] && j > 0 {
				d.Imports = f.Symbols[0].Imports
			}
		}
	}
	return &p
}

// On a changed roster a broader rebuild might follow. Never reuse partial
// records for a part whose membership, ownership or file bytes changed.
func (r *ResolverReport) readPages(ctx context.Context, s *Store, m Manifest, inv inventory, jobs int) (state, error) {
	byPart := map[string][]source{}
	for _, f := range inv.Files {
		byPart[f.Part] = append(byPart[f.Part], f)
	}
	units := make([]unit, len(m.Parts))
	deferred := make([]filter, len(m.Parts))
	err := parallel(ctx, len(m.Parts), jobs, func(i int) error {
		p := m.Parts[i]
		if files := byPart[p.Name]; len(files) == p.Files {
			if page := s.page(p.Facts); page != nil && slices.EqualFunc(page.Files, files, func(a record, b source) bool { return a.Source == b }) {
				units[i].Files = page.Files
				deferred[i] = page.Names
				return nil
			}
		}
		return s.unpack(p.Facts, &units[i].Files)
	})
	if err != nil {
		return nil, err
	}
	out := state{}
	r.pages = map[string]projection{}
	r.refresh = map[string]bool{}
	for i, p := range m.Parts {
		out[p.Name] = &units[i]
		if deferred[i] != nil {
			r.pages[p.Name] = projection{p, deferred[i]}
			r.PagesRead++
		} else {
			r.FactPacksRead++
			r.refresh[p.Name] = true
		}
	}
	return out, nil
}

// Open the actual caller data before resolving any calls. A Bloom hit
// widens I/O only. Grove still checks the exact name at each site.
// A nil files map means an unrestricted fallback, including repartition.
func (r *ResolverReport) hydrate(ctx context.Context, prev, next state, files, names map[string]bool) error {
	if len(r.pages) == 0 {
		return nil
	}
	var keys []string
	for k, page := range r.pages {
		needed := files == nil
		for _, f := range prev[k].Files {
			if files[f.Source.Path] {
				needed = true
				break
			}
		}
		if !needed {
			for name := range names {
				if page.names.probe(name, false) {
					needed = true
					break
				}
			}
		}
		if needed {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	full := make([][]record, len(keys))
	if e := parallel(ctx, len(keys), r.pending.jobs, func(i int) error {
		return r.pending.store.unpack(r.pages[keys[i]].part.Facts, &full[i])
	}); e != nil {
		return e
	}
	for i, k := range keys {
		prev[k].Files = full[i]
		// All these files were proven identical and in the same order above.
		next[k].Files = full[i]
		delete(r.pages, k)
	}
	r.FactPacksRead += len(keys)
	return nil
}

func (r *ResolverReport) writePages(ctx context.Context, s *Store, m Manifest, st state, jobs int) {
	if err := parallel(ctx, len(m.Parts), jobs, func(i int) error {
		p := m.Parts[i]
		if _, thin := r.pages[p.Name]; thin {
			return nil
		}
		if r.Cache != "built" && !r.refresh[p.Name] {
			return nil
		}
		return s.savePage(p.Facts, st[p.Name].Files)
	}); err != nil {
		r.Warning = err.Error()
	}
}
