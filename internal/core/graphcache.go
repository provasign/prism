package core

// Graph-delivery deduplication: the session-compression contract, extended
// from file reads to the whole-repo graph tools (change_impact, map,
// dead_code, …), whose payloads are the fattest Prism sends (a 310-site
// change_impact ≈ 26k tokens).
//
// Design rule — dedupe the DELIVERY, never the computation. A graph result
// depends on many files, so no input hash can prove an old delivery is
// still valid. Instead every call recomputes (the traversal is milliseconds;
// the tokens are the cost), canonicalizes, and hashes the RESULT. Only when
// the fresh result is byte-identical to what this session already received
// does Prism send a one-line [prism:cached] pointer instead of the body.
// Freshness is proven by recomputation; the hash only decides rendering.
// A changed result — even by one site — is always delivered in full:
// complete-set tools deliver complete sets, never deltas an agent must
// mentally merge (the relay rule exists because re-assembled sets drop
// sites).
//
// Attention discipline mirrors the compressor: the first identical repeat
// gets a pointer unconditionally (just delivered); later repeats get one
// only at High confidence that the prior delivery is still inside the
// agent's attention window — an agent asking a third time has probably
// lost it, so Prism re-sends rather than pointing at content the model can
// no longer see. A pointer is never followed by another pointer: an
// identical repeat after a pointer always delivers in full (the graph
// equivalent of read's force:true, without a public schema change).

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/provasign/prism/v2/internal/compression"
	"github.com/provasign/prism/v2/internal/ranking"
	"github.com/provasign/prism/v2/internal/session"
)

// The tools wired through this dedupe (see Invoke): change_impact,
// missing_implementations, map, rename_plan, dead_code, cycles.
// prism_verify and prism_arch_check are deliberately EXCLUDED: they are
// gates, and a gate's verdict is always delivered in full.

// minGraphPointerTokens: below this, the pointer line plus any ambiguity it
// introduces costs more than re-sending the result. Small results are never
// pointered.
const minGraphPointerTokens = 600

// graphPointerLevel is the session DisclosureLevel recorded for a pointer
// delivery; graphDedupe never sends two pointers in a row for one key.
const graphPointerLevel = "sha-pointer"

// refreshIndexBestEffort delta-reindexes before a whole-repo graph tool
// runs. Best-effort: an index failure must not fail the tool — the result
// is then computed against the existing (possibly stale) index. The failure
// is returned as a warning string ("" on success) so the caller can attach
// it to the result: an authoritative-looking set computed on a stale index
// must say so, not read as fresh.
func (h *Handler) refreshIndexBestEffort(ctx context.Context) string {
	if h.Grove == nil {
		return ""
	}
	res, err := h.Grove.Index(ctx, h.Root)
	if err != nil {
		return "index refresh failed (" + err.Error() + "); this result was computed against a possibly stale index"
	}
	if res == nil {
		return ""
	}
	// A nil error does not mean every file indexed: per-file failures come
	// back in res.Errors, and a file that failed keeps its old facts.
	return h.indexErrorWarning(ctx, res.Errors)
}

// freshened runs an index-backed READ tool against a delta-refreshed index.
//
// The whole-repo planning tools above have refreshed since the day an added
// caller was found invisible to change_impact. The reading tools never did —
// and they are the ones agents call constantly. Proven 2026-09-07 on the
// mason repo: append a function to a file, then `prism lookup` it without
// reindexing, and the answer is "no symbol named StalenessProbeXYZ in the
// index" — silently wrong, with nothing signalling that the index predates
// the edit. The CLI makes it permanent rather than transient, because
// AutoIndexIfEmpty only builds when SymbolCount == 0: a CLI process answers
// from whatever the index held when it was last written, which is why
// `prism watch` had to exist at all.
//
// Affordable, measured on that repo: 0.01s when nothing changed (grove's
// SkipNoopGraph path returns without rebuilding the graph), 0.12s after a
// real edit. Tools that answer from DISK (prism_read, via os.ReadFile) are
// inherently fresh and are deliberately NOT wrapped — the cost belongs only
// where the answer comes out of the index.
func (h *Handler) freshened(ctx context.Context, fn func() (any, error)) (any, error) {
	stale := h.refreshIndexBestEffort(ctx)
	out, err := fn()
	if err != nil {
		return nil, err
	}
	return attachStaleWarning(out, stale), nil
}

// textRefreshBudget bounds the index refresh before a text search. Its
// matches come from the files on disk; the index adds only the enclosing
// bodies. A refresh is 0.01-0.12s and a small repository's first build fits
// easily, but the first build of a large one takes minutes (a 10,000-file
// Python project, 2026-11-02), and it used to take the text scan's whole
// deadline with it: the scan then failed over to the slow built-in scanner
// and returned nothing.
const textRefreshBudget = 10 * time.Second

// freshenedWithin is freshened with the refresh cut off after budget.
func (h *Handler) freshenedWithin(ctx context.Context, budget time.Duration, fn func() (any, error)) (any, error) {
	rctx, cancel := context.WithTimeout(ctx, budget)
	stale := h.refreshIndexBestEffort(rctx)
	timedOut := rctx.Err() != nil
	cancel()
	if stale != "" && timedOut {
		stale = fmt.Sprintf("the index was not ready within %s: matches come from the files on disk, with fewer enclosing bodies until it is built (prism index)", budget)
	}
	out, err := fn()
	if err != nil {
		return nil, err
	}
	return attachStaleWarning(out, stale), nil
}

// attachStaleWarning adds a refresh-failure warning to a tool's map result.
// Best-effort: map and query results carry it; other shapes pass through.
func attachStaleWarning(out any, note string) any {
	if note == "" {
		return out
	}
	switch v := out.(type) {
	case map[string]any:
		if v != nil {
			v["staleWarning"] = note
		}
	case queryResult:
		v.StaleWarning = note
		return v
	case *queryResult:
		if v != nil {
			v.StaleWarning = note
		}
	}
	return out
}

// graphDelivery adapts graphDedupe to Invoke's (result, error) dispatch
// shape: errors pass through untouched; successful results carry any
// stale-index warning and go through the delivery dedupe.
func (h *Handler) graphDelivery(name string, args map[string]any, staleNote string) func(any, error) (any, error) {
	return func(out any, err error) (any, error) {
		if err != nil {
			return out, err
		}
		return h.graphDedupe(name, args, attachStaleWarning(out, staleNote)), nil
	}
}

// graphDedupe decides how to deliver a graph tool's freshly computed result.
// It returns the original result, or a compact cached-pointer response when
// the identical payload was already delivered this session and is still
// confidently within the agent's context. Never fails: any marshalling
// surprise delivers the full result.
func (h *Handler) graphDedupe(name string, args map[string]any, out any) any {
	if h.Session == nil || out == nil {
		return out
	}
	payload, err := json.Marshal(out) // map keys sort: canonical for equal values
	if err != nil {
		return out
	}
	tokens := ranking.EstimateTokens(string(payload))
	if tokens < minGraphPointerTokens {
		return out
	}
	key := graphDeliveryKey(name, args)
	hash := compression.Hash(string(payload))
	contextUsed := int64(intArg(args, "context_used", 0))

	entry, seen, sameHash := h.Session.Lookup(key, hash)
	if seen && sameHash {
		window := h.Cfg.WithModel(stringArg(args, "model", "")).ContextWindow()
		conf := h.confidenceFor(entry, contextUsed, window)
		// 2nd delivery: always a pointer (the body just went out). 3rd+:
		// only while demonstrably within the attention window — repeated
		// re-asking is itself evidence the prior delivery scrolled out.
		//
		// Recovery: a pointer is only ever sent right after a FULL delivery.
		// An identical repeat that follows a pointer is the agent saying it
		// cannot see the body (compacted, summarized away, never fully
		// shown), and the compact interface has no force argument for graph
		// ops — so that repeat delivers in full. Confidence alone cannot
		// decide this: without host context telemetry it sees only Prism's
		// own ledger, which stays High while the host compacts.
		if entry.DisclosureLevel != graphPointerLevel && (entry.AccessCount == 1 || conf == session.High) {
			// Capture the delivery ordinal BEFORE Record: Lookup returns the
			// live entry, so Record's increment would otherwise double-count.
			deliveries := entry.AccessCount + 1
			h.Session.Record(key, hash, int64(tokens), graphPointerLevel)
			h.Session.RecordContextUsed(key, contextUsed)
			pointer := graphPointerResponse(name, hash, deliveries, out)
			if pj, err := json.Marshal(pointer); err == nil {
				h.Ledger.Record(name, tokens, ranking.EstimateTokens(string(pj)))
			}
			return pointer
		}
	}
	// Fresh result, changed result, or low-confidence repeat: full delivery.
	h.Session.Record(key, hash, int64(tokens), "full")
	h.Session.RecordContextUsed(key, contextUsed)
	return out
}

// graphDeliveryKey identifies one logical query in the session tracker.
// Args that vary per call without changing the answer (context_used, model)
// are excluded; everything else (query, depth, roots, …) is part of the
// identity. The "graph://" scheme keeps these entries from ever colliding
// with real file paths in the shared LRU.
func graphDeliveryKey(name string, args map[string]any) string {
	filtered := make(map[string]any, len(args))
	for k, v := range args {
		switch k {
		case "context_used", "model", "dir":
			continue
		}
		filtered[k] = v
	}
	id, err := json.Marshal(filtered) // sorted keys: stable across calls
	if err != nil {
		id = []byte("{}")
	}
	return "graph://" + name + "?" + string(id)
}

// graphPointerResponse is the cached-delivery rendering: the compressor's
// [prism:cached] contract plus a structural summary (top-level list counts
// and identity scalars) so the agent can sanity-check WHAT it already has
// without Prism re-sending ordinary result groups. A bounded relaySites list
// is the exception because it is the canonical copyable inventory.
func graphPointerResponse(name, hash string, seenCount int, out any) map[string]any {
	short := hash
	if len(short) > 8 {
		short = short[:8]
	}
	resp := map[string]any{
		"cached": true,
		"tool":   name,
		"sha":    short,
		"seen":   seenCount,
		"note": fmt.Sprintf("// [prism:cached] %s @sha:%s (seen ×%d, result recomputed just now and is "+
			"IDENTICAL to the copy delivered earlier this session). This is NOT an error or an empty result: "+
			"use that copy; if it is no longer available, repeat this identical request and the full "+
			"result is delivered.", name, short, seenCount),
	}
	// Summarize without re-sending: array lengths + identity strings.
	var m map[string]any
	if b, err := json.Marshal(out); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	if len(m) > 0 {
		summary := map[string]any{}
		for k, v := range m {
			switch tv := v.(type) {
			case []any:
				if k == "relaySites" {
					// relaySites is a bounded canonical inventory, not an
					// ordinary result group. Preserve both its shape and values
					// on a cache hit so "copy this inventory" never points at a
					// bare integer count.
					summary[k] = tv
				} else {
					summary[k] = len(tv)
				}
			case string:
				switch k {
				case "staleWarning":
					// Recomputed with this call: a pointer must not hide
					// that the identical result is still stale.
					resp[k] = tv
				case "query", "completeness", "familyCompleteness", "callerCoverage", "callerEvidence", "coverageNote", "newName", "scope", "completenessScope", "scopeBoundary", "relayNote":
					summary[k] = tv
				}
			case bool:
				if k == "safeToClaimComplete" {
					summary[k] = tv
				}
			}
		}
		if len(summary) > 0 {
			resp["summary"] = summary
			// Programmatic callers read the response by KEY, not by prose.
			// mason's compactMeta whitelists declarations/family/callers/...
			// to build the model's view; when a repeat delivery replaced
			// those keys with a nested summary it saw an empty result,
			// concluded the tool had failed, and fell back to grep — guava
			// went from 1.7k to 91-186k input tokens for the same answer.
			// Mirror the counts at top level so key-matching consumers keep
			// working; the pointer stays compact either way.
			for k, v := range summary {
				if _, taken := resp[k]; !taken {
					resp[k] = v
				}
			}
		}
	}
	return resp
}
