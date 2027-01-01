// Package linkbundle builds what a repository uploads to a link server
// (linkserver.Bundle) from its index and its files. It is the client's half:
// it needs Grove and its parsers, and the server must not
// (internal/linkserver, cmd/prism-link-server).
package linkbundle

import (
	"context"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	groveeng "github.com/provasign/grove/pkg/grove"
	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/policy"
	"github.com/provasign/prism/v2/internal/trust"
)

// Attribution is what a format 2 bundle adds from the dependency analysis.
// Site gives a reference site's dependency instance (1-based into
// Dependencies, 0 for none) and whether it is the repository's own code.
type Attribution struct {
	Coverage     []linkserver.Coverage
	Dependencies []linkserver.Dependency
	Site         func(key, file string, line, col int) (dep int, own bool)
}

// Attributor computes the Attribution for the index under root, from the
// files of the index that tracked accepts.
type Attributor func(ctx context.Context, root string, tracked func(file string) bool) (Attribution, error)

// uploadPackages is the packages a repository provides, as uploaded.
func uploadPackages(pkgs []groveeng.ManifestPackage) []linkserver.Package {
	if pkgs == nil {
		return nil // null in the upload, as before
	}
	out := make([]linkserver.Package, len(pkgs))
	for i, p := range pkgs {
		out[i] = linkserver.Package(p)
	}
	return out
}

// uploadRequires drops the machine-local parts of manifest requirements, and
// go.work co-members the repository does not itself require.
func uploadRequires(reqs []groveeng.ManifestRequire) []linkserver.Require {
	out := []linkserver.Require{}
	for _, r := range reqs {
		if r.CoMember {
			continue
		}
		out = append(out, linkserver.Require{Manifest: r.Manifest, Ecosystem: r.Ecosystem, Name: r.Name,
			Version: r.Version, Local: r.LocalPath != ""})
	}
	return out
}

// Build reads the existing index and manifests under root into a bundle.
// repo and ref override what git reports; both may be empty. It fails when
// root has no index.
func Build(ctx context.Context, root, repo, ref string) (linkserver.Bundle, error) {
	return BuildAttributed(ctx, root, repo, ref, nil)
}

// BuildAttributed is Build with the dependency attribution of format 2.
// With attr nil the bundle has no coverage, instances or site mapping.
func BuildAttributed(ctx context.Context, root, repo, ref string, attr Attributor) (linkserver.Bundle, error) {
	r, err := groveeng.OpenReader(root)
	if err != nil {
		return linkserver.Bundle{}, err
	}
	defer r.Close()
	tree, published, err := publishedTree(root)
	if err != nil {
		return linkserver.Bundle{}, err
	}
	own, err := namesOf(root, tree, published)
	if err != nil {
		return linkserver.Bundle{}, err
	}
	defer own.close()
	b := linkserver.Bundle{
		Format: linkserver.FormatVersion, Repo: repo, Ref: ref, Created: time.Now().UTC().Format(time.RFC3339),
		Packages: uploadPackages(own.Packages), Requires: uploadRequires(own.Requires),
	}
	b.SHA = gitOut(root, "rev-parse", "HEAD")
	if b.Ref == "" {
		b.Ref = gitOut(root, "symbolic-ref", "--quiet", "--short", "HEAD")
	}
	b.Dirty = b.SHA != "" && changed(root)
	if b.Repo == "" {
		b.Repo = LocalRepoName(root)
	}
	st := r.State(ctx)
	b.Index = &linkserver.IndexIdentity{Head: st.Head, Ref: st.Ref, Built: st.Finished, Resolver: st.Resolver,
		Stale: st.Unfinished || st.Head != "" && b.SHA != "" && st.Head != b.SHA}
	untracked := map[string]bool{} // in the index, and not in the commit
	refs, syms, err := indexed(ctx, r, tree, own, untracked)
	if err != nil {
		return linkserver.Bundle{}, err
	}
	a, err := attribution(ctx, attr, root, tree, refs)
	if err != nil {
		return linkserver.Bundle{}, err
	}
	b.Coverage, b.Dependencies = a.Coverage, a.Dependencies
	files := map[string][]string{}
	read := func(file string) []string {
		src, ok := files[file]
		if !ok {
			if data, err := tree.ReadFile(file); err == nil {
				src = strings.Split(string(data), "\n")
			}
			files[file] = src
		}
		return src
	}
	may := policy.For(root, tree)
	// shown is for what goes from one file into the record of another: the
	// fields of a type. A record's text of its own file is taken out at the end.
	shown := shownLines(may, read)
	for _, ref := range refs {
		if strings.HasPrefix(ref.Key, "cs:") {
			continue // the index has few of C#'s: boundary.CSharpRefs reads them below
		}
		src := read(ref.File)
		s := linkserver.Site{Key: ref.Key, File: ref.File, From: ref.From, Line: ref.Line, Col: ref.Col, Test: boundary.IsTestPath(ref.File)}
		if a.Site != nil {
			s.Dep, s.Own = a.Site(ref.Key, ref.File, ref.Line, ref.Col)
		}
		if ref.Line >= 1 && ref.Line <= len(src) {
			s.Text = linkserver.CleanLine(boundary.MaskCryptoCall(ref.Key, strings.TrimSpace(strings.TrimRight(src[ref.Line-1], "\r"))), linkserver.KeyLeaf(ref.Key))
		}
		b.Refs = append(b.Refs, s)
	}
	inherited, err := r.InheritedMappings(ctx)
	if err != nil {
		return linkserver.Bundle{}, err
	}
	bsyms := make([]boundary.Symbol, 0, len(syms))
	seenFile := map[string]bool{}
	var sourceFiles []string
	for _, s := range syms {
		key, ok := own.key(s)
		if ok {
			b.Defs = append(b.Defs, linkserver.Def{Key: key, Kind: string(s.Kind), Name: s.QualifiedName,
				Signature: linkserver.CleanSignature(s.Signature), File: s.FilePath, Line: s.Span.Start})
		}
		if !seenFile[s.FilePath] {
			seenFile[s.FilePath] = true
			sourceFiles = append(sourceFiles, s.FilePath)
		}
		switch {
		case len(s.Annotations) > 0, s.Kind == "method", s.Kind == "class", s.Kind == "function", s.Kind == "constructor", s.Kind == "interface":
			bsyms = append(bsyms, boundary.Symbol{Kind: string(s.Kind), Name: s.Name, Qualified: s.QualifiedName, Parent: s.ParentSymbol,
				File: s.FilePath, Line: s.Span.Start, End: s.Span.End, Annotations: s.Annotations, Key: key, ID: s.ID, Inherited: BoundaryInherited(inherited[s.ID])})
		}
	}
	brefs := boundaryRefs(refs)
	found := boundary.Java(bsyms, brefs, read)
	found.Merge(boundary.OpenAPI(func() []string { return boundary.SpecFiles(tree) }, bsyms, read))
	found.Merge(boundary.RAML(func() []string { return boundary.RAMLFiles(tree) }, bsyms, read, shown))
	found.Merge(boundary.GRPC(func() []string { return boundary.ProtoFiles(tree) }, sourceFiles, bsyms, brefs, read, shown, false))
	found.Merge(boundary.DotNet(sourceFiles, func() []string { return boundary.ProjectFiles(tree) }, bsyms, read))
	// JavaScript: every tracked source file, not only the indexed ones. A
	// .vue file has calls and no symbols.
	nodeFiles, msgFiles := sourceFiles, sourceFiles
	for _, f := range sourceFiles {
		if boundary.ReadsNode(f) {
			nodeFiles = boundary.NodeFiles(tree)
			break
		}
	}
	found.Merge(boundary.Node(nodeFiles, func() []string { return boundary.PackageFiles(tree) }, bsyms, read))
	found.Merge(boundary.Scripts(sourceFiles, func() []string { return boundary.ModuleFiles(tree) }, bsyms, read))
	found.Merge(boundary.Messages(msgFiles, bsyms, read))
	found.Merge(boundary.Tables(msgFiles, boundary.TableFiles(tree), bsyms, read))
	found.Merge(boundary.Mainframe(boundary.MainframeFiles(tree), read))
	found.Merge(boundary.Gateways(boundary.GatewayFiles(tree), sourceFiles, read))
	webFiles := func() []string { return boundary.WebFiles(tree) }
	found.Merge(boundary.Servlets(webFiles, bsyms, read))
	found.PlaceServlets(webFiles, bsyms, read)
	found.DropTests()
	readSettings(&found, tree, read)
	boundary.Shapes(&found, bsyms, shown) // no fields of a type in a file that is kept back
	boundary.Reach(&found, bsyms, read, func(ids []string) []boundary.CallEdge {
		edges, err := r.CallersInto(ctx, ids)
		if err != nil {
			return nil
		}
		out := make([]boundary.CallEdge, len(edges))
		for i, e := range edges {
			out[i] = boundary.CallEdge{From: e.From, To: e.To, Lines: e.Lines}
		}
		return out
	})
	found.Gaps = append(append(found.Gaps, own.gap()...), notRead(tree, len(untracked))...)
	addBoundaries(&b, found, read)
	var csharp []string // with the files that only import: global usings
	for _, f := range sourceFiles {
		if boundary.ReadsDotNet(f) {
			csharp = boundary.CSharpFiles(tree)
			break
		}
	}
	for _, ref := range boundary.CSharpRefs(csharp, func() []string { return boundary.ProjectFiles(tree) }, bsyms, read) {
		s := linkserver.Site{Key: ref.Key, File: ref.File, From: ref.From, Line: ref.Line, Test: boundary.IsTestPath(ref.File)}
		if src := shown(ref.File); ref.Line >= 1 && ref.Line <= len(src) && !strings.HasPrefix(ref.Key, "csns:") && !s.Test {
			s.Text = linkserver.CleanLine(boundary.MaskCryptoCall(ref.Key, strings.TrimSpace(strings.TrimRight(src[ref.Line-1], "\r"))), linkserver.KeyLeaf(ref.Key))
		}
		b.Refs = append(b.Refs, s)
	}
	sort.SliceStable(b.Defs, func(i, j int) bool { return b.Defs[i].Key < b.Defs[j].Key })
	withhold(&b, may)
	return b, nil
}

// changed reports whether the files git tracks differ from the commit, or
// git cannot say so.
func changed(root string) bool {
	cmd := exec.Command("git", "-C", root, "status", "--porcelain", "--untracked-files=no", "--ignore-submodules=dirty")
	cmd.Env = trust.GitEnv(root)
	out, err := cmd.Output()
	return err != nil || len(out) > 0
}

// publishedTree opens the checkout for an export. A directory outside git
// has no commit, and no server takes its bundle; it is read for a look at
// what one would hold.
func publishedTree(root string) (tree *boundary.Checkout, published bool, err error) {
	tree, err = boundary.OpenPublished(root)
	if err != nil && !boundary.InGit(root) {
		return boundary.OpenCheckout(root), false, nil
	}
	return tree, true, err
}

// indexed gives the references and declarations of the index in the files
// git tracks. The files of the others are added to untracked.
func indexed(ctx context.Context, r *groveeng.Reader, tree *boundary.Checkout, own *names, untracked map[string]bool) ([]groveeng.ExternalRef, []groveeng.Symbol, error) {
	refs, err := r.AllExternalRefs(ctx)
	if err != nil {
		return nil, nil, err
	}
	syms, err := r.AllSymbols(ctx)
	if err != nil {
		return nil, nil, err
	}
	if own.dir != own.root {
		for i := range refs {
			own.see(refs[i].File)
		}
		for i := range syms {
			own.see(syms[i].FilePath)
		}
		refs = own.drop(refs)
	}
	refs = tracked(refs, func(i int) string { return refs[i].File }, tree, untracked)
	return refs, tracked(syms, func(i int) string { return syms[i].FilePath }, tree, untracked), nil
}

func boundaryRefs(refs []groveeng.ExternalRef) []boundary.Ref {
	out := make([]boundary.Ref, len(refs))
	for i, ref := range refs {
		out[i] = boundary.Ref{Key: ref.Key, File: ref.File, From: ref.From, Line: ref.Line}
	}
	return out
}

// tracked are the records of a list whose file git tracks. The files of the
// others are added to untracked.
func tracked[T any](list []T, file func(i int) string, tree *boundary.Checkout, untracked map[string]bool) []T {
	out := make([]T, 0, len(list))
	for i := range list {
		if f := file(i); tree.Tracked(f) {
			out = append(out, list[i])
		} else {
			untracked[f] = true
		}
	}
	return out
}

// notRead are the documents that were asked for and are no files of the
// repository: a link that leads out of it, an include git does not track.
// untracked is how many files of the index the same goes for.
func notRead(tree *boundary.Checkout, untracked int) []boundary.Gap {
	documents := []string{".yaml", ".yml", ".json", ".raml", ".xsd", ".schema", ".properties", ".proto", ".env", ".conf"}
	tree.CheckLinks(documents...)
	var out []boundary.Gap
	for file, why := range tree.Refused() {
		if !slices.ContainsFunc(documents, func(e string) bool { return strings.HasSuffix(strings.ToLower(file), e) }) {
			continue
		}
		out = append(out, boundary.Gap{File: file, Line: 1, Why: "not read: " + why.Error()})
	}
	if untracked > 0 {
		out = append(out, boundary.Gap{File: ".", Line: 1, Why: fmt.Sprintf("%d file(s) of the index are not tracked by git, so they are not in this upload", untracked)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out
}

// readSettings gives the calls made through a setting the address the
// repository's files give it, and reads its service map, when it has one.
func readSettings(found *boundary.Result, tree *boundary.Checkout, read func(string) []string) {
	settings := boundary.Settings(boundary.SettingFiles(tree), read)
	found.ApplySettings(settings)
	if lines := read(boundary.ServiceMapFile); lines != nil {
		entries, mapped, gaps := boundary.ServiceMap(lines)
		found.Map, found.Settings, found.Gaps = entries, append(found.Settings, mapped...), append(found.Gaps, gaps...)
	}
}

// BoundaryInherited is what the index holds of a symbol's inherited
// mappings, for the boundary extractors.
func BoundaryInherited(list []groveeng.InheritedMapping) []boundary.Inherited {
	var out []boundary.Inherited
	for _, m := range list {
		out = append(out, boundary.Inherited{Owner: m.Owner, Member: m.Member, Annotations: m.Annotations})
	}
	return out
}

// AddForwards records the rules of a gateway, each under its public path and
// under the service it leads to, and returns how many.
func AddForwards(b *linkserver.Bundle, list []boundary.Forward, read func(file string) []string) (n int) {
	for _, f := range list {
		if n == linkserver.MaxForwards {
			break
		}
		n++
		text := ""
		if codeFile(f.File) {
			// A route in a deployment file is described by its name; the
			// line may hold more (uri: http://user:password@orders).
			text = lineText(read, f.File, f.Line)
		}
		public, inside := f.From, f.To
		if f.Rest {
			public, inside = strings.TrimRight(public, "/")+"/**", strings.TrimRight(inside, "/")+"/**"
		}
		d := linkserver.Def{Key: boundary.GatewayKey(f.GatewayPrefix()), Kind: "http-forward", Name: public + " -> " + f.Target + " " + inside, Signature: text,
			File: f.File, Line: f.Line, Via: f.Via, Forward: &linkserver.Forward{From: f.From, To: f.To, Rest: f.Rest, Methods: f.Methods, Target: f.Target, Hosts: f.Hosts, Some: f.Some}}
		b.Defs = append(b.Defs, d)
		if name := boundary.ServiceName(f.Target); name != "" {
			d.Key = boundary.GatewayToKey(name)
			b.Defs = append(b.Defs, d)
		}
	}
	return n
}

// addBoundaries records what the boundary extraction found: a served route
// as a declaration under its boundary key, a call as a reference to it.
func addBoundaries(b *linkserver.Bundle, res boundary.Result, read func(file string) []string) {
	if len(res.Endpoints) == 0 && len(res.Gaps) == 0 && len(res.Forwards) == 0 && len(res.Settings) == 0 && len(res.Map) == 0 {
		return
	}
	sum := &linkserver.BoundarySummary{GapCount: len(res.Gaps)}
	own := res.OwnCalls()
	for _, e := range res.Endpoints {
		text := ""
		if src := read(e.File); e.Line >= 1 && e.Line <= len(src) {
			text = linkserver.CleanLine(strings.TrimSpace(strings.TrimRight(src[e.Line-1], "\r")), "")
		}
		grpc := strings.HasPrefix(e.Key, "grpc:")
		message := boundary.IsNamedKey(e.Key)
		switch {
		case boundary.IsTableKey(e.Key):
			sum.Tables++
		case boundary.IsProgramKey(e.Key):
			sum.Programs++
		case message:
			sum.Messages++
		}
		if e.Role == boundary.Serves {
			if e.Service == "" && boundary.NamedByDirectory(e.Framework) {
				e.Service = boundary.ServiceName(b.Repo[strings.LastIndexByte(b.Repo, '/')+1:])
			}
			if e.Service == "" && e.Called == "" && !grpc && !message {
				e.Called = boundary.ServiceName(b.Repo[strings.LastIndexByte(b.Repo, '/')+1:])
			}
			if !message {
				sum.Serves++
			}
			d := linkserver.Def{Key: e.Key, Kind: "http-route", Name: e.Method + " " + e.Path, Signature: text,
				File: e.File, Line: e.Line, Symbol: e.Symbol, Via: e.Framework, Service: e.Service, Called: e.Called}
			if e.Service != "" {
				d.Called = ""
			}
			if d.Symbol == "" && e.From != "" && !e.Inline {
				d.Symbol = "#" + e.From // no key across repositories, but a name
			}
			for _, o := range e.Reaches {
				d.Reaches = append(d.Reaches, linkserver.Reach{Key: boundary.MaskKey(o.Target, o.Key), Target: o.Target, File: o.File, Line: o.Line, Own: o.Own, Path: o.Path, Setting: o.Setting, SetIn: o.SetIn})
			}
			d.MoreReaches, d.MoreTables = e.MoreReaches, e.MoreTables
			if message {
				d.Kind, d.Name = "message-consumer", e.Path
				if boundary.IsTableKey(e.Key) {
					d.Kind, d.Service = "table", e.Target // which database, when known
				} else if boundary.IsProgramKey(e.Key) {
					d.Kind = "program"
				}
			}
			if grpc {
				// The name is the method as the contract names it, with
				// its package when the .proto is in the repository.
				d.Kind, d.Name = "grpc-method", e.Path
				if e.Contract != "" {
					d.Name = e.Contract + "/" + e.Method
				}
			}
			if s := e.Shape; s != nil {
				d.Request, d.Response = s.Request, s.Response
				for _, t := range s.Types {
					d.Types = append(d.Types, linkserver.DefType{Name: t.Name, Fields: t.Fields, More: t.MoreFields})
					d.MoreTypes += t.MoreTypes
				}
			}
			b.Defs = append(b.Defs, d)
			continue
		}
		if !message {
			sum.Calls++
		}
		e.Key = boundary.MaskKey(e.Target, e.Key)
		site := linkserver.Site{Key: e.Key, File: e.File, From: e.From, Line: e.Line, Text: text, Test: boundary.IsTestPath(e.File),
			Target: e.Target, Via: e.Framework, Reached: e.ReachedFrom, MoreReached: e.MoreReachedFrom, Own: own(e), Setting: e.Setting, SetIn: e.SetIn}
		b.Refs = append(b.Refs, site)
		if name := boundary.ServiceName(e.Target); name != "" && !grpc && !message {
			site.Key, site.Route = boundary.ServiceKey(name), e.Key
			b.Refs = append(b.Refs, site)
		}
		if name, ok := boundary.SettingOf(e.Target); ok && !grpc && !message && !site.Test {
			site.Key, site.Route = boundary.CallBySettingKey(name), e.Key
			b.Refs = append(b.Refs, site)
		}
		if host, ok := boundary.PublicHost(e.Target); ok && !grpc && !message && !site.Test {
			site.Key, site.Route = boundary.CallByHostKey(host), e.Key
			b.Refs = append(b.Refs, site)
		}
	}
	for _, svc := range res.Services {
		text := lineText(read, svc.File, svc.Line)
		sum.Services = append(sum.Services, svc.Name)
		b.Defs = append(b.Defs, linkserver.Def{Key: boundary.ServiceKey(svc.Name), Kind: "http-service", Name: svc.Name, Signature: text,
			File: svc.File, Line: svc.Line, Via: "spring-boot"})
	}
	gaps := res.Gaps
	beyond := func(file string, line, n, most int, what string) {
		gaps = append([]boundary.Gap{{File: file, Line: line, Why: fmt.Sprintf("%d %s from here on are not recorded: there is room for %d", n-most, what, most)}}, gaps...)
	}
	sum.Forwards = AddForwards(b, res.Forwards, read)
	if n := len(res.Forwards); n > linkserver.MaxForwards {
		beyond(res.Forwards[linkserver.MaxForwards].File, res.Forwards[linkserver.MaxForwards].Line, n, linkserver.MaxForwards, "gateway rules")
	}
	if n := len(res.Settings); n > linkserver.MaxSettings {
		beyond(res.Settings[linkserver.MaxSettings].File, res.Settings[linkserver.MaxSettings].Line, n, linkserver.MaxSettings, "addresses in settings")
	}
	if n := len(res.Map); n > linkserver.MaxMapped {
		beyond(boundary.ServiceMapFile, res.Map[linkserver.MaxMapped].Line, n, linkserver.MaxMapped, "entries of the service map")
	}
	for _, x := range res.Settings {
		if sum.Settings == linkserver.MaxSettings {
			break
		}
		sum.Settings++
		// The address, and not the line it is on: the line may hold more.
		d := linkserver.Def{Key: boundary.SettingKey(x.Name), Kind: "setting", Name: x.Name, File: x.File, Line: x.Line, Via: x.Via,
			Setting: &linkserver.SettingValue{Host: strings.ToLower(x.Host), Path: x.Path, Workload: x.Workload}}
		b.Defs = append(b.Defs, d)
		// By the service it leads to, or by the host, for a service map.
		name := boundary.ServiceOfHost(x.Host)
		if name == "" {
			name = x.Host
		}
		d.Key = boundary.SettingToKey(name)
		b.Defs = append(b.Defs, d)
	}
	for _, m := range res.Map {
		if sum.Mapped == linkserver.MaxMapped {
			break
		}
		sum.Mapped++
		b.Defs = append(b.Defs, linkserver.Def{Key: m.Key, Kind: "map", Name: m.Name, Service: m.To, File: boundary.ServiceMapFile, Line: m.Line, Via: boundary.ServiceMapVia})
	}
	seen := map[boundary.Gap]bool{} // two extractors may skip one file
	sum.GapCount = 0
	for _, g := range gaps {
		if seen[g] {
			continue
		}
		seen[g] = true
		if sum.GapCount++; len(sum.Gaps) == linkserver.MaxBoundaryGaps {
			continue
		}
		sum.Gaps = append(sum.Gaps, linkserver.BoundaryGap{File: g.File, Line: g.Line, Why: g.Why})
	}
	b.Boundaries = sum
}

// LocalRepoName is the name a checkout uploads under: RepoName of its
// origin remote.
func LocalRepoName(root string) string {
	return RepoName(gitOut(root, "config", "--get", "remote.origin.url"), root)
}

// RepoName turns a git remote URL into host/org/repo, falling back to the
// directory name for a repository with no remote.
func RepoName(remote, root string) string {
	s := strings.TrimSuffix(strings.TrimSpace(remote), ".git")
	if s == "" {
		return filepath.Base(root)
	}
	if rest, ok := strings.CutPrefix(s, "git@"); ok {
		return strings.Replace(rest, ":", "/", 1)
	}
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
		if at := strings.IndexByte(s, '@'); at >= 0 && at < strings.IndexByte(s+"/", '/') {
			s = s[at+1:] // drop user:password@ — never store a credential
		}
	}
	return strings.Trim(s, "/")
}

func gitOut(dir string, args ...string) string {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = trust.GitEnv(dir)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// lineText is a source line as it is uploaded; "" when the file has none.
func lineText(read func(string) []string, file string, line int) string {
	src := read(file)
	if line < 1 || line > len(src) {
		return ""
	}
	return linkserver.CleanLine(strings.TrimSpace(strings.TrimRight(src[line-1], "\r")), "")
}

// codeFile reports whether a gateway's rule is written in code (a Java route
// locator), whose lines are uploaded, and not in a deployment file, whose
// lines are not.
func codeFile(file string) bool {
	switch strings.ToLower(path.Ext(file)) {
	case ".java", ".kt", ".go", ".js", ".ts", ".mjs", ".cjs", ".cs", ".py", ".rs":
		return true
	}
	return false
}
