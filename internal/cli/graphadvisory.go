package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/graphui"
	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/workspace"
)

// The explorer's Vulnerability view: `prism deps <library> --sites` kept to
// the function an advisory names, for this repository, for each linked
// checkout and, by exact symbol key, for the link server.

// advisoryServerTimeout bounds the link server's answer.
const advisoryServerTimeout = 20 * time.Second

// advisoryKeyCap bounds the symbol keys one link server question carries.
const advisoryKeyCap = 50

func advisoryOf(root string, linked func() []workspace.Root) graphui.AdvisoryFunc {
	return func(ctx context.Context, lib, fn string) (*graphui.AdvisoryData, error) {
		d, err := advisoryIn(ctx, root, lib, fn)
		if err != nil {
			return nil, err
		}
		keys := map[string]bool{}
		for _, s := range d.Symbols {
			if s.Matched {
				keys[s.Key] = true
			}
		}
		seen := map[string]bool{}
		for _, r := range linked() {
			// A cache clone is a library's own source, not a consumer.
			if r.Cache || sameDir(r.Path, root) {
				continue
			}
			seen[r.ID] = true
			row := graphui.AdvisoryRepo{ID: r.ID, Where: "linked"}
			if why := r.Unusable(); why != "" {
				row.Error = why
			} else if od, err := advisoryIn(ctx, r.Path, lib, fn); err != nil {
				row.Error = err.Error()
			} else {
				row = advisoryRow(r.ID, od)
				for _, s := range od.Symbols {
					if s.Matched {
						keys[s.Key] = true
					}
				}
			}
			d.Repos = append(d.Repos, row)
		}
		if server := workspaceServerOf(root); server != "" {
			advisoryFromServer(ctx, server, fn, keys, seen, d)
		}
		return d, nil
	}
}

func sameDir(a, b string) bool {
	if a == b {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// advisoryIn answers for the repository at root, from its index.
func advisoryIn(ctx context.Context, root, lib, fn string) (*graphui.AdvisoryData, error) {
	rep, err := core.Deps(ctx, root, core.DepsOptions{Package: lib, Sites: true})
	if err != nil {
		return nil, err
	}
	return advisoryData(rep, lib, fn), nil
}

// advisoryData keeps a `prism deps <library> --sites` answer to the symbols
// fn names.
func advisoryData(rep core.DepsReport, lib, fn string) *graphui.AdvisoryData {
	d := &graphui.AdvisoryData{Library: lib, Function: fn}
	seen := map[graphui.AdvisoryDep]bool{}
	for _, dep := range rep.Dependencies {
		x := graphui.AdvisoryDep{Ecosystem: dep.Ecosystem, Name: dep.Name, Version: dep.Version, Evidence: dep.Evidence,
			Scope: dep.Scope, Direct: dep.Direct, Dev: dep.Dev}
		if !seen[x] {
			seen[x] = true
			d.Deps = append(d.Deps, x)
		}
	}
	matched := map[string]bool{}
	for _, s := range rep.Symbols {
		m := graphui.MatchLibrarySymbol(s.Key, fn)
		matched[s.Key] = m
		d.Symbols = append(d.Symbols, graphui.AdvisorySymbol{Key: s.Key, Sites: s.Sites, TestSites: s.TestSites, Matched: m})
	}
	for _, s := range rep.Sites {
		if matched[s.Key] {
			d.Sites = append(d.Sites, graphui.LibrarySite{File: s.File, Line: s.Line, From: s.From, Key: s.Key, Test: s.Test})
		}
	}
	d.Note = advisoryCoverageNote(rep, d.Deps)
	return d
}

// advisoryLanguages: the languages whose code can reference a package of
// an ecosystem.
var advisoryLanguages = map[string][]string{
	"go": {"go"}, "npm": {"javascript", "typescript"}, "maven": {"java", "kotlin"}, "gradle": {"java", "kotlin"},
	"pypi": {"python"}, "cargo": {"rust"}, "composer": {"php"}, "nuget": {"csharp"}, "swift": {"swift"},
}

// advisoryCoverageNote names the languages whose reference sites are not
// recorded in full: a call in one of them is not seen. With the library
// in the build, only the languages that can reference it count.
func advisoryCoverageNote(rep core.DepsReport, deps []graphui.AdvisoryDep) string {
	only := map[string]bool{}
	for _, d := range deps {
		langs, ok := advisoryLanguages[d.Ecosystem]
		if !ok {
			only = nil
			break
		}
		for _, l := range langs {
			only[l] = true
		}
	}
	var gaps []string
	for _, c := range rep.Coverage {
		if c.State == "complete" || c.Files == 0 {
			continue
		}
		if len(only) > 0 && !only[c.Language] {
			continue
		}
		g := c.Language + ": " + c.State
		if c.Detail != "" {
			g += " (" + c.Detail + ")"
		}
		gaps = append(gaps, g)
	}
	return strings.Join(gaps, "; ")
}

// advisoryRow is another repository's answer in one row.
func advisoryRow(id string, d *graphui.AdvisoryData) graphui.AdvisoryRepo {
	row := graphui.AdvisoryRepo{ID: id, Where: "linked", CanOpen: true, Note: d.Note,
		InBuild: len(d.Deps) > 0 || len(d.Symbols) > 0}
	for _, dep := range d.Deps {
		v := strings.TrimSpace(dep.Name + " " + dep.Version)
		if !containsText(row.Versions, v) {
			row.Versions = append(row.Versions, v)
		}
	}
	for _, s := range d.Sites {
		if s.Test {
			row.TestSites++
		} else {
			row.Sites++
		}
	}
	return row
}

func containsText(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// advisoryFromServer adds the repositories uploaded to the link server
// that reference the symbols. The server answers exact symbol keys: the
// ones this repository and its linked checkouts reference, and fn itself
// when it is written as a key.
func advisoryFromServer(ctx context.Context, server, fn string, keys, seen map[string]bool, d *graphui.AdvisoryData) {
	if strings.Contains(fn, "#") {
		keys[fn] = true
	}
	if len(keys) == 0 {
		d.ReposNote = "The link server " + server + " was not asked: it answers exact symbol keys, and no repository here references one for this function. Enter the key (for example go:example.com/lib#Client.Do) to ask it."
		return
	}
	list := make([]string, 0, len(keys))
	for k := range keys {
		list = append(list, k)
	}
	sort.Strings(list)
	asked := len(list)
	if asked > advisoryKeyCap {
		list = list[:advisoryKeyCap]
	}
	cctx, cancel := context.WithTimeout(ctx, advisoryServerTimeout)
	defer cancel()
	resp, err := linkserver.AskConsumers(cctx, server, linkserver.ConsumersRequest{Keys: list})
	if err != nil {
		d.ReposNote = "The link server " + server + " did not answer: " + err.Error()
		return
	}
	n := 0
	for _, r := range resp.Repos {
		if seen[r.Repo] {
			continue
		}
		n++
		d.Repos = append(d.Repos, advisoryServerRow(r))
	}
	d.ReposNote = fmt.Sprintf("Link server %s: %d of %d uploaded repositories reference %s.", server, len(resp.Repos), resp.Searched, pluralKeys(len(list)))
	if n < len(resp.Repos) {
		d.ReposNote += fmt.Sprintf(" %d of them linked here, listed above.", len(resp.Repos)-n)
	}
	if asked > len(list) {
		d.ReposNote += fmt.Sprintf(" %d more symbols were not asked about: name a function.", asked-len(list))
	}
	if resp.Unreadable > 0 {
		d.ReposNote += fmt.Sprintf(" %d repositories were not searched: this credential may not read them.", resp.Unreadable)
	}
}

func pluralKeys(n int) string {
	if n == 1 {
		return "the symbol"
	}
	return fmt.Sprintf("one of the %d symbols", n)
}

// advisoryServerRow is one uploaded repository's sites in a row.
func advisoryServerRow(r linkserver.RepoSites) graphui.AdvisoryRepo {
	row := graphui.AdvisoryRepo{ID: r.Repo, Where: "server", InBuild: true}
	used := map[int]bool{}
	for _, s := range r.Sites {
		if s.Own {
			continue
		}
		if s.Test {
			row.TestSites++
		} else {
			row.Sites++
		}
		used[s.Dep] = true
	}
	for i, dep := range r.Dependencies {
		if !used[i+1] {
			continue
		}
		if v := strings.TrimSpace(dep.Name + " " + dep.Version); !containsText(row.Versions, v) {
			row.Versions = append(row.Versions, v)
		}
	}
	if len(row.Versions) == 0 && r.Requires != "" {
		row.Versions = []string{"requires " + r.Requires}
	}
	if r.Index != nil && r.Index.Stale {
		row.Note = "its index is not of the uploaded commit"
	}
	return row
}
