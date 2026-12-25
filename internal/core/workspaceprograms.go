package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkserver"
)

// changedPrograms are the COBOL programs among the changed symbols. A
// program is called by its name, from any repository.
func changedPrograms(syms []grove.SymbolRecord) []servedRoute {
	var out []servedRoute
	seen := map[string]bool{}
	for _, s := range syms {
		if s.Language != "cobol" || s.Kind != "program" || seen[strings.ToUpper(s.Name)] {
			continue
		}
		name := strings.ToUpper(s.Name)
		seen[name] = true
		out = append(out, servedRoute{Key: boundary.ProgramKey(name), Name: "program " + name, Handler: name, Program: true})
	}
	return out
}

// programCallers lists where other repositories call the changed programs.
func (h *Handler) programCallers(ctx context.Context, server string, routes []servedRoute) (lines []string, repos []LinkedRepo, scope string) {
	var scopes []string
	for _, r := range routes {
		if !r.Program {
			continue
		}
		l, rs, s := h.namedUses(ctx, server, r, false)
		lines, repos, scopes = append(lines, l...), append(repos, rs...), append(scopes, s)
	}
	return lines, repos, strings.Join(scopes, "; ")
}

// namedUses lists the uploaded places that call a program, start a
// transaction or send a message, by its name. own keeps this repository's.
func (h *Handler) namedUses(ctx context.Context, server string, r servedRoute, own bool) (lines []string, repos []LinkedRepo, scope string) {
	what := "callers of "
	if r.Message {
		what = "senders of "
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := linkserver.AskConsumers(rctx, server, linkserver.ConsumersRequest{Keys: []string{r.Key}})
	if err != nil {
		return nil, nil, fmt.Sprintf("%s%s: server NOT REACHED (%v), not searched", what, r.Name, err)
	}
	self := linkserver.LocalRepoName(h.Root)
	sites := 0
	for _, repo := range resp.Repos {
		calls := matchRouteCalls(repo.Sites, nil)[r.Key]
		if len(calls) == 0 || repo.Repo == self && !own {
			continue
		}
		l, lr := routeRepoLines(repo, r, calls)
		if repo.Repo == self {
			l[0] = strings.Replace(l[0], "from the server, not checked out", "this repository, as uploaded", 1)
		}
		lines, repos = append(lines, l...), append(repos, lr)
		sites += len(calls)
	}
	if len(lines) > 0 {
		lines = append([]string{fmt.Sprintf("// %s%s, matched by the %s, not resolved by a compiler:", what, r.Name, matchedBy(r.Key))}, lines...)
	}
	scope = fmt.Sprintf("%s%s: %d in %d of %d uploaded repositories", what, r.Name, sites, len(repos), resp.Searched)
	if resp.Unreadable > 0 {
		scope += fmt.Sprintf("; %d uploaded repositories NOT READABLE with this token, not searched", resp.Unreadable)
	}
	return lines, repos, scope
}

// usesOfNamed lists who uses the queue, message, table or program a lookup
// asks for. Who declares it is only half of what the question is for, and
// often no repository does.
func (h *Handler) usesOfNamed(ctx context.Context, server, key, name string) (lines []string, scope string) {
	r := servedRoute{Key: key, Name: name}
	if boundary.IsTableKey(key) {
		r.Table = true
		lines, _, scope = h.tableUses(ctx, server, []servedRoute{r})
		return lines, scope
	}
	r.Message, r.Program = boundary.IsMessageKey(key), boundary.IsProgramKey(key)
	lines, _, scope = h.namedUses(ctx, server, r, true)
	return lines, scope
}
