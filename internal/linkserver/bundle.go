// Package linkserver holds what a shared Prism link server stores and
// answers: per repository and commit, where that repository references
// symbols other repositories declare, and what it declares itself.
//
// A bundle carries locations, one line of source per reference, and
// declaration signatures. It carries no source bodies: answering "who uses
// this" for repositories that are not on a machine needs no more, and a
// server that never holds bodies is a smaller thing to protect.
package linkserver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	groveeng "github.com/provasign/grove/pkg/grove"
	"github.com/provasign/prism/v2/internal/boundary"
)

// FormatVersion is the bundle format this build writes and the newest one
// a server accepts. 0 is the v1.3.x format, which had no format field.
// 2 is self-contained for versions: the index snapshot it was read from,
// per-language coverage of reference sites, the dependency instances each
// build unit resolves, and which instance each site goes to. A server
// answers 0 and 1 with the declared requirement only.
// 3 adds HTTP boundaries (internal/boundary): a route the repository
// serves is a declaration under its boundary key ("http:GET /orders/{}"),
// and a call it makes is a reference to that key. A server that accepts
// only up to 2 is sent the bundle without them (Bundle.Downgrade).
// 4 adds gRPC methods ("grpc:CartService/AddItem"), the same way. A server
// that accepts up to 3 is sent the bundle without those.
// 5 adds reach: on a call across a boundary, the routes and rpcs of the
// same repository whose handlers lead to it, and on a served one the calls
// its handler leads to (boundary.Reach), and the service a route belongs
// to. A server that accepts up to 4 is sent the bundle without them.
// 6 adds the rules of a gateway the repository configures: which public
// paths go to which service, and as what (boundary.Gateways); and queues,
// topics and message types (boundary.Messages), a consumer as a declaration
// ("topic:orders") and a sender as a reference. A server
// that accepts up to 5 is sent the bundle without them.
// 7 folds the sites of a symbol used thousands of times into one record per
// file (Site.Also, Bundle.Compact). A server that accepts up to 6 is sent
// them written out.
// 8 adds settings: the address a deployment's files give one
// ("setting:ordersurl"), and the calls made through one whose address the
// calling repository does not have ("httpset:ordersurl") or to a public host
// ("httphost:orders.example.com"); and what a service map says
// (boundary.ServiceMap), from the repository the server takes one from.
const FormatVersion = 8

// SettingFormat is the first format that carries settings.
const SettingFormat = 8

// ReachFormat is the first format that carries reach.
const ReachFormat = 5

// compactFormat is the first format that carries Site.Also.
const compactFormat = 7

// GatewayFormat is the first format that carries the rules of a gateway,
// and the queues, topics and messages a repository takes from and sends to.
const GatewayFormat = 6

// keyFormat is the first bundle format that carries a key: 3 for HTTP
// boundaries, 4 for gRPC, 6 for gateway rules and messages, 0 for a symbol key.
func keyFormat(key string) int {
	switch {
	case strings.HasPrefix(key, "setting:"), strings.HasPrefix(key, "settingto:"), strings.HasPrefix(key, "httpset:"), strings.HasPrefix(key, "httphost:"), boundary.IsMapKey(key):
		return SettingFormat
	case strings.HasPrefix(key, "httpgw:"), strings.HasPrefix(key, "httpgwto:"), boundary.IsNamedKey(key), boundary.IsCSharpKey(key):
		return GatewayFormat
	case strings.HasPrefix(key, "grpc:"):
		return 4
	case strings.HasPrefix(key, "http:"), strings.HasPrefix(key, "httpsvc:"):
		return 3
	}
	return 0
}

// Bundle is one repository's link data at one commit.
type Bundle struct {
	Format   int                        `json:"format"`
	Repo     string                     `json:"repo"` // stable name: host/org/repo, or the directory name
	SHA      string                     `json:"sha"`
	Ref      string                     `json:"ref,omitempty"` // branch it was exported from
	Dirty    bool                       `json:"dirty,omitempty"`
	Created  string                     `json:"created"`
	Packages []groveeng.ManifestPackage `json:"packages"`
	Requires []Require                  `json:"requires"`
	Refs     []Site                     `json:"refs"`
	Defs     []Def                      `json:"defs"`
	// Format 2.
	Index        *IndexIdentity `json:"index,omitempty"`
	Coverage     []Coverage     `json:"coverage,omitempty"`
	Dependencies []Dependency   `json:"dependencies,omitempty"`
	// Format 3.
	Boundaries *BoundarySummary `json:"boundaries,omitempty"`
}

// BoundarySummary says what the boundary extraction found, and what it saw
// and could not turn into a key.
type BoundarySummary struct {
	Serves int `json:"serves"`
	Calls  int `json:"calls"`
	// Forwards counts the gateway rules (format 6).
	Forwards int `json:"forwards,omitempty"`
	// Messages counts the places that take or send a message (format 6).
	Messages int `json:"messages,omitempty"`
	// Tables counts the places that create or use a table, Programs the
	// mainframe programs and transactions, and the calls to them (format 6).
	Tables   int `json:"tables,omitempty"`
	Programs int `json:"programs,omitempty"`
	// Settings counts the addresses given to settings (format 8).
	Settings int `json:"settings,omitempty"`
	// Mapped counts what a service map says (format 8).
	Mapped int `json:"mapped,omitempty"`
	// Services are the names the repository's services register under.
	Services []string      `json:"services,omitempty"`
	Gaps     []BoundaryGap `json:"gaps,omitempty"` // at most maxBoundaryGaps
	// GapCount counts every gap, listed or not.
	GapCount int `json:"gapCount,omitempty"`
}

// BoundaryGap is a route or call that was seen and not understood.
type BoundaryGap struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Why  string `json:"why"`
}

const (
	maxBoundaryGaps = 500
	maxForwards     = 5000
	maxSettings     = 5000
	maxMapped       = 200000
)

// boundaryKeyPrefixes are the key schemes format 3 adds.
var boundaryKeyPrefixes = []string{"http:", "httpsvc:", "grpc:", "httpgw:", "httpgwto:", "topic:", "event:", "table:", "program:", "transaction:",
	"setting:", "settingto:", "httpset:", "httphost:", "maphost:", "maprepo:", "mapsvc:", "mapname:", "map:"}

// IsBoundaryKey reports whether key names a boundary and not a symbol.
func IsBoundaryKey(key string) bool {
	for _, p := range boundaryKeyPrefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// DropMap removes what a service map says, and returns how much it was. A
// map speaks for the whole organisation, so a server takes one only from
// the repository its operator names; from any other it would let one
// repository say where everybody's calls go.
func (b *Bundle) DropMap() int {
	keep, n := b.Defs[:0], 0
	for _, d := range b.Defs {
		if boundary.IsMapKey(d.Key) || d.Via == boundary.ServiceMapVia {
			n++
			continue
		}
		keep = append(keep, d)
	}
	b.Defs = keep
	if n > 0 && b.Boundaries != nil {
		b.Boundaries.Mapped = 0
	}
	return n
}

// HasReach reports whether the bundle says which of its routes lead to
// which of its calls (format 5).
func (b *Bundle) HasReach() bool {
	for i := range b.Refs {
		if len(b.Refs[i].Reached) > 0 {
			return true
		}
	}
	return false
}

// Downgrade rewrites the bundle in an older format, without the
// boundaries that format does not carry: to 4 without reach, to 3 without
// gRPC, to 2 without any. It reports whether anything was removed.
func (b *Bundle) Downgrade(format int) bool {
	if format >= b.Format || format < 2 {
		return false
	}
	removed := false
	if format < compactFormat && b.Format >= compactFormat {
		removed = b.uncompact() > 0
	}
	refs := b.Refs[:0:0]
	for _, r := range b.Refs {
		if keyFormat(r.Key) > format {
			continue
		}
		if format < 3 {
			r.Target, r.Via, r.Route = "", "", ""
		}
		if format < ReachFormat && len(r.Reached) > 0 {
			r.Reached, removed = nil, true
		}
		refs = append(refs, r)
	}
	defs := b.Defs[:0:0]
	for _, d := range b.Defs {
		if keyFormat(d.Key) > format {
			continue
		}
		if format < 3 {
			d.Symbol, d.Via = "", ""
		}
		if format < 4 {
			d.Request, d.Response, d.Types = "", "", nil
		}
		if format < ReachFormat {
			removed = removed || len(d.Reaches) > 0
			d.Service, d.Reaches = "", nil
		}
		defs = append(defs, d)
	}
	removed = removed || len(refs) != len(b.Refs) || len(defs) != len(b.Defs)
	b.Refs, b.Defs, b.Format = refs, defs, format
	if sum := b.Boundaries; sum != nil {
		if format < 3 {
			b.Boundaries, removed = nil, true
		} else {
			// Count what is left.
			left := *sum
			left.Serves, left.Calls = 0, 0
			if format < SettingFormat {
				left.Settings, left.Mapped = 0, 0
			}
			if format < GatewayFormat {
				left.Forwards, left.Messages, left.Tables, left.Programs = 0, 0, 0, 0
			}
			for _, d := range defs {
				if d.Kind == "http-route" || d.Kind == "grpc-method" {
					left.Serves++
				}
			}
			for _, r := range refs {
				if strings.HasPrefix(r.Key, "http:") || strings.HasPrefix(r.Key, "grpc:") {
					left.Calls++
				}
			}
			b.Boundaries = &left
		}
	}
	return removed
}

// IndexIdentity is the index snapshot a bundle was read from. Head is the
// commit the index was last written at, which can differ from the bundle's
// SHA (the checkout at export) when the refresh failed: Stale says so.
type IndexIdentity struct {
	Head     string `json:"head,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Built    string `json:"built,omitempty"`
	Resolver string `json:"resolver,omitempty"`
	Stale    bool   `json:"stale,omitempty"`
}

// Coverage says, for one language, whether its reference sites into
// dependencies were recorded: complete, partial, import-scoped, absent,
// not-recorded or unsupported, as `prism deps` reports it.
type Coverage struct {
	Language string `json:"language"`
	Files    int    `json:"files"`
	State    string `json:"state"`
	Detail   string `json:"detail,omitempty"`
}

// Dependency is one dependency instance a build unit resolves: portable,
// with no machine-local path (Path is repo-relative, an npm install path).
// Evidence says how the version is known: declared, locked, observed or
// unknown.
type Dependency struct {
	Scope     string `json:"scope,omitempty"`
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	Version   string `json:"version,omitempty"`
	Evidence  string `json:"evidence"`
	Source    string `json:"source,omitempty"`
	Path      string `json:"path,omitempty"`
	Direct    bool   `json:"direct,omitempty"`
	Dev       bool   `json:"dev,omitempty"`
	Local     bool   `json:"local,omitempty"`
	Note      string `json:"note,omitempty"`
}

// Attribution is what a format 2 bundle adds from the dependency analysis.
// Site gives a reference site's dependency instance (1-based into
// Dependencies, 0 for none) and whether it is the repository's own code.
type Attribution struct {
	Coverage     []Coverage
	Dependencies []Dependency
	Site         func(key, file string, line, col int) (dep int, own bool)
}

// Attributor computes the Attribution for the index under root.
type Attributor func(ctx context.Context, root string) (Attribution, error)

// Require is one dependency a repository declares, as uploaded. It is the
// manifest requirement without its machine-local parts: Grove's LocalPath is
// an absolute path on the machine that exported the bundle (a CI runner's
// workspace) and its Evidence line can quote one (a go.work use), so neither
// leaves the machine. Local says only that the dependency was built from a
// local directory, so the version is not what it was built against.
type Require struct {
	Manifest  string `json:"manifest"`
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	Version   string `json:"version,omitempty"`
	Local     bool   `json:"local,omitempty"`
}

// uploadRequires drops the machine-local parts of manifest requirements, and
// go.work co-members the repository does not itself require.
func uploadRequires(reqs []groveeng.ManifestRequire) []Require {
	out := []Require{}
	for _, r := range reqs {
		if r.CoMember {
			continue
		}
		out = append(out, Require{Manifest: r.Manifest, Ecosystem: r.Ecosystem, Name: r.Name,
			Version: r.Version, Local: r.LocalPath != ""})
	}
	return out
}

// Site is one place a repository references another's symbol.
type Site struct {
	Key  string `json:"key"`
	File string `json:"file"`
	From string `json:"from"`
	Line int    `json:"line"`
	Col  int    `json:"col,omitempty"`
	Text string `json:"text,omitempty"`
	Test bool   `json:"test,omitempty"`
	// Format 2: Dep is the 1-based position in the bundle's Dependencies
	// of the instance the site goes to (0: unattributed); Own marks a site
	// into the repository's own code.
	Dep int  `json:"dep,omitempty"`
	Own bool `json:"own,omitempty"`
	// Format 3, on a call across a boundary: Target is what names the
	// other side in the code (a service name, a host, "${property}"; ""
	// when the code does not say), Via the client library. A call that
	// names a service is recorded a second time under the service's key
	// ("httpsvc:accounts"), with Route holding the call's own key: the
	// path in the calling code may carry a prefix the serving code does
	// not (a context path, a gateway), and the name is what both share.
	Target string `json:"target,omitempty"`
	Via    string `json:"via,omitempty"`
	Route  string `json:"route,omitempty"`
	// Format 5, on a call across a boundary: the keys of the routes and
	// rpcs this repository serves whose handlers lead to the call through
	// its own call graph. At most boundary.MaxReachedFrom.
	Reached []string `json:"reached,omitempty"`
	// Format 7: the other lines of File that reference Key, ascending, of a
	// symbol with so many uses that they are kept by file.
	Also []int `json:"also,omitempty"`
	// Format 8, on a call across a boundary: the setting its address comes
	// from, and where that is given the value Target has.
	Setting string `json:"setting,omitempty"`
	SetIn   string `json:"setIn,omitempty"`
}

// Reach is a call across a boundary that a served route's handler leads to.
type Reach struct {
	Key    string `json:"key"`
	Target string `json:"target,omitempty"`
	File   string `json:"file"`
	Line   int    `json:"line"`
	Own    bool   `json:"own,omitempty"` // to a route this repository serves itself
	// Path is the path of an HTTP call as written, when the key, in lower
	// case, does not show it.
	Path string `json:"path,omitempty"`
	// Setting is the setting the address comes from when this repository
	// says what it is, and SetIn where ("file:line").
	Setting string `json:"setting,omitempty"`
	SetIn   string `json:"setIn,omitempty"`
}

// Def is one symbol a repository declares that others can reference.
type Def struct {
	Key       string `json:"key"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Signature string `json:"signature,omitempty"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	// Format 3, on a served boundary: Symbol is the key of the symbol that
	// serves it (the handler method), Via the framework.
	Symbol string `json:"symbol,omitempty"`
	Via    string `json:"via,omitempty"`
	// Format 4, on a served boundary: what it takes and gives, as the code
	// or the contract names the types, and the fields of those types.
	Request  string    `json:"request,omitempty"`
	Response string    `json:"response,omitempty"`
	Types    []DefType `json:"types,omitempty"` // at most MaxDefTypes
	// Format 5, on a served boundary: Service is the name its module
	// registers under ("" when not configured), Reaches the calls to other
	// services its handler leads to, at most boundary.MaxReaches.
	Service string  `json:"service,omitempty"`
	Reaches []Reach `json:"reaches,omitempty"`
	// Format 6, on a gateway's rule (kind "http-forward").
	Forward *Forward `json:"forward,omitempty"`
	// Format 8, on a served route with no Service: what it is likely
	// deployed as, by its module's directory or its repository's name.
	Called string `json:"called,omitempty"`
	// Format 8, on a setting's address (kind "setting").
	Setting *SettingValue `json:"setting,omitempty"`
}

// SettingValue is the address a deployment gives a setting. Only addresses
// are uploaded: a setting that holds anything else is not.
type SettingValue struct {
	Host     string `json:"host"`
	Path     string `json:"path,omitempty"`
	Workload string `json:"workload,omitempty"` // what it is given to
}

// Forward is a rule of a gateway this repository configures: a request for
// a path at or below From goes to Target with From replaced by To. It is
// stored twice, under the fixed start of From ("httpgw:/api/customer") and
// under the service it leads to ("httpgwto:customers-service").
type Forward struct {
	From    string   `json:"from"`
	To      string   `json:"to"`
	Rest    bool     `json:"rest,omitempty"` // false: From is one whole path
	Methods []string `json:"methods,omitempty"`
	Target  string   `json:"target"`
}

// DefType is a data type of a served boundary's contract: its name and
// its fields as written ("String customerId"). Never a body.
type DefType struct {
	Name   string   `json:"name"`
	Fields []string `json:"fields,omitempty"` // at most MaxTypeFields
}

const (
	MaxDefTypes   = 6
	MaxTypeFields = 40
)

// Build reads the existing index and manifests under root into a bundle.
// repo and ref override what git reports; both may be empty. It fails when
// root has no index.
func Build(ctx context.Context, root, repo, ref string) (Bundle, error) {
	return BuildAttributed(ctx, root, repo, ref, nil)
}

// BuildAttributed is Build with the dependency attribution of format 2.
// With attr nil the bundle has no coverage, instances or site mapping.
func BuildAttributed(ctx context.Context, root, repo, ref string, attr Attributor) (Bundle, error) {
	r, err := groveeng.OpenReader(root)
	if err != nil {
		return Bundle{}, err
	}
	defer r.Close()
	manifests := groveeng.ScanManifests(root)
	b := Bundle{
		Format: FormatVersion, Repo: repo, Ref: ref, Created: time.Now().UTC().Format(time.RFC3339),
		Packages: manifests.Packages, Requires: uploadRequires(manifests.Requires),
	}
	b.SHA = gitOut(root, "rev-parse", "HEAD")
	if b.Ref == "" {
		b.Ref = gitOut(root, "symbolic-ref", "--quiet", "--short", "HEAD")
	}
	b.Dirty = gitOut(root, "status", "--porcelain", "--untracked-files=no") != ""
	if b.Repo == "" {
		b.Repo = LocalRepoName(root)
	}
	st := r.State(ctx)
	b.Index = &IndexIdentity{Head: st.Head, Ref: st.Ref, Built: st.Finished, Resolver: st.Resolver,
		Stale: st.Head != "" && b.SHA != "" && st.Head != b.SHA}
	var a Attribution
	if attr != nil {
		if a, err = attr(ctx, root); err != nil {
			return Bundle{}, err
		}
		b.Coverage, b.Dependencies = a.Coverage, a.Dependencies
	}
	refs, err := r.AllExternalRefs(ctx)
	if err != nil {
		return Bundle{}, err
	}
	files := map[string][]string{}
	for _, ref := range refs {
		if strings.HasPrefix(ref.Key, "cs:") {
			continue // the index has few of C#'s: boundary.CSharpRefs reads them below
		}
		src, ok := files[ref.File]
		if !ok {
			if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(ref.File))); err == nil {
				src = strings.Split(string(data), "\n")
			}
			files[ref.File] = src
		}
		s := Site{Key: ref.Key, File: ref.File, From: ref.From, Line: ref.Line, Col: ref.Col, Test: isTestPath(ref.File)}
		if a.Site != nil {
			s.Dep, s.Own = a.Site(ref.Key, ref.File, ref.Line, ref.Col)
		}
		if ref.Line >= 1 && ref.Line <= len(src) {
			s.Text = CleanLine(strings.TrimSpace(strings.TrimRight(src[ref.Line-1], "\r")), keyLeaf(ref.Key))
		}
		b.Refs = append(b.Refs, s)
	}
	syms, err := r.AllSymbols(ctx)
	if err != nil {
		return Bundle{}, err
	}
	inherited, err := r.InheritedMappings(ctx)
	if err != nil {
		return Bundle{}, err
	}
	bsyms := make([]boundary.Symbol, 0, len(syms))
	seenFile := map[string]bool{}
	var sourceFiles []string
	for _, s := range syms {
		key, ok := groveeng.SymbolKey(root, s)
		if ok {
			b.Defs = append(b.Defs, Def{Key: key, Kind: string(s.Kind), Name: s.QualifiedName,
				Signature: CleanLine(s.Signature, ""), File: s.FilePath, Line: s.Span.Start})
		}
		if !seenFile[s.FilePath] {
			seenFile[s.FilePath] = true
			sourceFiles = append(sourceFiles, s.FilePath)
		}
		switch {
		case len(s.Annotations) > 0, s.Kind == "method", s.Kind == "class", s.Kind == "function", s.Kind == "constructor", s.Kind == "interface":
			bsyms = append(bsyms, boundary.Symbol{Kind: string(s.Kind), Name: s.Name, Qualified: s.QualifiedName, Parent: s.ParentSymbol,
				File: s.FilePath, Line: s.Span.Start, End: s.Span.End, Annotations: s.Annotations, Key: key, ID: s.ID, Inherited: BoundaryInherited(inherited[s.ID])})
		}
	}
	brefs := make([]boundary.Ref, len(refs))
	for i, ref := range refs {
		brefs[i] = boundary.Ref{Key: ref.Key, File: ref.File, From: ref.From, Line: ref.Line}
	}
	read := func(file string) []string {
		src, ok := files[file]
		if !ok {
			if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file))); err == nil {
				src = strings.Split(string(data), "\n")
			}
			files[file] = src
		}
		return src
	}
	found := boundary.Java(bsyms, brefs, read)
	found.Merge(boundary.OpenAPI(func() []string { return boundary.SpecFiles(root) }, bsyms, read))
	found.Merge(boundary.GRPC(func() []string { return boundary.ProtoFiles(root) }, sourceFiles, bsyms, brefs, read, false))
	found.Merge(boundary.DotNet(sourceFiles, func() []string { return boundary.ProjectFiles(root) }, bsyms, read))
	// JavaScript: every tracked source file, not only the indexed ones. A
	// .vue file has calls and no symbols.
	nodeFiles, msgFiles := sourceFiles, sourceFiles
	for _, f := range sourceFiles {
		if boundary.ReadsNode(f) {
			nodeFiles = boundary.NodeFiles(root)
			break
		}
	}
	found.Merge(boundary.Node(nodeFiles, func() []string { return boundary.PackageFiles(root) }, bsyms, read))
	found.Merge(boundary.Scripts(sourceFiles, func() []string { return boundary.ModuleFiles(root) }, bsyms, read))
	found.Merge(boundary.Messages(msgFiles, bsyms, read))
	found.Merge(boundary.Tables(msgFiles, boundary.TableFiles(root), bsyms, read))
	found.Merge(boundary.Mainframe(boundary.MainframeFiles(root), read))
	found.Merge(boundary.Gateways(boundary.GatewayFiles(root), sourceFiles, read))
	webFiles := func() []string { return boundary.WebFiles(root) }
	found.Merge(boundary.Servlets(webFiles, bsyms, read))
	found.PlaceServlets(webFiles, bsyms, read)
	found.DropTests()
	readSettings(&found, root, read)
	boundary.Shapes(&found, bsyms, read)
	boundary.Reach(&found, bsyms, read, func(ids []string) []boundary.CallEdge {
		edges, err := r.CallersInto(ctx, ids)
		if err != nil {
			return nil
		}
		out := make([]boundary.CallEdge, len(edges))
		for i, e := range edges {
			out[i] = boundary.CallEdge{From: e.From, To: e.To, Lines: e.Lines}
		}
		return out
	})
	addBoundaries(&b, found, read)
	var csharp []string // with the files that only import: global usings
	for _, f := range sourceFiles {
		if boundary.ReadsDotNet(f) {
			csharp = boundary.CSharpFiles(root)
			break
		}
	}
	for _, ref := range boundary.CSharpRefs(csharp, func() []string { return boundary.ProjectFiles(root) }, bsyms, read) {
		s := Site{Key: ref.Key, File: ref.File, From: ref.From, Line: ref.Line, Test: isTestPath(ref.File)}
		if src := read(ref.File); ref.Line >= 1 && ref.Line <= len(src) && !strings.HasPrefix(ref.Key, "csns:") && !s.Test {
			s.Text = CleanLine(strings.TrimSpace(strings.TrimRight(src[ref.Line-1], "\r")), keyLeaf(ref.Key))
		}
		b.Refs = append(b.Refs, s)
	}
	sort.SliceStable(b.Defs, func(i, j int) bool { return b.Defs[i].Key < b.Defs[j].Key })
	return b, nil
}

// readSettings gives the calls made through a setting the address the
// repository's files give it, and reads its service map, when it has one.
func readSettings(found *boundary.Result, root string, read func(string) []string) {
	settings := boundary.Settings(boundary.SettingFiles(root), read)
	found.ApplySettings(settings)
	if lines := read(boundary.ServiceMapFile); lines != nil {
		entries, mapped, gaps := boundary.ServiceMap(lines)
		found.Map, found.Settings, found.Gaps = entries, append(found.Settings, mapped...), append(found.Gaps, gaps...)
	}
}

// BoundaryInherited is what the index holds of a symbol's inherited
// mappings, for the boundary extractors.
func BoundaryInherited(list []groveeng.InheritedMapping) []boundary.Inherited {
	var out []boundary.Inherited
	for _, m := range list {
		out = append(out, boundary.Inherited{Owner: m.Owner, Member: m.Member, Annotations: m.Annotations})
	}
	return out
}

// addBoundaries records what the boundary extraction found: a served route
// as a declaration under its boundary key, a call as a reference to it.
func addBoundaries(b *Bundle, res boundary.Result, read func(file string) []string) {
	if len(res.Endpoints) == 0 && len(res.Gaps) == 0 && len(res.Forwards) == 0 && len(res.Settings) == 0 && len(res.Map) == 0 {
		return
	}
	sum := &BoundarySummary{GapCount: len(res.Gaps)}
	own := res.OwnCalls()
	for _, e := range res.Endpoints {
		text := ""
		if src := read(e.File); e.Line >= 1 && e.Line <= len(src) {
			text = CleanLine(strings.TrimSpace(strings.TrimRight(src[e.Line-1], "\r")), "")
		}
		grpc := strings.HasPrefix(e.Key, "grpc:")
		message := boundary.IsNamedKey(e.Key)
		switch {
		case boundary.IsTableKey(e.Key):
			sum.Tables++
		case boundary.IsProgramKey(e.Key):
			sum.Programs++
		case message:
			sum.Messages++
		}
		if e.Role == boundary.Serves {
			if e.Service == "" && boundary.NamedByDirectory(e.Framework) {
				e.Service = boundary.ServiceName(b.Repo[strings.LastIndexByte(b.Repo, '/')+1:])
			}
			if e.Service == "" && e.Called == "" && !grpc && !message {
				e.Called = boundary.ServiceName(b.Repo[strings.LastIndexByte(b.Repo, '/')+1:])
			}
			if !message {
				sum.Serves++
			}
			d := Def{Key: e.Key, Kind: "http-route", Name: e.Method + " " + e.Path, Signature: text,
				File: e.File, Line: e.Line, Symbol: e.Symbol, Via: e.Framework, Service: e.Service, Called: e.Called}
			if e.Service != "" {
				d.Called = ""
			}
			if d.Symbol == "" && e.From != "" && !e.Inline {
				d.Symbol = "#" + e.From // no key across repositories, but a name
			}
			for _, o := range e.Reaches {
				d.Reaches = append(d.Reaches, Reach{Key: boundary.MaskKey(o.Target, o.Key), Target: o.Target, File: o.File, Line: o.Line, Own: o.Own, Path: o.Path, Setting: o.Setting, SetIn: o.SetIn})
			}
			if message {
				d.Kind, d.Name = "message-consumer", e.Path
				if boundary.IsTableKey(e.Key) {
					d.Kind, d.Service = "table", e.Target // which database, when known
				} else if boundary.IsProgramKey(e.Key) {
					d.Kind = "program"
				}
			}
			if grpc {
				// The name is the method as the contract names it, with
				// its package when the .proto is in the repository.
				d.Kind, d.Name = "grpc-method", e.Path
				if e.Contract != "" {
					d.Name = e.Contract + "/" + e.Method
				}
			}
			if s := e.Shape; s != nil {
				d.Request, d.Response = s.Request, s.Response
				for _, t := range s.Types {
					d.Types = append(d.Types, DefType{Name: t.Name, Fields: t.Fields})
				}
			}
			b.Defs = append(b.Defs, d)
			continue
		}
		if !message {
			sum.Calls++
		}
		e.Key = boundary.MaskKey(e.Target, e.Key)
		site := Site{Key: e.Key, File: e.File, From: e.From, Line: e.Line, Text: text, Test: isTestPath(e.File),
			Target: e.Target, Via: e.Framework, Reached: e.ReachedFrom, Own: own(e), Setting: e.Setting, SetIn: e.SetIn}
		b.Refs = append(b.Refs, site)
		if name := boundary.ServiceName(e.Target); name != "" && !grpc && !message {
			site.Key, site.Route = boundary.ServiceKey(name), e.Key
			b.Refs = append(b.Refs, site)
		}
		if name, ok := boundary.SettingOf(e.Target); ok && !grpc && !message && !site.Test {
			site.Key, site.Route = boundary.CallBySettingKey(name), e.Key
			b.Refs = append(b.Refs, site)
		}
		if host, ok := boundary.PublicHost(e.Target); ok && !grpc && !message && !site.Test {
			site.Key, site.Route = boundary.CallByHostKey(host), e.Key
			b.Refs = append(b.Refs, site)
		}
	}
	for _, svc := range res.Services {
		text := ""
		if src := read(svc.File); svc.Line >= 1 && svc.Line <= len(src) {
			text = CleanLine(strings.TrimSpace(strings.TrimRight(src[svc.Line-1], "\r")), "")
		}
		sum.Services = append(sum.Services, svc.Name)
		b.Defs = append(b.Defs, Def{Key: boundary.ServiceKey(svc.Name), Kind: "http-service", Name: svc.Name, Signature: text,
			File: svc.File, Line: svc.Line, Via: "spring-boot"})
	}
	for _, f := range res.Forwards {
		if sum.Forwards == maxForwards {
			break
		}
		sum.Forwards++
		text := ""
		if src := read(f.File); f.Line >= 1 && f.Line <= len(src) {
			text = CleanLine(strings.TrimSpace(strings.TrimRight(src[f.Line-1], "\r")), "")
		}
		public, inside := f.From, f.To
		if f.Rest {
			public, inside = strings.TrimRight(public, "/")+"/**", strings.TrimRight(inside, "/")+"/**"
		}
		d := Def{Key: boundary.GatewayKey(f.GatewayPrefix()), Kind: "http-forward", Name: public + " -> " + f.Target + " " + inside, Signature: text,
			File: f.File, Line: f.Line, Via: f.Via, Forward: &Forward{From: f.From, To: f.To, Rest: f.Rest, Methods: f.Methods, Target: f.Target}}
		b.Defs = append(b.Defs, d)
		if name := boundary.ServiceName(f.Target); name != "" {
			d.Key = boundary.GatewayToKey(name)
			b.Defs = append(b.Defs, d)
		}
	}
	for _, x := range res.Settings {
		if sum.Settings == maxSettings {
			break
		}
		sum.Settings++
		// The address, and not the line it is on: the line may hold more.
		d := Def{Key: boundary.SettingKey(x.Name), Kind: "setting", Name: x.Name, File: x.File, Line: x.Line, Via: x.Via,
			Setting: &SettingValue{Host: strings.ToLower(x.Host), Path: x.Path, Workload: x.Workload}}
		b.Defs = append(b.Defs, d)
		// By the service it leads to, or by the host, for a service map.
		name := boundary.ServiceOfHost(x.Host)
		if name == "" {
			name = x.Host
		}
		d.Key = boundary.SettingToKey(name)
		b.Defs = append(b.Defs, d)
	}
	for _, m := range res.Map {
		if sum.Mapped == maxMapped {
			break
		}
		sum.Mapped++
		b.Defs = append(b.Defs, Def{Key: m.Key, Kind: "map", Name: m.Name, Service: m.To, File: boundary.ServiceMapFile, Line: m.Line, Via: boundary.ServiceMapVia})
	}
	for i, g := range res.Gaps {
		if i == maxBoundaryGaps {
			break
		}
		sum.Gaps = append(sum.Gaps, BoundaryGap{File: g.File, Line: g.Line, Why: g.Why})
	}
	b.Boundaries = sum
}

// LocalRepoName is the name a checkout uploads under: RepoName of its
// origin remote.
func LocalRepoName(root string) string {
	return RepoName(gitOut(root, "config", "--get", "remote.origin.url"), root)
}

// RepoName turns a git remote URL into host/org/repo, falling back to the
// directory name for a repository with no remote.
func RepoName(remote, root string) string {
	s := strings.TrimSuffix(strings.TrimSpace(remote), ".git")
	if s == "" {
		return filepath.Base(root)
	}
	if rest, ok := strings.CutPrefix(s, "git@"); ok {
		return strings.Replace(rest, ":", "/", 1)
	}
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
		if at := strings.IndexByte(s, '@'); at >= 0 && at < strings.IndexByte(s+"/", '/') {
			s = s[at+1:] // drop user:password@ — never store a credential
		}
	}
	return strings.Trim(s, "/")
}

func isTestPath(p string) bool { return boundary.IsTestPath(p) }

func gitOut(dir string, args ...string) string {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
