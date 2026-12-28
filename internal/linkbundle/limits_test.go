package linkbundle

import (
	"fmt"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/linkserver"
)

// What an upload has no room for is counted, also by the server that trims it.
func TestWhatIsLeftOutIsCounted(t *testing.T) {
	var res boundary.Result
	line := 0
	handler := boundary.Symbol{ID: "h", Kind: "function", Name: "h", Qualified: "h", File: "a.go", Line: 1, End: 2}
	syms := []boundary.Symbol{handler}
	var edges []boundary.CallEdge
	add := func(key string, n int) {
		for i := range n {
			line += 10
			id := fmt.Sprint(key, i)
			syms = append(syms, boundary.Symbol{ID: id, Kind: "function", Name: id, Qualified: id, File: "b.go", Line: line, End: line + 5})
			edges = append(edges, boundary.CallEdge{From: "h", To: id, Lines: []int{1}})
			res.Endpoints = append(res.Endpoints, boundary.Endpoint{Role: boundary.Calls, Method: "GET", Path: "/x", Key: fmt.Sprintf(key, i), File: "b.go", Line: line + 1})
		}
	}
	res.Endpoints = append(res.Endpoints, boundary.Endpoint{Role: boundary.Serves, Method: "GET", Path: "/in", Key: "http:GET /in", File: "a.go", Line: 1, From: "h",
		Shape: &boundary.Shape{Request: "A", Types: []boundary.Type{{Name: "A", Fields: []string{"int x"}, MoreFields: 7, MoreTypes: 2}}}})
	add("http:GET /out/%d", boundary.MaxReaches+3)
	add("table:t%d", 5)
	boundary.Reach(&res, syms, func(string) []string { return nil }, func(ids []string) (out []boundary.CallEdge) {
		for _, e := range edges {
			for _, id := range ids {
				if e.To == id {
					out = append(out, e)
				}
			}
		}
		return out
	})
	for i := range linkserver.MaxForwards + 4 {
		res.Forwards = append(res.Forwards, boundary.Forward{From: "/f", To: "/", Target: "x", File: "gw.yml", Line: i + 1})
	}
	for i := range linkserver.MaxSettings + 2 {
		res.Settings = append(res.Settings, boundary.Setting{Name: "A_URL", Host: "a", File: "s.yml", Line: i + 1})
	}
	res.Gaps = append(res.Gaps, boundary.Gap{File: "big.js", Line: 1, Why: "w"}, boundary.Gap{File: "big.js", Line: 1, Why: "w"})
	var b linkserver.Bundle
	addBoundaries(&b, res, func(string) []string { return nil })
	d := b.Defs[0]
	if len(d.Reaches) != boundary.MaxReaches || d.MoreReaches != 3 || d.MoreTables != 5 || d.MoreTypes != 2 || d.Types[0].More != 7 {
		t.Errorf("%d calls, %d more, %d more tables, %d more types, %d more fields", len(d.Reaches), d.MoreReaches, d.MoreTables, d.MoreTypes, d.Types[0].More)
	}
	if g := b.Boundaries.Gaps; b.Boundaries.GapCount != 3 || len(g) != 3 || g[1].Line != linkserver.MaxForwards+1 || !strings.HasPrefix(g[1].Why, "4 gateway rules from here on") ||
		g[0].Line != linkserver.MaxSettings+1 || !strings.HasPrefix(g[0].Why, "2 addresses in settings from here on") {
		t.Errorf("%d gaps: %+v", b.Boundaries.GapCount, g)
	}
}
