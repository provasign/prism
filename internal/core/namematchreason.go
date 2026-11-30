package core

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/trust"
)

// GAP-08: a caller found only by name now says why the compiler did not
// resolve it, with the fix, from facts the index already records: the trust
// state, each language's compiler-backed readiness, and the Go packages a
// native pass type-checked only partially. "Found by name" alone sent agents
// to re-check every such site without knowing whether a build fix would
// make the answer exact.

// partialGoPackage captures the first file a "type-checked partially"
// diagnostic names: "go: project import x type-checked partially: /abs/p/f.go:5:2: ...".
var partialGoPackage = regexp.MustCompile(`type-checked partially: (\S+?\.go):\d+`)

// nameMatchReasons maps each name-matched caller's ID to the reason the
// compiler did not resolve it.
func (h *Handler) nameMatchReasons(ctx context.Context, r *grove.ChangeImpactResult) map[string]string {
	if r == nil || len(r.NameMatchedCallers) == 0 || h.Grove == nil {
		return nil
	}
	st, err := h.Grove.QuickStatus(ctx)
	if err != nil || st == nil {
		return nil
	}
	ready := map[string]grove.ReadinessIssue{}
	for _, ri := range st.Readiness {
		if _, seen := ready[ri.Language]; !seen {
			ready[ri.Language] = ri
		}
	}
	partialDirs := map[string]bool{}
	for _, line := range st.Native {
		if m := partialGoPackage.FindStringSubmatch(line); m != nil {
			p := m[1]
			if rel, err := filepath.Rel(h.Root, p); err == nil && !strings.HasPrefix(rel, "..") {
				p = rel
			}
			partialDirs[path.Dir(filepath.ToSlash(p))] = true
		}
	}
	untrusted := h.Root != "" && trust.For(h.Root).Untrusted
	byID := map[string]grove.SymbolRecord{}
	for _, c := range r.Callers {
		byID[c.ID] = c
	}
	out := map[string]string{}
	for _, id := range r.NameMatchedCallers {
		c, ok := byID[id]
		if !ok {
			continue
		}
		lang := c.Language
		file := normalizePath(c.FilePath)
		switch {
		case untrusted && (lang == "java" || lang == "kotlin" || lang == "typescript" || lang == "tsx" || lang == "rust"):
			out[id] = "the repository is untrusted, so its build tools did not run (fix: prism trust)"
		case ready[lang].Language != "":
			ri := ready[lang]
			out[id] = fmt.Sprintf("%s compiler analysis did not run: %s (fix: %s)", lang, ri.Problem, ri.Fix)
		case lang == "go" && partialDirs[path.Dir(file)]:
			out[id] = fmt.Sprintf("its package %s was type-checked partially (fix: go build ./%s)", path.Dir(file), path.Dir(file))
		default:
			out[id] = "the compiler did not resolve this call"
		}
	}
	return out
}

// nameMatchSummary groups name-matched callers by reason: "found by name: 2
// because its package x was type-checked partially (fix: ...); 1 because
// the compiler did not resolve this call".
func nameMatchSummary(reasons map[string]string) string {
	if len(reasons) == 0 {
		return ""
	}
	count := map[string]int{}
	for _, why := range reasons {
		count[why]++
	}
	whys := make([]string, 0, len(count))
	for why := range count {
		whys = append(whys, why)
	}
	sort.Slice(whys, func(i, j int) bool {
		if count[whys[i]] != count[whys[j]] {
			return count[whys[i]] > count[whys[j]]
		}
		return whys[i] < whys[j]
	})
	parts := make([]string, len(whys))
	for i, why := range whys {
		parts[i] = fmt.Sprintf("%d because %s", count[why], why)
	}
	return "Callers found by name: " + strings.Join(parts, "; ") + "."
}
