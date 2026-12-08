// Package linkserver holds what a shared Prism link server stores and
// answers: per repository and commit, where that repository references
// symbols other repositories declare, and what it declares itself.
//
// A bundle carries locations, one line of source per reference, and
// declaration signatures. It carries no source bodies: answering "who uses
// this" for repositories that are not on a machine needs no more, and a
// server that never holds bodies is a smaller thing to protect.
package linkserver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	groveeng "github.com/provasign/grove/pkg/grove"
)

// FormatVersion is the bundle format this build writes and the newest one
// a server accepts. 0 is the v1.3.x format, which had no format field.
// 2 is self-contained for versions: the index snapshot it was read from,
// per-language coverage of reference sites, the dependency instances each
// build unit resolves, and which instance each site goes to. A server
// answers 0 and 1 with the declared requirement only.
const FormatVersion = 2

// Bundle is one repository's link data at one commit.
type Bundle struct {
	Format   int                        `json:"format"`
	Repo     string                     `json:"repo"` // stable name: host/org/repo, or the directory name
	SHA      string                     `json:"sha"`
	Ref      string                     `json:"ref,omitempty"` // branch it was exported from
	Dirty    bool                       `json:"dirty,omitempty"`
	Created  string                     `json:"created"`
	Packages []groveeng.ManifestPackage `json:"packages"`
	Requires []Require                  `json:"requires"`
	Refs     []Site                     `json:"refs"`
	Defs     []Def                      `json:"defs"`
	// Format 2.
	Index        *IndexIdentity `json:"index,omitempty"`
	Coverage     []Coverage     `json:"coverage,omitempty"`
	Dependencies []Dependency   `json:"dependencies,omitempty"`
}

// IndexIdentity is the index snapshot a bundle was read from. Head is the
// commit the index was last written at, which can differ from the bundle's
// SHA (the checkout at export) when the refresh failed: Stale says so.
type IndexIdentity struct {
	Head     string `json:"head,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Built    string `json:"built,omitempty"`
	Resolver string `json:"resolver,omitempty"`
	Stale    bool   `json:"stale,omitempty"`
}

// Coverage says, for one language, whether its reference sites into
// dependencies were recorded: complete, partial, import-scoped, absent,
// not-recorded or unsupported, as `prism deps` reports it.
type Coverage struct {
	Language string `json:"language"`
	Files    int    `json:"files"`
	State    string `json:"state"`
	Detail   string `json:"detail,omitempty"`
}

// Dependency is one dependency instance a build unit resolves: portable,
// with no machine-local path (Path is repo-relative, an npm install path).
// Evidence says how the version is known: declared, locked, observed or
// unknown.
type Dependency struct {
	Scope     string `json:"scope,omitempty"`
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	Version   string `json:"version,omitempty"`
	Evidence  string `json:"evidence"`
	Source    string `json:"source,omitempty"`
	Path      string `json:"path,omitempty"`
	Direct    bool   `json:"direct,omitempty"`
	Dev       bool   `json:"dev,omitempty"`
	Local     bool   `json:"local,omitempty"`
	Note      string `json:"note,omitempty"`
}

// Attribution is what a format 2 bundle adds from the dependency analysis.
// Site gives a reference site's dependency instance (1-based into
// Dependencies, 0 for none) and whether it is the repository's own code.
type Attribution struct {
	Coverage     []Coverage
	Dependencies []Dependency
	Site         func(key, file string, line, col int) (dep int, own bool)
}

// Attributor computes the Attribution for the index under root.
type Attributor func(ctx context.Context, root string) (Attribution, error)

// Require is one dependency a repository declares, as uploaded. It is the
// manifest requirement without its machine-local parts: Grove's LocalPath is
// an absolute path on the machine that exported the bundle (a CI runner's
// workspace) and its Evidence line can quote one (a go.work use), so neither
// leaves the machine. Local says only that the dependency was built from a
// local directory, so the version is not what it was built against.
type Require struct {
	Manifest  string `json:"manifest"`
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	Version   string `json:"version,omitempty"`
	Local     bool   `json:"local,omitempty"`
}

// uploadRequires drops the machine-local parts of manifest requirements, and
// go.work co-members the repository does not itself require.
func uploadRequires(reqs []groveeng.ManifestRequire) []Require {
	out := []Require{}
	for _, r := range reqs {
		if r.CoMember {
			continue
		}
		out = append(out, Require{Manifest: r.Manifest, Ecosystem: r.Ecosystem, Name: r.Name,
			Version: r.Version, Local: r.LocalPath != ""})
	}
	return out
}

// Site is one place a repository references another's symbol.
type Site struct {
	Key  string `json:"key"`
	File string `json:"file"`
	From string `json:"from"`
	Line int    `json:"line"`
	Col  int    `json:"col,omitempty"`
	Text string `json:"text,omitempty"`
	Test bool   `json:"test,omitempty"`
	// Format 2: Dep is the 1-based position in the bundle's Dependencies
	// of the instance the site goes to (0: unattributed); Own marks a site
	// into the repository's own code.
	Dep int  `json:"dep,omitempty"`
	Own bool `json:"own,omitempty"`
}

// Def is one symbol a repository declares that others can reference.
type Def struct {
	Key       string `json:"key"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Signature string `json:"signature,omitempty"`
	File      string `json:"file"`
	Line      int    `json:"line"`
}

// Build reads the existing index and manifests under root into a bundle.
// repo and ref override what git reports; both may be empty. It fails when
// root has no index.
func Build(ctx context.Context, root, repo, ref string) (Bundle, error) {
	return BuildAttributed(ctx, root, repo, ref, nil)
}

// BuildAttributed is Build with the dependency attribution of format 2.
// With attr nil the bundle has no coverage, instances or site mapping.
func BuildAttributed(ctx context.Context, root, repo, ref string, attr Attributor) (Bundle, error) {
	r, err := groveeng.OpenReader(root)
	if err != nil {
		return Bundle{}, err
	}
	defer r.Close()
	manifests := groveeng.ScanManifests(root)
	b := Bundle{
		Format: FormatVersion, Repo: repo, Ref: ref, Created: time.Now().UTC().Format(time.RFC3339),
		Packages: manifests.Packages, Requires: uploadRequires(manifests.Requires),
	}
	b.SHA = gitOut(root, "rev-parse", "HEAD")
	if b.Ref == "" {
		b.Ref = gitOut(root, "symbolic-ref", "--quiet", "--short", "HEAD")
	}
	b.Dirty = gitOut(root, "status", "--porcelain", "--untracked-files=no") != ""
	if b.Repo == "" {
		b.Repo = RepoName(gitOut(root, "config", "--get", "remote.origin.url"), root)
	}
	st := r.State(ctx)
	b.Index = &IndexIdentity{Head: st.Head, Ref: st.Ref, Built: st.Finished, Resolver: st.Resolver,
		Stale: st.Head != "" && b.SHA != "" && st.Head != b.SHA}
	var a Attribution
	if attr != nil {
		if a, err = attr(ctx, root); err != nil {
			return Bundle{}, err
		}
		b.Coverage, b.Dependencies = a.Coverage, a.Dependencies
	}
	refs, err := r.AllExternalRefs(ctx)
	if err != nil {
		return Bundle{}, err
	}
	files := map[string][]string{}
	for _, ref := range refs {
		if strings.HasPrefix(ref.Key, "cs:") {
			continue // C# references are not supported (grove.UnsupportedRefKey)
		}
		src, ok := files[ref.File]
		if !ok {
			if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(ref.File))); err == nil {
				src = strings.Split(string(data), "\n")
			}
			files[ref.File] = src
		}
		s := Site{Key: ref.Key, File: ref.File, From: ref.From, Line: ref.Line, Col: ref.Col, Test: isTestPath(ref.File)}
		if a.Site != nil {
			s.Dep, s.Own = a.Site(ref.Key, ref.File, ref.Line, ref.Col)
		}
		if ref.Line >= 1 && ref.Line <= len(src) {
			s.Text = CleanLine(strings.TrimSpace(strings.TrimRight(src[ref.Line-1], "\r")), keyLeaf(ref.Key))
		}
		b.Refs = append(b.Refs, s)
	}
	syms, err := r.AllSymbols(ctx)
	if err != nil {
		return Bundle{}, err
	}
	for _, s := range syms {
		if key, ok := groveeng.SymbolKey(root, s); ok {
			b.Defs = append(b.Defs, Def{Key: key, Kind: string(s.Kind), Name: s.QualifiedName,
				Signature: CleanLine(s.Signature, ""), File: s.FilePath, Line: s.Span.Start})
		}
	}
	sort.SliceStable(b.Defs, func(i, j int) bool { return b.Defs[i].Key < b.Defs[j].Key })
	return b, nil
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

func isTestPath(p string) bool {
	base := strings.ToLower(filepath.Base(p))
	return strings.HasSuffix(base, "_test.go") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") ||
		strings.HasPrefix(base, "test_") || strings.Contains(filepath.ToSlash(p), "/test/") || strings.Contains(filepath.ToSlash(p), "/tests/")
}

func gitOut(dir string, args ...string) string {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
