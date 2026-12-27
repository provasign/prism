package core

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkbundle"
	"github.com/provasign/prism/v2/internal/linkserver"
)

func csharpTargets(targets []linkTarget) bool {
	for _, t := range targets {
		if t.Namespace != "" && len(t.Uses) > 0 {
			return true
		}
	}
	return false
}

// csharpUses asks the server where other repositories use C# symbols of
// this one. A use is recorded by name, and counts when its file sees the
// namespace the symbol is declared in (boundary.CSharpRefs). It is matched,
// not resolved: it has its own heading and is in no completeness claim.
func (h *Handler) csharpUses(ctx context.Context, server string, targets []linkTarget) (lines []string, repos []LinkedRepo, scope string) {
	uses := map[string]map[string]bool{} // a use's key -> the namespaces it may be of
	req := linkserver.ConsumersRequest{}
	seen := map[string]bool{}
	ask := func(k string) {
		if !seen[k] {
			seen[k] = true
			req.Keys = append(req.Keys, k)
		}
	}
	for _, t := range targets {
		if t.Namespace == "" {
			continue
		}
		for _, u := range t.Uses {
			k := boundary.CSharpUseKey(u)
			if uses[k] == nil {
				uses[k] = map[string]bool{}
			}
			uses[k][t.Namespace] = true
			ask(k)
			ask(boundary.CSharpNamespaceKey(t.Namespace))
		}
	}
	for _, pkg := range grove.ManifestPackages(h.Root) {
		req.Packages = append(req.Packages, pkg.Ecosystem+":"+pkg.Name)
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := linkserver.AskConsumers(rctx, server, req)
	if err != nil {
		return nil, nil, fmt.Sprintf("link server NOT REACHED (%v): C# uses in other repositories not searched", err)
	}
	self := linkbundle.LocalRepoName(h.Root)
	total := 0
	for _, repo := range resp.Repos {
		if repo.Repo == self {
			continue
		}
		sees := map[string]map[string]bool{} // file -> namespaces
		for _, st := range repo.Sites {
			if ns, ok := strings.CutPrefix(st.Key, "csns:"); ok {
				if sees[st.File] == nil {
					sees[st.File] = map[string]bool{}
				}
				sees[st.File][ns] = true
			}
		}
		at := map[string]linkserver.Site{} // file and line, once
		var order []string
		for _, st := range repo.Sites {
			for ns := range uses[st.Key] {
				if id := fmt.Sprintf("%s\x00%09d", st.File, st.Line); sees[st.File][ns] {
					if _, dup := at[id]; !dup {
						at[id] = st
						order = append(order, id)
					}
				}
			}
		}
		if len(order) == 0 {
			continue
		}
		sort.Strings(order)
		name, sha := linkserver.CleanName(repo.Repo, 256), linkserver.CleanName(repo.SHA, 128)
		head := fmt.Sprintf("// repo %s@%s", name, shortCommit(sha))
		if repo.Ref != "" {
			head += " (" + linkserver.CleanName(repo.Ref, 256) + ")"
		}
		head += "  from the server, not checked out"
		lr := LinkedRepo{ID: name, Source: "server", Commit: sha, Ref: linkserver.CleanName(repo.Ref, 256), State: "name-matched", Sites: []LinkedSite{}}
		if pin := linkserver.CleanName(repo.Requires, 512); pin != "" {
			head += "  requires " + pin
			lr.Pin = pin
		}
		if up := uploadedOn(repo.Created); up != "" {
			head += "  " + up
			lr.Note = up
		}
		if len(lines) == 0 {
			lines = append(lines, "// C# uses in files that see the declaring namespace, matched by name, not resolved by a compiler:")
		}
		lines = append(lines, head)
		for _, id := range order {
			st := at[id]
			file, text, from := linkserver.CleanName(st.File, 1024), linkserver.CleanLine(st.Text, ""), linkserver.CleanName(st.From, 512)
			l := fmt.Sprintf("  %s:%s:%d: %s", name, file, st.Line, text)
			if from != "" {
				l += "  [in " + from + "]"
			}
			if strings.HasPrefix(st.Key, "csuse:~") {
				l += "  [extension method, by its name]"
			}
			if st.Test {
				l += "  [test]"
			}
			lines = append(lines, l)
			lr.Sites = append(lr.Sites, LinkedSite{File: file, Line: st.Line, Text: text, From: from, Evidence: "name-and-namespace", Test: st.Test})
			total++
		}
		repos = append(repos, lr)
	}
	scope = fmt.Sprintf("server %s: %d C# use(s) in %d of %d uploaded repositories, matched by namespace and name; uses through a value whose type is not written near are not recorded", server, total, len(repos), resp.Searched)
	if resp.Boundaries != nil && resp.Boundaries.Without > 0 {
		scope += fmt.Sprintf("; %d of them uploaded without C# uses (an older prism), not searched", resp.Boundaries.Without)
	}
	if resp.Unreadable > 0 {
		scope += fmt.Sprintf("; %d uploaded repositories NOT READABLE with this token, not searched", resp.Unreadable)
	}
	return lines, repos, scope
}
