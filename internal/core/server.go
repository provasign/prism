// Package core is Prism's engine: the prism_* tools, the compact gateway's
// argument decoding, and the text renderers every surface shares. The
// transports call Handler: internal/mcp (JSON-RPC over stdio, through
// Handler.CallTool), internal/cli and internal/httpapi.
package core

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/provasign/prism/v2/internal/compression"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/ranking"
	"github.com/provasign/prism/v2/internal/sensitive"
)

const enclosingBodiesHeader = "// Exact source for bounded enclosing hits selected by evidence rank; other matches remain locators, and inventory completeness is reported above:"

// compactPickedLabel heads the small-result pick's body section.
const compactPickedLabel = "this small, complete locator result"

const compactSearchLocatorGuidance = "// locator result — use the prism tool with op=lookup for known symbol bodies, op=read for a known file/range, or op=query for related implementations, callers, and tests"

func rewriteCompactGuidance(text string) string {
	return strings.ReplaceAll(text, searchLocatorGuidance, compactSearchLocatorGuidance)
}

var (
	// compactSourceLine matches delivered source: numbered Read-style lines,
	// grep context lines, and path:line: hits. Their text is verbatim code
	// and is never reworded.
	compactSourceLine  = regexp.MustCompile(`^(\s*\d+(?:\t|→)|\s+\d+[:-] |\s*[^\s:]+:\d+(?::\d+)?[:-] )`)
	compactReadOffset  = regexp.MustCompile(`prism_read\(file, offset=(\d+), limit=(\d+)\)`)
	compactLegacyTools = regexp.MustCompile(`\bprism_(lookup|read|search|query|change_impact|verify)\b`)
)

// compactToolWording rewrites legacy tool names in Prism's own notes and
// footers to the single-tool form (op=lookup, op=read from=/to=) so one
// response does not alternate "op=lookup" and "prism_lookup" wording for
// the same call. Source lines are left untouched.
func compactToolWording(text string) string {
	if !strings.Contains(text, "prism_") {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.Contains(line, "prism_") || compactSourceLine.MatchString(line) {
			continue
		}
		line = compactReadOffset.ReplaceAllStringFunc(line, func(m string) string {
			sub := compactReadOffset.FindStringSubmatch(m)
			from, _ := strconv.Atoi(sub[1])
			limit, _ := strconv.Atoi(sub[2])
			return fmt.Sprintf("op=read from=%d to=%d", from, from+maxInt(limit, 1)-1)
		})
		lines[i] = compactLegacyTools.ReplaceAllString(line, "op=$1")
	}
	return strings.Join(lines, "\n")
}

var compactOperations = map[string]string{
	"search":        "prism_search",
	"query":         "prism_query",
	"read":          "prism_read",
	"lookup":        "prism_lookup",
	"change_impact": "prism_change_impact",
	"verify":        "prism_verify",
	// CON-05: the implementation check completes the change workflow, as
	// an op value only (one enum entry, not a tool). test_plan stays off:
	// paired runs (2026-10-27) found agents never called it unsteered and
	// the steered version did not pay for itself.
	"missing_implementations": "prism_missing_implementations",
}

// Compact argument validation runs against the selected op before expansion;
// legacy tools keep their own published schemas and unknown-field checks.

func validateCompactArguments(op string, args map[string]any) error {
	allowed := compactFields[op]
	if allowed == nil {
		return fmt.Errorf("prism: unknown op %q", op)
	}
	allowedSet := make(map[string]bool, len(allowed))
	for _, field := range allowed {
		allowedSet[field] = true
	}
	keys := make([]string, 0, len(args))
	for field := range args {
		keys = append(keys, field)
	}
	sort.Strings(keys)
	properties := CompactToolSchemas()[0]["inputSchema"].(map[string]any)["properties"].(map[string]any)["args"].(map[string]any)["properties"].(map[string]any)
	for _, field := range keys {
		value := args[field]
		if !allowedSet[field] {
			return compactFieldError(op, field, args)
		}
		// repo is accepted without a schema entry (see argAliases): the
		// schema is paid for in every session, the argument only matters
		// where repositories are linked, and initialize names it there.
		if field == "repo" {
			if s, ok := value.(string); !ok || s == "" {
				return fmt.Errorf("prism: %s args.repo needs a linked repository id or \"all\"", op)
			}
			continue
		}
		if !schemaAcceptsValue(properties[field].(map[string]any), value) {
			return fmt.Errorf("prism: %s args.%s has the wrong type. Accepted fields: %s", op, field, strings.Join(allowed, ", "))
		}
		switch field {
		case "name":
			if !compactName(value) {
				return fmt.Errorf("prism: %s args.name needs one symbol or an array of 1-10 symbols", op)
			}
		case "terms", "paths", "glob":
			if !compactStringList(value) {
				return fmt.Errorf("prism: %s args.%s needs one string or 1-10 strings", op, field)
			}
		case "ranges":
			if !compactRanges(value) {
				return fmt.Errorf("prism: read args.ranges needs 1-10 {file,from,to} windows with positive inclusive lines")
			}
		case "from", "to", "max_results":
			n := intArg(args, field, 0)
			if n < 1 || (field == "max_results" && n > exhaustiveSymbolCap) {
				return fmt.Errorf("prism: %s args.%s is outside its advertised bounds", op, field)
			}
		case "scope":
			s := value.(string)
			if s != "both" && s != "text" && s != "symbols" {
				return fmt.Errorf("prism: search args.scope must be both, text, or symbols")
			}
		case "fields":
			items := value.([]any)
			for _, item := range items {
				s, ok := item.(string)
				if !ok || !strings.Contains("|signature|doc|body|kind|parent|modifiers|", "|"+s+"|") {
					return fmt.Errorf("prism: lookup args.fields has an invalid projection")
				}
			}
		case "removed_symbols":
			for _, item := range value.([]any) {
				if _, ok := item.(string); !ok {
					return fmt.Errorf("prism: verify args.removed_symbols must contain strings")
				}
			}
		}
	}
	require := func(field string) error {
		if _, ok := args[field]; !ok {
			return fmt.Errorf("prism: %s requires args.%s. Accepted fields: %s", op, field, strings.Join(allowed, ", "))
		}
		return nil
	}
	switch op {
	case "lookup", "change_impact":
		if err := require("name"); err != nil {
			return err
		}
		if op == "change_impact" {
			if items, ok := args["name"].([]any); ok && len(items) != 1 {
				return fmt.Errorf("prism: change_impact accepts exactly one symbol in args.name")
			}
		}
	case "read":
		if _, batch := args["ranges"]; batch {
			for _, field := range []string{"file", "from", "to"} {
				if _, present := args[field]; present {
					return fmt.Errorf("prism: read ranges cannot be mixed with file, from, or to")
				}
			}
		} else {
			if err := require("file"); err != nil {
				return err
			}
			from, to := intArg(args, "from", 1), intArg(args, "to", 0)
			if to > 0 && to < from {
				return fmt.Errorf("prism: read args.to must be >= args.from")
			}
		}
	case "search":
		if err := require("terms"); err != nil {
			return err
		}
	case "query":
		if err := require("terms"); err != nil {
			return err
		}
	}
	return nil
}

// unwrapNestedCall accepts a whole call nested inside args:
// {"args":{"op":"read","args":{...}}}, with or without the same op outside.
// Measured 2026-10-01: 7 of ~92 calls on the shorter tool definition took
// this shape (2 of 454 before) and each cost a retry turn on "op is required".
func unwrapNestedCall(envelope map[string]any) map[string]any {
	inner, ok := envelope["args"].(map[string]any)
	if !ok {
		return envelope
	}
	innerOp, ok := inner["op"].(string)
	if !ok {
		return envelope
	}
	if outerOp, has := envelope["op"]; has && outerOp != innerOp {
		return envelope
	}
	for key := range envelope {
		if key != "op" && key != "args" {
			return envelope // other outer fields: not clearly one nested call
		}
	}
	return inner
}

func expandCompactCall(envelope map[string]any) (string, map[string]any, error) {
	envelope = unwrapNestedCall(envelope)
	op, ok := envelope["op"].(string)
	// Arguments placed beside op instead of inside args are what the agent
	// meant: {"op":"change_impact","name":"walk"} was rejected on a first
	// call and cost a turn (2026-09-29 forced probe). Fold known fields of
	// the selected op into args; anything else is still an error.
	for key := range envelope {
		if key == "op" || key == "args" {
			continue
		}
		if !ok || !compactFieldAllowed(op, compactAlias(op, key)) {
			return "", nil, fmt.Errorf("prism: unknown parameter %q — use op and args", key)
		}
	}
	if !ok || op == "" {
		return "", nil, fmt.Errorf("prism: op is required")
	}
	name, ok := compactOperations[op]
	if !ok {
		return "", nil, fmt.Errorf("prism: unknown op %q — use search, query, read, lookup, change_impact, verify, or missing_implementations", op)
	}
	args := map[string]any{}
	if raw, present := envelope["args"]; present {
		given, isMap := raw.(map[string]any)
		if !isMap {
			return "", nil, fmt.Errorf("prism: args must be an object")
		}
		for k, v := range given {
			args[k] = v
		}
	}
	for key, value := range envelope {
		if key != "op" && key != "args" {
			if _, set := args[key]; !set {
				args[key] = value
			}
		}
	}
	args = normalizeCompactArgs(op, args)
	if err := validateCompactArguments(op, args); err != nil {
		return "", nil, err
	}
	legacy := map[string]any{}
	switch op {
	case "lookup":
		legacy["name"] = args["name"]
		if v, ok := args["repo"]; ok {
			legacy["repo"] = v
		}
		if v, ok := args["symbol_file"]; ok {
			legacy["file"] = v
		}
		if v, ok := args["fields"]; ok {
			legacy["fields"] = v
		}
		if v, ok := args["signature"]; ok {
			legacy["signature"] = v
		}
	case "read":
		if v, ok := args["force"]; ok {
			legacy["force"] = v
		}
		if v, ok := args["ranges"]; ok {
			legacy["ranges"] = v
		} else {
			legacy["file"] = args["file"]
			from := intArg(args, "from", 1)
			to := intArg(args, "to", from+compactReadLimit-1)
			legacy["offset"] = from
			legacy["limit"] = minInt(to-from+1, compactReadLimit)
		}
	case "search":
		legacy["query"] = args["terms"]
		for compact, old := range map[string]string{"paths": "path", "max_results": "limit",
			"scope": "scope", "glob": "glob", "regex": "regex", "files_only": "files_only", "exhaustive": "exhaustive",
			"include_bodies": "include_bodies", "context": "context", "rollup_only": "rollup_only", "repo": "repo"} {
			if v, ok := args[compact]; ok {
				legacy[old] = v
			}
		}
	case "query":
		if s, ok := args["terms"].(string); ok {
			legacy["terms"] = []any{s}
		} else {
			legacy["terms"] = args["terms"]
		}
		for _, field := range []string{"paths", "glob"} {
			if v, ok := args[field]; ok {
				legacy[field] = v
			}
		}
	case "change_impact":
		symbol := args["name"]
		if items, ok := symbol.([]any); ok {
			symbol = items[0]
		}
		if scoped, ok := symbol.(map[string]any); ok {
			legacy["query"] = scoped["name"]
			legacy["file"] = scoped["file"]
		} else {
			legacy["query"] = symbol
		}
		if v, ok := args["symbol_file"]; ok {
			if existing, has := legacy["file"]; has && existing != v {
				return "", nil, fmt.Errorf("prism: change_impact symbol_file conflicts with name item's file")
			}
			legacy["file"] = v
		}
		if v, ok := args["signature"]; ok {
			legacy["signature"] = v
		}
	case "verify":
		for _, field := range []string{"base", "removed_symbols", "strict"} {
			if v, ok := args[field]; ok {
				legacy[field] = v
			}
		}
	case "missing_implementations":
		symbol := args["name"]
		if items, ok := symbol.([]any); ok && len(items) > 0 {
			symbol = items[0]
		}
		legacy["query"] = symbol
		if v, ok := args["symbol_file"]; ok {
			legacy["file"] = v
		}
	}
	return name, legacy, nil
}

func schemaAcceptsValue(schema map[string]any, value any) bool {
	if alternatives, ok := schema["oneOf"].([]map[string]any); ok {
		for _, alternative := range alternatives {
			if schemaAcceptsValue(alternative, value) {
				return true
			}
		}
		return false
	}
	var types []string
	switch declared := schema["type"].(type) {
	case string:
		types = []string{declared}
	case []string:
		types = declared
	default:
		return true
	}
	for _, declared := range types {
		switch declared {
		case "string":
			if _, ok := value.(string); ok {
				return true
			}
		case "boolean":
			if _, ok := value.(bool); ok {
				return true
			}
		case "array":
			if _, ok := value.([]any); ok {
				return true
			}
			if _, ok := value.([]string); ok {
				return true
			}
		case "object":
			if _, ok := value.(map[string]any); ok {
				return true
			}
		case "integer":
			switch number := value.(type) {
			case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
				return true
			case float64:
				if !math.IsNaN(number) && !math.IsInf(number, 0) && math.Trunc(number) == number {
					return true
				}
			}
		}
	}
	return false
}

// RenderToolText is the one text renderer for a tool result. The MCP server
// and the CLI's --format text both call it, so an agent sees the same answer
// through either transport: same layout, same edit sites, same wording.
// rendered=false means the shape is not covered and the caller falls back to
// JSON. compact selects the compact gateway's tool wording ("op=read", not
// "prism_read").
func (h *Handler) RenderToolText(compact bool, tool string, args map[string]any, out any) (string, bool) {
	var text string
	var rendered bool
	var stale string
	if qr, ok := out.(queryResult); ok && tool == "prism_query" && len(qr.Symbols) == 0 && len(qr.TextMatches) == 0 && qr.Note != "" {
		// An empty query answer is a struct, not a map, so it fell through
		// to JSON ({"budgetUsed":..,"symbols":[],"note":..}) even with
		// --format text: say the miss in the form that was asked for.
		return "// " + qr.Note + "\n", true
	}
	if m, ok := out.(map[string]any); ok {
		if tool != "prism_change_impact" {
			// Only change_impact's renderer knows staleWarning; the others
			// reject an unknown field and fall back to JSON, which for a
			// lookup carries the body twice. Render without it, print it once.
			m, stale = splitStaleWarning(m)
		}
		switch tool {
		case "prism_callers":
			text, rendered = renderCallersText(m), true
		case "prism_call_path":
			text, rendered = renderCallPathText(m), true
		case "prism_search":
			if compact {
				text, rendered = h.RenderCompactSearchText(context.Background(), m, args)
			} else if listing, ok := m["linkedSearch"].(string); ok && len(m) == 1 {
				text, rendered = listing, true
			} else {
				text, rendered = renderSearchAsText(m)
				if rendered {
					text = h.once.apply(text)
					if tail := h.LinkedSearchTail(context.Background(), args); tail != "" {
						if !strings.HasSuffix(text, "\n") {
							text += "\n"
						}
						text += tail
					}
				}
			}
		case "prism_change_impact_diff":
			text, rendered = renderImpactDiffText(m), true
		case "prism_read":
			// +7-18% JSON escaping over whole source bodies, on the
			// highest-call-count tool (56% of prism calls in full38).
			text, rendered = renderReadAsText(m)
		case "prism_change_impact":
			// 3.1x measured: symbol-record lists are the most
			// repetitive JSON this server emits (graphtext.go).
			text, rendered = renderChangeImpactAsText(m)
			if rendered && compact {
				text = compactImpactText(text)
			}
		case "prism_lookup":
			// 4.8x measured: the JSON form shipped the body twice
			// plus index internals (graphtext.go).
			text, rendered = renderLookupAsText(m)
		case "prism_verify":
			text, rendered = renderVerifyAsText(m)
		case "prism_test_plan":
			text, rendered = renderTestPlanAsText(m)
		case "prism_query":
			// source delivery only; the symbols-delivery struct is not
			// a map and correctly falls through to JSON.
			text, rendered = renderQuerySourceAsText(m)
		}
	}
	if rendered && compact && tool != "prism_test_plan" {
		text = compactToolWording(text)
		if tool != "prism_search" {
			text = h.once.applyKnown(text)
		}
	}
	if rendered && stale != "" && !strings.Contains(text, stale) {
		// The warning was split off above; without it a result computed
		// on a stale or partially refreshed index would read as fresh.
		text = "// " + stale + "\n" + text
	}
	if rendered && tool == "prism_query" && h.Workspace != nil {
		// query answers "who calls this" from one repository's graph. With
		// repositories linked, an agent that stops here misses the callers
		// change-impact would list; one line says so.
		if linked := h.Workspace.Linked(); len(linked) > 0 {
			ids := make([]string, 0, len(linked))
			for _, r := range linked {
				ids = append(ids, r.ID)
			}
			op := "change-impact"
			if compact {
				op = "op=change_impact"
			}
			if !strings.HasSuffix(text, "\n") {
				text += "\n"
			}
			text += "// this repository only; callers and uses in linked repositories (" + strings.Join(ids, ", ") + ") are listed by " + op + "\n"
		}
	}
	return text, rendered
}

// splitStaleWarning returns out without its staleWarning field (a shallow
// copy, so the caller's map is untouched) and the warning itself.
func splitStaleWarning(out map[string]any) (map[string]any, string) {
	w, _ := out["staleWarning"].(string)
	if _, has := out["staleWarning"]; !has {
		return out, ""
	}
	cp := make(map[string]any, len(out))
	for k, v := range out {
		if k != "staleWarning" {
			cp[k] = v
		}
	}
	return cp, w
}

// RenderCompactSearchText is the canonical compact search renderer shared by
// MCP and CLI. Bodies were attached by the search itself (attachSearchBodies);
// this only renders. The ctx and args parameters are kept for the callers.
func (h *Handler) RenderCompactSearchText(ctx context.Context, out map[string]any, args map[string]any) (string, bool) {
	if listing, ok := out["linkedSearch"].(string); ok && len(out) == 1 {
		return listing, true // repo=<id>: matches in that linked repository only
	}
	out, stale := splitStaleWarning(out)
	text, rendered := renderSearchAsText(out)
	if !rendered {
		return "", false
	}

	text = rewriteCompactGuidance(text)
	text = grepShapeSearchText(text, args)
	if bodies, _ := out["inlineBodies"].(string); bodies != "" {
		// A flat result whose body IS the small complete result needs no
		// "locator result" pointer: the source is right there.
		if _, batched := out["results"]; !batched && strings.HasPrefix(bodies, "\n// Exact source for "+compactPickedLabel) {
			text = strings.Replace(text, compactSearchLocatorGuidance, "", 1)
		}
	}
	text = h.once.apply(text)
	if stale != "" {
		text = "// " + stale + "\n" + text
	}
	if tail := h.LinkedSearchTail(ctx, args); tail != "" {
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += tail
	}
	return text, true
}

// compactSearchBodiesPicked is the small-result pick: a complete, small
// literal result inside a bounded function or method, a batched search's
// unique exact first symbol, or a lone symbol match. It also reports the
// symbols whose source it delivered so the enclosing pass can serve the
// remaining hits without repeating them.
func (h *Handler) compactSearchBodiesPicked(ctx context.Context, out map[string]any) (string, []grove.SymbolRecord, func()) {
	if h.Grove == nil {
		return "", nil, func() {}
	}
	// A batched search may have many substring hits yet one exact match for
	// its first, most specific term. A qualified query such as "class Foo"
	// can also have one unambiguous small symbol without equalling its name.
	// Deliver that body without implying the other terms were read.
	if results, ok := out["results"].([]map[string]any); ok && len(results) > 0 {
		first := results[0]
		if boolArg(first, "symbolsTruncated") {
			return "", nil, func() {}
		}
		term, _ := first["query"].(string)
		symbols, _ := first["symbols"].([]map[string]any)
		var exact map[string]any
		for _, item := range symbols {
			if item["qualifiedName"] != term {
				continue
			}
			if exact != nil {
				return "", nil, func() {} // ambiguous exact name
			}
			exact = item
		}
		selected := exact
		label := "the unique exact-name match in the first batched term; other hits remain locators"
		if selected == nil && len(symbols) == 1 {
			selected = symbols[0]
			label = "the unique small symbol match in the first batched term; other hits remain locators"
		}
		if selected == nil {
			return "", nil, func() {}
		}
		file, _ := selected["filePath"].(string)
		name, _ := selected["qualifiedName"].(string)
		span, _ := selected["span"].(map[string]any)
		if file == "" || name == "" || span == nil {
			return "", nil, func() {}
		}
		syms, err := h.Grove.FileSymbols(ctx, file)
		if err != nil {
			return "", nil, func() {}
		}
		for _, sym := range syms {
			if sym.QualifiedName == name && sym.Span.Start == intArg(span, "start", 0) &&
				sym.Span.End == intArg(span, "end", 0) {
				if exact == nil && (sym.Span.End-sym.Span.Start+1 > 40 || len(sym.RawText) > 2400) {
					return "", nil, func() {}
				}
				pick := ranking.BudgetedSymbol{Symbol: sym, Score: 1,
					Category: ranking.CategoryTarget, Disclosure: ranking.DisclosureFull}
				text, commit := h.renderCompactSearchBodiesDeferred([]ranking.BudgetedSymbol{pick}, label)
				return text, []grove.SymbolRecord{sym}, commit
			}
		}
		return "", nil, func() {}
	}
	if symbols, ok := out["symbols"].([]map[string]any); ok && len(symbols) == 1 && !boolArg(out, "symbolsTruncated") {
		picked := make([]ranking.BudgetedSymbol, 0, len(symbols))
		for _, item := range symbols {
			file, _ := item["filePath"].(string)
			span, _ := item["span"].(map[string]any)
			name, _ := item["qualifiedName"].(string)
			if file == "" || span == nil || name == "" {
				picked = nil
				break
			}
			syms, err := h.Grove.FileSymbols(ctx, file)
			if err != nil {
				picked = nil
				break
			}
			found := false
			for _, sym := range syms {
				if sym.QualifiedName == name && sym.Span.Start == intArg(span, "start", 0) &&
					sym.Span.End == intArg(span, "end", 0) {
					picked = append(picked, ranking.BudgetedSymbol{Symbol: sym, Score: 1,
						Category: ranking.CategoryTarget, Disclosure: ranking.DisclosureFull})
					found = true
					break
				}
			}
			if !found {
				picked = nil
				break
			}
		}
		if len(picked) == len(symbols) {
			if body, commit := h.renderCompactSearchBodiesDeferred(picked); body != "" {
				return body, budgetedSymbols(picked), commit
			}
		}
	}
	if !boolArg(out, "resultsComplete") {
		return "", nil, func() {}
	}
	groups, ok := out["textHits"].([]map[string]any)
	if !ok {
		return "", nil, func() {}
	}
	totalHits := 0
	for _, group := range groups {
		totalHits += len(anySlice(group["hits"]))
	}
	if totalHits != 1 {
		return "", nil, func() {}
	}

	seen := map[string]bool{}
	var picked []ranking.BudgetedSymbol
	for _, group := range groups {
		file, _ := group["file"].(string)
		if file == "" {
			continue
		}
		syms, err := h.Grove.FileSymbols(ctx, file)
		if err != nil {
			continue
		}
		for _, raw := range anySlice(group["hits"]) {
			hit, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			line := intArg(hit, "line", 0)
			sym := tightestEnclosingSymbol(syms, line)
			if sym == nil || (sym.Kind != "function" && sym.Kind != "method") ||
				sym.Span.End-sym.Span.Start+1 > 160 || len(sym.RawText) > 10000 {
				continue
			}
			key := fmt.Sprintf("%s:%d:%d", sym.FilePath, sym.Span.Start, sym.Span.End)
			if seen[key] {
				continue
			}
			seen[key] = true
			picked = append(picked, ranking.BudgetedSymbol{
				Symbol: *sym, Score: 1, Category: ranking.CategoryTarget,
				Disclosure: ranking.DisclosureFull,
			})
		}
	}
	if len(picked) == 0 || len(picked) > 2 {
		return "", nil, func() {}
	}

	body, commit := h.renderCompactSearchBodiesDeferred(picked)
	return body, budgetedSymbols(picked), commit
}

func budgetedSymbols(picked []ranking.BudgetedSymbol) []grove.SymbolRecord {
	syms := make([]grove.SymbolRecord, 0, len(picked))
	for _, item := range picked {
		syms = append(syms, item.Symbol)
	}
	return syms
}

type searchSourceRegion struct {
	file         string
	hit          int
	start        int
	end          int
	symbol       grove.SymbolRecord
	hasSymbol    bool
	window       bool
	evidence     string
	ownerContext bool
	// maxLines bounds a full body (0: the default 160-line bound); past it
	// the region is a window of about maxLines*2/3 lines around the hit.
	maxLines int
}

// compactSearchBodiesEnclosing delivers bounded source for visible file:line
// hits even when the enclosing symbol is too large for a full body. The
// inventory's own completeness and scope labels remain intact.
func (h *Handler) compactSearchBodiesEnclosing(ctx context.Context, out map[string]any) string {
	return h.compactSearchBodiesEnclosingExcept(ctx, out, nil)
}

func (h *Handler) compactSearchBodiesLegacyWith(ctx context.Context, out map[string]any, skip []grove.SymbolRecord, opts searchBodyOptions) string {
	if h.Grove == nil {
		return ""
	}
	maxBodyLines, maxBodyBytes := searchFullBodyMaxLines, searchFullBodyMaxBytes
	perTermRegions, maxRegions, radius := 2, 4, 50
	if opts.maxLines > 0 {
		maxBodyLines, maxBodyBytes, radius = opts.maxLines, opts.maxLines*80, opts.maxLines/3
	}
	if opts.single {
		perTermRegions, maxRegions = 1, 1
	}
	const maxVisited = 128
	files := map[string][]grove.SymbolRecord{}
	var picked []searchSourceRegion
	visitedHits := 0
	full := func() bool { return len(picked) >= maxRegions || visitedHits >= maxVisited }
	skipped := func(file string, start, end int) bool {
		for _, sym := range skip {
			if sym.FilePath == file && sym.Span.Start <= start && end <= sym.Span.End {
				return true
			}
		}
		return false
	}
	fileSymbols := func(file string) []grove.SymbolRecord {
		if file == "" {
			return nil
		}
		if syms, ok := files[file]; ok {
			return syms
		}
		syms, err := h.Grove.FileSymbols(ctx, file)
		if err != nil {
			syms = nil
		}
		files[file] = syms
		return syms
	}
	// add reports whether a new region was picked for this hit.
	add := func(file string, hit int, sym *grove.SymbolRecord) bool {
		if file == "" || hit < 1 || full() || sensitive.Match(file) {
			return false
		}
		visitedHits++
		region := searchSourceRegion{file: file, hit: hit, maxLines: opts.maxLines}
		if sym != nil && sym.Span.Start > 0 && sym.Span.End >= sym.Span.Start {
			region.symbol, region.hasSymbol = *sym, true
			if sym.Span.End-sym.Span.Start+1 <= maxBodyLines && len(sym.RawText) <= maxBodyBytes {
				region.start, region.end = sym.Span.Start, sym.Span.End
			} else {
				region.window = true
				region.start = maxInt(sym.Span.Start, hit-radius)
				region.end = minInt(sym.Span.End, hit+radius)
			}
		} else {
			region.window = true
			region.start = maxInt(1, hit-radius)
			region.end = hit + radius
		}
		if skipped(file, hit, hit) {
			return false // delivered by the small-result rule already
		}
		for _, selected := range picked {
			if selected.file == file && region.start <= selected.end && selected.start <= region.end {
				if hit >= selected.start && hit <= selected.end {
					return false // this hit's source was already delivered
				}
				// Nearby windows can overlap while the second hit itself is
				// still outside the first. Trim only the repeated part.
				region.window = true
				if hit > selected.end {
					region.start = selected.end + 1
				} else {
					region.end = selected.start - 1
				}
			}
		}
		if region.start > region.end || hit < region.start || hit > region.end {
			return false
		}
		picked = append(picked, region)
		return true
	}
	// visit picks up to allow regions from one term's result.
	visit := func(result map[string]any, allow int, productionOnly bool) int {
		taken := 0
		for _, group := range anySlice(result["textHits"]) {
			g, ok := group.(map[string]any)
			if !ok {
				continue
			}
			file, _ := g["file"].(string)
			if productionOnly && !isProductionSourcePath(file) {
				continue
			}
			for _, raw := range anySlice(g["hits"]) {
				hit, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				line := intArg(hit, "line", 0)
				if add(file, line, tightestEnclosingSymbol(fileSymbols(file), line)) {
					taken++
				}
				if taken >= allow || full() {
					return taken
				}
			}
		}
		for _, item := range anySlice(result["symbols"]) {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			file, _ := entry["filePath"].(string)
			if productionOnly && !isProductionSourcePath(file) {
				continue
			}
			name, _ := entry["qualifiedName"].(string)
			span, _ := entry["span"].(map[string]any)
			line := intArg(span, "start", 0)
			var matched *grove.SymbolRecord
			for i := range fileSymbols(file) {
				sym := &files[file][i]
				if sym.QualifiedName == name && span != nil &&
					sym.Span.Start == line && sym.Span.End == intArg(span, "end", 0) {
					matched = sym
					break
				}
			}
			if add(file, line, matched) {
				taken++
			}
			if taken >= allow || full() {
				return taken
			}
		}
		return taken
	}
	if groups, ok := out["results"].([]map[string]any); ok {
		served := make([]int, len(groups))
		for _, productionOnly := range []bool{true, false} {
			if !productionOnly && opts.single && !opts.allowTests {
				break
			}
			for pass := 1; pass <= perTermRegions && !full(); pass++ {
				for i, group := range groups {
					if served[i] < pass {
						served[i] += visit(group, pass-served[i], productionOnly)
					}
					if full() {
						break
					}
				}
			}
			if full() {
				break
			}
		}
	} else {
		visit(out, perTermRegions, true)
		if !full() && len(picked) < perTermRegions && (!opts.single || opts.allowTests) {
			visit(out, perTermRegions-len(picked), false)
		}
	}
	if len(picked) == 0 {
		return ""
	}
	return h.renderSearchBodiesUnlessShared(out, picked, opts.single)
}

// renderEnclosingSearchBodies uses exact source spans. Oversized symbols are
// represented by labeled windows rather than silently disappearing.
func (h *Handler) renderEnclosingSearchBodies(picked []searchSourceRegion) string {
	const budget = 2400
	var sections []string
	var commits []func()
	tokens := 0
	for _, region := range picked {
		data, err := os.ReadFile(filepath.Join(h.Root, filepath.FromSlash(region.file)))
		if err != nil {
			continue
		}
		content := string(data)
		lines := strings.Split(content, "\n")
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		if region.hit > len(lines) || region.start < 1 {
			continue
		}
		start, end, isWindow := region.start, minInt(region.end, len(lines)), region.window
		if end < start {
			continue
		}
		fullBodyLines, fullBodyBytes, radius := 160, 10000, 50
		if region.ownerContext {
			fullBodyLines = 240
		}
		if region.maxLines > 0 {
			fullBodyLines, fullBodyBytes, radius = region.maxLines, region.maxLines*80, region.maxLines/3
		}
		if !isWindow && (end-start+1 > fullBodyLines || len(strings.Join(lines[start-1:end], "\n")) > fullBodyBytes) {
			isWindow = true
			start = maxInt(region.symbol.Span.Start, region.hit-radius)
			end = minInt(len(lines), minInt(region.symbol.Span.End, region.hit+radius))
		}
		for start <= end {
			var b strings.Builder
			fmt.Fprintf(&b, "**`%s`**\n", region.file)
			if isWindow {
				if region.hasSymbol {
					fmt.Fprintf(&b, "// WINDOW %s:%d-%d around hit line %d; enclosing %s spans %d-%d (full body not included; %s)\n",
						region.file, start, end, region.hit, region.symbol.QualifiedName,
						region.symbol.Span.Start, region.symbol.Span.End,
						narrowReadHint(region.file, region.symbol.Span.Start, region.symbol.Span.End, start, end))
				} else {
					fmt.Fprintf(&b, "// WINDOW %s:%d-%d around hit line %d; no indexed enclosing symbol for this hit\n",
						region.file, start, end, region.hit)
				}
			} else {
				fmt.Fprintf(&b, "// Full enclosing body %s spans %d-%d\n",
					region.symbol.QualifiedName, region.symbol.Span.Start, region.symbol.Span.End)
			}
			if region.evidence != "" {
				fmt.Fprintf(&b, "// Evidence: %s\n", region.evidence)
			}
			fmt.Fprintf(&b, "\n```%s\n", langTag(region.file))
			for line := start; line <= end; line++ {
				fmt.Fprintf(&b, "%d"+SourceLineSep+"%s\n", line, clampSourceLine(lines[line-1]))
			}
			b.WriteString("```\n\n")
			section := b.String()
			if len(section) <= 10000 && tokens+ranking.EstimateTokens(section) <= budget {
				tokens += ranking.EstimateTokens(section)
				sections = append(sections, section)
				path, hash, delivered := region.file, compression.Hash(content), lineWindow{start: start, end: end}
				commits = append(commits, func() {
					h.recordDeliveredRanges(path, hash, []lineWindow{delivered})
				})
				break
			}
			if !isWindow {
				isWindow = true
				start = maxInt(region.symbol.Span.Start, region.hit-radius)
				end = minInt(len(lines), minInt(region.symbol.Span.End, region.hit+radius))
				continue
			}
			if end-start+1 <= 20 {
				break // a smaller window is not worth a slot; leave the hit as a locator
			}
			if region.hit-start >= end-region.hit {
				start++
			} else {
				end--
			}
		}
	}
	if len(sections) == 0 {
		return ""
	}
	for _, commit := range commits {
		commit()
	}
	return "\n" + enclosingBodiesHeader + "\n" +
		strings.Join(sections, "")
}

// renderCompactSearchBodiesDeferred renders compact search bodies but
// records nothing as delivered until commit runs: a caller that may
// still discard the rendering (a pick the budget rejects) commits only what
// it sends. Recording a discarded pick made a later read answer
// "[prism:cached] ... lines 1-71" for source the agent never saw.
func (h *Handler) renderCompactSearchBodiesDeferred(picked []ranking.BudgetedSymbol, note ...string) (string, func()) {
	const budget = 4000
	for _, item := range picked {
		if item.Symbol.Span.End-item.Symbol.Span.Start+1 > 160 || len(item.Symbol.RawText) > 10000 || sensitive.Match(item.Symbol.FilePath) {
			return "", func() {} // of a sensitive file a search says only where
		}
	}
	var sections []string
	var commits []func()
	tokens := 0
	for _, group := range groupPickedByFile(picked) {
		section, commit, ok := h.renderFileSection(group)
		if !ok {
			return "", func() {}
		}
		tokens += ranking.EstimateTokens(section)
		if tokens > budget {
			return "", func() {}
		}
		sections = append(sections, section)
		commits = append(commits, commit)
	}
	if len(sections) == 0 {
		return "", func() {}
	}
	label := compactPickedLabel
	if len(note) > 0 {
		label = note[0]
	}
	return "\n// Exact source for " + label + " (already read; do not fetch it again):\n" + strings.Join(sections, ""), func() {
		for _, commit := range commits {
			commit()
		}
	}
}

// contextBearingTool reports whether a tool delivers code context the agent
// may go on to rely on — the calls worth annotating with staleness warnings.
func contextBearingTool(name string) bool {
	switch name {
	case "prism_query", "prism_read", "prism_search", "prism_lookup",
		"prism_node",                // symbol bodies + edge file:lines, both index-derived
		"prism_rename_plan",         // its edits carry index-derived line numbers — stale index means wrong-line edits applied verbatim
		"prism_map", "prism_cycles": // their sites carry index-derived file:line evidence
		return true
	default:
		return false
	}
}
