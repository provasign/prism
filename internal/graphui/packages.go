package graphui

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/provasign/prism/v2/internal/grove"
)

// The Packages view: the repository's dependency graph (build units and the
// third-party packages they resolve), drawn with the same nodes and links
// as the code views. "" is the build units with their direct packages;
// "pu:<ecosystem>|<dir>" one unit and "pp:<ecosystem>|<name>|<version>" one
// package, each with what it depends on and what depends on it.

// PackagesFunc reads the dependency graph: its edges and the files whose
// edges are not all known.
type PackagesFunc func(ctx context.Context) ([]grove.DependencyGraphEdge, []grove.DependencyGraphGap, error)

// SetPackages enables the Packages view.
func (s *Server) SetPackages(f PackagesFunc) { s.packages = f }

// packageNodeCap bounds one Packages view; the rest is counted in Hidden.
const packageNodeCap = 400

type pkgGraph struct {
	nodes map[string]grove.DependencyGraphNode
	out   map[string][]grove.DependencyGraphEdge
	in    map[string][]grove.DependencyGraphEdge
	gaps  []grove.DependencyGraphGap
}

type pkgCache struct {
	mu sync.Mutex
	at int64
	g  *pkgGraph
}

func pkgID(n grove.DependencyGraphNode) string {
	if n.Unit != "" {
		return "pu:" + n.Ecosystem + "|" + n.Unit
	}
	return "pp:" + n.Ecosystem + "|" + n.Name + "|" + n.Version
}

func pkgNode(n grove.DependencyGraphNode) Node {
	if n.Unit != "" {
		label := n.Unit
		if label == "." {
			label = "(root)"
		}
		return Node{ID: pkgID(n), Label: label, Type: "unit", Kind: n.Ecosystem, Path: n.Unit}
	}
	return Node{ID: pkgID(n), Label: n.Name, Type: "pkg", Kind: n.Ecosystem, Detail: n.Version}
}

func (s *Server) pkgGraph(ctx context.Context) (*pkgGraph, error) {
	s.pkgs.mu.Lock()
	defer s.pkgs.mu.Unlock()
	if s.pkgs.g != nil && s.pkgs.at == s.loadedAt.Load() {
		return s.pkgs.g, nil
	}
	edges, gaps, err := s.packages(ctx)
	if err != nil {
		return nil, err
	}
	g := &pkgGraph{nodes: map[string]grove.DependencyGraphNode{}, out: map[string][]grove.DependencyGraphEdge{},
		in: map[string][]grove.DependencyGraphEdge{}, gaps: gaps}
	for _, e := range edges {
		f, t := pkgID(e.From), pkgID(e.To)
		g.nodes[f], g.nodes[t] = e.From, e.To
		g.out[f] = append(g.out[f], e)
		g.in[t] = append(g.in[t], e)
	}
	s.pkgs.g, s.pkgs.at = g, s.loadedAt.Load()
	return g, nil
}

func (s *Server) packagesView(w http.ResponseWriter, r *http.Request) {
	if s.packages == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("the Packages view is not available here"))
		return
	}
	g, err := s.pkgGraph(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	v, err := buildPackagesView(g, r.URL.Query().Get("scope"), s.Model().Meta().Name)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	s.libraryIssues(r.Context(), g, v)
	writeJSON(w, http.StatusOK, v)
}

// PackagesGraph is a Packages view: the Graph the page draws, with the
// chains that bring the focus package in, and what is not known.
type PackagesGraph struct {
	Graph
	Why  [][]Crumb `json:"why,omitempty"`
	Gaps []string  `json:"gaps,omitempty"`
	// Units and Packages count the whole graph.
	Units    int `json:"units"`
	Packages int `json:"packages"`
}

func buildPackagesView(g *pkgGraph, scope, repo string) (*PackagesGraph, error) {
	v := &PackagesGraph{Graph: Graph{Nodes: []Node{}, Links: []Link{}}}
	for _, n := range g.nodes {
		if n.Unit != "" {
			v.Units++
		} else {
			v.Packages++
		}
	}
	for _, gp := range g.gaps {
		v.Gaps = append(v.Gaps, gp.File+": "+gp.Reason)
	}
	root := Crumb{ID: "", Label: repo}
	drawn := map[string]bool{}
	draw := func(id string, focus bool) bool {
		if drawn[id] {
			return true
		}
		if len(drawn) >= packageNodeCap {
			v.Hidden++
			return false
		}
		n := pkgNode(g.nodes[id])
		n.Focus, n.In, n.Out = focus, len(g.in[id]), len(g.out[id])
		drawn[id] = true
		v.Nodes = append(v.Nodes, n)
		return true
	}
	links := map[[2]string]bool{}
	link := func(e grove.DependencyGraphEdge) {
		f, t := pkgID(e.From), pkgID(e.To)
		if !drawn[f] || !drawn[t] || links[[2]string{f, t}] {
			return
		}
		links[[2]string{f, t}] = true
		kind := e.Kind
		if kind == "" {
			kind = "depends on"
		}
		v.Links = append(v.Links, Link{From: f, To: t, Weight: 1, Kinds: map[string]int{kind: 1}})
	}
	if scope == "" {
		v.Scope = Node{ID: "", Label: repo, Type: "unit"}
		v.Crumbs = []Crumb{root}
		// The build units, then their direct packages.
		var units []string
		for id, n := range g.nodes {
			if n.Unit != "" {
				units = append(units, id)
			}
		}
		sort.Strings(units)
		for _, u := range units {
			draw(u, false)
		}
		for _, u := range units {
			for _, e := range sortedEdges(g.out[u], false) {
				draw(pkgID(e.To), false)
			}
		}
		for _, n := range v.Nodes {
			for _, e := range g.out[n.ID] {
				link(e)
			}
		}
		return v, nil
	}
	if _, ok := g.nodes[scope]; !ok {
		return nil, fmt.Errorf("%s is not in the dependency graph", scope)
	}
	n := g.nodes[scope]
	v.Scope = pkgNode(n)
	v.Crumbs = []Crumb{root, {ID: scope, Label: v.Scope.Label}}
	draw(scope, true)
	for _, e := range sortedEdges(g.out[scope], false) {
		if draw(pkgID(e.To), false) {
			link(e)
		}
	}
	for _, e := range sortedEdges(g.in[scope], true) {
		if draw(pkgID(e.From), false) {
			link(e)
		}
	}
	if n.Unit == "" {
		v.Why = whyChains(g, scope)
	}
	return v, nil
}

func sortedEdges(es []grove.DependencyGraphEdge, byFrom bool) []grove.DependencyGraphEdge {
	out := append([]grove.DependencyGraphEdge{}, es...)
	key := func(e grove.DependencyGraphEdge) string {
		n := e.To
		if byFrom {
			n = e.From
		}
		return n.Unit + "\x00" + n.Name + "\x00" + n.Version
	}
	sort.Slice(out, func(i, j int) bool { return key(out[i]) < key(out[j]) })
	return out
}

// whyChains is the shortest chain from each build unit that reaches id.
func whyChains(g *pkgGraph, id string) [][]Crumb {
	next := map[string]string{id: ""}
	queue := []string{id}
	var units []string
	for len(queue) > 0 {
		x := queue[0]
		queue = queue[1:]
		if g.nodes[x].Unit != "" {
			units = append(units, x)
		}
		preds := make([]string, 0, len(g.in[x]))
		for _, e := range g.in[x] {
			preds = append(preds, pkgID(e.From))
		}
		sort.Strings(preds)
		for _, p := range preds {
			if _, ok := next[p]; !ok {
				next[p] = x
				queue = append(queue, p)
			}
		}
	}
	sort.Strings(units)
	var out [][]Crumb
	for _, u := range units {
		var chain []Crumb
		for x := u; x != ""; x = next[x] {
			n := pkgNode(g.nodes[x])
			label := n.Label
			if n.Detail != "" {
				label += "@" + n.Detail
			}
			chain = append(chain, Crumb{ID: x, Label: label})
		}
		out = append(out, chain)
		if len(out) >= 50 {
			break
		}
	}
	return out
}

// pkgSearch finds packages by name for the page's search.
func (s *Server) pkgSearch(ctx context.Context, q string, limit int) []Hit {
	if s.packages == nil || q == "" {
		return nil
	}
	g, err := s.pkgGraph(ctx)
	if err != nil {
		return nil
	}
	q = strings.ToLower(q)
	var hits []Hit
	for id, n := range g.nodes {
		if n.Unit == "" && strings.Contains(strings.ToLower(n.Name), q) {
			hits = append(hits, Hit{ID: id, Label: n.Name + "@" + n.Version, Type: "pkg", Kind: n.Ecosystem})
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Label < hits[j].Label })
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}
