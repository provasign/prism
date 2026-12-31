package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/core"
	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkbundle"
	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/policy"
	"github.com/provasign/prism/v2/internal/trust"
	"github.com/provasign/prism/v2/internal/workspace"
)

// cmdWorkspace shows, adds, or removes the repositories linked to this one.
func cmdWorkspace(args []string) int {
	// Any workspace command is the user reviewing this repository's links:
	// the ones its prism.yaml declares come into force on this machine.
	if here, _ := cliRoot(""); here != "" {
		if own, err := config.LoadFromDir(here); err == nil {
			workspace.ConfirmLinks(here, own)
		}
	}
	if len(args) > 0 {
		switch args[0] {
		case "add":
			return workspaceAdd(args[1:])
		case "remove", "rm":
			return workspaceRemove(args[1:])
		case "discover":
			return workspaceDiscover(args[1:])
		case "fetch":
			return workspaceFetch(args[1:])
		case "export", "push":
			return workspaceExport(args[0] == "push", args[1:])
		case "read":
			return workspaceRead(args[1:])
		case "trace":
			return workspaceTrace(args[1:])
		case "prune":
			for _, dir := range workspace.PruneClones() {
				fmt.Println("removed", dir)
			}
			return 0
		default:
			fmt.Fprintln(os.Stderr, "usage: prism workspace [add <path|git-url[@ref]> [--id <name>] | remove <id> | discover [--link] | fetch | prune | export [-o <file>] | push [--server <url>] [--missing-only] | read <repository>@<commit> <file> [<from>-<to>] | trace <route> [--depth <n>] [--up|--down]]")
			return 2
		}
	}
	root, _ := cliRoot("")
	cfg, err := config.LoadFromDir(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "workspace:", err)
		return 1
	}
	self := workspace.Inspect(workspace.Root{ID: filepath.Base(root), Path: root})
	fmt.Printf("// workspace of %s  %s\n", root, refHead(self))
	ws := workspace.Load(root, cfg)
	if ws == nil {
		fmt.Println("// no linked repositories")
		return 0
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPATH\tBRANCH@COMMIT\tINDEX\tLINKED BY")
	for _, r := range ws.Roots {
		s := workspace.Inspect(r)
		index := "not indexed"
		switch {
		case s.Missing:
			index = "-"
		case s.Indexed:
			index = s.IndexedAt.Format("2006-01-02 15:04")
		}
		state := refHead(s)
		if why := r.Unusable(); why != "" {
			state, index = why, "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.ID, ws.RelPath(r.Path), state, index, r.Evidence)
	}
	tw.Flush()
	return 0
}

func refHead(s workspace.Status) string {
	if s.Head == "" {
		return "(not a git work tree)"
	}
	ref := s.Ref
	if ref == "" {
		ref = "detached"
	}
	out := ref + "@" + s.Head
	if s.Dirty {
		out += " (uncommitted changes)"
	}
	return out
}

func workspaceAdd(args []string) int {
	var id string
	index, trusted := true, false
	it := newArgIter("workspace add", args)
	for it.next() {
		switch {
		case it.Flag == "--no-index":
			index = false
		case it.Flag == "--trusted":
			trusted = true
		case it.Flag == "--id":
			v, ok := it.rawValue()
			if !ok {
				return it.unknown()
			}
			id = v
		case strings.HasPrefix(it.Flag, "--id="):
			id = strings.TrimPrefix(it.Flag, "--id=")
		default:
			return it.unknown()
		}
	}
	targets := it.Pos
	if len(targets) == 0 || (id != "" && len(targets) > 1) {
		fmt.Fprintln(os.Stderr, "usage: prism workspace add <path|git-url[@ref]>... [--id <name>] [--no-index] [--trusted]   (--id names a single repository; --trusted lets a fetched repository's build tools run while indexing it)")
		return 2
	}
	rc := 0
	for _, target := range targets {
		if r := workspaceAddOne(target, id, index, trusted); r != 0 {
			rc = r
		}
	}
	return rc
}

// ensureLinkedIndex builds the first index of a repository that was just
// linked. A linked repository with no index answers nothing, and the user
// asked for the link, so the index is part of the request. An existing
// index is left for the ordinary staleness check.
func ensureLinkedIndex(dir string) {
	if _, err := os.Stat(filepath.Join(dir, ".grove", "grove.db")); err == nil {
		return
	}
	fmt.Fprintf(os.Stderr, "indexing %s (first time; --no-index skips this)\n", dir)
	if err := grove.RefreshIndex(context.Background(), dir, workspace.RootsOf(dir)...); err != nil {
		fmt.Fprintf(os.Stderr, "workspace add: %s was linked but not indexed: %v\n", dir, err)
	}
}

func workspaceAddOne(target, id string, index, trusted bool) int {
	if target == "" {
		fmt.Fprintln(os.Stderr, "usage: prism workspace add <path> [--id <name>]")
		return 2
	}
	root, _ := cliRoot("")
	if workspace.IsGitURL(target) {
		return workspaceAddClone(root, target, id, trusted)
	}
	abs := mustAbs(target)
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		fmt.Fprintf(os.Stderr, "workspace add: %s is not a directory\n", target)
		return 1
	}
	// A plain folder that holds several checkouts declares them once for
	// all of them (workspace.Load reads an ancestor prism.yaml). Inside a
	// git work tree a path below the root is part of this repository.
	folder := !inGitWorkTree(root)
	if abs == root || isWithin(abs, root) || (isWithin(root, abs) && !folder) {
		fmt.Fprintf(os.Stderr, "workspace add: %s overlaps this repository (%s); link a separate checkout\n", target, root)
		return 1
	}
	if id == "" {
		id = filepath.Base(abs)
	}
	if strings.ContainsAny(id, "=# \t") {
		fmt.Fprintf(os.Stderr, "workspace add: id %q may not contain spaces, '=' or '#'\n", id)
		return 1
	}
	yaml := filepath.Join(root, "prism.yaml")
	data, err := os.ReadFile(yaml)
	created := false
	if err != nil {
		// A link needs only prism.yaml, not the agent setup prism init
		// writes, so the file is started here. Never in the home directory
		// or above: a prism.yaml there is an ancestor config for every
		// repository below it.
		if !os.IsNotExist(err) {
			fmt.Fprintln(os.Stderr, "workspace add:", err)
			return 1
		}
		if home, herr := os.UserHomeDir(); herr == nil && isWithin(root, mustAbs(home)) {
			fmt.Fprintf(os.Stderr, "workspace add: %s is your home directory or above it; run this inside a repository\n", root)
			return 1
		}
		data, created = []byte("# Prism project configuration. `prism init` adds the agent setup.\n"), true
	}
	cfg, _ := config.LoadFromDir(root)
	for _, r := range cfg.WorkspaceRepos {
		if r.ID == id {
			fmt.Fprintf(os.Stderr, "workspace add: id %q is already linked (%s)\n", id, r.Path)
			return 1
		}
		p := r.Path
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, filepath.FromSlash(p))
		}
		if mustAbs(p) == abs {
			fmt.Fprintf(os.Stderr, "workspace add: %s is already linked as %q\n", target, r.ID)
			return 1
		}
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		rel = abs
	}
	text := string(data)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	text += fmt.Sprintf("workspace_repo: %s=%s\n", id, filepath.ToSlash(rel))
	if err := os.WriteFile(yaml, []byte(text), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "workspace add:", err)
		return 1
	}
	if created {
		fmt.Printf("wrote %s\n", yaml)
	}
	fmt.Printf("linked %s -> %s\n", id, filepath.ToSlash(rel))
	// The other end, on this machine: abs now sees this repository too.
	workspace.LinkReverse(root, abs)
	if index {
		ensureLinkedIndex(abs)
	}
	refreshSteering(root)
	refreshSteering(abs)
	return 0
}

func workspaceRemove(args []string) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(os.Stderr, "usage: prism workspace remove <id>")
		return 2
	}
	id := args[0]
	root, _ := cliRoot("")
	yaml := filepath.Join(root, "prism.yaml")
	data, err := os.ReadFile(yaml)
	if err != nil {
		fmt.Fprintln(os.Stderr, "workspace remove:", err)
		return 1
	}
	var kept []string
	removed := false
	var other string
	if cfg, err := config.LoadFromDir(root); err == nil {
		for _, r := range cfg.WorkspaceRepos {
			if r.ID == id {
				p := r.Path
				if !filepath.IsAbs(p) {
					p = filepath.Join(root, filepath.FromSlash(p))
				}
				workspace.UnlinkReverse(root, p)
				other = p
			}
		}
	}
	defer func() {
		refreshSteering(root)
		if other != "" {
			refreshSteering(other)
		}
	}()
	for _, line := range strings.Split(string(data), "\n") {
		if workspaceLineID(line) == id {
			removed = true
			continue
		}
		kept = append(kept, line)
	}
	if !removed {
		if workspace.UnlinkClone(root, id) {
			fmt.Printf("unlinked %s (its cache clone stays until `prism workspace prune`)\n", id)
			return 0
		}
		fmt.Fprintf(os.Stderr, "workspace remove: %q is not linked in %s\n", id, yaml)
		return 1
	}
	if err := os.WriteFile(yaml, []byte(strings.Join(kept, "\n")), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "workspace remove:", err)
		return 1
	}
	fmt.Printf("unlinked %s\n", id)
	return 0
}

// workspaceLineID returns the id a `workspace_repo:` line declares, or "".
func workspaceLineID(line string) string {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "workspace_repo:") {
		return ""
	}
	v := strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "workspace_repo:")), `"'`)
	if j := strings.Index(v, " #"); j >= 0 {
		v = strings.TrimSpace(v[:j])
	}
	if j := strings.IndexByte(v, '='); j >= 0 {
		return strings.TrimSpace(v[:j])
	}
	return filepath.Base(filepath.Clean(v))
}

// workspaceDiscover lists repositories on disk that the manifests relate to
// this one. With --link it adds the ones not yet linked.
func workspaceDiscover(args []string) int {
	link := false
	for _, a := range args {
		if a != "--link" {
			return rejectUnknownFlag("workspace discover", a)
		}
		link = true
	}
	root, _ := cliRoot("")
	cfg, err := config.LoadFromDir(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "workspace discover:", err)
		return 1
	}
	ws := workspace.Load(root, cfg)
	cands := workspace.Discover(root, ws)
	defer printUnlinked(root, workspace.Missing(root, ws, cands))
	if len(cands) == 0 {
		fmt.Println("// no related repositories found: no manifest here points at a directory, and no sibling directory declares or requires a matching package")
		return 0
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "REPOSITORY\tRELATION\tPACKAGE\tSTATE\tEVIDENCE")
	for _, c := range cands {
		state := "not linked"
		if c.Linked {
			state = "linked"
		}
		rel, _ := filepath.Rel(root, c.Path)
		kind := c.Relation
		if c.Explicit {
			kind += " (build points here)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", filepath.ToSlash(rel), kind, c.Package, state, c.Evidence)
	}
	tw.Flush()
	if !link {
		return 0
	}
	rc := 0
	for _, c := range cands {
		if c.Linked {
			continue
		}
		if r := workspaceAdd([]string{c.Path}); r != 0 {
			rc = r
		}
	}
	return rc
}

// offerWorkspaceLinks runs at the end of `prism init`: it records the
// repository in the per-user registry, looks for related checkouts, and
// links them only on a yes. mode is "auto" (link all found), "none" (do not
// look), or "" (ask when interactive, otherwise only report). Linking
// changes what every later answer covers, so it is never done silently.
func offerWorkspaceLinks(root, mode string) {
	workspace.Register(root)
	if cfg, err := config.LoadFromDir(root); err == nil {
		workspace.ConfirmLinks(root, cfg)
	}
	if mode == "none" {
		return
	}
	cfg, err := config.LoadFromDir(root)
	if err != nil {
		return
	}
	var pending []workspace.Candidate
	for _, c := range workspace.Discover(root, workspace.Load(root, cfg)) {
		if !c.Linked {
			pending = append(pending, c)
		}
	}
	if len(pending) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "\nrelated checkouts found (%d):\n", len(pending))
	for _, c := range pending {
		rel, _ := filepath.Rel(root, c.Path)
		fmt.Fprintf(os.Stderr, "  %s  %s  — %s\n", filepath.ToSlash(rel), c.Relation, c.Evidence)
	}
	link := mode == "auto"
	if mode == "" && isInteractive() {
		fmt.Fprint(os.Stderr, "Link them, so lookup, read and change-impact cover them? [y/N]: ")
		line, _ := initStdin().ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes":
			link = true
		}
	}
	if !link {
		fmt.Fprintln(os.Stderr, "not linked; `prism workspace discover --link` links them later")
		return
	}
	wd, _ := os.Getwd()
	if os.Chdir(root) == nil {
		for _, c := range pending {
			workspaceAdd([]string{c.Path})
		}
		_ = os.Chdir(wd)
	}
}

// steeringFor is the steering block for a repository: the interface's
// instructions, plus one line naming its linked repositories on the CLI.
// Over MCP the server says the same at initialize, from the links as they
// are when the session starts, so the file carries nothing that can go out
// of date.
func steeringFor(root, iface string) string {
	if iface != interfaceCLI {
		return steeringBlock()
	}
	steering := cliSteeringInstructionsForOS(runtime.GOOS)
	if line := workspaceSteeringLine(root); line != "" {
		steering = strings.Replace(steering, "<!-- prism:end -->", line+"\n\n<!-- prism:end -->", 1)
	}
	return steering
}

// workspaceSteeringLine is what the CLI steering block carries when
// repositories are linked or a link server is configured. Steering is paid
// for at every session start, so it is one sentence for each, absent without
// a workspace.
func workspaceSteeringLine(root string) string {
	cfg, err := config.LoadFromDir(root)
	if err != nil {
		return ""
	}
	var lines []string
	if ws := workspace.Load(root, cfg); ws != nil && len(ws.Linked()) > 0 {
		lines = append(lines, "Linked repositories: "+ws.Describe()+". change-impact, verify and test-plan also list their "+
			"consumers; lookup and read reach their source. search, lookup, read, query and change-impact take --repo <id>; query and change-impact use that repository's graph.")
	}
	if cfg.WorkspaceServer != "" {
		lines = append(lines, linkServerSteeringLine)
	}
	return strings.Join(lines, "\n\n")
}

// linkServerSteeringLine tells an agent what a link server answers. Nothing
// else does: the routes and rpcs of a repository that is not checked out are
// in no local file, so an agent that is not told searches and finds nothing.
const linkServerSteeringLine = "Link server: repositories that are not checked out here are answered from it. " +
	"change-impact also lists their uses of this repository's symbols and their calls to its HTTP routes and gRPC methods. " +
	"For a route or rpc another repository serves, `prism lookup \"POST /api/orders\" --format text` (method and path) or " +
	"`prism lookup Service/Method --format text` says which repository serves it, where, and what it takes and gives. " +
	"`prism lookup \"table orders\" --format text`, and \"topic X\", \"message X\" or \"program X\" the same way, says which repositories declare it and which use it."

// refreshSteering rewrites the steering block of a repository Prism was set
// up in, after its links changed: an agent told about yesterday's links
// searches the wrong places. A repository never initialised (no recorded
// harnesses) is left alone.
func refreshSteering(root string) {
	yaml := filepath.Join(root, "prism.yaml")
	harnesses := readRecordedHarnesses(yaml)
	if len(harnesses) == 0 {
		return
	}
	iface := readRecordedInterface(yaml)
	if iface == "" {
		iface = interfaceMCP
	}
	if iface != interfaceCLI {
		return // MCP steering carries no links
	}
	writeSteeringBlock(root, harnesses, true, steeringFor(root, iface))
}

// workspaceAddClone fetches a remote repository at a ref into the cache,
// indexes it, and links it to this repository on this machine only.
func workspaceAddClone(root, target, id string, trusted bool) int {
	repo, ref := workspace.SplitURLRef(target)
	if id == "" {
		id = strings.TrimSuffix(filepath.Base(strings.TrimRight(repo, "/")), ".git")
	}
	link, err := fetchAndIndexClone(repo, ref, trusted)
	if err != nil {
		fmt.Fprintln(os.Stderr, "workspace add:", err)
		return 1
	}
	link.ID = id
	if err := workspace.LinkClone(root, link); err != nil {
		fmt.Fprintln(os.Stderr, "workspace add:", err)
		return 1
	}
	fmt.Printf("linked %s -> %s (cache clone at %s, read-only reference)\n", id, link.Path, shortSHA(link.SHA))
	if !trusted {
		fmt.Println("  indexed without running its build tools (a repository fetched from a URL is untrusted); answers about it may be name-matched. --trusted allows them.")
	}
	return 0
}

// A fetched repository is indexed without running its build tools (Maven,
// Gradle, TypeScript, rust-analyzer build scripts, a pinned Go toolchain,
// module downloads) unless trusted: it is code from elsewhere, and an
// agent can be talked into adding a URL. The decision is recorded for the
// clone's directory, so every later refresh of it follows it too.
func fetchAndIndexClone(repo, ref string, trusted bool) (workspace.CacheLink, error) {
	dir, sha, err := workspace.FetchClone(repo, ref)
	if err != nil {
		return workspace.CacheLink{}, err
	}
	state := trust.Untrusted
	if trusted {
		state = trust.Trusted
	}
	if err := trust.Set(dir, state); err != nil {
		return workspace.CacheLink{}, fmt.Errorf("record trust for %s: %w", dir, err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, ".grove", "grove.db")); statErr != nil {
		fmt.Fprintf(os.Stderr, "indexing %s at %s (once per commit)\n", workspace.RedactURL(repo), shortSHA(sha))
		if err := grove.RefreshIndex(context.Background(), dir); err != nil {
			return workspace.CacheLink{}, fmt.Errorf("index %s: %w", dir, err)
		}
	}
	return workspace.CacheLink{URL: repo, Ref: ref, SHA: sha, Path: dir, Trusted: trusted}, nil
}

// workspaceFetch re-resolves every cache clone's ref. A branch that moved
// gets a new directory and index; the link is pointed at it.
func workspaceFetch(args []string) int {
	if len(args) > 0 {
		return rejectUnknownFlag("workspace fetch", args[0])
	}
	root, _ := cliRoot("")
	rc := 0
	for _, l := range workspace.CacheLinks(root) {
		next, err := fetchAndIndexClone(l.URL, l.Ref, l.Trusted)
		if err != nil {
			fmt.Fprintf(os.Stderr, "workspace fetch: %s: %v\n", l.ID, err)
			rc = 1
			continue
		}
		if next.SHA == l.SHA {
			fmt.Printf("%s: unchanged at %s\n", l.ID, shortSHA(l.SHA))
			continue
		}
		next.ID = l.ID
		if err := workspace.LinkClone(root, next); err != nil {
			fmt.Fprintf(os.Stderr, "workspace fetch: %s: %v\n", l.ID, err)
			rc = 1
			continue
		}
		fmt.Printf("%s: %s -> %s\n", l.ID, shortSHA(l.SHA), shortSHA(next.SHA))
	}
	return rc
}

func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// workspaceExport writes this repository's link bundle, or with push
// uploads it to the link server. The bundle holds locations, one source
// line per reference and declaration signatures; no source bodies.
// workspaceTrace follows a route or rpc across the repositories uploaded
// to the link server: what its handler calls in other services, and which
// routes of other services lead to it.
func workspaceTrace(args []string) int {
	var server string
	var opts core.TraceOptions
	format := formatText
	it := newArgIter("workspace trace", args)
	for it.next() {
		var err error
		switch it.Flag {
		case "--server":
			v, ok := it.rawValue()
			if !ok {
				fmt.Fprintln(os.Stderr, "workspace trace: --server needs a value")
				return 2
			}
			server = v
		case "--depth":
			opts.Depth, err = it.positiveInt()
		case "--tables":
			opts.Tables = true
		case "--up":
			opts.Up = true
		case "--down":
			opts.Down = true
		case "--format":
			format, err = it.format()
		case "--json":
			format = formatJSON
		default:
			return it.unknown()
		}
		if err != nil {
			return usageError(err)
		}
	}
	if len(it.Pos) == 0 {
		fmt.Fprintln(os.Stderr, "usage: prism workspace trace <route> [--depth <n>] [--up|--down] [--server <url>] [--format text|json]\n"+
			"  <route> is a method and a path (\"POST /api/orders\") or a gRPC service and method (\"CartService/AddItem\")")
		return 2
	}
	if server == "" {
		root, _ := cliRoot("")
		if cfg, err := config.LoadFromDir(root); err == nil {
			server = cfg.WorkspaceServer
		}
	}
	if server == "" {
		fmt.Fprintln(os.Stderr, "workspace trace: no server; pass --server <url> or set workspace_server in prism.yaml")
		return 2
	}
	// "POST /api/orders" may arrive as one argument or as two.
	res, err := core.TraceRoute(context.Background(), server, strings.Join(it.Pos, " "), opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "workspace trace:", err)
		return 1
	}
	if format == formatJSON {
		data, _ := json.MarshalIndent(res, "", " ")
		fmt.Println(string(data))
	} else {
		fmt.Print(res.Text())
	}
	if res.Incomplete != "" {
		fmt.Fprintln(os.Stderr, "workspace trace: not whole:", res.Incomplete)
		return 1
	}
	return 0
}

func workspaceExport(push bool, args []string) int {
	var outFile, server, repo, ref string
	missingOnly := false
	name := "workspace export"
	if push {
		name = "workspace push"
	}
	it := newArgIter(name, args)
	for it.next() {
		var dst *string
		switch it.Flag {
		case "--trusted":
			trust.SetOverride(trust.Trusted)
			continue
		case "--untrusted":
			trust.SetOverride(trust.Untrusted)
			continue
		case "--missing-only":
			if !push {
				return it.unknown()
			}
			missingOnly = true
			continue
		case "-o", "--output":
			dst = &outFile
		case "--server":
			dst = &server
		case "--repo":
			dst = &repo
		case "--ref":
			dst = &ref
		default:
			return it.unknown()
		}
		v, ok := it.rawValue()
		if !ok {
			fmt.Fprintf(os.Stderr, "workspace: %s needs a value\n", it.Flag)
			return 2
		}
		*dst = v
	}
	if len(it.Pos) > 0 {
		return rejectUnknownFlag(name, it.Pos[0]) // it takes no positionals
	}
	root, _ := cliRoot("")
	// A bundle names one commit, so it must describe exactly the git
	// repository that commit belongs to. cliRoot prefers an enclosing
	// prism.yaml, which for a repository nested in another checkout is the
	// outer one: push uploaded the outer repository's sites and source lines
	// under the inner one's name (2026-11-27).
	if top := gitToplevel("."); top != "" {
		root = top
	}
	noteUntrustedIndex(root)
	if push && server == "" {
		if cfg, err := config.LoadFromDir(root); err == nil {
			server = cfg.WorkspaceServer
		}
	}
	return exportLinks(root, push, missingOnly, outFile, server, repo, ref)
}

// policyOf reads what the repository keeps to itself, and says what of its
// settings could not be read.
func policyOf(root string) (*policy.Policy, error) {
	may, err := policy.Of(root)
	if err != nil {
		return nil, err
	}
	for _, problem := range may.Problems() {
		if !toldProblems[problem] && !config.QuietProblems {
			toldProblems[problem] = true
			fmt.Fprintln(os.Stderr, problem)
		}
	}
	return may, nil
}

var toldProblems = map[string]bool{}

// exportLinks writes the link bundle of the checkout to a file, or uploads
// it.
func exportLinks(root string, push, missingOnly bool, outFile, server, repo, ref string) int {
	var how *linkserver.PartsPush
	if missingOnly {
		if server == "" {
			fmt.Fprintln(os.Stderr, "workspace push: no server; pass --server <url> or set workspace_server in prism.yaml")
			return 2
		}
		// Before anything is read: a commit whose files the server holds
		// already needs no reading.
		var done bool
		var code int
		if how, done, code = pushSameTree(root, server, repo, ref); done {
			return code
		}
	}
	// The bundle must describe the tree on disk: bring the index up to date.
	if err := grove.RefreshIndex(context.Background(), root); err != nil {
		fmt.Fprintln(os.Stderr, "workspace: index:", err)
		return 1
	}
	if _, err := policyOf(root); err != nil { // says what of the settings cannot be read
		fmt.Fprintln(os.Stderr, "workspace:", err)
		return 1
	}
	b, err := linkbundle.BuildAttributed(context.Background(), root, repo, ref, core.TrackedAttribution)
	if err != nil {
		fmt.Fprintln(os.Stderr, "workspace:", err)
		return 1
	}
	b.Compact()
	if !push {
		data, _ := json.MarshalIndent(b, "", " ")
		if outFile == "" {
			fmt.Println(string(data))
			return 0
		}
		if err := os.WriteFile(outFile, data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "workspace export:", err)
			return 1
		}
		fmt.Printf("wrote %s: %s@%s, %d reference(s), %d declaration(s)\n", outFile, b.Repo, shortSHA(b.SHA), b.RefCount(), len(b.Defs))
		return 0
	}
	return pushBundle(root, server, b, how)
}

// pushBundle uploads a bundle to the link server, whole or, with how, as
// the parts the server lacks, and says what was uploaded.
func pushBundle(root, server string, b linkserver.Bundle, how *linkserver.PartsPush) int {
	if server == "" {
		fmt.Fprintln(os.Stderr, "workspace push: no server; pass --server <url> or set workspace_server in prism.yaml")
		return 2
	}
	if b.Dirty {
		fmt.Fprintln(os.Stderr, "workspace push: the tree has uncommitted changes, so its commit does not describe it; commit first")
		return 1
	}
	_, classpathNote, _ := grove.JavaClasspath(root)
	if note := unresolvedJavaNote(b.Coverage, classpathNote); note != "" {
		fmt.Fprintln(os.Stderr, "workspace push:", note)
	}
	if b.Ref == "" {
		// Most CI checkouts are a detached HEAD. The server answers from
		// main/master; an upload with no branch counts only as the latest.
		fmt.Fprintln(os.Stderr, "workspace push: HEAD is detached, so no branch is recorded and answers keep using the repository's main branch; pass --ref <branch> (for example --ref main in CI)")
	}
	return pushWorkspaceBundle(root, server, b, how)
}

func pushWorkspaceBundle(root, server string, b linkserver.Bundle, how *linkserver.PartsPush) int {
	var sent, ignored int
	var parts *linkserver.PartsResult
	var err error
	if how != nil {
		res, perr := linkserver.PushParts(context.Background(), server, b, *how)
		switch {
		case perr == nil:
			sent, ignored, parts = b.Format, res.MapIgnored, &res
		case errors.Is(perr, linkserver.ErrNoParts) || strings.Contains(perr.Error(), "is newer than this server accepts"):
			// The whole bundle goes in a format the server takes.
			fmt.Fprintln(os.Stderr, "workspace push: this link server does not take this upload in parts, so the whole bundle is sent; upgrade it for --missing-only")
		default:
			err = perr
		}
	}
	if parts == nil && err == nil {
		advance := func(held string) (bool, error) {
			return advanceBranch(root, b.Ref, b.SHA, held)
		}
		sent, ignored, err = linkserver.PushBranch(context.Background(), server, b, advance, func(retry string) {
			fmt.Fprintln(os.Stderr, "workspace push:", retry)
		})
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "workspace push:", err)
		if errors.Is(err, linkserver.ErrSuperseded) {
			return 0
		}
		if strings.Contains(err.Error(), "request body too large") {
			fmt.Fprintln(os.Stderr, "workspace push: the link server's upload limit is lower than this repository needs; raise it with --max-bundle-mb on the server (default 64)")
		}
		return 1
	}
	var before linkserver.BoundarySummary
	if b.Boundaries != nil {
		before = *b.Boundaries
	}
	if ignored > 0 {
		fmt.Fprintf(os.Stderr, "workspace push: the link server did not take this repository's %s: it takes one only from the repository its operator names with --service-map\n", boundary.ServiceMapFile)
	}
	if b.Boundaries != nil {
		for _, g := range b.Boundaries.Gaps {
			if g.File == boundary.ServiceMapFile {
				fmt.Fprintf(os.Stderr, "workspace push: %s:%d: %s\n", g.File, g.Line, g.Why)
			}
		}
	}
	reach := b.HasReach()
	b.Downgrade(sent) // count what was uploaded
	var after linkserver.BoundarySummary
	if b.Boundaries != nil {
		after = *b.Boundaries
	}
	if serves, calls := before.Serves-after.Serves, before.Calls-after.Calls; serves+calls > 0 {
		fmt.Fprintf(os.Stderr, "workspace push: the server accepts bundle format %d, so %d served and %d called HTTP route(s) and gRPC method(s) were not uploaded; upgrade the link server to record them\n",
			sent, serves, calls)
	}
	if n := before.Tables + before.Programs; n > 0 && sent < linkserver.GatewayFormat {
		fmt.Fprintf(os.Stderr, "workspace push: the server accepts bundle format %d, so %d use(s) of tables and mainframe programs were not uploaded; upgrade the link server\n", sent, n)
	}
	if before.Messages > 0 && sent < linkserver.GatewayFormat {
		fmt.Fprintf(os.Stderr, "workspace push: the server accepts bundle format %d, so %d place(s) that take or send a message were not uploaded; upgrade the link server\n", sent, before.Messages)
	}
	if before.Forwards > 0 && sent < linkserver.GatewayFormat {
		fmt.Fprintf(os.Stderr, "workspace push: the server accepts bundle format %d, so %d gateway rule(s) were not uploaded and calls through the gateway are not linked; upgrade the link server\n", sent, before.Forwards)
	}
	if before.Settings > 0 && sent < linkserver.SettingFormat {
		fmt.Fprintf(os.Stderr, "workspace push: the server accepts bundle format %d, so %d address(es) given to a setting were not uploaded and calls through those settings are matched by path alone; upgrade the link server\n", sent, before.Settings)
	}
	if reach && sent < linkserver.ReachFormat {
		fmt.Fprintf(os.Stderr, "workspace push: the server accepts bundle format %d, so which routes lead to which calls was not uploaded and `prism workspace trace` stops at this repository; upgrade the link server\n", sent)
	}
	branch := b.Ref
	if branch == "" {
		branch = "no branch"
	}
	routes := uploadedBoundaries(b.Boundaries, ignored)
	if parts != nil {
		routes += fmt.Sprintf("; sent %d of %d file(s) with records, the server had the rest", parts.Sent, parts.Sent+parts.Kept)
	}
	fmt.Printf("pushed %s@%s (%s) to %s: %d reference(s), %d declaration(s)%s\n", b.Repo, shortSHA(b.SHA), branch, server, b.RefCount(), len(b.Defs), routes)
	return 0
}

// uploadedBoundaries says what of an upload crosses the repository's edge;
// ignored is how much of its service map the server did not take.
func uploadedBoundaries(s *linkserver.BoundarySummary, ignored int) string {
	routes := ""
	if s == nil {
		return routes
	}
	if s.Serves+s.Calls > 0 {
		// The routes are among the declarations, the calls among the references.
		routes = fmt.Sprintf(", including %d served and %d called HTTP route(s) and gRPC method(s)", s.Serves, s.Calls)
	}
	if s.Messages+s.Forwards > 0 {
		routes += fmt.Sprintf(", %d place(s) that take or send a message, %d gateway rule(s)", s.Messages, s.Forwards)
	}
	if s.Mapped > 0 && ignored == 0 {
		routes += fmt.Sprintf(", %d line(s) of a service map", s.Mapped)
	}
	if s.Settings > 0 {
		routes += fmt.Sprintf(", %d address(es) given to a setting", s.Settings)
	}
	if s.Tables+s.Programs > 0 {
		routes += fmt.Sprintf(", %d use(s) of a table, %d of a mainframe program", s.Tables, s.Programs)
	}
	return routes
}

// unresolvedJavaNote says what an upload lacks when Java was indexed without
// its library classpath. RestTemplate, WebClient and RestClient calls are
// found through resolved library references, so such an upload carries none
// of them, and a route they call then looks as if nothing called it. The
// upload still goes: routes, Feign clients and declarations are in it.
// classpathNote is why the classpath is missing or partial, "" when it
// resolved: Java that then does not compile lacks something else (generated
// sources, usually), and only the code around that is affected.
func unresolvedJavaNote(cov []linkserver.Coverage, classpathNote string) string {
	for _, c := range cov {
		if c.Language != "java" || c.Files == 0 || (c.State != "partial" && c.State != "absent") {
			continue
		}
		why := c.Detail
		if why == "" {
			why = "library types unresolved"
		}
		if classpathNote == "" && c.State == "partial" {
			return "the Java library classpath resolved, but some of the code does not compile here (" + why + "): RestTemplate, WebClient and RestClient calls in that code may not be in this upload; " +
				"sources generated by the build are the usual reason: build the project, run `prism index --force`, then push again"
		}
		return "Java was indexed without its library classpath (" + why + "), so RestTemplate, WebClient and RestClient calls are not in this upload; " +
			"build the project so its dependencies resolve, run `prism index --force`, then push again"
	}
	return ""
}

// printUnlinked lists declared dependencies with no checkout on this
// machine. Nothing here was searched; a repository that matters can be
// brought in with `prism workspace add <git-url>[@ref]`.
func printUnlinked(root string, missing []workspace.Unlinked) {
	if len(missing) == 0 {
		return
	}
	const show = 20
	fmt.Printf("\n// required, no checkout found on this machine (%d): not linked, not searched\n", len(missing))
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	for i, m := range missing {
		if i == show {
			break
		}
		fmt.Fprintf(tw, "unlinked: %s:%s\t%s\t%s\n", m.Ecosystem, m.Name, m.Version, m.URL)
	}
	tw.Flush()
	if len(missing) > show {
		fmt.Printf("// … and %d more\n", len(missing)-show)
	}
}

// gitToplevel is the root of the git work tree containing dir, or "".
func gitToplevel(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ""
	}
	top := strings.TrimSpace(string(out))
	if real, err := filepath.EvalSymlinks(top); err == nil {
		top = real
	}
	return top
}
