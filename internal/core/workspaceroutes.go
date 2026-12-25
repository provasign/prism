package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkserver"
)

// Two services often share no code: one serves an HTTP route, the other
// calls it. No compiler connects the two, so change impact on a handler
// used to end at the repository's edge. The link server records routes and
// calls under one key (internal/boundary); this file asks it who calls the
// routes a changed method serves.
//
// These callers are matched by method and path, not resolved: they are
// listed under their own heading, never counted as resolved sites, and
// never part of a completeness claim.

// servedRoute is an HTTP route a changed method serves.
type servedRoute struct {
	Key     string // http:GET /api/accounts/{}
	Name    string // GET /api/accounts/{accountId}
	Handler string // AccountController.get
}

// routesServed returns the HTTP routes the Java methods among syms serve,
// read from each method's file as it is on disk.
func (h *Handler) routesServed(ctx context.Context, syms []grove.SymbolRecord) []servedRoute {
	changed := map[string]map[string]bool{} // file -> qualified names
	for _, s := range syms {
		if s.Language == "java" && s.Kind == "method" {
			if changed[s.FilePath] == nil {
				changed[s.FilePath] = map[string]bool{}
			}
			changed[s.FilePath][s.QualifiedName] = true
		}
	}
	if len(changed) == 0 || h.Grove == nil {
		return nil
	}
	files := make([]string, 0, len(changed))
	for f := range changed {
		files = append(files, f)
	}
	sort.Strings(files)
	read := func(file string) []string {
		data, err := os.ReadFile(filepath.Join(h.Root, filepath.FromSlash(file)))
		if err != nil {
			return nil
		}
		return strings.Split(string(data), "\n")
	}
	var out []servedRoute
	seen := map[string]bool{}
	for _, file := range files {
		recs, err := h.Grove.FileSymbols(ctx, file)
		if err != nil {
			continue
		}
		bsyms := make([]boundary.Symbol, 0, len(recs))
		for _, s := range recs {
			bsyms = append(bsyms, boundary.Symbol{Kind: s.Kind, Name: s.Name, Qualified: s.QualifiedName, Parent: s.ParentSymbol,
				File: s.FilePath, Line: s.Span.Start, End: s.Span.End, Annotations: s.Annotations})
		}
		for _, e := range boundary.Java(bsyms, nil, read).Endpoints {
			if e.Role != boundary.Serves || !changed[file][e.From] || seen[e.Key+"\x00"+e.From] {
				continue
			}
			seen[e.Key+"\x00"+e.From] = true
			out = append(out, servedRoute{Key: e.Key, Name: e.Method + " " + e.Path, Handler: e.From})
		}
	}
	return out
}

// addRouteCallers extends a cross-repository answer with the callers of
// the routes the changed methods serve, as the link server records them.
// Without a link server, or when no changed method serves a route, the
// answer is left as it was.
func (h *Handler) addRouteCallers(ctx context.Context, ans *linkedAnswer, syms []grove.SymbolRecord) (asked bool) {
	if h.Cfg == nil || h.Cfg.WorkspaceServer == "" {
		return false
	}
	routes := h.routesServed(ctx, syms)
	if len(routes) == 0 {
		return false
	}
	lines, repos, scope := h.routeCallers(ctx, h.Cfg.WorkspaceServer, routes)
	ans.lines = append(ans.lines, lines...)
	for _, r := range repos {
		merged := false
		for i := range ans.repos {
			if ans.repos[i].Source == "server" && ans.repos[i].ID == r.ID && ans.repos[i].Commit == r.Commit {
				ans.repos[i].Sites = append(ans.repos[i].Sites, r.Sites...)
				merged = true
			}
		}
		if !merged {
			ans.repos = append(ans.repos, r)
		}
	}
	if ans.scope != "" {
		ans.scope += "; "
	}
	ans.scope += scope
	return true
}

func routeNames(routes []servedRoute) string {
	var names []string
	seen := map[string]bool{}
	for _, r := range routes {
		if !seen[r.Name] {
			seen[r.Name] = true
			names = append(names, r.Name)
		}
	}
	return strings.Join(names, ", ")
}

// routeCallers asks the server who calls routes.
func (h *Handler) routeCallers(ctx context.Context, server string, routes []servedRoute) (lines []string, repos []LinkedRepo, scope string) {
	names := routeNames(routes)
	req := linkserver.ConsumersRequest{}
	seen := map[string]bool{}
	for _, r := range routes {
		if !seen[r.Key] {
			seen[r.Key] = true
			req.Keys = append(req.Keys, r.Key)
		}
	}
	// Only this repository is left out: a linked checkout's index holds no
	// HTTP calls, so its upload is the record of them.
	for _, pkg := range grove.ManifestPackages(h.Root) {
		req.ExcludePackages = append(req.ExcludePackages, pkg.Ecosystem+":"+pkg.Name)
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := linkserver.AskConsumers(rctx, server, req)
	if err != nil {
		return nil, nil, fmt.Sprintf("HTTP callers of %s: server NOT REACHED (%v), not searched", names, err)
	}
	if resp.Boundaries == nil {
		return nil, nil, fmt.Sprintf("HTTP callers of %s: not searched, this link server does not record HTTP routes (upgrade it)", names)
	}
	self := linkserver.LocalRepoName(h.Root)
	byKey := map[string][]linkserver.RepoSites{}
	calls, with := 0, 0
	for _, repo := range resp.Repos {
		if repo.Repo == self {
			continue
		}
		with++
		perKey := map[string][]linkserver.Site{}
		for _, st := range repo.Sites {
			perKey[st.Key] = append(perKey[st.Key], st)
		}
		for key, sites := range perKey {
			part := repo
			part.Sites = sites
			byKey[key] = append(byKey[key], part)
		}
	}
	for _, r := range routes {
		if !seen[r.Key] {
			continue // a second handler of the same route: listed once
		}
		seen[r.Key] = false
		answers := byKey[r.Key]
		if len(answers) == 0 {
			continue
		}
		lines = append(lines, fmt.Sprintf("// HTTP callers of %s (served by %s), matched by method and path, not resolved by a compiler:", r.Name, r.Handler))
		if also := h.alsoServedBy(rctx, server, r.Key, self); also != "" {
			lines = append(lines, "// the same method and path is also served by "+also+": a call below may be to that service")
		}
		for _, repo := range answers {
			l, lr, n := routeRepoLines(repo, r)
			lines = append(lines, l...)
			repos = append(repos, lr)
			calls += n
		}
	}
	scope = fmt.Sprintf("HTTP callers of %s: %d call(s) in %d of %d uploaded repositories, matched by method and path; "+
		"only Java clients with a path written in the code are recorded", names, calls, with, resp.Searched)
	if resp.Boundaries.Without > 0 {
		scope += fmt.Sprintf("; %d of them uploaded without HTTP calls (an older prism), not searched", resp.Boundaries.Without)
	}
	if resp.Unreadable > 0 {
		scope += fmt.Sprintf("; %d uploaded repositories NOT READABLE with this token, not searched", resp.Unreadable)
	}
	return lines, repos, scope
}

// routeRepoLines prints one uploaded repository's calls to a route.
func routeRepoLines(repo linkserver.RepoSites, r servedRoute) (lines []string, lr LinkedRepo, calls int) {
	repo.Repo, repo.SHA, repo.Ref = linkserver.CleanName(repo.Repo, 256), linkserver.CleanName(repo.SHA, 128), linkserver.CleanName(repo.Ref, 256)
	repo.Created = linkserver.CleanName(repo.Created, 64)
	sha := repo.SHA
	if len(sha) > 8 {
		sha = sha[:8]
	}
	header := fmt.Sprintf("// repo %s@%s", repo.Repo, sha)
	if repo.Ref != "" {
		header += " (" + repo.Ref + ")"
	}
	header += "  from the server, not checked out"
	lr = LinkedRepo{ID: repo.Repo, Source: "server", Commit: repo.SHA, Ref: repo.Ref, State: "route-matched", Sites: []LinkedSite{}}
	if day, _, ok := strings.Cut(repo.Created, "T"); ok {
		header += "  uploaded " + day
		lr.Note = "uploaded " + day
	}
	lines = append(lines, header)
	for _, st := range repo.Sites {
		st.Text = linkserver.CleanLine(st.Text, "")
		st.File, st.From = linkserver.CleanName(st.File, 1024), linkserver.CleanName(st.From, 512)
		st.Target, st.Via = linkserver.CleanName(st.Target, 256), linkserver.CleanName(st.Via, 64)
		lr.Sites = append(lr.Sites, LinkedSite{File: st.File, Line: st.Line, Text: st.Text, From: st.From, Evidence: "route-match", Detail: r.Name, Test: st.Test})
		tag := "  [HTTP call"
		if st.Via != "" {
			tag += ", " + st.Via
		}
		if st.Target != "" {
			tag += ", to " + st.Target
		}
		tag += "]"
		if st.Test {
			tag += "  [test]"
		}
		from := ""
		if st.From != "" {
			from = "  [in " + st.From + "]"
		}
		lines = append(lines, fmt.Sprintf("  %s:%s:%d: %s%s%s", repo.Repo, st.File, st.Line, st.Text, from, tag))
		calls++
	}
	return lines, lr, calls
}

// alsoServedBy names the other uploaded repositories that serve key. A
// path alone does not say which service a call goes to.
func (h *Handler) alsoServedBy(ctx context.Context, server, key, self string) string {
	ans, err := linkserver.AskDefine(ctx, server, key)
	if err != nil {
		return ""
	}
	var others []string
	for _, r := range ans.Repos {
		if r.Repo == self || len(r.Defs) == 0 {
			continue
		}
		name := linkserver.CleanName(r.Repo, 256)
		if sym := linkserver.CleanName(r.Defs[0].Symbol, 1024); sym != "" {
			name += " (" + linkserver.KeyLeafPath(sym) + ")"
		}
		others = append(others, name)
	}
	sort.Strings(others)
	return strings.Join(others, ", ")
}
