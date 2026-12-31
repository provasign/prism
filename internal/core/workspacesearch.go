package core

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/provasign/prism/v2/internal/textsearch"
	"github.com/provasign/prism/v2/internal/view"
	"github.com/provasign/prism/v2/internal/workspace"
)

// Bound the count, preview and skipped-file check for each linked repository.
const linkedSearchBudget = 1500 * time.Millisecond

type linkedQuery struct {
	terms     []string
	scope     searchScope
	regex     bool
	limit     int
	sizeScans chan struct{}
}

func linkedSearchArgs(args map[string]any) linkedQuery {
	return linkedQuery{
		terms: stringsArg(args, "query"), scope: searchShape{}.scope(args),
		regex: boolArg(args, "regex"), limit: intArg(args, "limit", 0),
	}
}

func (q linkedQuery) options(term string) textsearch.Options {
	sc := q.scope
	return textsearch.Options{
		Paths: sc.paths, Glob: sc.glob, Regex: q.regex, MaxHits: q.limit,
		Exhaustive: sc.exhaustive, Word: sc.word, CaseSensitive: sc.caseSensitive(term, q.regex),
		NoDefaultExcludes: sc.noDefaultExcludes, ShowSensitive: sc.includeSensitive,
	}
}

// linkedSearchRoots resolves the repo argument: a linked repository's id,
// or "all".
func (h *Handler) linkedSearchRoots(repo string) ([]workspace.Root, error) {
	if h.Workspace == nil {
		return nil, fmt.Errorf("repo=%q needs linked repositories; none are declared (workspace_repo in prism.yaml)", repo)
	}
	if len(h.Workspace.Linked()) == 0 {
		var why []string
		for _, r := range h.Workspace.Roots {
			why = append(why, r.ID+": "+r.Unusable())
		}
		return nil, fmt.Errorf("repo=%q: no linked repository can be searched (%s)", repo, strings.Join(why, "; "))
	}
	var roots []workspace.Root
	for _, r := range h.Workspace.Linked() {
		if repo == "all" || r.ID == repo {
			roots = append(roots, r)
		}
	}
	for _, r := range h.Workspace.Roots {
		if why := r.Unusable(); why != "" && r.ID == repo {
			return nil, fmt.Errorf("linked repository %q (%s) NOT SEARCHED: %s", repo, h.Workspace.DisplayPath(r), why)
		}
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("no linked repository %q; linked: %s", repo, h.Workspace.Describe())
	}
	return roots, nil
}

// linkedSearchListing lists text matches in the given linked repositories,
// with paths relative to the primary root.
func (h *Handler) linkedSearchListing(ctx context.Context, roots []workspace.Root, args map[string]any) string {
	q := linkedSearchArgs(args)
	var b strings.Builder
	none := map[string][]string{} // term -> repositories searched in full without a match
	for _, r := range roots {
		rel := h.Workspace.RelPath(r.Path)
		for _, t := range q.terms {
			opts := q.options(t)
			if len(opts.Paths) > 0 || len(opts.Glob) > 0 {
				if miss := scopeFilterCheck(r.Path, opts.Paths, opts.Glob, true); miss.noFiles {
					fmt.Fprintf(&b, "// repo %s  %s  %q: %s\n", r.ID, rel, t, miss.note)
					continue
				}
			}
			head := fmt.Sprintf("// repo %s  %s  %q: ", r.ID, rel, t)
			if ctx.Err() != nil {
				b.WriteString(head + "NOT SEARCHED: INCOMPLETE (cancelled)\n")
				continue
			}
			if q.scope.filesOnly {
				// Count has no internal deadline. Match the text search default.
				cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				c := textsearch.Count(cctx, r.Path, t, opts)
				large, listed := textsearch.LargeFiles(cctx, r.Path, t, opts)
				sort.Strings(c.Unreadable)
				status := linkedStatus(c.TotalHits, !c.Complete || c.TimedOut, false, gapsText(large, listed, c.Unreadable), c.RejectedPaths)
				cancel()
				if status == linkedNoMatch && len(roots) > 1 {
					none[t] = append(none[t], r.ID)
					continue
				}
				b.WriteString(head + status)
				paths := make([]string, len(c.Files))
				for i, f := range c.Files {
					paths[i] = f.File
				}
				writeLinkedPaths(&b, rel, paths, q.fileLimit(100))
				continue
			}
			// A per-file cap in the backend can otherwise look like a complete
			// listing. Fetch one extra line to detect that case.
			const perFile = 20
			opts.MaxPerFile = perFile + 1
			res := textsearch.Search(ctx, r.Path, t, opts)
			if !opts.Exhaustive {
				counts := map[string]int{}
				res.Hits = slices.DeleteFunc(res.Hits, func(hit textsearch.Hit) bool {
					counts[hit.File]++
					if counts[hit.File] <= perFile {
						return false
					}
					res.Truncated = true
					return true
				})
			}
			large, listed := textsearch.LargeFiles(ctx, r.Path, t, opts)
			sort.Strings(res.Unreadable)
			status := linkedStatus(max(res.TotalHits, len(res.Hits)), res.TimedOut, res.Truncated, gapsText(large, listed, res.Unreadable), res.RejectedPaths)
			if status == linkedNoMatch && len(roots) > 1 {
				none[t] = append(none[t], r.ID)
				continue
			}
			b.WriteString(head + status)
			testHits, testFiles := 0, map[string]bool{}
			var shown []textsearch.Hit
			for _, hit := range res.Hits {
				if !opts.Exhaustive && view.IsTestPath(hit.File) {
					testHits++
					testFiles[hit.File] = true
					continue
				}
				shown = append(shown, hit)
			}
			writeLinkedHits(&b, rel, shown)
			if testHits > 0 {
				fmt.Fprintf(&b, "// test files: %d hit(s) in %d file(s) of %s, lines omitted (--exhaustive lists them)\n", testHits, len(testFiles), r.ID)
			}
		}
	}
	for _, t := range q.terms {
		if ids := none[t]; len(ids) > 0 {
			fmt.Fprintf(&b, "// %q: no matches in %s\n", t, strings.Join(ids, ", "))
		}
	}
	return b.String()
}

// linkedNoMatch is the status of a repository that was searched in full and
// has no match.
const linkedNoMatch = "0 match(es)\n"

func linkedStatus(total int, timeout, truncated bool, gap string, rejected []string) string {
	var b strings.Builder
	if truncated {
		b.WriteString("at least ")
	}
	fmt.Fprintf(&b, "%d match(es)", total)
	if truncated {
		b.WriteString(", sample shown (--exhaustive raises the limit)")
	}
	if timeout {
		b.WriteString(", search timed out")
	}
	if timeout || gap != "" || len(rejected) > 0 {
		b.WriteString(": INCOMPLETE")
	}
	b.WriteByte('\n')
	if gap != "" {
		fmt.Fprintf(&b, "// %s\n", gap)
	}
	for _, p := range rejected {
		fmt.Fprintf(&b, "// path %q is outside the repository; ignored\n", p)
	}
	return b.String()
}

// writeLinkedHits writes matching lines as the search of this repository
// does: a file's only line on one row, several under its path. The order
// stays, so a definition ranked first is still first.
func writeLinkedHits(b *strings.Builder, rel string, hits []textsearch.Hit) {
	for i := 0; i < len(hits); {
		n := i + 1
		for n < len(hits) && hits[n].File == hits[i].File {
			n++
		}
		if n == i+1 {
			fmt.Fprintf(b, "%s/%s:%d: %s\n", rel, hits[i].File, hits[i].Line, hits[i].Text)
		} else {
			fmt.Fprintf(b, "%s/%s:\n", rel, hits[i].File)
			for _, hit := range hits[i:n] {
				fmt.Fprintf(b, "  %d: %s\n", hit.Line, hit.Text)
			}
		}
		i = n
	}
}

// LinkedSearchTail appends a bounded preview of linked matches or, for
// repo=all, a listing of each repository in workspace order.
func (h *Handler) LinkedSearchTail(ctx context.Context, args map[string]any) string {
	if h.Workspace == nil {
		return ""
	}
	linked := h.Workspace.Linked()
	var absent []string
	for _, r := range h.Workspace.Roots {
		if why := r.Unusable(); why != "" {
			absent = append(absent, r.ID+" "+shortReason(why))
		}
	}
	if len(linked) == 0 && len(absent) == 0 {
		return ""
	}
	if stringArg(args, "repo", "") == "all" {
		out := h.linkedSearchListing(ctx, linked, args)
		for _, a := range absent {
			out += "// repo " + a + ": NOT SEARCHED\n"
		}
		return out
	}
	q := linkedSearchArgs(args)
	how := "--repo <id> lists them"
	if h.toolSurface {
		how = "repo=<id> lists them"
	}
	if len(q.scope.paths) > 0 {
		return "// linked repositories not counted: the path filter applies to this repository (" + how + ", with paths of that repository)\n"
	}
	// Count each root independently. A slow preview must not discard a
	// completed count or take another repository's time budget.
	// Bound the extra filesystem walks so they cannot all compete with
	// counts still running in larger checkouts.
	q.sizeScans = make(chan struct{}, 4)
	counts := make([]string, len(linked))
	previews := make([]string, len(linked))
	var wg sync.WaitGroup
	for i, r := range linked {
		wg.Go(func() {
			cctx, cancel := context.WithTimeout(ctx, linkedSearchBudget)
			defer cancel()
			counts[i], previews[i] = h.linkedPreview(cctx, r, q)
		})
	}
	wg.Wait()
	var out strings.Builder
	fmt.Fprintf(&out, "// linked repositories, text matches not listed above (%s): %s\n", how, strings.Join(append(namedOnce(counts), absent...), "; "))
	for _, p := range previews {
		out.WriteString(p)
	}
	return out.String()
}

// In the 22-task multi-repo bench 38 of 153 calls were --repo reruns.
// Keep a separate preview for each repository, including later definitions.
const linkedPreviewLines = 5

func (h *Handler) linkedPreview(ctx context.Context, r workspace.Root, q linkedQuery) (string, string) {
	files := map[string]bool{}
	var hits int
	var unreadable []string
	for _, t := range q.terms {
		c := textsearch.Count(ctx, r.Path, t, q.options(t))
		if !c.Complete || c.TimedOut || ctx.Err() != nil {
			return r.ID + " not counted (timed out, INCOMPLETE)", ""
		}
		hits += c.TotalHits
		unreadable = append(unreadable, c.Unreadable...)
		for _, f := range c.Files {
			files[f.File] = true
		}
	}
	return h.previewCounted(ctx, r, q, hits, files, unreadable)
}

// Once all terms were counted the result stands, even if the preview
// runs out of time. Check large files alongside it under the same deadline.
func (h *Handler) previewCounted(ctx context.Context, r workspace.Root, q linkedQuery, hits int, files map[string]bool, unreadable []string) (string, string) {
	var large []textsearch.LargeFile
	var listed bool
	var wg sync.WaitGroup
	wg.Go(func() { large, listed = q.largeFiles(ctx, r.Path, q.terms) })
	status := r.ID + " 0"
	var lines strings.Builder
	if hits > 0 {
		status = fmt.Sprintf("%s %d in %d file(s)", r.ID, hits, len(files))
		rel := h.Workspace.RelPath(r.Path)
		// When the count identified a small set of matches, the preview can
		// read exactly those files. A second full walk can lose a definition
		// to the deadline on a large checkout. Keep the normal ranking depth.
		var paths []string
		if q.scope.filesOnly || len(files) <= 200 {
			for p := range files {
				if !q.scope.filesOnly && strings.TrimSpace(p) != p {
					// Explicit path operands are trimmed by the text backend.
					paths = nil
					break
				}
				paths = append(paths, p)
			}
			sort.Slice(paths, func(i, j int) bool { return textsearch.PathLess(paths[i], paths[j]) })
		}
		if q.scope.filesOnly {
			writeLinkedPaths(&lines, rel, paths, q.fileLimit(linkedPreviewLines))
		} else {
			var shown []textsearch.Hit
			for _, t := range q.terms {
				if len(shown) >= linkedPreviewLines || ctx.Err() != nil {
					break
				}
				opts := q.options(t)
				opts.MaxHits, opts.Exhaustive = linkedPreviewLines, false
				if len(paths) > 0 {
					opts.Paths, opts.Glob = paths, nil
				}
				res := textsearch.Search(ctx, r.Path, t, opts)
				unreadable = append(unreadable, res.Unreadable...)
				for _, hit := range res.Hits {
					if len(shown) >= linkedPreviewLines {
						break
					}
					if view.IsTestPath(hit.File) {
						continue
					}
					hit.Text = strings.TrimSpace(hit.Text)
					shown = append(shown, hit)
				}
			}
			writeLinkedHits(&lines, rel, shown)
			if more := hits - len(shown); more > 0 {
				how := "--repo " + r.ID + " --exhaustive"
				if h.toolSurface {
					how = "repo=" + r.ID + " exhaustive=true"
				}
				fmt.Fprintf(&lines, "// %s: %d more match(es) not shown (%s lists them)\n", r.ID, more, how)
			}
		}
	}
	wg.Wait()
	sort.Strings(unreadable)
	if gap := gapsText(large, listed, slices.Compact(unreadable)); gap != "" {
		status += " INCOMPLETE (" + gap + ")"
	}
	return status, lines.String()
}

// namedOnce puts the repositories without a match ("lib 0") behind the
// others under one heading. Every other state keeps its own entry.
func namedOnce(counts []string) []string {
	var out, none []string
	for _, c := range counts {
		if id, ok := strings.CutSuffix(c, " 0"); ok && !strings.Contains(id, " ") {
			none = append(none, id)
		} else {
			out = append(out, c)
		}
	}
	switch len(none) {
	case 0:
	case 1:
		out = append(out, none[0]+" 0")
	default:
		out = append(out, "no matches in "+strings.Join(none, ", "))
	}
	return out
}

func (q linkedQuery) fileLimit(fallback int) int {
	if q.scope.exhaustive {
		return 100000
	}
	if q.limit > 0 {
		return q.limit
	}
	return fallback
}

func writeLinkedPaths(b *strings.Builder, rel string, paths []string, limit int) {
	for _, p := range paths[:min(limit, len(paths))] {
		fmt.Fprintf(b, "%s/%s\n", rel, p)
	}
	if more := len(paths) - limit; more > 0 {
		fmt.Fprintf(b, "// %d more file(s) not shown (--exhaustive lists all)\n", more)
	}
}

// Combine gaps across terms before limiting the number of names shown.
func (q linkedQuery) largeFiles(ctx context.Context, root string, terms []string) ([]textsearch.LargeFile, bool) {
	if q.sizeScans != nil {
		select {
		case q.sizeScans <- struct{}{}:
			defer func() { <-q.sizeScans }()
		case <-ctx.Done():
			return nil, false
		}
	}
	var large []textsearch.LargeFile
	seen := map[string]bool{}
	listed := true
	for _, term := range terms {
		if ctx.Err() != nil {
			listed = false
			break
		}
		files, ok := textsearch.LargeFiles(ctx, root, term, q.options(term))
		listed = listed && ok
		for _, f := range files {
			if !seen[f.File] {
				large = append(large, f)
				seen[f.File] = true
			}
		}
	}
	return large, listed
}

// linkedPathRepo reports whether every path argument of a search with no
// repo argument resolves inside one linked repository, and those paths
// relative to it.
func (h *Handler) linkedPathRepo(args map[string]any) (id string, rels []string, ok bool) {
	if h.Workspace == nil || stringArg(args, "repo", "") != "" {
		return "", nil, false
	}
	paths := stringsArg(args, "path")
	if len(paths) == 0 {
		return "", nil, false
	}
	for _, p := range paths {
		abs := p
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(h.Root, p)
		}
		abs = filepath.Clean(abs)
		if rel, err := filepath.Rel(h.Root, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", nil, false // inside this repository: an ordinary search
		}
		found := ""
		for _, r := range h.Workspace.Linked() {
			rel, err := filepath.Rel(r.Path, abs)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			found = r.ID
			rels = append(rels, filepath.ToSlash(rel))
			break
		}
		if found == "" || (id != "" && found != id) {
			return "", nil, false
		}
		id = found
	}
	return id, rels, true
}

// outsideRootHint says where a path outside the root can be searched.
func (h *Handler) outsideRootHint() string {
	if h.Workspace != nil && len(h.Workspace.Linked()) > 0 {
		var ids []string
		for _, r := range h.Workspace.Linked() {
			ids = append(ids, r.ID)
		}
		flag := "--repo <id>"
		if h.toolSurface {
			flag = "repo=<id>"
		}
		return "a linked repository is searched with " + flag + " and paths of that repository; linked: " + strings.Join(ids, ", ")
	}
	return "for another repository run the prism CLI there or use its own prism MCP server"
}

// pathScopeListCap bounds a file listing answered for a path-only search.
const pathScopeListCap = 200

// pathScopeTerms turns a search term that ends in "/" and names a real
// directory into a path scope, in a project with linked repositories.
// `prism search sigstore-go/` searched the literal text (about 10k characters
// of unrelated hits in the multi-repo bench); the agent meant "look in that
// repository". A term must end in "/" and exist as a directory: the primary
// root's, or a linked repository named by its id or folder name. Dropping
// the slash searches the text.
//
// routed carries the term's scope (repo/path) with the remaining terms. When
// no term remains, listing is the scope's files and routed is nil. ok=false
// leaves the search untouched.
func (h *Handler) pathScopeTerms(args map[string]any) (routed map[string]any, note, listing string, ok bool) {
	if h.Workspace == nil || len(h.Workspace.Linked()) == 0 || boolArg(args, "regex") ||
		stringArg(args, "repo", "") != "" || len(stringsArg(args, "path")) > 0 {
		return nil, "", "", false
	}
	var rest, scoped, rels []string
	scopeRepo, first := "", true
	for _, t := range stringsArg(args, "query") {
		id, rel, hit := h.resolvePathTerm(t)
		if !hit || (!first && id != scopeRepo) {
			rest = append(rest, t)
			continue
		}
		first, scopeRepo = false, id
		scoped = append(scoped, t)
		if rel != "" {
			rels = append(rels, rel)
		}
	}
	if len(scoped) == 0 {
		return nil, "", "", false
	}
	where := "this repository"
	if scopeRepo != "" {
		where = "--repo " + scopeRepo
	}
	note = fmt.Sprintf("treated %q as a path scope (%s); drop the trailing slash to search it as text", strings.Join(scoped, `", "`), where)
	if len(rest) == 0 {
		base, display := h.Root, ""
		if scopeRepo != "" {
			roots, err := h.linkedSearchRoots(scopeRepo)
			if err != nil || len(roots) == 0 {
				return nil, "", "", false
			}
			base, display = roots[0].Path, h.Workspace.RelPath(roots[0].Path)
		}
		subs := rels
		if len(subs) == 0 {
			subs = []string{""}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "// %s\n", note)
		for _, sub := range subs {
			b.WriteString(scopeFiles(base, sub, display))
		}
		return nil, note, b.String(), true
	}
	routed = make(map[string]any, len(args)+2)
	for k, v := range args {
		routed[k] = v
	}
	routed["query"] = rest
	if scopeRepo != "" {
		routed["repo"] = scopeRepo
	}
	if len(rels) > 0 {
		routed["path"] = rels
	}
	return routed, note, "", true
}

// resolvePathTerm reports whether term is "<dir>/" naming an existing
// directory, and where: a linked repository's id ("" for this repository)
// with the path inside it ("" for its root).
func (h *Handler) resolvePathTerm(term string) (repo, rel string, ok bool) {
	if !strings.HasSuffix(term, "/") || strings.ContainsAny(term, " \t*?[]{}()|^$:\\") {
		return "", "", false
	}
	clean := strings.Trim(strings.TrimPrefix(term, "./"), "/")
	if clean == "" || filepath.IsAbs(term) || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", "", false
	}
	isDir := func(p string) bool { info, err := os.Stat(p); return err == nil && info.IsDir() }
	if isDir(filepath.Join(h.Root, filepath.FromSlash(clean))) {
		return "", clean, true
	}
	segs := strings.SplitN(clean, "/", 2)
	for _, r := range h.Workspace.Linked() {
		if segs[0] != r.ID && segs[0] != filepath.Base(r.Path) {
			continue
		}
		sub := ""
		if len(segs) == 2 {
			sub = segs[1]
		}
		if isDir(filepath.Join(r.Path, filepath.FromSlash(sub))) {
			return r.ID, sub, true
		}
	}
	return "", "", false
}

// scopeFiles lists the files under base/sub (paths shown under display),
// skipping hidden and vendored folders, capped at pathScopeListCap.
func scopeFiles(base, sub, display string) string {
	start := filepath.Join(base, filepath.FromSlash(sub))
	var files []string
	_ = filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != start && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if rel, err := filepath.Rel(base, p); err == nil {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	var b strings.Builder
	for i, f := range files {
		if i == pathScopeListCap {
			fmt.Fprintf(&b, "// %d more file(s) not shown; add a search term to narrow\n", len(files)-i)
			break
		}
		if display != "" {
			f = display + "/" + f
		}
		b.WriteString(f + "\n")
	}
	if len(files) == 0 {
		b.WriteString("// no files\n")
	}
	return b.String()
}
