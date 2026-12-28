// Package linkserver holds what a shared Prism link server stores and
// answers: per repository and commit, where that repository references
// symbols other repositories declare, and what it declares itself.
//
// A bundle carries locations, one line of source per reference, and
// declaration signatures. It carries no source bodies: answering "who uses
// this" for repositories that are not on a machine needs no more, and a
// server that never holds bodies is a smaller thing to protect.
//
// The package reads no source and links no parser: a bundle is built from an
// index by internal/linkbundle, on the machine that has the code.
package linkserver

import (
	"strings"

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
	Format   int       `json:"format"`
	Repo     string    `json:"repo"` // stable name: host/org/repo, or the directory name
	SHA      string    `json:"sha"`
	Ref      string    `json:"ref,omitempty"` // branch it was exported from
	Dirty    bool      `json:"dirty,omitempty"`
	Created  string    `json:"created"`
	Packages []Package `json:"packages"`
	Requires []Require `json:"requires"`
	Refs     []Site    `json:"refs"`
	Defs     []Def     `json:"defs"`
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
	Gaps     []BoundaryGap `json:"gaps,omitempty"` // at most MaxBoundaryGaps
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
	MaxBoundaryGaps = 500
	MaxForwards     = 5000
	MaxSettings     = 5000
	MaxMapped       = 200000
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
			r.Reached, r.MoreReached, removed = nil, 0, true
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
			d.Service, d.Reaches, d.MoreReaches, d.MoreTables = "", nil, 0, 0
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

// Package is one package a repository provides, as its manifest names it.
// The fields and their JSON names are those of Grove's manifest package,
// which uploads carried before this type: the format did not change.
type Package struct {
	Dir       string `json:"dir"`       // repo-relative directory of the manifest; "" is the root
	Ecosystem string `json:"ecosystem"` // go | npm | cargo | pypi | maven | composer
	Name      string `json:"name"`      // module path, package name
	Version   string `json:"version,omitempty"`
	Manifest  string `json:"manifest"` // repo-relative manifest path
}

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
	// MoreReached is how many further routes lead to it, -1 when that is
	// not known. A server older than v2.28 does not keep it.
	MoreReached int `json:"moreReached,omitempty"`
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
	// MoreReaches and MoreTables are how many further calls and tables it
	// leads to, and MoreTypes how many more types belong to Types.
	MoreReaches int `json:"moreReaches,omitempty"`
	MoreTables  int `json:"moreTables,omitempty"`
	MoreTypes   int `json:"moreTypes,omitempty"`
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
	// Hosts are the hosts the rule is for, none for any, and Some says that
	// it takes only some of the requests: a header decides, or a share. A
	// server older than v2.27 does not keep them.
	Hosts []string `json:"hosts,omitempty"`
	Some  bool     `json:"some,omitempty"`
}

// DefType is a data type of a served boundary's contract: its name and
// its fields as written ("String customerId"). Never a body.
type DefType struct {
	Name   string   `json:"name"`
	Fields []string `json:"fields,omitempty"` // at most MaxTypeFields
	More   int      `json:"more,omitempty"`   // fields left out
}

const (
	MaxDefTypes   = 6
	MaxTypeFields = 40
)
