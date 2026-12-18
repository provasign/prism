package graphui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// The SBOM and CBOM views: the same reports `prism sbom` and `prism cbom`
// write, drawn and downloadable. The package does not compute them; the
// command wires in functions that do (SetBOMs).

// LibraryInfo is one library's SBOM entry.
type LibraryInfo struct {
	PURL     string   `json:"purl,omitempty"`
	Evidence string   `json:"evidence,omitempty"`
	Direct   bool     `json:"direct,omitempty"`
	Dev      bool     `json:"dev,omitempty"`
	Local    bool     `json:"local,omitempty"`
	Licenses []string `json:"licenses,omitempty"`
	Scopes   []string `json:"scopes,omitempty"`
	Sources  []string `json:"sources,omitempty"`
	Notes    []string `json:"notes,omitempty"`
	// Issues: no license read; the version is not locked; a known
	// vulnerability.
	Issues []string `json:"issues,omitempty"`
	// Vulnerabilities: with SBOMAsk.Vulnerabilities, the ones known for
	// this version.
	Vulnerabilities []VulnInfo `json:"vulnerabilities,omitempty"`
}

// SBOMAsk is what the person viewing has allowed the SBOM to do beyond
// reading this machine: run package managers for build files nothing pins
// (in a temporary copy), and look vulnerabilities up at OSV.
type SBOMAsk struct {
	Resolve         bool `json:"resolve"`
	Vulnerabilities bool `json:"vulnerabilities"`
}

// VulnInfo is one known vulnerability of a library.
type VulnInfo struct {
	ID       string   `json:"id"`
	Aliases  []string `json:"aliases,omitempty"`
	Severity string   `json:"severity"`
	Summary  string   `json:"summary,omitempty"`
	Fixed    []string `json:"fixed,omitempty"`
	// Library: the package and version it affects, for the summary's list.
	Library string `json:"library,omitempty"`
}

// SBOMData is the SBOM the explorer serves.
type SBOMData struct {
	Complete        bool     `json:"complete"`
	Incomplete      string   `json:"incomplete,omitempty"`
	GraphIncomplete string   `json:"graphIncomplete,omitempty"`
	NotRead         []string `json:"notRead,omitempty"`
	NotCounted      string   `json:"notCounted,omitempty"`
	Components      int      `json:"components"`
	// Asked: what this SBOM was allowed to do; Resolved and ResolveFailed
	// the build files a package manager was asked about; VulnLookup what
	// the vulnerability lookup covered, Vulnerabilities what it found.
	Asked           SBOMAsk    `json:"asked"`
	Resolved        []string   `json:"resolved,omitempty"`
	ResolveFailed   []string   `json:"resolveFailed,omitempty"`
	VulnLookup      string     `json:"vulnLookup,omitempty"`
	Vulnerabilities []VulnInfo `json:"vulnerabilities,omitempty"`
	// Unpinned: packages only a build file names or states; resolving
	// could say more about them.
	Unpinned int `json:"unpinned"`
	// Libraries is keyed by LibraryKey.
	Libraries map[string]*LibraryInfo `json:"-"`
	CycloneDX []byte                  `json:"-"`
}

// LibraryKey keys a library by ecosystem, name and version, as the
// dependency graph names it (Maven group:artifact, npm @scope/name).
func LibraryKey(eco, name, version string) string { return eco + "|" + name + "|" + version }

// LibrarySite is one place the repository's code references a library.
type LibrarySite struct {
	File string `json:"file"`
	Line int    `json:"line"`
	From string `json:"from,omitempty"`
	Key  string `json:"key,omitempty"`
	Test bool   `json:"test,omitempty"`
	// NodeID: the indexed symbol holding the site, for the page's links.
	NodeID string `json:"nodeId,omitempty"`
}

// CryptoSite is one code site of a cryptographic asset.
type CryptoSite struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	From   string `json:"from,omitempty"`
	Fn     string `json:"fn,omitempty"`
	Via    string `json:"via,omitempty"`
	Test   bool   `json:"test,omitempty"`
	NodeID string `json:"nodeId,omitempty"`
	// Uncalled: in a function the call graph finds no caller for.
	Uncalled string `json:"uncalled,omitempty"`
}

// CryptoAssetInfo is one CBOM asset.
type CryptoAssetInfo struct {
	Ref        string `json:"ref"`
	Type       string `json:"type"`
	Name       string `json:"name"`
	Primitive  string `json:"primitive,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Weak       string `json:"weak,omitempty"`
	Unresolved bool   `json:"unresolved,omitempty"`
	// QuantumClass: quantum-vulnerable, post-quantum or hybrid; Quantum
	// the label with its standard and role.
	QuantumClass string       `json:"quantumClass,omitempty"`
	Quantum      string       `json:"quantum,omitempty"`
	QuantumRole  string       `json:"quantumRole,omitempty"`
	Sites        []CryptoSite `json:"sites"`
}

// CryptoProvider is a runtime or package the cryptography goes through.
type CryptoProvider struct {
	Name              string   `json:"name"`
	Kind              string   `json:"kind"`
	Version           string   `json:"version,omitempty"`
	VersionFrom       string   `json:"versionFrom,omitempty"`
	Sites             int      `json:"sites"`
	QuantumVulnerable int      `json:"quantumVulnerable"`
	PostQuantum       []string `json:"postQuantum,omitempty"`
	Note              string   `json:"note,omitempty"`
	// Library: a package's node in the Libraries view (pp:eco|name|version),
	// when the SBOM lists it.
	Library string `json:"library,omitempty"`
	// Assets: the names of the assets named through it.
	Assets []string `json:"assets,omitempty"`
}

// CryptoMaterial is a key, certificate or keystore file.
type CryptoMaterial struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	File      string `json:"file"`
	Line      int    `json:"line,omitempty"`
	Format    string `json:"format,omitempty"`
	Algorithm string `json:"algorithm,omitempty"`
	Subject   string `json:"subject,omitempty"`
	NotAfter  string `json:"notAfter,omitempty"`
	Encrypted bool   `json:"encrypted,omitempty"`
	Unread    string `json:"unread,omitempty"`
	Weak      string `json:"weak,omitempty"`
	Test      bool   `json:"test,omitempty"`
	// QuantumClass and Quantum: the key's algorithm and quantum computers.
	QuantumClass string `json:"quantumClass,omitempty"`
	Quantum      string `json:"quantum,omitempty"`
}

// CryptoSetting is a cryptography setting in a configuration file.
type CryptoSetting struct {
	File  string `json:"file"`
	Line  int    `json:"line"`
	Kind  string `json:"kind"`
	Key   string `json:"key"`
	Value string `json:"value"`
	Test  bool   `json:"test,omitempty"`
}

// CryptoData is the CBOM the explorer serves.
type CryptoData struct {
	Complete   bool   `json:"complete"`
	Incomplete string `json:"incomplete,omitempty"`
	NotCounted string `json:"notCounted,omitempty"`
	Operations int    `json:"operations"`
	NotAssets  int    `json:"notAssets"`
	// QuantumNotRead: what the quantum labels do not cover.
	QuantumNotRead string `json:"quantumNotRead,omitempty"`
	// CallerCaveat: what the call graph does not see, when sites were
	// checked for callers.
	CallerCaveat string            `json:"callerCaveat,omitempty"`
	Assets       []CryptoAssetInfo `json:"assets"`
	// Providers: the runtimes and packages the cryptography goes through,
	// with what each offers for post-quantum cryptography by version.
	Providers []CryptoProvider `json:"providers,omitempty"`
	Materials []CryptoMaterial `json:"materials,omitempty"`
	Settings  []CryptoSetting  `json:"settings,omitempty"`
	CycloneDX []byte           `json:"-"`
}

// SBOMFunc computes the SBOM; CBOMFunc the CBOM; LibrarySitesFunc the
// code sites that reference one library, with a note when none could be
// recorded.
type (
	SBOMFunc         func(ctx context.Context, ask SBOMAsk) (*SBOMData, error)
	CBOMFunc         func(ctx context.Context) (*CryptoData, error)
	LibrarySitesFunc func(ctx context.Context, eco, name, version string) ([]LibrarySite, string, error)
)

// SetBOMs enables the SBOM details, the library sites, the Crypto view and
// the downloads. Any of them may be nil.
func (s *Server) SetBOMs(sbom SBOMFunc, cbom CBOMFunc, sites LibrarySitesFunc) {
	s.sbom, s.cbom, s.libSites = sbom, cbom, sites
}

// SetBOMStamp installs a read-only checkout check before the first load.
func (s *Server) SetBOMStamp(stamp func() string) { s.bomStamp = stamp }

func (s *Server) checkBOM() error {
	if s.bomStamp != nil {
		at := s.bomLoaded.Load()
		if at == nil || *at == "" {
			return errors.New("index freshness could not be verified. Select Re-index to retry and load BOM data")
		}
		if *at != s.bomStamp() {
			return errors.New("checkout or index changed. Select Re-index to refresh BOM data")
		}
	}
	return nil
}

// bomCache holds one computed report per loaded index.
type bomCache[T any] struct {
	mu  sync.Mutex
	at  int64
	val *T
}

func (c *bomCache[T]) get(at int64, f func() (*T, error)) (*T, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.val != nil && c.at == at {
		return c.val, nil
	}
	v, err := f()
	if err != nil {
		return nil, err
	}
	c.val, c.at = v, at
	return v, nil
}

func (s *Server) sbomData(ctx context.Context) (*SBOMData, error) {
	if err := s.checkBOM(); err != nil {
		return nil, err
	}
	if s.sbom == nil {
		return nil, errors.New("the SBOM is not available in this server")
	}
	s.askMu.Lock()
	ask := s.ask
	s.askMu.Unlock()
	return s.sbomCache.get(s.loadedAt.Load(), func() (*SBOMData, error) { return s.sbom(ctx, ask) })
}

// sbomAsk answers POST /api/sbom/ask {"resolve":bool,"vulnerabilities":bool}:
// the person's permission for the SBOM to run package managers or to ask
// OSV. It holds until changed or the server stops; the SBOM is computed
// again and its summary returned. Like reload, it needs a header a
// cross-origin request cannot set.
func (s *Server) sbomAsk(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Prism-Graph") == "" {
		writeErr(w, http.StatusForbidden, errors.New("missing X-Prism-Graph header"))
		return
	}
	var ask SBOMAsk
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&ask); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.askMu.Lock()
	changed := s.ask != ask
	s.ask = ask
	s.askMu.Unlock()
	if changed {
		s.sbomCache.reset()
	}
	s.sbomView(w, r)
}

func (c *bomCache[T]) reset() {
	c.mu.Lock()
	c.val = nil
	c.mu.Unlock()
}

func (s *Server) cbomData(ctx context.Context) (*CryptoData, error) {
	if err := s.checkBOM(); err != nil {
		return nil, err
	}
	if s.cbom == nil {
		return nil, errors.New("the CBOM is not available in this server")
	}
	return s.cbomCache.get(s.loadedAt.Load(), func() (*CryptoData, error) { return s.cbom(ctx) })
}

// download answers /api/sbom.cdx.json and /api/cbom.cdx.json with the
// CycloneDX document the command line writes.
func (s *Server) download(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var doc []byte
		var err error
		if kind == "sbom" {
			var d *SBOMData
			if d, err = s.sbomData(r.Context()); err == nil {
				doc = d.CycloneDX
			}
		} else {
			var d *CryptoData
			if d, err = s.cbomData(r.Context()); err == nil {
				doc = d.CycloneDX
			}
		}
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err)
			return
		}
		name := strings.Map(func(r rune) rune {
			if r == '"' || r == '\\' || r < ' ' || r == '/' {
				return '_'
			}
			return r
		}, s.Model().Meta().Name)
		w.Header().Set("Content-Type", "application/vnd.cyclonedx+json")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.%s.cdx.json"`, name, kind))
		_, _ = w.Write(doc)
	}
}

// SBOMSummary is /api/sbom: the SBOM's completeness and the libraries
// with an issue.
type SBOMSummary struct {
	*SBOMData
	Issues []SBOMIssue `json:"issues,omitempty"`
	// NoLicense, Unlocked, Vulnerable count the libraries with each issue.
	NoLicense  int `json:"noLicense"`
	Unlocked   int `json:"unlocked"`
	Vulnerable int `json:"vulnerable"`
}

// SBOMIssue is one library with an issue.
type SBOMIssue struct {
	ID     string   `json:"id"`
	Label  string   `json:"label"`
	Issues []string `json:"issues"`
}

func (s *Server) sbomView(w http.ResponseWriter, r *http.Request) {
	d, err := s.sbomData(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	out := SBOMSummary{SBOMData: d}
	// Only libraries the dependency graph draws can be opened.
	var g *pkgGraph
	if s.packages != nil {
		g, _ = s.pkgGraph(r.Context())
	}
	if g != nil {
		for id, n := range g.nodes {
			if n.Unit != "" {
				continue
			}
			li := d.Libraries[LibraryKey(n.Ecosystem, n.Name, n.Version)]
			if li == nil || len(li.Issues) == 0 {
				continue
			}
			out.Issues = append(out.Issues, SBOMIssue{ID: id, Label: n.Name + "@" + n.Version, Issues: li.Issues})
		}
		sort.Slice(out.Issues, func(i, j int) bool { return out.Issues[i].Label < out.Issues[j].Label })
	}
	for _, li := range d.Libraries {
		for _, is := range li.Issues {
			switch is {
			case IssueNoLicense:
				out.NoLicense++
			case IssueUnlocked:
				out.Unlocked++
			case IssueVulnerable:
				out.Vulnerable++
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// SBOMCryptoView is /api/sbom/crypto: the SBOM packages the code's
// cryptography goes through, from the CBOM, and the sites that go through
// a runtime instead.
type SBOMCryptoView struct {
	Packages     []CryptoProvider `json:"packages"`
	RuntimeSites int              `json:"runtimeSites"`
}

func (s *Server) sbomCryptoView(w http.ResponseWriter, r *http.Request) {
	d, err := s.cbomData(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	out := SBOMCryptoView{Packages: []CryptoProvider{}}
	for _, p := range d.Providers {
		if p.Kind == "runtime" {
			out.RuntimeSites += p.Sites
			continue
		}
		out.Packages = append(out.Packages, p)
	}
	writeJSON(w, http.StatusOK, out)
}

// The issues a library's SBOM entry can have.
const (
	IssueNoLicense = "no license read"
	IssueUnlocked  = "version not locked"
	// IssueVulnerable is first among a library's issues when it has one.
	IssueVulnerable = "known vulnerability"
)

// LibraryView is /api/library: one library's SBOM entry.
type LibraryView struct {
	*LibraryInfo
	Known bool `json:"known"`
}

func (s *Server) libraryView(w http.ResponseWriter, r *http.Request) {
	eco, name, version, err := s.libraryOf(r)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	d, err := s.sbomData(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	li := d.Libraries[LibraryKey(eco, name, version)]
	if li == nil {
		writeJSON(w, http.StatusOK, LibraryView{LibraryInfo: &LibraryInfo{}})
		return
	}
	writeJSON(w, http.StatusOK, LibraryView{LibraryInfo: li, Known: true})
}

// libraryOf reads ?id=pp:<eco>|<name>|<version>, a library drawn in the
// Libraries view.
func (s *Server) libraryOf(r *http.Request) (eco, name, version string, err error) {
	id := r.URL.Query().Get("id")
	rest, ok := strings.CutPrefix(id, "pp:")
	if !ok {
		return "", "", "", fmt.Errorf("%q is not a library", id)
	}
	eco, rest, _ = strings.Cut(rest, "|")
	i := strings.LastIndex(rest, "|")
	if eco == "" || i < 0 {
		return "", "", "", fmt.Errorf("%q is not a library", id)
	}
	return eco, rest[:i], rest[i+1:], nil
}

// librarySitesView answers /api/library-sites?id=: where the code uses
// the library, each site placed on its enclosing symbol.
func (s *Server) librarySitesView(w http.ResponseWriter, r *http.Request) {
	if s.libSites == nil {
		writeErr(w, http.StatusNotImplemented, errors.New("library sites are not available in this server"))
		return
	}
	eco, name, version, err := s.libraryOf(r)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	sites, note, err := s.libSites(r.Context(), eco, name, version)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	m := s.Model()
	for i := range sites {
		if j, ok := m.enclosing(sites[i].File, sites[i].Line); ok {
			sites[i].NodeID = "s:" + m.syms[j].ID
		}
	}
	if sites == nil {
		sites = []LibrarySite{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sites": sites, "note": note})
}

// libraryIssues marks the drawn libraries whose SBOM entry has an issue.
// It does nothing when the SBOM cannot be computed: the view still draws.
func (s *Server) libraryIssues(ctx context.Context, g *pkgGraph, v *PackagesGraph) {
	if s.sbom == nil {
		return
	}
	d, err := s.sbomData(ctx)
	if err != nil {
		return
	}
	for i := range v.Nodes {
		n, ok := g.nodes[v.Nodes[i].ID]
		if !ok || n.Unit != "" {
			continue
		}
		if li := d.Libraries[LibraryKey(n.Ecosystem, n.Name, n.Version)]; li != nil && len(li.Issues) > 0 {
			v.Nodes[i].Issue = strings.Join(li.Issues, "; ")
		}
	}
}

// cryptoNodeCap caps the Crypto view's drawn nodes.
const cryptoNodeCap = 400

// CryptoGraph is the Crypto view: each asset linked from the symbols
// that use it, and the whole CBOM for the panel.
type CryptoGraph struct {
	Graph
	*CryptoData
}

func (s *Server) cryptoView(w http.ResponseWriter, r *http.Request) {
	d, err := s.cbomData(r.Context())
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, buildCryptoView(s.Model(), d, boolParam(r, "tests")))
}

func buildCryptoView(m *Model, d *CryptoData, tests bool) *CryptoGraph {
	repo := m.Meta().Name
	v := &CryptoGraph{Graph: Graph{Nodes: []Node{}, Links: []Link{}, IncludeTests: tests,
		Scope: Node{ID: "", Label: repo, Type: "crypto"}, Crumbs: []Crumb{{ID: "", Label: repo}}}}
	// The panel's copy carries every site with its symbol; the graph
	// leaves test sites out unless tests are on.
	cd := *d
	cd.Assets = make([]CryptoAssetInfo, len(d.Assets))
	drawn := map[string]int{}
	links := map[[2]string]*Link{}
	draw := func(n Node) bool {
		if _, ok := drawn[n.ID]; ok {
			return true
		}
		if len(v.Nodes) >= cryptoNodeCap {
			v.Hidden++
			return false
		}
		drawn[n.ID] = len(v.Nodes)
		v.Nodes = append(v.Nodes, n)
		return true
	}
	// Weak assets first, so the cap never hides them.
	order := make([]int, len(d.Assets))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return (d.Assets[order[a]].Weak != "") && (d.Assets[order[b]].Weak == "")
	})
	for _, ai := range order {
		a := d.Assets[ai]
		sites := make([]CryptoSite, len(a.Sites))
		copy(sites, a.Sites)
		aid := "ca:" + a.Ref
		label := a.Name
		an := Node{ID: aid, Label: label, Type: "crypto", Kind: a.Type, Issue: a.Weak, Detail: a.Primitive}
		assetDrawn := false
		for i := range sites {
			st := &sites[i]
			j, ok := m.enclosing(st.File, st.Line)
			if !ok {
				continue
			}
			sn := m.symNode(j)
			st.NodeID = sn.ID
			if st.Test && !tests {
				continue
			}
			if !assetDrawn {
				if !draw(an) {
					continue
				}
				assetDrawn = true
			}
			if _, ok := drawn[sn.ID]; !ok && !draw(sn) {
				continue
			}
			key := [2]string{sn.ID, aid}
			kind := st.Fn
			if kind == "" {
				kind = "uses"
			}
			if l := links[key]; l != nil {
				l.Weight++
				l.Kinds[kind]++
				continue
			}
			links[key] = &Link{From: sn.ID, To: aid, Weight: 1, Kinds: map[string]int{kind: 1}}
			v.Nodes[drawn[sn.ID]].Out++
			v.Nodes[drawn[aid]].In++
		}
		a.Sites = sites
		cd.Assets[ai] = a
	}
	keys := make([][2]string, 0, len(links))
	for k := range links {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i][0]+keys[i][1] < keys[j][0]+keys[j][1] })
	for _, k := range keys {
		v.Links = append(v.Links, *links[k])
	}
	v.CryptoData = &cd
	return v
}
