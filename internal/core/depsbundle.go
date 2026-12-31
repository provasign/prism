package core

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkbundle"
	"github.com/provasign/prism/v2/internal/linkserver"
)

// TrackedAttribution is the dependency attribution a format 2 bundle
// carries (linkbundle.Attributor): the same as `prism deps` gives for the
// index under root, so a server answers with the versions the repository
// builds against without its jars, environments or lockfiles. Files that
// tracked does not accept are left out.
func TrackedAttribution(ctx context.Context, root string, tracked func(file string) bool) (linkbundle.Attribution, error) {
	refs, imports, err := grove.ReadAllExternalRefs(ctx, root)
	if err != nil {
		return linkbundle.Attribution{}, err
	}
	refs = slices.DeleteFunc(refs, func(r grove.ExternalRef) bool { return !tracked(r.File) })
	maps.DeleteFunc(imports, func(file string, _ []string) bool { return !tracked(file) })
	var out linkbundle.Attribution
	cov, _ := depsCoverageOf(ctx, root, imports)
	for _, c := range cov {
		out.Coverage = append(out.Coverage, linkserver.Coverage{Language: c.Language, Files: c.Files, State: c.State, Detail: portableText(c.Detail, root)})
	}
	type siteID struct {
		key, file string
		line, col int
	}
	at := newDepsAttributor(root, imports)
	siteInst := map[siteID]instKey{}
	siteOwn := map[siteID]bool{}
	for _, r := range refs {
		id := siteID{r.Key, r.File, r.Line, r.Col}
		k, _, own, _ := at.attribute(r)
		if own {
			siteOwn[id] = true
			continue
		}
		siteInst[id] = k
	}
	keys := make([]instKey, 0, len(at.inst))
	for k := range at.inst {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		for _, p := range [][2]string{{a.scope, b.scope}, {a.eco, b.eco}, {a.name, b.name}, {a.version, b.version}, {a.path, b.path}} {
			if p[0] != p[1] {
				return p[0] < p[1]
			}
		}
		return false
	})
	pos := map[instKey]int{}
	for _, k := range keys {
		d := at.inst[k]
		out.Dependencies = append(out.Dependencies, linkserver.Dependency{Scope: portableText(d.Scope, root), Ecosystem: d.Ecosystem,
			Name: portableText(d.Name, root), Version: d.Version, Evidence: d.Evidence, Source: portableText(d.Source, root),
			Path: portableText(d.Path, root), Direct: d.Direct, Dev: d.Dev, Local: d.Local, Note: portableText(d.Note, root)})
		pos[k] = len(out.Dependencies)
	}
	out.Site = func(key, file string, line, col int) (int, bool) {
		id := siteID{key, file, line, col}
		if siteOwn[id] {
			return 0, true
		}
		if k, ok := siteInst[id]; ok {
			return pos[k], false
		}
		return 0, false
	}
	return out, nil
}

// FormatServerDeps renders a link server's answer to `prism deps --symbol`:
// per repository, the version its sites use (format 2) or, for an older
// upload, its declared requirement only.
func FormatServerDeps(key, server string, resp linkserver.ConsumersResponse) string {
	var b strings.Builder
	fmt.Fprintf(&b, "// %s across repositories uploaded to %s: %d of %d searched reference it\n", key, server, len(resp.Repos), resp.Searched)
	if n := resp.Unreadable - resp.Damaged; n > 0 {
		fmt.Fprintf(&b, "// %d repositories were not searched: this credential may not read them\n", n)
	}
	if resp.Damaged > 0 {
		fmt.Fprintf(&b, "// %d repositories were not searched: the server has lost their upload; push them again\n", resp.Damaged)
	}
	for _, r := range resp.Repos {
		head := fmt.Sprintf("%s@%s", r.Repo, shortHash(r.SHA))
		if r.Ref != "" {
			head += " (" + r.Ref + ")"
		}
		if r.Index != nil && r.Index.Stale {
			head += ", index from " + shortHash(r.Index.Head) + ", not the uploaded commit"
		}
		fmt.Fprintln(&b, head)
		if len(r.Dependencies) == 0 {
			if r.Requires != "" {
				fmt.Fprintf(&b, "  requires %s (declared; uploaded before versions were recorded)\n", r.Requires)
			} else {
				fmt.Fprintln(&b, "  version not recorded (uploaded before versions were recorded)")
			}
		}
		for _, s := range r.Sites {
			line := fmt.Sprintf("  %s:%d", s.File, s.Line)
			if s.From != "" {
				line += "  " + s.From
			}
			switch {
			case s.Own:
				line += "  [its own code]"
			case s.Dep > 0 && s.Dep <= len(r.Dependencies):
				d := r.Dependencies[s.Dep-1]
				v := strings.TrimSpace(d.Name + " " + d.Version)
				if d.Local {
					v += ", local"
				}
				line += "  [" + v + ", " + d.Evidence + "]"
			case len(r.Dependencies) > 0:
				line += "  [unattributed]"
			}
			fmt.Fprintln(&b, line)
		}
	}
	return b.String()
}

func shortHash(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// absPath matches an absolute filesystem path in free text, at the start
// or after a space or opening punctuation: /a/b, C:\a\b, ~/a, file:///a.
var absPath = regexp.MustCompile(`(^|[\s(\[='"])((?:file://)?(?:/[^\s,;()\[\]'"]+|[A-Za-z]:\\[^\s,;()\[\]'"]+|~/[^\s,;()\[\]'"]+))`)

// portableText keeps a machine-local path out of what a bundle uploads: a
// path inside root becomes repo-relative, any other absolute path "a local
// path". Grove builds its notes without paths; this holds for text it
// may add later.
func portableText(s, root string) string {
	if s == "" {
		return s
	}
	if root != "" {
		s = strings.ReplaceAll(s, filepath.ToSlash(root)+"/", "")
		s = strings.ReplaceAll(s, root+string(filepath.Separator), "")
	}
	return absPath.ReplaceAllString(s, "${1}a local path")
}
