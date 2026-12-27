// Package grove holds typed mirrors of Grove's result shapes used by the
// Prism client. They are plain structs sharing Grove's JSON wire tags so the
// rest of Prism (ranking, MCP, CLI) never touches engine types directly, and
// records can round-trip back into the engine (see toEngineSymbol).
package grove

// SymbolRecord mirrors grove/internal/core.SymbolRecord.
type SymbolRecord struct {
	ID             string     `json:"id"`
	FilePath       string     `json:"filePath"`
	BlobSha        string     `json:"blobSha"`
	Language       string     `json:"language"`
	Kind           string     `json:"kind"`
	Name           string     `json:"name"`
	QualifiedName  string     `json:"qualifiedName"`
	Signature      string     `json:"signature"`
	Docstring      string     `json:"docstring,omitempty"`
	Span           SpanInfo   `json:"span"`
	ParentSymbol   string     `json:"parentSymbol,omitempty"`
	Imports        []string   `json:"imports,omitempty"`
	Exports        bool       `json:"exports"`
	RawText        string     `json:"rawText,omitempty"`
	Modifiers      []string   `json:"modifiers,omitempty"`
	TypeParameters []string   `json:"typeParameters,omitempty"`
	Annotations    []string   `json:"annotations,omitempty"`
	CallSites      []CallSite `json:"callSites,omitempty"`
}

// SpanInfo is the start/end line range.
type SpanInfo struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// CallSite mirrors grove/internal/core.CallSite.
type CallSite struct {
	Callee string `json:"callee"`
	Line   int    `json:"line"`
	Col    int    `json:"col,omitempty"`  // called name's 1-based column; 0 = unknown
	Argc   int    `json:"argc,omitempty"` // argument count; 0 = none or unknown
}

// Edge mirrors grove/internal/core.Edge.
type Edge struct {
	From       string  `json:"from"`
	To         string  `json:"to"`
	Type       string  `json:"type"`
	Confidence float64 `json:"confidence"`
	// Source is the evidence layer that produced the edge (astkit, native,
	// tree_sitter, heuristic, regex). Derived views map it to a capability
	// tier so aggregated results can report their weakest constituent.
	Source string `json:"source,omitempty"`
	// Lines holds the reference positions an edge was recorded at
	// ("line:col,..."), when the engine knows them.
	Lines string `json:"lines,omitempty"`
	// Reason is the resolver mechanism ("dispatch", "ast-narrowed", ...).
	Reason string `json:"reason,omitempty"`
}

// StatusResult mirrors Grove's /status response.
type StatusResult struct {
	FilesIndexed int `json:"filesIndexed"`
	SymbolCount  int `json:"symbolCount"`
	EdgeCount    int `json:"edgeCount"`
	// Native / Readiness: the last index run's compiler-backed analysis
	// diagnostics, and the languages left name-based (see Readiness).
	Native    []string         `json:"native,omitempty"`
	Readiness []ReadinessIssue `json:"readiness,omitempty"`
}

// IndexResult mirrors Grove's /index response.
type IndexResult struct {
	Root         string   `json:"root"`
	FilesSeen    int      `json:"filesSeen"`
	FilesUpdated int      `json:"filesUpdated"`
	FilesSkipped int      `json:"filesSkipped"`
	FilesPruned  int      `json:"filesPruned"`
	SymbolCount  int      `json:"symbolCount"`
	EdgeCount    int      `json:"edgeCount"`
	Errors       []string `json:"errors,omitempty"`
	// Native is grove's per-analyzer diagnostics (compiler-backed passes):
	// what ran, what was skipped, and why.
	Native []string `json:"native,omitempty"`
	// Readiness lists languages whose compiler-backed analysis did not run
	// or complete, each with the command that fixes it.
	Readiness []ReadinessIssue `json:"readiness,omitempty"`
}

// ImpactNode is one entry returned by Grove's /impact endpoint.
type ImpactNode = SymbolRecord

// SymbolChange mirrors grove's core.SymbolChange: one symbol's before/after
// pair in a structural diff.
type SymbolChange struct {
	Before           *SymbolRecord `json:"before,omitempty"`
	After            *SymbolRecord `json:"after,omitempty"`
	SignatureChanged bool          `json:"signatureChanged"`
	BodyChanged      bool          `json:"bodyChanged"`
}

// FileGraphDiff mirrors grove's core.GraphDiff scoped to one file: the
// structural delta between a delivered symbol snapshot and the current
// index, with renames paired and breaking changes classified.
type FileGraphDiff struct {
	Added    []SymbolRecord `json:"added"`
	Removed  []SymbolRecord `json:"removed"`
	Changed  []SymbolChange `json:"changed"`
	Renamed  []SymbolChange `json:"renamed,omitempty"`
	Breaking []SymbolChange `json:"breakingChanges"`
}

// ChangeImpactResult is the deterministic change-set for a method signature
// change: the declaration(s), the override/implementation family in the
// subtype closure, super-declarations up the hierarchy, and every method
// with a resolved call edge into the set.
type ChangeImpactResult struct {
	Query        string         `json:"query"`
	Declarations []SymbolRecord `json:"declarations"`
	Supers       []SymbolRecord `json:"supers"`
	Family       []SymbolRecord `json:"family"`
	Callers      []SymbolRecord `json:"callers"`

	// DeclaringTypes: type declarations whose bodies contain a change-set
	// member signature that is not indexed as its own symbol (Go and TS
	// interface members) — the type's declaration block is itself a change
	// site and must be relayed as one. Empty for languages whose member
	// declarations are real symbols (Java, Python).
	DeclaringTypes []SymbolRecord `json:"declaringTypes,omitempty"`

	// ExternalSupers: supertype names declared in the hierarchy that resolve
	// to no indexed type (JDK / dependency types). Informational.
	ExternalSupers []string `json:"externalSupers,omitempty"`
	// OverridesExternal: "Type#method" when the queried method belongs to an
	// external supertype's contract — a signature change breaks a contract
	// the project does not own; the change-set is project-local only.
	OverridesExternal []string `json:"overridesExternal,omitempty"`
	// Completeness: "closed", "project-local", or "callers-only".
	Completeness string `json:"completeness,omitempty"`
	// HasHeuristicRefs is true when the caller set includes at least one
	// name-derived edge (framework template/JPA references) rather than
	// only AST-certain ones — the set is deliberately over-inclusive
	// rather than silently incomplete, but is not certain in the way a
	// bare "closed" implies.
	HasHeuristicRefs bool `json:"hasHeuristicRefs,omitempty"`
	// NameMatchedCallers: IDs of callers reached only by name-derived edges.
	// Every other caller has a compiler- or AST-resolved edge into the set.
	NameMatchedCallers []string `json:"nameMatchedCallers,omitempty"`
	// CallerLines: per caller ID, the positions ("line:col" of the called
	// name) where the compiler resolved its calls into the change set (javac).
	CallerLines map[string][]string `json:"callerLines,omitempty"`
	// ResolvedCallerLines: the same for callers no compiler resolved, from
	// grove's resolver; a same-named call absent here went to another target.
	ResolvedCallerLines map[string][]string `json:"resolvedCallerLines,omitempty"`

	// Data-member anchors only (fields, properties, constants, variables).
	// MemberKind is non-empty exactly for those. Accesses are the source
	// lines confirmed (by receiver type or declaring scope) to read, write,
	// initialize, or declare the member; AmbiguousAccesses match the name
	// without receiver evidence; ExcludedAccesses counts same-named
	// occurrences evidence attributes to something else.
	MemberKind        string         `json:"memberKind,omitempty"`
	Accesses          []MemberAccess `json:"accesses,omitempty"`
	AmbiguousAccesses []MemberAccess `json:"ambiguousAccesses,omitempty"`
	ExcludedAccesses  int            `json:"excludedAccesses,omitempty"`
	// AccessCoverage: receiver-typed | partial | name-matched | declaration-only.
	AccessCoverage string `json:"accessCoverage,omitempty"`
	AccessNote     string `json:"accessNote,omitempty"`

	// Related is grove's bounded related-but-not-affected group: other
	// callers of what the target calls, and same-named methods in one
	// hierarchy that lack a helper call their peers share. Never part of
	// the change set or relaySites.
	Related []RelatedSite `json:"related,omitempty"`
	// ReExports are TS/JS export-specifier lines re-exporting or aliasing
	// the queried function; they ARE reference sites (a rename must edit
	// them) but not symbols.
	ReExports []MemberAccess `json:"reExports,omitempty"`
}

// RelatedSite is one related-but-not-affected pointer (see Related).
type RelatedSite struct {
	Symbol   SymbolRecord `json:"symbol"`
	Relation string       `json:"relation"` // co-caller | peer-lacks | target-lacks
	Via      string       `json:"via,omitempty"`
	Detail   string       `json:"detail,omitempty"`
}

// MemberAccess is one source line touching a data member.
type MemberAccess struct {
	FilePath      string `json:"filePath"`
	Line          int    `json:"line"`
	Enclosing     string `json:"enclosing,omitempty"` // qualified name of the enclosing symbol
	EnclosingKind string `json:"enclosingKind,omitempty"`
	Access        string `json:"access"`             // decl | read | write | init | call
	Evidence      string `json:"evidence,omitempty"` // confirming evidence, or the ambiguity reason
	Text          string `json:"text,omitempty"`
	// Cols are the 0-based columns of the member's name on the line that
	// this access covers.
	Cols []int `json:"-"`
}

// MissingImplementationsResult answers "which types claiming this contract do
// not implement Type.method" — the interface-evolution companion to
// ChangeImpactResult: what must change vs. who is broken once the member is
// required.
type MissingImplementationsResult struct {
	Query    string         `json:"query"`
	Contract []SymbolRecord `json:"contract"`

	// Missing: concrete closure types with no implementation, own or
	// inherited through the class-extends chain — compile errors once the
	// member is required.
	Missing []SymbolRecord `json:"missing"`
	// AbstractMissing: abstract classes without an implementation.
	// Informational — their concrete subtypes appear in Missing.
	AbstractMissing []SymbolRecord `json:"abstractMissing,omitempty"`
	// Unverifiable: no visible implementation, but the class-extends chain
	// leaves the index — an external base may provide the member.
	Unverifiable []SymbolRecord `json:"unverifiable,omitempty"`

	ImplementedCount int  `json:"implementedCount"`
	DefaultProvided  bool `json:"defaultProvided,omitempty"`

	ExternalSupers    []string `json:"externalSupers,omitempty"`
	OverridesExternal []string `json:"overridesExternal,omitempty"`
	Completeness      string   `json:"completeness,omitempty"`
}

// RenameEdit is one suggested line edit in a rename plan.
type RenameEdit struct {
	FilePath string `json:"filePath"`
	Line     int    `json:"line"`
	Before   string `json:"before"`
	After    string `json:"after"`
	Site     string `json:"site"`
	// Reason: for data-member plans, the evidence confirming the edit or
	// why it is ambiguous (receiver not typed).
	Reason string `json:"reason,omitempty"`
}

// RenamePlanResult converts a change-impact set into concrete line edits.
type RenamePlanResult struct {
	Query   string `json:"query"`
	NewName string `json:"newName"`

	Edits      []RenameEdit `json:"edits"`
	Ambiguous  []RenameEdit `json:"ambiguous,omitempty"`
	Unresolved []string     `json:"unresolved,omitempty"`

	SitesTotal        int      `json:"sitesTotal"`
	ExternalSupers    []string `json:"externalSupers,omitempty"`
	OverridesExternal []string `json:"overridesExternal,omitempty"`
	Completeness      string   `json:"completeness,omitempty"`
}

// DeadCodeResult reports production functions/methods nothing reaches.
// Precision-first; Caveats are part of the answer, not documentation.
type DeadCodeResult struct {
	RootCount            int            `json:"rootCount"`
	ReachableCount       int            `json:"reachableCount"`
	Considered           int            `json:"considered"`
	Dead                 []SymbolRecord `json:"dead"`
	ExportedUnreferenced []SymbolRecord `json:"exportedUnreferenced"`
	Caveats              []string       `json:"caveats"`
}
