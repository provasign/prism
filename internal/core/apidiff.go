package core

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// MKT-07: the exported-API difference between a git base and the working
// tree, from the same per-file symbol diff verify uses (the base side parsed
// from `git show`, the current side from the file on disk), so no second
// index is built.

// APIChange is one exported symbol that changed.
type APIChange struct {
	Kind      string   `json:"kind"` // removed, signature, unexported, renamed, interface-member, identity, added
	Symbol    string   `json:"symbol"`
	File      string   `json:"file"`
	Line      int      `json:"line,omitempty"`
	Before    string   `json:"before,omitempty"`
	After     string   `json:"after,omitempty"`
	Consumers []string `json:"consumers,omitempty"` // in-repo callers, capped
	More      int      `json:"moreConsumers,omitempty"`
}

// APIDiffResult is the verdict and the changes behind it.
type APIDiffResult struct {
	Base       string      `json:"base"`
	Verdict    string      `json:"verdict"` // breaking, additions-only, compatible
	Semver     string      `json:"semver"`  // advice only
	Breaking   []APIChange `json:"breaking,omitempty"`
	Added      []APIChange `json:"added,omitempty"`
	Unverified []string    `json:"unverified,omitempty"`
	// SkippedUntracked counts files git does not track that were left out
	// (APIDiffOptions.IncludeUntracked brings them in).
	SkippedUntracked int `json:"skippedUntracked,omitempty"`
}

// APIDiffOptions adjusts what APIDiff compares.
type APIDiffOptions struct {
	// IncludeUntracked compares files git does not track. Off by default:
	// scratch scripts and local notes in the working tree are not the API a
	// release publishes.
	IncludeUntracked bool
}

const apiDiffConsumerCap = 5

// apiPublicFile is a file whose exported symbols are public API: not a test,
// and for Go not under an internal/ directory (importable only inside the
// module).
func apiPublicFile(f string) bool {
	if isTestFilePath(f) {
		return false
	}
	if strings.HasSuffix(f, ".go") && (strings.HasPrefix(f, "internal/") || strings.Contains(f, "/internal/")) {
		return false
	}
	return true
}

// APIDiff compares the exported symbols of every tracked file changed since
// base, and the package identity its manifests declare.
func (h *Handler) APIDiff(ctx context.Context, base string) (*APIDiffResult, error) {
	return h.APIDiffWith(ctx, base, APIDiffOptions{})
}

// APIDiffWith is APIDiff with options.
func (h *Handler) APIDiffWith(ctx context.Context, base string, opts APIDiffOptions) (*APIDiffResult, error) {
	if base == "" {
		base = "HEAD"
	}
	changed, deleted, err := verifyDiff(h.Root, base)
	if err != nil {
		return nil, err
	}
	res := &APIDiffResult{Base: base}
	if !opts.IncludeUntracked {
		for f := range gitUntrackedFiles(h.Root) {
			if _, ok := changed[f]; ok {
				delete(changed, f)
				res.SkippedUntracked++
			}
		}
	}
	// Callers come from the index: bring it up to the working tree first.
	if stale := h.refreshIndexBestEffort(ctx); stale != "" {
		res.Unverified = append(res.Unverified, stale)
	}
	files := make([]string, 0, len(changed))
	for f := range changed {
		files = append(files, f)
	}
	sort.Strings(files)
	sort.Strings(deleted)
	for _, f := range deleted {
		if !apiPublicFile(f) {
			continue
		}
		content := gitShow(h.Root, base, f)
		if goMainPackage(f, content) {
			continue
		}
		before, err := h.Grove.PreviewFileSymbols(f, content)
		if err != nil {
			res.Unverified = append(res.Unverified, f+": base version could not be parsed ("+err.Error()+")")
			continue
		}
		for _, s := range before {
			if s.Exports {
				res.Breaking = append(res.Breaking, APIChange{Kind: "removed", Symbol: displayQN(s), File: f, Before: s.Signature})
			}
		}
	}
	res.Breaking = append(res.Breaking, apiIdentityChanges(h.Root, base, files)...)
	for _, f := range files {
		if apiPublicFile(f) {
			h.apiDiffFile(ctx, base, f, res)
		}
	}
	for i := range res.Breaking {
		h.apiDiffConsumers(ctx, &res.Breaking[i])
	}
	switch {
	case len(res.Breaking) > 0:
		res.Verdict, res.Semver = "breaking", "major (minor before 1.0)"
	case len(res.Added) > 0:
		res.Verdict, res.Semver = "additions-only", "minor"
	default:
		res.Verdict, res.Semver = "compatible", "patch"
	}
	return res, nil
}

func (h *Handler) apiDiffFile(ctx context.Context, base, f string, res *APIDiffResult) {
	abs, _, err := safePathWithinRoot(h.Root, f)
	if err != nil {
		return
	}
	content, err := os.ReadFile(abs)
	if err != nil {
		return
	}
	baseContent := gitShow(h.Root, base, f)
	if goMainPackage(f, content) && (baseContent == nil || goMainPackage(f, baseContent)) {
		return
	}
	var before []grove.SymbolRecord
	if baseContent != nil {
		if before, err = h.Grove.PreviewFileSymbols(f, baseContent); err != nil {
			res.Unverified = append(res.Unverified, f+": base version could not be parsed ("+err.Error()+")")
			return
		}
	}
	fd, err := h.Grove.DiffFileContent(before, f, content)
	if err != nil {
		res.Unverified = append(res.Unverified, f+": diff failed ("+err.Error()+")")
		return
	}
	after, _ := h.Grove.PreviewFileSymbols(f, content)
	interfaces := map[string]bool{}
	for _, s := range after {
		if s.Kind == "interface" || s.Kind == "trait" || s.Kind == "protocol" {
			interfaces[s.ID] = true
			interfaces[s.QualifiedName] = true
			interfaces[s.Name] = true
		}
	}
	for _, s := range fd.Removed {
		if s.Exports {
			res.Breaking = append(res.Breaking, APIChange{Kind: "removed", Symbol: displayQN(s), File: f, Before: s.Signature})
		}
	}
	for _, c := range fd.Renamed {
		if c.Before != nil && c.After != nil && c.Before.Exports {
			kind := "renamed"
			if !c.After.Exports {
				kind = "unexported"
			}
			res.Breaking = append(res.Breaking, APIChange{Kind: kind, Symbol: displayQN(*c.Before), File: f, Line: c.After.Span.Start,
				Before: displayQN(*c.Before), After: displayQN(*c.After)})
		}
	}
	for _, c := range fd.Changed {
		if c.Before == nil || c.After == nil || !c.Before.Exports {
			continue
		}
		ch := APIChange{Symbol: displayQN(*c.After), File: f, Line: c.After.Span.Start, Before: c.Before.Signature, After: c.After.Signature}
		switch {
		case !c.After.Exports:
			ch.Kind = "unexported"
		case signatureChanged(c):
			ch.Kind = "signature"
		default:
			continue
		}
		res.Breaking = append(res.Breaking, ch)
	}
	for _, s := range fd.Added {
		if !s.Exports && !interfaces[s.ParentSymbol] {
			continue
		}
		ch := APIChange{Kind: "added", Symbol: displayQN(s), File: f, Line: s.Span.Start, After: s.Signature}
		if s.ParentSymbol != "" && interfaces[s.ParentSymbol] && baseContent != nil {
			// Every implementation outside the change must add it.
			ch.Kind = "interface-member"
			res.Breaking = append(res.Breaking, ch)
			continue
		}
		res.Added = append(res.Added, ch)
	}
}

// apiDiffConsumers lists the in-repo callers of a breaking symbol that still
// exists. A removed symbol is gone from the index; prism verify --removed
// finds its remaining mentions.
func (h *Handler) apiDiffConsumers(ctx context.Context, c *APIChange) {
	if c.Kind == "removed" || c.Kind == "renamed" || c.Kind == "identity" {
		return
	}
	query := c.Symbol
	if c.Kind == "interface-member" {
		if i := strings.LastIndexByte(query, '.'); i > 0 {
			query = query[:i] // the interface: its implementations must change
		}
	}
	r, err := h.Grove.ChangeImpactScoped(ctx, query, c.File)
	if err != nil || r == nil {
		return
	}
	seen := map[string]bool{}
	var sites []string
	add := func(s grove.SymbolRecord) {
		label := fmt.Sprintf("%s:%d:%s", normalizePath(s.FilePath), s.Span.Start, displayQN(s))
		if !seen[label] {
			seen[label] = true
			sites = append(sites, label)
		}
	}
	if c.Kind == "interface-member" {
		for _, s := range r.Family {
			if normalizePath(s.FilePath) != c.File {
				add(s)
			}
		}
	} else {
		for _, s := range r.Callers {
			add(s)
		}
	}
	sort.Strings(sites)
	if len(sites) > apiDiffConsumerCap {
		c.More = len(sites) - apiDiffConsumerCap
		sites = sites[:apiDiffConsumerCap]
	}
	c.Consumers = sites
}

// APIDiffText renders the result for a terminal or an agent.
func APIDiffText(r *APIDiffResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "API vs %s: %s (semver advice: %s); %d breaking, %d added\n", r.Base, r.Verdict, r.Semver, len(r.Breaking), len(r.Added))
	what := map[string]string{
		"removed": "removed", "signature": "signature changed", "unexported": "no longer exported",
		"renamed": "renamed", "interface-member": "interface gained a member", "added": "added",
		"identity": "changed:",
	}
	line := func(c APIChange) {
		loc := c.File
		if c.Line > 0 {
			loc = fmt.Sprintf("%s:%d", c.File, c.Line)
		}
		fmt.Fprintf(&b, "  %s %s (%s)\n", what[c.Kind], c.Symbol, loc)
		switch {
		case c.Kind == "renamed" || (c.Kind == "unexported" && c.Before != "" && !strings.Contains(c.Before, " ")):
			fmt.Fprintf(&b, "    now %s\n", c.After)
		case c.Before != "" && c.After != "" && c.Before != c.After:
			fmt.Fprintf(&b, "    before: %s\n    after:  %s\n", oneLine(c.Before), oneLine(c.After))
		}
		if c.Kind == "identity" {
			b.WriteString("    every importer must change how it names this package\n")
		}
		if c.Kind == "removed" || c.Kind == "renamed" || (c.Kind == "unexported" && c.Line > 0 && len(c.Consumers) == 0) {
			fmt.Fprintf(&b, "    remaining references: prism verify --removed %s\n", c.Symbol[strings.LastIndexByte(c.Symbol, '.')+1:])
		}
		if len(c.Consumers) > 0 {
			label := "callers"
			if c.Kind == "interface-member" {
				label = "implementations to update"
			}
			fmt.Fprintf(&b, "    %s: %s", label, strings.Join(c.Consumers, ", "))
			if c.More > 0 {
				fmt.Fprintf(&b, " and %d more", c.More)
			}
			b.WriteString("\n")
		}
	}
	if len(r.Breaking) > 0 {
		b.WriteString("breaking:\n")
		for _, c := range r.Breaking {
			line(c)
		}
	}
	if len(r.Added) > 0 {
		b.WriteString("added:\n")
		for _, c := range r.Added {
			line(c)
		}
	}
	for _, u := range r.Unverified {
		fmt.Fprintf(&b, "not checked: %s\n", u)
	}
	if r.SkippedUntracked > 0 {
		fmt.Fprintf(&b, "not compared: %d untracked file(s); git add them, or pass --include-untracked\n", r.SkippedUntracked)
	}
	return b.String()
}

// goMainPackage reports a Go file of package main: its exported names are
// not importable, so they are not API.
func goMainPackage(f string, content []byte) bool {
	if !strings.HasSuffix(f, ".go") {
		return false
	}
	m := goPackageClauseRE.FindSubmatch(content)
	return m != nil && string(m[1]) == "main"
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
