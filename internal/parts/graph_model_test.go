package parts

import (
	"github.com/provasign/grove/pkg/backend"
	"testing"
)

// Two permanent files with one optional symbol each. Each part can store
// any subset of the four directed edges, even edges owned by the other file.
// The oracle knows only the definition of a valid directed graph with owners.
type tinyGraph struct {
	vertices int
	links    [2]int
}

func (g tinyGraph) valid() bool {
	for owner, mask := range g.links {
		for edge := 0; edge < 4; edge++ {
			if mask&(1<<edge) == 0 {
				continue
			}
			from, to := edge/2, edge%2
			if owner != from || g.vertices&(1<<from) == 0 || g.vertices&(1<<to) == 0 {
				return false
			}
		}
	}
	return true
}

func TestEndpointModel(t *testing.T) {
	db, err := Open(t.TempDir())
	must(t, err)
	names := [2]string{"a", "b"}
	var symbols [2]backend.Symbol
	var files [2][2][]record
	var facts [2][2]string
	for i, name := range names {
		symbols[i] = backend.Symbol{FilePath: name, ID: name + "::fn@blob", BlobSHA: "blob"}
		for live := 0; live < 2; live++ {
			r := record{Source: source{Path: name, Part: name}}
			if live != 0 {
				r.Symbols = []backend.Symbol{symbols[i]}
			}
			files[i][live] = []record{r}
			facts[i][live], err = db.pack(files[i][live])
			must(t, err)
		}
	}
	var links [16][]backend.Edge
	var keys [16]string
	var filters [16]filter
	for mask := range links {
		filters[mask] = newFilter(4)
		for edge := 0; edge < 4; edge++ {
			if mask&(1<<edge) != 0 {
				e := backend.Edge{From: token(symbols[edge/2]), To: token(symbols[edge%2]), Type: "calls"}
				links[mask] = append(links[mask], e)
				filters[mask].probe(e.To, true)
			}
		}
		keys[mask], err = db.pack(links[mask])
		must(t, err)
	}
	revision := func(g tinyGraph) *revisionView {
		var m Manifest
		for i, name := range names {
			mask := g.links[i]
			m.Parts = append(m.Parts, Part{Name: name, Facts: facts[i][(g.vertices>>i)&1], Links: keys[mask], References: filters[mask]})
		}
		r := newRevision(db, m, nil)
		r.owners = map[string]string{"a": "a", "b": "b"}
		return r
	}
	var graphs, parents []tinyGraph
	for code := 0; code < 1024; code++ {
		g := tinyGraph{code >> 8, [2]int{code & 15, (code >> 4) & 15}}
		graphs = append(graphs, g)
		if g.valid() {
			parents = append(parents, g)
		}
	}
	if len(parents) != 21 {
		t.Fatal("unexpected valid parent count", len(parents))
	}
	for _, p := range parents {
		for _, q := range graphs {
			a, b := revision(p), revision(q)
			dirty := state{}
			for i, name := range names {
				old, now := (p.vertices>>i)&1, (q.vertices>>i)&1
				if old != now {
					a.facts[name] = &unit{Files: files[i][old]}
				}
				if old != now || p.links[i] != q.links[i] {
					dirty[name] = &unit{Files: files[i][now], Links: links[q.links[i]]}
					b.facts[name] = &unit{Files: files[i][now]}
				}
			}
			d := deltaCheck{ctx: t.Context(), jobs: 1, old: a, next: b}
			if err := d.checkGraph(dirty); err == fullValidation || (err == nil) != q.valid() {
				t.Fatalf("parent %+v candidate %+v expected %v got %v", p, q, q.valid(), err)
			}
		}
	}
}
