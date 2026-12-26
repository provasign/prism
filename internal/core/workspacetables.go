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

// mappedTables are the tables the changed classes are mapped to. A field
// of an entity is a column: every other user of the table is affected.
func (h *Handler) mappedTables(ctx context.Context, syms []grove.SymbolRecord) []servedRoute {
	if h.Grove == nil {
		return nil
	}
	changed := map[string]map[string]bool{} // file -> classes
	for _, s := range syms {
		name := ""
		switch s.Kind {
		case "class", "record", "struct":
			name = s.Name
		case "field", "property":
			name = s.ParentSymbol[strings.LastIndexAny(s.ParentSymbol, ".$")+1:]
		}
		if name != "" && boundary.ReadsMessages(s.FilePath) {
			if changed[s.FilePath] == nil {
				changed[s.FilePath] = map[string]bool{}
			}
			changed[s.FilePath][name] = true
		}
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
		var bs []boundary.Symbol
		for _, s := range recs {
			bs = append(bs, boundary.Symbol{Kind: s.Kind, Name: s.Name, Qualified: s.QualifiedName, Parent: s.ParentSymbol, File: s.FilePath, Line: s.Span.Start, End: s.Span.End})
		}
		for _, e := range boundary.Tables([]string{file}, nil, bs, read).Endpoints {
			class := e.From[strings.LastIndexAny(e.From, ".$")+1:]
			if !strings.HasSuffix(e.Framework, " mapped") || !changed[file][class] || seen[e.Key] {
				continue
			}
			seen[e.Key] = true
			out = append(out, servedRoute{Key: e.Key, Name: e.Path, Handler: e.From, Table: true, Database: e.Target})
		}
	}
	return out
}

// tableUses lists where other repositories create, read and write the
// tables a changed class is mapped to: one line for each file.
func (h *Handler) tableUses(ctx context.Context, server string, routes []servedRoute) (lines []string, repos []LinkedRepo, scope string) {
	var names []string
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	self := linkserver.LocalRepoName(h.Root)
	for _, r := range routes {
		if !r.Table {
			continue
		}
		resp, err := linkserver.AskConsumers(rctx, server, linkserver.ConsumersRequest{Keys: []string{r.Key}})
		if err != nil {
			names = append(names, fmt.Sprintf("other uses of %s: server NOT REACHED (%v), not searched", r.Name, err))
			continue
		}
		made, err := linkserver.AskDefine(rctx, server, r.Key)
		if err != nil {
			names = append(names, fmt.Sprintf("who else creates %s: server NOT REACHED (%v), not searched", r.Name, err))
		}
		by := map[string]map[string]*tableFile{} // repo -> file
		head := map[string]string{}
		order := []string{}
		add := func(repo, sha, ref, file string, line int, how, from, db string) {
			if repo == self || !boundary.SameDatabase(r.Database, db) {
				return
			}
			repo = linkserver.CleanName(repo, 256)
			if by[repo] == nil {
				by[repo] = map[string]*tableFile{}
				order = append(order, repo)
				if len(sha) > 8 {
					sha = sha[:8]
				}
				head[repo] = fmt.Sprintf("// repo %s@%s", repo, linkserver.CleanName(sha, 64))
				if ref != "" {
					head[repo] += " (" + linkserver.CleanName(ref, 256) + ")"
				}
				head[repo] += "  from the server, not checked out"
			}
			file = linkserver.CleanName(file, 1024)
			t := by[repo][file]
			if t == nil {
				t = &tableFile{db: linkserver.CleanName(db, 256), how: map[string]bool{}, in: map[string]bool{}}
				by[repo][file] = t
			}
			t.lines = append(t.lines, line)
			t.how[linkserver.CleanName(how, 64)] = true
			if from = linkserver.CleanName(from, 512); from != "" {
				t.in[from] = true
			}
		}
		for _, repo := range made.Repos {
			for _, d := range repo.Defs {
				add(repo.Repo, repo.SHA, repo.Ref, d.File, d.Line, d.Via+" create", "", d.Service)
			}
		}
		for _, repo := range resp.Repos {
			for _, st := range repo.Sites {
				add(repo.Repo, repo.SHA, repo.Ref, st.File, st.Line, st.Via, st.From, st.Target)
			}
		}
		if len(order) == 0 {
			names = append(names, fmt.Sprintf("other uses of %s: none in %d uploaded repositories", r.Name, resp.Searched))
			continue
		}
		sort.Strings(order)
		known := "which database is not written in this repository"
		if r.Database != "" {
			known = r.Database
		}
		title := fmt.Sprintf("// other uses of %s (mapped by %s; %s), matched by the table name:", r.Name, r.Handler, known)
		if r.Handler == "" {
			title = fmt.Sprintf("// uses of %s in other repositories, matched by the table name:", r.Name)
		}
		lines = append(lines, title)
		files := 0
		for _, repo := range order {
			lines = append(lines, head[repo])
			lr := LinkedRepo{ID: repo, Source: "server", State: "route-matched", Sites: []LinkedSite{}}
			paths := make([]string, 0, len(by[repo]))
			for f := range by[repo] {
				paths = append(paths, f)
			}
			sort.Strings(paths)
			for _, f := range paths {
				t := by[repo][f]
				files++
				l, first := t.text(repo, f)
				lines = append(lines, l)
				lr.Sites = append(lr.Sites, LinkedSite{File: f, Line: first, Text: strings.TrimSpace(l), Evidence: "table-name", Detail: r.Name})
			}
			repos = append(repos, lr)
		}
		names = append(names, fmt.Sprintf("other uses of %s: %d file(s) in %d of %d uploaded repositories, matched by name", r.Name, files, len(order), resp.Searched))
	}
	return lines, repos, strings.Join(names, "; ")
}

// tableFile is what one file does with a table.
type tableFile struct {
	db    string
	lines []int
	how   map[string]bool
	in    map[string]bool
}

func (t *tableFile) text(repo, file string) (string, int) {
	sort.Ints(t.lines)
	var at []string
	for i, n := range t.lines {
		if i == 0 || n != t.lines[i-1] {
			at = append(at, fmt.Sprint(n))
		}
	}
	s := fmt.Sprintf("  %s:%s:%s  [%s", repo, file, strings.Join(at, ","), strings.Join(sortedKeys(t.how), ", "))
	if t.db != "" {
		s += "; " + t.db
	}
	s += "]"
	if in := sortedKeys(t.in); len(in) > 0 && len(in) <= 6 {
		s += "  in " + strings.Join(in, ", ")
	}
	return s, t.lines[0]
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
