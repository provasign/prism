package ranking

import (
	"fmt"
	"sort"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// DisclosureLevel controls how much of a symbol is rendered.
type DisclosureLevel string

const (
	DisclosureFull      DisclosureLevel = "full"
	DisclosureSignature DisclosureLevel = "signature"
	DisclosureReference DisclosureLevel = "reference"
)

// Category is the budget allocation bucket for a symbol.
type Category string

const (
	CategoryTarget     Category = "target"
	CategoryDependency Category = "dependency"
	CategoryTest       Category = "test"
	CategoryDoc        Category = "doc"
	CategorySummary    Category = "summary"
)

// BudgetedSymbol is the output of the selector for one chosen symbol.
type BudgetedSymbol struct {
	Symbol     grove.SymbolRecord
	Relation   RelationTier
	Score      float64
	Category   Category
	Disclosure DisclosureLevel
	TokenCost  int
}

// RelationTier preserves verified structural evidence ahead of file-level or
// retrieval-order signals. Seeds outrank direct call neighbors, which outrank
// symbols found only by lexical retrieval.
type RelationTier uint8

const (
	RelationRetrieval RelationTier = iota
	RelationDirectCall
	RelationSeed
)

// Candidate is one input symbol with a precomputed score and category.
type Candidate struct {
	Symbol   grove.SymbolRecord
	Relation RelationTier
	Score    float64
	Category Category
	// PreviouslySeen indicates the symbol's file has already been delivered
	// in this session at the given confidence.
	PreviouslySeen bool
	Confidence     string // "high" | "medium" | "low"
}

// ScoreCliffFactor is the multiplier applied to the highest candidate score
// seen in the retrieval-only tier to derive its cutoff. Verified direct call
// neighbors never encounter this cliff.
// 0.6 means: stop when score falls more than 40% below the peak.
const ScoreCliffFactor = 0.6

// FileBudgetFraction caps how much of the total budget one FILE's selected
// content may consume (seeds included in the accounting). Same rationale as the
// type-seed 40% rule above, applied to the aggregate: without it, every
// method of a well-matching class arrives as its own graph-connected
// candidate, each individually fits its own budget check, and collectively
// they tile the entire file — measured 2026-08-31 (werkzeug routing/map.py,
// budget=14000): merged candidate windows covered 913 of 951 lines, a
// whole-file delivery in all but name. Past the cap, further candidates
// from that file degrade to signature disclosure (the contract survives;
// the body is one prism_read away via the omission marker's pointer).
const FileBudgetFraction = 0.4

// Select runs the budget-aware greedy selector.
//
//   - Seeds are charged to the same pool as candidates, with room reserved for
//     later seed references when the budget permits.
//   - Remaining candidates are sorted by score desc and assigned a disclosure
//     level that fits the unspent budget.
//   - Candidates below RelevanceThreshold are forced to DisclosureSignature
//     even if a higher level would fit.
//   - Previously-seen items are demoted by confidence.
//   - Retrieval-only selection stops at the score cliff; verified call
//     neighbors are retained while budget permits.
func Select(seeds []grove.SymbolRecord, candidates []Candidate, totalBudget int) []BudgetedSymbol {
	out := make([]BudgetedSymbol, 0, len(seeds)+len(candidates))
	perFile := map[string]int{}
	fileCap := int(float64(totalBudget) * FileBudgetFraction)
	remaining := totalBudget
	if remaining < 0 {
		remaining = 0
	}
	minimumTail := make([]int, len(seeds)+1)
	for i := len(seeds) - 1; i >= 0; i-- {
		minimumTail[i] = minimumTail[i+1] + EstimateTokens(Render(seeds[i], DisclosureReference))
	}
	for i, s := range seeds {
		disc := DisclosureFull
		// A module-wide pseudo-symbol overlaps the named anchors in its file.
		// Keep it as a pointer so it cannot spend the budget needed to show
		// the body of a specific function the query named.
		if s.Name == "<top-level>" {
			for _, other := range seeds {
				if other.FilePath == s.FilePath && other.ID != s.ID && other.Name != "<top-level>" {
					disc = DisclosureSignature
					break
				}
			}
		}
		// TYPE seeds are budget-aware. Full disclosure of a 2,000-line class
		// blew the section budget and truncated away the METHOD seeds at
		// high line numbers (BeanDeserializerBase: class window 29-1986
		// forced a cut at 1369, killing the score-1.0 seed at 1482). But
		// signature-ALWAYS overcorrected: when the task is about the type
		// itself, the need spreads across its body, and five oracle cells
		// regressed when whole-type delivery vanished (RecyclerPool: the
		// fix touches the interface and every nested impl). Rule: a type
		// seed keeps full disclosure while the file's CUMULATIVE spend
		// (this seed included) fits inside FileBudgetFraction of the total
		// budget — one type may anchor a delivery, not monopolize it. The
		// check is aggregate, not per-symbol: a broad term resolving two
		// large classes in one file (measured 2026-08-31, "Map" -> Map +
		// MapAdapter in werkzeug routing/map.py, budget=14000) passed the
		// old per-symbol check twice and tiled 913 of 951 lines. Method
		// seeds are tried at full disclosure first, subject to the shared pool.
		switch s.Kind {
		case "class", "interface", "struct", "enum", "type":
			if disc == DisclosureFull && perFile[s.FilePath]+EstimateTokens(Render(s, DisclosureFull)) > fileCap {
				disc = DisclosureSignature
			}
		}
		var cost int
		picked := DisclosureLevel("")
		reserve := minimumTail[i+1]
		if minimumTail[i] > remaining {
			// When all remaining seed references cannot fit, keep the
			// earliest named anchor instead of discarding every seed.
			reserve = 0
		}
		for _, level := range []DisclosureLevel{disc, DisclosureSignature, DisclosureReference} {
			cost = EstimateTokens(Render(s, level))
			if cost <= remaining-reserve {
				picked = level
				break
			}
		}
		if picked == "" {
			continue
		}
		disc = picked
		remaining -= cost
		perFile[s.FilePath] += cost
		out = append(out, BudgetedSymbol{
			Symbol:     s,
			Relation:   RelationSeed,
			Score:      1.0,
			Category:   CategoryTarget,
			Disclosure: disc,
			TokenCost:  cost,
		})
	}

	// Total order, not just score: with a score-only stable sort, tie order
	// is the INPUT order, and part of the input arrives from Go map
	// iteration (graph adjacency) — measured 2026-08-26: five identical
	// `prism query` runs produced three different context selections,
	// recurring, exactly the signature of ties resolved by map order. A
	// ranking that depends on runtime map layout is not a ranking.
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Relation != candidates[j].Relation {
			return candidates[i].Relation > candidates[j].Relation
		}
		if candidates[i].Score != candidates[j].Score {
			return candidates[i].Score > candidates[j].Score
		}
		if candidates[i].Symbol.FilePath != candidates[j].Symbol.FilePath {
			return candidates[i].Symbol.FilePath < candidates[j].Symbol.FilePath
		}
		if candidates[i].Symbol.Span.Start != candidates[j].Symbol.Span.Start {
			return candidates[i].Symbol.Span.Start < candidates[j].Symbol.Span.Start
		}
		return candidates[i].Symbol.ID < candidates[j].Symbol.ID
	})

	var peakScore float64
	var currentRelation RelationTier
	haveRelation := false
	for _, cand := range candidates {
		if !haveRelation || cand.Relation != currentRelation {
			currentRelation = cand.Relation
			haveRelation = true
			peakScore = 0
		}
		// Score-cliff cutoff: stop when relevance falls off sharply from the
		// peak. This prevents budget-filling with low-signal noise once the
		// genuinely relevant symbols have been selected.
		if cand.Relation == RelationDirectCall {
			// A verified neighbor is never cut by a score cliff caused by a
			// different signal or an earlier retrieval position.
		} else if cand.Score > peakScore {
			peakScore = cand.Score
		} else if peakScore > 0 && cand.Score < peakScore*ScoreCliffFactor {
			break
		}

		desired := chooseDisclosure(cand)
		// A non-anchor type body can contain hundreds of unrelated members.
		// Keep its contract as a pointer; named type seeds retain their own
		// budget-aware full-disclosure path above.
		switch cand.Symbol.Kind {
		case "class", "interface", "struct", "enum", "type":
			desired = DisclosureSignature
		}
		// Per-file cap: once this candidate's file has spent its share of
		// the budget, the best it can get is signature disclosure — the
		// aggregate-tiling failure mode this prevents is bodies, not
		// contracts (a signature line costs little and keeps the symbol
		// discoverable; its body is one prism_read away).
		if perFile[cand.Symbol.FilePath] >= fileCap && desired == DisclosureFull {
			desired = DisclosureSignature
		}
		// Try desired level first, then degrade until it fits or we give up.
		levels := []DisclosureLevel{desired, DisclosureSignature, DisclosureReference}
		picked := DisclosureLevel("")
		var cost int
		for _, lvl := range levels {
			cost = EstimateTokens(Render(cand.Symbol, lvl))
			if cost <= remaining {
				picked = lvl
				break
			}
		}
		if picked == "" {
			continue // does not fit even at reference level
		}
		remaining -= cost
		perFile[cand.Symbol.FilePath] += cost
		out = append(out, BudgetedSymbol{
			Symbol:     cand.Symbol,
			Relation:   cand.Relation,
			Score:      cand.Score,
			Category:   cand.Category,
			Disclosure: picked,
			TokenCost:  cost,
		})
	}
	return out
}

// IsTrivialBody reports whether a symbol's body carries no additional
// information beyond its signature. Trivial symbols (short one-liners,
// passthrough wrappers, getters) are always rendered at DisclosureSignature
// regardless of their relevance score — the agent needs the signature but
// gains nothing from seeing the implementation.
//
// A symbol is trivial when ALL of:
//   - span is populated (End > Start) and spans ≤ 8 lines
//   - no outgoing calls (CallSites is empty)
//   - kind is function, method, or constructor
func IsTrivialBody(sym grove.SymbolRecord) bool {
	if sym.Span.End <= sym.Span.Start {
		return false // span not populated — do not assume trivial
	}
	if sym.Span.End-sym.Span.Start > 8 {
		return false
	}
	if len(sym.CallSites) > 0 {
		return false
	}
	switch sym.Kind {
	case "function", "method", "constructor":
		return true
	}
	return false
}

// chooseDisclosure picks the desired (pre-budget-check) disclosure level
// based on score + session history.
func chooseDisclosure(c Candidate) DisclosureLevel {
	// Doc symbols (markdown, plaintext) have no graph to traverse.
	// Return reference level only — the agent gets the ranked file name
	// and fetches the content itself via prism_read if needed.
	if c.Category == CategoryDoc {
		return DisclosureReference
	}
	if c.PreviouslySeen {
		switch c.Confidence {
		case "high":
			return DisclosureReference
		case "medium":
			return DisclosureSignature
		}
		// low confidence — treat as fresh
	}
	// Trivial bodies are semantically equivalent to their signature.
	if IsTrivialBody(c.Symbol) {
		return DisclosureSignature
	}
	if c.Score >= RelevanceThreshold {
		return DisclosureFull
	}
	return DisclosureSignature
}

// Render returns the textual representation of a symbol at the given level.
// Used by both the selector (cost estimate) and the compressor (output).
// MaxRenderedLineChars bounds ONE line of rendered symbol source. Generated
// files embed whole stylesheets or bundles as a single string literal; a
// symbol containing an 85,462-char line was emitted verbatim and the host
// rejected the entire tool response. Seeds bypass the token budget by design,
// so the budget alone cannot prevent this — the clamp has to live at the
// point of rendering.
const MaxRenderedLineChars = 1200

// ClampLines truncates pathologically long lines, saying so in-band. Normal
// source passes through byte-for-byte: the verbatim contract holds for every
// line a human would actually read.
func ClampLines(src string) string {
	if len(src) <= MaxRenderedLineChars {
		return src // fast path: nothing can be over the limit
	}
	lines := strings.Split(src, "\n")
	changed := false
	for i, l := range lines {
		if len(l) > MaxRenderedLineChars {
			lines[i] = l[:MaxRenderedLineChars] + fmt.Sprintf(
				"… [line truncated by prism: %d chars — Read the file at this line for the rest]", len(l))
			changed = true
		}
	}
	if !changed {
		return src
	}
	return strings.Join(lines, "\n")
}

func Render(sym grove.SymbolRecord, lvl DisclosureLevel) string {
	switch lvl {
	case DisclosureFull:
		if sym.RawText != "" {
			return ClampLines(sym.RawText)
		}
		return sym.Signature
	case DisclosureSignature:
		if sym.Kind == "document" || sym.Language == "plaintext" {
			if sym.Signature != "" {
				return sym.Signature
			}
			if sym.Docstring != "" {
				return sym.Docstring
			}
		}
		if sym.Docstring != "" && sym.Signature != "" {
			return sym.Docstring + "\n" + sym.Signature
		}
		if sym.Signature != "" {
			return sym.Signature
		}
		return sym.QualifiedName
	case DisclosureReference:
		return formatReference(sym)
	}
	return sym.QualifiedName
}

func formatReference(s grove.SymbolRecord) string {
	q := s.QualifiedName
	if q == "" {
		q = s.Name
	}
	return s.Kind + " " + q + " (" + s.FilePath + ":" + itoa(s.Span.Start) + ")"
}

// EstimateTokens is the ~4 chars/token approximation also used by Grove.
func EstimateTokens(text string) int {
	if text == "" {
		return 0
	}
	n := len(text) / 4
	if n == 0 {
		n = 1
	}
	return n
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	buf := [20]byte{}
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
