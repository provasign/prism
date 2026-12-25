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

// messageTypes are the changed C# classes that may be messages of a bus
// that routes by type. Each service declares its own copy of the class, so
// no reference connects them: whether one is a message is for the server
// to say.
func messageTypes(syms []grove.SymbolRecord) []servedRoute {
	var out []servedRoute
	seen := map[string]bool{}
	for _, s := range syms {
		name := ""
		switch s.Kind {
		case "class", "record", "struct":
			name = s.Name
		case "property", "field":
			name = s.ParentSymbol[strings.LastIndexByte(s.ParentSymbol, '.')+1:]
		}
		if name == "" || seen[name] || !boundary.ReadsDotNet(s.FilePath) {
			continue
		}
		seen[name] = true
		out = append(out, servedRoute{Key: boundary.EventKey(name), Name: "message " + name, Message: true})
	}
	return out
}

// messageEnds lists the other ends of the messages among routes: the
// senders of what a changed method takes, the receivers of what it sends,
// and both of a changed message type. They are matched by name, as routes
// are, and never counted as resolved.
func (h *Handler) messageEnds(ctx context.Context, server string, routes []servedRoute) (lines []string, repos []LinkedRepo, scope string) {
	var names []string
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	self := linkserver.LocalRepoName(h.Root)
	for _, r := range routes {
		if !r.Message {
			continue
		}
		isType := r.Handler == ""
		by := "matched by the " + strings.Replace(matchedBy(r.Key), "message type", "message's type", 1) + ", not resolved by a compiler"
		found := 0
		if r.Sends || isType {
			ans, err := linkserver.AskDefine(rctx, server, r.Key)
			if err != nil {
				if !isType {
					names = append(names, fmt.Sprintf("receivers of %s: server NOT REACHED (%v), not searched", r.Name, err))
				}
				continue
			}
			var body []string
			for _, repo := range ans.Repos {
				if repo.Repo == self || len(repo.Defs) == 0 {
					continue
				}
				l, lr := receiverLines(repo, r)
				body, repos = append(body, l...), append(repos, lr)
				found += len(repo.Defs)
			}
			if len(body) > 0 {
				head := fmt.Sprintf("// receivers of %s", r.Name)
				if !isType {
					head += " (sent by " + r.Handler + ")"
				}
				lines = append(append(lines, head+", "+by+":"), body...)
			}
			if !isType || found > 0 {
				names = append(names, fmt.Sprintf("receivers of %s: %d", r.Name, found))
			}
		}
		if !r.Sends || isType {
			resp, err := linkserver.AskConsumers(rctx, server, linkserver.ConsumersRequest{Keys: []string{r.Key}})
			if err != nil {
				if !isType {
					names = append(names, fmt.Sprintf("senders of %s: server NOT REACHED (%v), not searched", r.Name, err))
				}
				continue
			}
			var body []string
			sent := 0
			for _, repo := range resp.Repos {
				calls := matchRouteCalls(repo.Sites, nil)[r.Key]
				if repo.Repo == self || len(calls) == 0 {
					continue
				}
				l, lr := routeRepoLines(repo, r, calls)
				body, repos = append(body, l...), append(repos, lr)
				sent += len(calls)
			}
			if len(body) > 0 {
				head := fmt.Sprintf("// senders of %s", r.Name)
				if !isType {
					head += " (taken by " + r.Handler + ")"
				}
				lines = append(append(lines, head+", "+by+":"), body...)
			}
			if !isType || sent > 0 {
				names = append(names, fmt.Sprintf("senders of %s: %d in %d uploaded repositories", r.Name, sent, resp.Searched))
			}
		}
	}
	return lines, repos, strings.Join(names, "; ")
}

// receiverLines prints where one uploaded repository takes a message.
func receiverLines(repo linkserver.RepoDefs, r servedRoute) (lines []string, lr LinkedRepo) {
	name, sha := linkserver.CleanName(repo.Repo, 256), linkserver.CleanName(repo.SHA, 128)
	short := sha
	if len(short) > 8 {
		short = short[:8]
	}
	header := fmt.Sprintf("// repo %s@%s", name, short)
	if repo.Ref != "" {
		header += " (" + linkserver.CleanName(repo.Ref, 256) + ")"
	}
	lines = append(lines, header+"  from the server, not checked out")
	lr = LinkedRepo{ID: name, Source: "server", Commit: sha, Ref: linkserver.CleanName(repo.Ref, 256), State: "route-matched", Sites: []LinkedSite{}}
	for _, d := range repo.Defs {
		file, text := linkserver.CleanName(d.File, 1024), linkserver.CleanLine(d.Signature, "")
		in := linkserver.KeyLeafPath(linkserver.CleanName(d.Symbol, 1024))
		from := ""
		if in != "" {
			from = "  [in " + in + "]"
		}
		lines = append(lines, fmt.Sprintf("  %s:%s:%d: %s%s  [takes the message, %s]", name, file, d.Line, text, from, linkserver.CleanName(d.Via, 64)))
		lr.Sites = append(lr.Sites, LinkedSite{File: file, Line: d.Line, Text: text, From: in, Evidence: "route-match", Detail: "takes " + r.Name})
	}
	return lines, lr
}
