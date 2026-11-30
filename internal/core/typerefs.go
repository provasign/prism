package core

import (
	"context"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/provasign/prism/v2/internal/grove"
)

// A type-level answer (change-impact on a bare type name) lists the type's
// dependents, but its edit sites came only from call positions: an
// `implements X`, an import, a field or parameter type, a cast is not a call.
// So editSites held the declaration alone and every one of those lines was
// filed as "code naming another X (not in this change)", next to a relaySites
// list naming the same symbols as affected (jackson-databind
// ResolvableDeserializer; jackson-core BufferRecyclerPool, a type rename with
// 63 gold sites answered with 1, 2026-11-28).
//
// typeReferenceSites adds each whole-word code reference to the type in the
// files the graph ties to it: the declaration's file and every dependent's
// file. When another declaration shares the name, a line in those files may
// name the other one, so only lines inside a dependent's own span count.
// Comments and strings are never added. Lines outside these files stay in the
// line partition, under its "decide per line" title (see attachEditSites).
func (h *Handler) typeReferenceSites(ctx context.Context, r *grove.ChangeImpactResult, c *editCollector, leaf string) {
	if r == nil || c == nil || r.Completeness != "type-level" || leaf == "" || len(r.Declarations) == 0 {
		return
	}
	declFiles := map[string]bool{}
	for _, d := range r.Declarations {
		declFiles[normalizePath(d.FilePath)] = true
	}
	unique := true
	if h.Grove != nil {
		if cands, err := h.Grove.Resolve(ctx, leaf); err == nil {
			for _, cd := range cands {
				if leafName(cd.Name) == leaf && !declFiles[normalizePath(cd.File)] {
					unique = false
					break
				}
			}
		}
	}
	type span struct{ start, end int }
	spans := map[string][]span{}
	var files []string
	addFile := func(f string) {
		if _, ok := spans[f]; !ok {
			spans[f] = nil
			files = append(files, f)
		}
	}
	for f := range declFiles {
		addFile(f)
	}
	for _, group := range [][]grove.SymbolRecord{r.Callers, r.Family} {
		for _, s := range group {
			f := normalizePath(s.FilePath)
			addFile(f)
			if s.Span.Start > 0 {
				spans[f] = append(spans[f], span{s.Span.Start, s.Span.End})
			}
		}
	}
	var add []editSite
	for _, f := range files {
		src := c.lines(f)
		if src == nil {
			continue
		}
		ext := strings.ToLower(filepath.Ext(f))
		if docFileExts[ext] {
			continue
		}
		var block map[int]bool
		for i, text := range src {
			n := i + 1
			if !strings.Contains(text, leaf) || isCommentLineExt(text, ext) {
				continue
			}
			if !unique && !declFiles[f] {
				in := false
				for _, s := range spans[f] {
					if n >= s.start && (s.end <= 0 || n <= s.end) {
						in = true
						break
					}
				}
				if !in {
					continue
				}
			}
			if block == nil {
				block = blockCommentLines(filepath.Join(h.Root, f), ext)
				if block == nil {
					block = map[int]bool{}
				}
			}
			if block[n] {
				continue
			}
			for _, at := range wordPositions(text, leaf) {
				if codeAt(text[:at], ext) {
					add = append(add, editSite{f, n, at + 1, ""})
				}
			}
		}
	}
	// Past the compact form's bound finish() drops the whole list; keep the
	// declaration-only list rather than lose it.
	if c.count()+len(add) > editSitesFileMax {
		return
	}
	for _, s := range add {
		c.add(s.file, s.line, s.col, leaf)
	}
}

// codeAt reports whether a name starting after prefix is code: not inside a
// string and not after a line comment marker.
func codeAt(prefix, ext string) bool {
	quotes := strings.Count(prefix, `"`) + strings.Count(prefix, "'") + strings.Count(prefix, "`")
	if quotes%2 == 1 {
		return false
	}
	if strings.Contains(prefix, "//") {
		return false
	}
	hash := ext == ".py" || ext == ".pyi" || ext == ".rb" || ext == ".sh" || ext == ".php"
	return !(hash && strings.Contains(prefix, "#"))
}

// wordPositions lists the byte offsets of leaf as a whole identifier in s.
func wordPositions(s, leaf string) []int {
	isIdent := func(r rune) bool {
		return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
	}
	var out []int
	for from := 0; from < len(s); {
		i := strings.Index(s[from:], leaf)
		if i < 0 {
			break
		}
		at := from + i
		end := at + len(leaf)
		before, _ := utf8.DecodeLastRuneInString(s[:at])
		after, _ := utf8.DecodeRuneInString(s[end:])
		if (at == 0 || !isIdent(before)) && (end == len(s) || !isIdent(after)) {
			out = append(out, at)
		}
		from = end
	}
	return out
}
