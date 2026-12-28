package core

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkbundle"
	"github.com/provasign/prism/v2/internal/linkserver"
)

// lookupLinked answers a name this repository does not define from the
// repositories linked to it. It reads their existing indexes only; a linked
// repository with no index is returned in unread so the miss can name it,
// because "not looked at" must not read as "not there".
//
// A hit keeps the usual lookup shape. Its file path is relative to this
// root ("../grove/pkg/x.go"), which the agent's own file tools accept.
func (h *Handler) lookupLinked(ctx context.Context, q lookupQuery, fields []string) (out map[string]any, unread []string) {
	return h.lookupLinkedIn(ctx, q, fields, "")
}

// lookupInRepo answers a lookup from one linked repository by id, or from
// every one for "all", without consulting this repository.
func (h *Handler) lookupInRepo(ctx context.Context, name, repo string, fields []string) (any, error) {
	if _, err := h.linkedSearchRoots(repo); err != nil {
		return nil, err
	}
	only := repo
	if repo == "all" {
		only = ""
	}
	out, unread := h.lookupLinkedIn(ctx, parseLookupName(name), fields, only)
	if out != nil {
		// Asked for by repository: whether this repository also defines
		// the name was not looked at, so the note must not claim it.
		if note, _ := out["note"].(string); note != "" {
			out["note"] = strings.Replace(note, "not defined in this repository; shown from", "shown from", 1)
		}
		return out, nil
	}
	note := fmt.Sprintf("no symbol named %q in linked repository %s", name, repo)
	if len(unread) > 0 {
		note += "; NOT SEARCHED: " + strings.Join(unread, ", ")
	}
	return map[string]any{"symbol": nil, "name": name, "matched": false, "note": note}, nil
}

// lookupLinkedIn is lookupLinked restricted to the linked repository with
// id only ("" for all of them).
func (h *Handler) lookupLinkedIn(ctx context.Context, q lookupQuery, fields []string, only string) (out map[string]any, unread []string) {
	if h.Workspace == nil || len(q.segs) == 0 {
		return nil, nil
	}
	// A repository this one requires is the likelier home of a name it uses.
	required := map[string]bool{}
	for _, req := range grove.ManifestRequires(h.Root) {
		required[req.Ecosystem+":"+req.Name] = true
	}
	leaf := q.name()
	names := []string{leaf, strings.Join(q.segs, ".")}
	if n := len(q.segs); n > 2 {
		names = append(names, strings.Join(q.segs[n-2:], "."))
	}
	type hit struct {
		sym   grove.SymbolRecord
		repo  string
		score int
	}
	var hits []hit
	staleBy := map[string]string{}
	for _, r := range h.Workspace.Roots {
		if why := r.Unusable(); why != "" && (only == "" || r.ID == only) {
			unread = append(unread, r.ID+" ("+h.Workspace.DisplayPath(r)+", "+shortReason(why)+")")
		}
	}
	for _, r := range h.Workspace.Linked() {
		if only != "" && r.ID != only {
			continue
		}
		bonus := 0
		for _, pkg := range grove.ManifestPackages(r.Path) {
			if required[pkg.Ecosystem+":"+pkg.Name] {
				bonus = 1
			}
		}
		stale, indexed := h.freshenLinked(ctx, r)
		if !indexed {
			unread = append(unread, r.ID+" ("+h.Workspace.RelPath(r.Path)+")")
			continue
		}
		staleBy[r.ID] = stale
		syms, err := grove.ReadSymbolsNamed(ctx, r.Path, names)
		if err != nil {
			unread = append(unread, r.ID+" ("+h.Workspace.RelPath(r.Path)+")")
			continue
		}
		for _, s := range syms {
			score := 0
			switch {
			case len(q.segs) == 1 && s.QualifiedName == leaf:
				score = 3 // a bare name that is a top-level symbol
			case len(q.segs) > 1 && contains(names[1:], s.QualifiedName):
				score = 3 // Type.member as asked
			case s.Name == leaf && len(q.segs) == 1:
				score = 2 // a bare name that is some type's member
			case s.Name == leaf:
				// The qualifier names a package or module, not an owner
				// type: it must match the symbol's directory or file, or
				// "store.Normalize" would return any Normalize anywhere.
				qual := strings.ToLower(q.segs[len(q.segs)-2])
				dir := strings.ToLower(filepath.Base(filepath.Dir(filepath.FromSlash(s.FilePath))))
				stem := strings.ToLower(strings.TrimSuffix(filepath.Base(s.FilePath), filepath.Ext(s.FilePath)))
				if dir != qual && stem != qual && s.ParentSymbol != "" {
					continue
				}
				score = 1
				if dir == qual || stem == qual {
					score = 3
				}
			default:
				continue
			}
			score = score*4 + bonus*2
			if isTestFilePath(s.FilePath) {
				score--
			}
			s.FilePath = h.Workspace.RelPath(filepath.Join(r.Path, filepath.FromSlash(s.FilePath)))
			hits = append(hits, hit{sym: s, repo: r.ID, score: score})
		}
	}
	if len(hits) == 0 {
		return nil, unread
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	best := hits[0]
	// Several repositories or files fit equally well: say so and list them,
	// rather than let the order of workspace_repo lines pick a definition.
	tied := 0
	for _, o := range hits {
		if o.score == best.score && (o.repo != best.repo || o.sym.FilePath != best.sym.FilePath) {
			tied++
		}
	}
	if len(fields) > 0 {
		out = projectSymbol(h.Root, best.sym, fields)
	} else {
		out = map[string]any{"symbol": best.sym, "content": h.sourceText(best.sym)}
	}
	note := fmt.Sprintf("not defined in this repository; shown from linked repository %s", best.repo)
	if stale := staleBy[best.repo]; stale != "" {
		note += " — " + stale
	}
	if len(unread) > 0 {
		note += "; linked repositories not searched (no index, or not checked out): " + strings.Join(unread, ", ")
	}
	out["note"] = note
	var also []string
	for _, o := range hits[1:] {
		if len(also) == lookupAlsoNamedMax {
			also = append(also, "…")
			break
		}
		also = append(also, lookupCandidateLabel(o.sym))
	}
	if tied > 0 {
		cands := []string{lookupCandidateLabel(best.sym) + "  " + best.sym.Signature}
		for _, o := range hits[1:] {
			if o.score == best.score {
				cands = append(cands, lookupCandidateLabel(o.sym)+"  "+o.sym.Signature)
			}
		}
		out["ambiguous"] = true
		out["candidates"] = cands
	} else if len(also) > 0 {
		out["alsoNamed"] = also
	}
	return out, nil
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// serverDeclarations says where the link server knows a missed name to be
// declared, in repositories that are not checked out here. The server holds
// signatures and locations, not bodies, so this is a pointer, not an answer.
func (h *Handler) serverDeclarations(ctx context.Context, q lookupQuery) string {
	if h.Cfg == nil || h.Cfg.WorkspaceServer == "" || len(q.segs) == 0 {
		return ""
	}
	name := strings.Join(q.segs, ".")
	if n := len(q.segs); n > 2 {
		name = strings.Join(q.segs[n-2:], ".")
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ans, err := linkserver.AskDefineName(rctx, h.Cfg.WorkspaceServer, name)
	if err != nil {
		return fmt.Sprintf("Link server %s not reached (%v): repositories only it knows were not searched.", h.Cfg.WorkspaceServer, err)
	}
	hidden := leftOut(ans.Unreadable, ans.Damaged)
	var parts []string
	for _, r := range ans.Repos {
		sha := r.SHA
		if len(sha) > 8 {
			sha = sha[:8]
		}
		for _, d := range r.Defs {
			if len(parts) == 6 {
				parts = append(parts, "…")
				break
			}
			at := fmt.Sprintf("%s@%s %s:%d", linkserver.CleanName(r.Repo, 256), linkserver.CleanName(sha, 128), linkserver.CleanName(d.File, 1024), d.Line)
			if d.Signature != "" {
				at += " `" + linkserver.CleanLine(d.Signature, "") + "`"
			}
			parts = append(parts, at)
		}
	}
	if len(parts) == 0 {
		return strings.TrimSpace(hidden)
	}
	return "Declared in repositories the link server knows, not checked out here (signature only; the body needs a checkout or a cache clone): " + strings.Join(parts, "; ") + "." + hidden
}

var (
	routeAsked = regexp.MustCompile(`^(?i:(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\s+)?(/\S*)$`)
	// "GET pets/visits": a mapping may leave the first slash out, and an
	// answer prints it as written.
	routeNoSlash = regexp.MustCompile(`^(?i:(GET|POST|PUT|DELETE|PATCH|HEAD|OPTIONS)\s+)([^/\s]\S*/\S*)$`)
	// "topic shipping-task", "message OrderPaidIntegrationEvent".
	messageAsked = regexp.MustCompile(`^(?i:(topic|queue|event|message|table|program|transaction))\s+(\S+)$`)
	rpcAsked     = regexp.MustCompile(`^(?:[\w.]+\.)?([A-Za-z_]\w*)/([A-Za-z_]\w*)$`)
)

// messageKeys are the keys of a queue, topic or message asked about by name.
func messageKeys(kind, name string) []string {
	switch strings.ToLower(kind) {
	case "topic", "queue":
		return []string{boundary.TopicKey(name), boundary.EventKey(name)}
	case "table":
		return []string{boundary.TableKey(name[strings.LastIndexByte(name, '.')+1:])}
	case "program":
		return []string{boundary.ProgramKey(name)}
	case "transaction":
		return []string{boundary.TransactionKey(name)}
	}
	return []string{boundary.EventKey(name), boundary.TopicKey(name)}
}

// serverRoute answers a lookup of an HTTP route ("POST /api/orders") or a
// gRPC method ("CartService/AddItem") from the link server: which uploaded
// repositories serve it, where, and what it takes and gives. A caller has
// no checkout of the service it calls, so this is what it can read of it.
//
// Only a method and a path is surely a route. A path alone may be a file,
// and "encoding/json" has the form of a service and a method: for those
// there is an answer only when a repository serves it.
func (h *Handler) serverRoute(ctx context.Context, name string) string {
	if h.Cfg == nil || h.Cfg.WorkspaceServer == "" {
		return ""
	}
	name = routeNoSlash.ReplaceAllString(strings.TrimSpace(name), "$1 /$2")
	var keys []string
	sure := false
	if m := routeAsked.FindStringSubmatch(name); m != nil {
		verbs := []string{strings.ToUpper(m[1])}
		sure = m[1] != ""
		if m[1] == "" {
			verbs = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}
		}
		for _, v := range verbs {
			keys = append(keys, boundary.Key(v, m[2]))
		}
	} else if m := messageAsked.FindStringSubmatch(name); m != nil {
		keys, sure = messageKeys(m[1], m[2]), true
	} else if m := rpcAsked.FindStringSubmatch(name); m != nil {
		keys = append(keys, boundary.GRPCKey(m[1], m[2]))
	} else {
		return ""
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	self := linkbundle.LocalRepoName(h.Root)
	var lines []string
	hidden, damaged, unlisted := 0, 0, 0
	var defErr error
	define := cachedDefine(rctx, h.Cfg.WorkspaceServer, &defErr)
	served := func(key, service string) (found bool) {
		var repos []linkserver.RepoDefs
		for _, k := range append(keysServing(key), newSettingResolver(define).otherNames(key)...) {
			ans := define(k)
			hidden, damaged = max(hidden, ans.Unreadable), max(damaged, ans.Damaged)
			repos = append(repos, ans.Repos...)
		}
		for _, r := range repos {
			sha := r.SHA
			if len(sha) > 8 {
				sha = sha[:8]
			}
			for _, d := range r.Defs {
				if service != "" && !strings.EqualFold(d.Service, service) {
					continue
				}
				found = true
				if len(lines) >= 40 {
					unlisted++
					continue
				}
				where := "not checked out here"
				if r.Repo == self {
					where = "this repository, as uploaded"
				}
				verb := "served"
				if boundary.IsNamedKey(d.Key) {
					verb = nodeWords(d.Key).served
				}
				line := fmt.Sprintf("%s is %s by %s@%s (%s) at %s:%d", linkserver.CleanName(d.Name, 512), verb, linkserver.CleanName(r.Repo, 256),
					linkserver.CleanName(sha, 128), where, linkserver.CleanName(d.File, 1024), d.Line)
				if sym := linkserver.CleanName(d.Symbol, 1024); sym != "" {
					line += ", handler " + linkserver.KeyLeafPath(sym)
				}
				if via := linkserver.CleanName(d.Via, 64); via != "" {
					line += " [" + via + "]"
				}
				if sig := linkserver.CleanLine(d.Signature, ""); sig != "" {
					line += ": `" + sig + "`"
				}
				lines = append(lines, line)
				lines = append(lines, contractLines(d)...)
			}
		}
		return found
	}
	for _, key := range keys {
		found := served(key, "")
		if defErr != nil {
			if !sure {
				return ""
			}
			return fmt.Sprintf("Link server %s not reached (%v): who serves %s was not searched.", h.Cfg.WorkspaceServer, defErr, name)
		}
		if boundary.IsNamedKey(key) {
			l, scope := h.usesOfNamed(ctx, h.Cfg.WorkspaceServer, key, routeOfKey(key))
			if len(l) > 0 || found || strings.Contains(scope, "NOT ") {
				lines = append(append(lines, l...), scope)
			}
			continue
		}
		if found {
			continue
		}
		// A public path of a gateway: what it leads to.
		passages := newGateways(define).behind(key, "")
		for _, p := range passages {
			to := boundary.ServiceName(p.rule.Target)
			line := fmt.Sprintf("%s goes through a gateway to %s as %s (rule at %s [%s]%s)", routeOfKey(key), p.rule.Target, routeOfKey(p.key), p.rule.at(), p.rule.Via, p.rule.forHosts())
			if p.rule.Via == boundary.BasePathVia {
				line = fmt.Sprintf("%s is %s of %s, %s", routeOfKey(key), routeOfKey(p.key), p.rule.Target, p.how())
			}
			at := len(lines)
			lines = append(lines, line)
			if to == "" || !served(p.key, to) {
				if !sure {
					lines = lines[:at] // a path alone: only the methods that lead somewhere
					continue
				}
				if !completed(passages, p) {
					lines[at] += "; no uploaded repository serves that route under that service name"
				}
			}
		}
	}
	tail := ""
	if unlisted > 0 {
		tail = fmt.Sprintf(" %d more places serve it and are not listed.", unlisted)
	}
	if hidden > 0 {
		tail += leftOut(hidden, damaged)
	}
	if len(lines) == 0 && !sure {
		return ""
	}
	if len(lines) == 0 {
		if messageAsked.MatchString(name) {
			return strings.TrimSpace(fmt.Sprintf("No uploaded repository has %s, as the link server records it.%s", name, tail))
		}
		return strings.TrimSpace(fmt.Sprintf("No uploaded repository serves %s, as the link server records it (a route is recorded when its path is written in the code, in a supported framework).%s", name, tail))
	}
	return strings.Join(lines, "\n") + strings.TrimRight("\n"+strings.TrimSpace(tail), "\n")
}

// contractLines prints what a served boundary takes and gives, with the
// fields of each type the server holds.
func contractLines(d linkserver.Def) []string {
	req, resp := linkserver.CleanName(d.Request, 256), linkserver.CleanName(d.Response, 256)
	if req == "" && resp == "" {
		return nil
	}
	var parts []string
	if req != "" {
		parts = append(parts, "takes "+req)
	}
	if resp != "" {
		parts = append(parts, "gives "+resp)
	}
	out := []string{"  " + strings.Join(parts, ", ")}
	for i, t := range d.Types {
		if i == linkserver.MaxDefTypes {
			break
		}
		fields := t.Fields
		if len(fields) > linkserver.MaxTypeFields {
			fields = fields[:linkserver.MaxTypeFields]
		}
		clean := make([]string, 0, len(fields))
		for _, f := range fields {
			clean = append(clean, linkserver.CleanName(f, 160))
		}
		if t.More > 0 {
			clean = append(clean, fmt.Sprintf("and %d more fields", t.More))
		}
		out = append(out, fmt.Sprintf("  %s { %s }", linkserver.CleanName(t.Name, 256), strings.Join(clean, "; ")))
	}
	if d.MoreTypes > 0 {
		out = append(out, fmt.Sprintf("  and %d more types these name", d.MoreTypes))
	}
	return out
}

// shortReason trims a refusal to its first clause for a one-line list.
func shortReason(why string) string {
	if i := strings.Index(why, " ("); i > 0 {
		return why[:i]
	}
	return why
}

// leftOut is notSearched as sentences.
func leftOut(unreadable, damaged int) (s string) {
	if n := unreadable - damaged; n > 0 {
		s += fmt.Sprintf(" %d uploaded repositories are not readable with this token and were not searched.", n)
	}
	if damaged > 0 {
		s += fmt.Sprintf(" %d uploaded repositories were not searched: the server has lost their upload, push them again.", damaged)
	}
	return s
}
