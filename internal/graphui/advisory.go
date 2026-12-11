package graphui

import (
	"context"
	"errors"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// The Vulnerability view: a library and, optionally, a function of it, as
// an advisory names them. It draws the library, the functions named, the
// code that calls them and what reaches that code, and says whether this
// repository and the repositories linked to it call the function.

// AdvisoryDep is the library as one build unit has it.
type AdvisoryDep struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	Version   string `json:"version,omitempty"`
	Evidence  string `json:"evidence,omitempty"`
	Scope     string `json:"scope,omitempty"`
	Direct    bool   `json:"direct,omitempty"`
	Dev       bool   `json:"dev,omitempty"`
}

// AdvisorySymbol is one symbol of the library the code references.
// Matched: it is what the advisory's function names.
type AdvisorySymbol struct {
	Key       string `json:"key"`
	Sites     int    `json:"sites"`
	TestSites int    `json:"testSites,omitempty"`
	Matched   bool   `json:"matched,omitempty"`
}

// AdvisoryRepo is the same question answered for another repository: a
// linked checkout ("linked") or one uploaded to the link server ("server").
type AdvisoryRepo struct {
	ID        string   `json:"id"`
	Where     string   `json:"where"`
	Versions  []string `json:"versions,omitempty"` // "name version", as its build has the library
	InBuild   bool     `json:"inBuild"`
	Sites     int      `json:"sites"`
	TestSites int      `json:"testSites,omitempty"`
	Note      string   `json:"note,omitempty"`
	Error     string   `json:"error,omitempty"`
	CanOpen   bool     `json:"canOpen,omitempty"`
}

// AdvisoryData is what the index says about one library and function.
type AdvisoryData struct {
	Library  string `json:"library"`
	Function string `json:"function,omitempty"`
	// Deps: the library in this repository's build; empty when it is not
	// a dependency Prism lists.
	Deps []AdvisoryDep `json:"deps"`
	// Symbols: every symbol of the library the code references.
	Symbols []AdvisorySymbol `json:"symbols"`
	// Sites: the reference sites of the matched symbols (of the whole
	// library when no function is named).
	Sites []LibrarySite `json:"sites"`
	// Note: what limits the sites (languages not recorded in full).
	Note string `json:"note,omitempty"`
	// Repos: the other repositories; ReposNote what was not asked.
	Repos     []AdvisoryRepo `json:"repos,omitempty"`
	ReposNote string         `json:"reposNote,omitempty"`
}

// AdvisoryFunc answers for one library and function ("" for the whole
// library).
type AdvisoryFunc func(ctx context.Context, library, function string) (*AdvisoryData, error)

// SetAdvisory enables the Vulnerability view.
func (s *Server) SetAdvisory(f AdvisoryFunc) { s.advisory = f }

// Verdicts of the Vulnerability view.
const (
	AdvisoryCalls        = "calls"        // code outside tests references it
	AdvisoryTestsOnly    = "tests-only"   // only test files reference it
	AdvisoryUnreferenced = "unreferenced" // in the build, no reference recorded
	AdvisoryAbsent       = "absent"       // not a dependency Prism lists
)

// advisoryFnCap bounds the library symbols drawn and advisoryNodeCap the
// whole view; the rest is counted in Hidden.
const (
	advisoryFnCap   = 40
	advisoryNodeCap = 400
)

// AdvisoryGraph is the Vulnerability view: the graph, the data behind it
// and the verdict for this repository.
type AdvisoryGraph struct {
	Graph
	*AdvisoryData
	Verdict     string         `json:"verdict"`
	Depth       int            `json:"depth"`
	Counts      map[string]int `json:"counts"`
	TestsHidden int            `json:"testsHidden"`
	// SBOMIncomplete: why "not in the build" is not certain.
	SBOMIncomplete string `json:"sbomIncomplete,omitempty"`
}

// advisoryCached is the last answer, kept while depth and tests change.
type advisoryCached struct {
	mu   sync.Mutex
	key  string
	data *AdvisoryData
}

func (s *Server) advisoryData(ctx context.Context, lib, fn string) (*AdvisoryData, error) {
	key := strconv.FormatInt(s.loadedAt.Load(), 10) + "\x00" + lib + "\x00" + fn
	s.advCache.mu.Lock()
	defer s.advCache.mu.Unlock()
	if s.advCache.data != nil && s.advCache.key == key {
		return s.advCache.data, nil
	}
	d, err := s.advisory(ctx, lib, fn)
	if err != nil {
		return nil, err
	}
	s.advCache.key, s.advCache.data = key, d
	return d, nil
}

// advisoryInputMax bounds the library and function names taken.
const advisoryInputMax = 300

func (s *Server) advisoryView(w http.ResponseWriter, r *http.Request) {
	if s.advisory == nil {
		writeErr(w, http.StatusNotImplemented, errors.New("the vulnerability view is not available in this server"))
		return
	}
	q := r.URL.Query()
	lib, fn := strings.TrimSpace(q.Get("lib")), strings.TrimSpace(q.Get("fn"))
	if lib == "" {
		writeErr(w, http.StatusBadRequest, errors.New("name a library"))
		return
	}
	if len(lib) > advisoryInputMax || len(fn) > advisoryInputMax {
		writeErr(w, http.StatusBadRequest, errors.New("the name is too long"))
		return
	}
	d, err := s.advisoryData(r.Context(), lib, fn)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	depth, _ := strconv.Atoi(q.Get("depth"))
	v := buildAdvisoryView(s.Model(), d, depth, boolParam(r, "tests"))
	// "Not in the build" rests on the package list: say when that list is
	// not whole.
	if v.Verdict == AdvisoryAbsent && s.sbom != nil {
		if sd, err := s.sbomData(r.Context()); err == nil && !sd.Complete {
			v.SBOMIncomplete = sd.Incomplete
			if v.SBOMIncomplete == "" {
				v.SBOMIncomplete = "the list of packages is not complete"
			}
		}
	}
	writeJSON(w, http.StatusOK, v)
}

// advisoryBuild draws one answer: the nodes kept under the cap and the
// links between them.
type advisoryBuild struct {
	m     *Model
	v     *AdvisoryGraph
	tests bool
	lib   Node
	drawn map[string]int
	links map[[2]string]*Link
	// fnNode: the drawn node of each symbol named; direct: the symbols
	// that hold a direct site.
	fnNode map[string]string
	direct map[int32]bool
}

func (b *advisoryBuild) draw(n Node) bool {
	if _, ok := b.drawn[n.ID]; ok {
		return true
	}
	if len(b.v.Nodes) >= advisoryNodeCap {
		b.v.Hidden++
		return false
	}
	b.drawn[n.ID] = len(b.v.Nodes)
	b.v.Nodes = append(b.v.Nodes, n)
	return true
}

func (b *advisoryBuild) link(from, to, kind string) {
	if from == to {
		return
	}
	k := [2]string{from, to}
	l := b.links[k]
	if l == nil {
		l = &Link{From: from, To: to, Kinds: map[string]int{}, Tiers: map[string]int{}}
		b.links[k] = l
	}
	l.Weight++
	l.Kinds[kind]++
}

// buildAdvisoryView draws d on the model: the library at the centre, the
// symbols named, the symbols whose code references them, and, when depth
// is above 1, the callers of those.
func buildAdvisoryView(m *Model, d *AdvisoryData, depth int, tests bool) *AdvisoryGraph {
	if depth < 1 {
		depth = 1
	}
	if depth > maxTransitiveDepth {
		depth = maxTransitiveDepth
	}
	cd := *d
	cd.Sites = make([]LibrarySite, len(d.Sites))
	copy(cd.Sites, d.Sites)
	if cd.Deps == nil {
		cd.Deps = []AdvisoryDep{}
	}
	if cd.Symbols == nil {
		cd.Symbols = []AdvisorySymbol{}
	}
	v := &AdvisoryGraph{AdvisoryData: &cd, Depth: depth, Counts: map[string]int{}}
	v.Nodes, v.Links, v.IncludeTests = []Node{}, []Link{}, tests

	lib := Node{ID: "al:" + d.Library, Label: d.Library, Type: "pkg", Focus: true, Role: RoleTarget}
	var versions []string
	for _, dep := range d.Deps {
		if lib.Kind == "" {
			lib.Kind = dep.Ecosystem
		}
		if dep.Version != "" && !containsString(versions, dep.Version) {
			versions = append(versions, dep.Version)
		}
	}
	lib.Detail = strings.Join(versions, ", ")
	v.Scope = lib
	v.Crumbs = []Crumb{{ID: "", Label: m.Meta().Name}, {ID: lib.ID, Label: d.Library}}

	b := &advisoryBuild{m: m, v: v, tests: tests, lib: lib, drawn: map[string]int{}, links: map[[2]string]*Link{},
		fnNode: map[string]string{}, direct: map[int32]bool{}}
	b.draw(lib)
	b.addNamed()
	b.addSites()
	b.addReached(depth)
	b.finish()

	switch {
	case v.Counts["sites"] > 0:
		v.Verdict = AdvisoryCalls
	case v.Counts["testSites"] > 0:
		v.Verdict = AdvisoryTestsOnly
	case len(d.Deps) > 0 || len(d.Symbols) > 0:
		v.Verdict = AdvisoryUnreferenced
	default:
		v.Verdict = AdvisoryAbsent
	}
	return v
}

// addNamed draws the symbols named, most referenced first. With no
// function named the library stands for all of them.
func (b *advisoryBuild) addNamed() {
	if b.v.Function == "" {
		return
	}
	n := 0
	for _, s := range b.v.Symbols {
		if !s.Matched || (!b.tests && s.Sites == s.TestSites) {
			continue
		}
		if n == advisoryFnCap {
			b.v.Hidden++
			continue
		}
		n++
		id := "af:" + s.Key
		if b.draw(Node{ID: id, Label: librarySymbolLabel(s.Key), Type: "libfn", Kind: "function", Role: RoleFamily, Detail: s.Key}) {
			b.fnNode[s.Key] = id
			b.link(b.lib.ID, id, "contains")
		}
	}
}

// addSites draws the direct sites: the symbol that holds each one, or its
// file, linked to the symbol it references.
func (b *advisoryBuild) addSites() {
	m, v := b.m, b.v
	callers, testCallers := map[string]bool{}, map[string]bool{}
	for i := range v.Sites {
		st := &v.Sites[i]
		var n Node
		sym := int32(-1)
		if j, ok := m.enclosing(st.File, st.Line); ok {
			sym = m.anchor[j]
			n = m.symNode(sym)
		} else {
			n = Node{ID: "f:" + st.File, Label: path.Base(st.File), Type: "file", Path: st.File, Test: st.Test}
		}
		n.Role = RoleCaller
		st.NodeID = n.ID
		if st.Test {
			v.Counts["testSites"]++
			testCallers[n.ID] = true
			if !b.tests {
				continue
			}
		} else {
			v.Counts["sites"]++
			callers[n.ID] = true
		}
		if !b.draw(n) {
			continue
		}
		if sym >= 0 {
			b.direct[sym] = true
		}
		to, kind := b.lib.ID, "uses"
		if id, ok := b.fnNode[st.Key]; ok {
			to, kind = id, "calls"
		}
		b.link(n.ID, to, kind)
	}
	v.Counts["callers"] = len(callers)
	for id := range testCallers {
		if !callers[id] {
			v.Counts["testCallers"]++
			if !b.tests {
				v.TestsHidden++
			}
		}
	}
}

// addReached draws the callers of the callers, one hop per depth above 1.
func (b *advisoryBuild) addReached(depth int) {
	m, v := b.m, b.v
	inSet := map[int32]bool{}
	frontier := make([]int32, 0, len(b.direct))
	for s := range b.direct {
		inSet[s] = true
		frontier = append(frontier, s)
	}
	sort.Slice(frontier, func(i, j int) bool { return frontier[i] < frontier[j] })
	for hop := 2; hop <= depth && len(frontier) > 0; hop++ {
		var next []int32
		for _, s := range frontier {
			var ups []dep
			for _, di := range m.in[s] {
				if dp := m.deps[di]; dp.kind == "calls" || dp.kind == valueKind {
					ups = append(ups, dp)
				}
			}
			ups = append(ups, m.dispatchCallers(s)...)
			for _, dp := range ups {
				a := m.anchor[dp.from]
				if a == s {
					continue
				}
				n := m.symNode(a)
				if n.Test && !b.tests {
					if !inSet[a] {
						inSet[a] = true
						v.TestsHidden++
					}
					continue
				}
				if !inSet[a] {
					inSet[a] = true
					n.Role = RoleTransitive
					if !b.draw(n) {
						continue
					}
					v.Counts["reached"]++
					next = append(next, a)
				}
				if _, ok := b.drawn[n.ID]; ok {
					b.link(n.ID, "s:"+m.syms[s].ID, dp.kind)
				}
			}
		}
		frontier = next
	}
}

// finish writes the links in a fixed order and each node's weights.
func (b *advisoryBuild) finish() {
	v := b.v
	keys := make([][2]string, 0, len(b.links))
	for k := range b.links {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	for _, k := range keys {
		l := b.links[k]
		fi, okF := b.drawn[l.From]
		ti, okT := b.drawn[l.To]
		if !okF || !okT {
			continue
		}
		v.Nodes[fi].Out += l.Weight
		v.Nodes[ti].In += l.Weight
		v.Links = append(v.Links, *l)
	}
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// librarySymbolLabel is a library symbol key's short name: what follows
// the package ("go:golang.org/x/crypto/bcrypt#GenerateFromPassword" is
// "bcrypt.GenerateFromPassword").
func librarySymbolLabel(key string) string {
	pkg, sym, ok := strings.Cut(key, "#")
	if !ok {
		return key
	}
	if i := strings.LastIndexAny(pkg, "/.\\:"); i >= 0 {
		pkg = pkg[i+1:]
	}
	if pkg == "" {
		return sym
	}
	return pkg + "." + sym
}

// MatchLibrarySymbol reports whether a library symbol key, as the index
// records it ("go:golang.org/x/crypto/bcrypt#GenerateFromPassword",
// "jvm:com.fasterxml.jackson.databind#ObjectMapper.readValue",
// "rs:regex#Regex::new"), is what want names. want is the key, or a
// function, a Type.method, a package and function, or a type or package
// (every member of it then matches), with ".", "::", "#", "/" or "\"
// between its parts. Letter case is not compared: a name in the wrong
// case must not read as "not called".
func MatchLibrarySymbol(key, want string) bool {
	if want == "" || key == want {
		return true
	}
	k, w := librarySymbolParts(key, true), librarySymbolParts(want, false)
	if len(w) == 0 || len(w) > len(k) {
		return false
	}
	for i := 0; i+len(w) <= len(k); i++ {
		hit := true
		for j := range w {
			if !strings.EqualFold(k[i+j], w[j]) {
				hit = false
				break
			}
		}
		if hit {
			return true
		}
	}
	return false
}

// librarySymbolParts splits a key or a typed name into its name parts,
// without the language prefix, a trailing "()" and Go major-version path
// elements ("v2").
func librarySymbolParts(s string, isKey bool) []string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, ':'); i > 0 && i <= 5 && i+1 < len(s) && s[i+1] != ':' {
		if lang := s[:i]; isKey || strings.Contains(s, "#") {
			if strings.IndexFunc(lang, func(r rune) bool { return r < 'a' || r > 'z' }) < 0 {
				s = s[i+1:]
			}
		}
	}
	if i := strings.IndexByte(s, '('); i > 0 {
		s = s[:i]
	}
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '.' || r == ':' || r == '#' || r == '/' || r == '\\' || r == ' '
	})
	out := parts[:0]
	for _, p := range parts {
		if len(p) >= 2 && p[0] == 'v' && strings.Trim(p[1:], "0123456789") == "" {
			continue
		}
		out = append(out, p)
	}
	return out
}
