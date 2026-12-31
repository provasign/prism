package linkbundle

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/provasign/grove/pkg/grove"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/linkserver"
)

// names gives what a repository calls itself and what it requires, from the
// build files git tracks. A package.json somebody keeps for themselves would
// otherwise name the package of every file below it.
type names struct {
	root string
	dir  string // holds the tracked build files alone; root when there is no list
	tmp  string // the directory dir is in, made for it
	// outside is how much the build files refer to that is not the
	// repository's: files that git does not track, builds elsewhere.
	outside int
	grove.Manifests
	// private are the packages that only untracked build files name, as a
	// key begins with them: "npm:name#".
	private map[string]bool
	files   map[string]bool // the directories they were found for
	tree    *boundary.Checkout
	plain   map[string]bool // the source files that are where git has them
}

// buildFile: the files a package's name, version or requirements are read
// from, and those that say where to look for them.
var buildFile = regexp.MustCompile(`^(?:go\.(?:mod|work)|package\.json|composer\.json|Cargo\.toml|py(?:project|lock.*)\.toml|Pipfile|setup\.(?:py|cfg)|.*requirements.*\.txt|pom\.xml|.*\.gradle(?:\.kts)?|gradle\.properties|.*\.versions\.toml|.*\.csproj)$`)

// namesOf reads the build files of a checkout. Only the tracked ones count
// when the checkout is read for an upload. close removes what it made.
func namesOf(root string, tree *boundary.Checkout, published bool) (*names, error) {
	n := &names{root: root, dir: root, private: map[string]bool{}, files: map[string]bool{}, tree: tree, plain: map[string]bool{}}
	if published {
		if err := n.copyBuildFiles(); err != nil {
			n.close()
			return nil, err
		}
	}
	n.Manifests = grove.ScanManifests(n.dir)
	if published {
		n.localAsSaid()
	}
	return n, nil
}

// copyBuildFiles puts the tracked build files in a directory of their own.
// It has the name of the checkout: Gradle names a project after it. What a
// file says of a place outside the repository is not in its copy, so that
// nothing there is read: what is found depends on the tracked files alone,
// and is the same on every machine.
func (n *names) copyBuildFiles() error {
	tmp, err := os.MkdirTemp("", "prism-names-")
	if err != nil {
		return err
	}
	base := filepath.Base(filepath.Clean(n.root))
	if base == "." || base == string(filepath.Separator) {
		base = "repository"
	}
	n.tmp, n.dir = tmp, filepath.Join(tmp, base)
	if err := os.Mkdir(n.dir, 0o700); err != nil {
		return err
	}
	text := map[string][]byte{}
	for _, f := range n.tree.Files("") {
		if !buildFile.MatchString(path.Base(f)) {
			continue
		}
		if data, err := n.tree.ReadFile(f); err == nil { // the gap of a file that is not read says so
			text[f] = asUTF8(data)
		}
	}
	pip := n.pipFiles(text)
	for f, data := range text {
		data = n.inside(f, data, pip[f])
		to := filepath.Join(n.dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(to, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// pipFiles finds the files that pip reads: those with its name, and those
// they include, which text gets too. For each it gives the directories that a
// path in it may be meant from: its own, and that of a file that includes it.
func (n *names) pipFiles(text map[string][]byte) map[string][]string {
	type ask struct{ file, from string }
	var asks []ask
	for f := range text {
		if pipFile.MatchString(path.Base(f)) {
			asks = append(asks, ask{f, path.Dir(f)})
		}
	}
	slices.SortFunc(asks, func(a, b ask) int { return strings.Compare(a.file, b.file) })
	from := map[string][]string{}
	lacks := map[string]bool{}
	for i := 0; i < len(asks); i++ {
		f, by := asks[i].file, asks[i].from
		if slices.Contains(from[f], by) || lacks[f] {
			continue
		}
		if text[f] == nil {
			data, err := []byte(nil), error(nil)
			if n.tree.Tracked(f) {
				data, err = n.tree.ReadFile(f)
			}
			if data == nil || err != nil {
				lacks[f] = true
				if err == nil {
					n.outside++
				}
				continue
			}
			text[f] = asUTF8(data)
		}
		if from[f] == nil && by != path.Dir(f) {
			from[f] = []string{path.Dir(f)}
		}
		from[f] = append(from[f], by)
		for _, m := range pipInclude.FindAllSubmatch(pipJoined.ReplaceAll(text[f], []byte(" ")), -1) {
			to := strings.Trim(string(m[1]), `"'`)
			if strings.Contains(to, "://") {
				continue
			}
			if to = filepath.ToSlash(to); !path.IsAbs(to) {
				to = path.Join(path.Dir(f), to)
			}
			asks = append(asks, ask{to, by})
		}
	}
	return from
}

// inside leaves out what a build file says of places outside the repository.
// A file can be read as more than one kind: what pip includes may be the
// settings of a Gradle build. So every rule that can apply does, and again
// until nothing changes, as what one takes out may join what is around it.
func (n *names) inside(f string, data []byte, pip []string) []byte {
	if pip != nil {
		data = pipJoined.ReplaceAll(data, []byte(" "))
	}
	for {
		was := len(data)
		if pip != nil {
			data = n.pipInside(data, pip)
		}
		if gradleSettings.MatchString(path.Base(f)) {
			data = gradleBuild.ReplaceAllFunc(data, func(b []byte) []byte {
				if !leadsOut(path.Dir(f), string(gradleBuild.FindSubmatch(b)[1])) {
					return b
				}
				n.outside++
				return nil
			})
		}
		if len(data) == was {
			return data
		}
	}
}

var (
	gradleSettings = regexp.MustCompile(`^settings\.gradle(?:\.kts)?$`)
	// gradleBuild: includeBuild("../lib"), another build used in place of
	// the package it makes.
	gradleBuild = regexp.MustCompile(`includeBuild\s*\(?\s*["']([^"']+)["']`)
	pipFile     = regexp.MustCompile(`requirements.*\.txt$`)
	// pipInclude: -r base.txt, --requirement=base.txt, -c limits.txt
	pipInclude = regexp.MustCompile(`(?m)^[ \t]*(?:-[rc][ \t]*|--(?:requirement|constraint)[ \t=][ \t]*)([^\s#]+)`)
	pipJoined  = regexp.MustCompile(`\\\r?\n`)
	pipComment = regexp.MustCompile(`(?:^|\s+)#.*$`)
	pipOwn     = regexp.MustCompile(`^(?:-e|--editable[ =])\s*`)
	pipNamed   = regexp.MustCompile(`^[A-Za-z0-9][\w.-]*\s*(?:\[[^\]]*\])?\s*@|[#&]egg=[A-Za-z0-9]`)
)

// pipInside leaves out the lines that install a directory outside the
// repository without its name: pip reads that there. from are the
// directories a path may be meant from.
func (n *names) pipInside(data []byte, from []string) []byte {
	lines := strings.Split(string(data), "\n")
	for i, l := range lines {
		l = strings.TrimSpace(pipComment.ReplaceAllString(strings.TrimRight(l, "\r"), ""))
		at := pipOwn.ReplaceAllString(l, "")
		if at == "" || at == l && strings.HasPrefix(l, "-") || pipNamed.MatchString(at) {
			continue
		}
		at, _, _ = strings.Cut(at, " ;")
		at = strings.TrimPrefix(strings.TrimPrefix(at, "file://"), "file:")
		if strings.Contains(at, "://") || strings.HasPrefix(at, "git+") {
			continue
		}
		if slices.ContainsFunc(from, func(dir string) bool { return leadsOut(dir, at) }) {
			n.outside++
			lines[i] = ""
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

var windowsPath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// leadsOut reports whether a path said in directory dir of the repository
// leads out of it, or is one of this machine.
func leadsOut(dir, to string) bool {
	to = strings.ReplaceAll(to, `\`, "/")
	if path.IsAbs(to) || windowsPath.MatchString(to) || strings.HasPrefix(to, "~") {
		return true
	}
	to = path.Join(dir, to)
	return to == ".." || strings.HasPrefix(to, "../")
}

// localAsSaid keeps the mark for a package that is built from a directory
// outside the repository only where the line that requires it says so.
// Composer's path repositories and a go.work name a directory alone: which
// package it holds is said there.
func (n *names) localAsSaid() {
	for i := range n.Requires {
		r := &n.Requires[i]
		if r.LocalPath == "" || within(n.dir, r.LocalPath) {
			continue
		}
		if r.Ecosystem == "composer" || r.Ecosystem == "go" && !strings.Contains(r.Evidence, "go.mod:") {
			r.LocalPath = ""
		}
	}
}

func within(dir, file string) bool {
	rel, err := filepath.Rel(dir, file)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// asUTF8 is what Grove makes of a file somebody saved as UTF-16.
func asUTF8(data []byte) []byte {
	if rest, ok := bytes.CutPrefix(data, []byte("\xef\xbb\xbf")); ok {
		return rest
	}
	var order binary.ByteOrder = binary.LittleEndian
	switch {
	case len(data)%2 != 0:
		return data
	case bytes.HasPrefix(data, []byte("\xff\xfe")):
	case bytes.HasPrefix(data, []byte("\xfe\xff")):
		order = binary.BigEndian
	default:
		return data
	}
	units := make([]uint16, 0, len(data)/2)
	for i := 2; i < len(data); i += 2 {
		units = append(units, order.Uint16(data[i:]))
	}
	return []byte(string(utf16.Decode(units)))
}

func (n *names) close() {
	if n.tmp != "" {
		os.RemoveAll(n.tmp)
	}
}

// key is the key of a declaration. A language whose keys come from the
// source file alone is read where the file is.
func (n *names) key(s grove.Symbol) (string, bool) {
	if n.from(s.FilePath) == n.root && n.dir != n.root {
		ok, seen := n.plain[s.FilePath]
		if !seen {
			_, err := n.tree.Resolve(s.FilePath)
			ok = err == nil
			n.plain[s.FilePath] = ok
		}
		if !ok {
			return "", false // a link that leads elsewhere by now
		}
	}
	return grove.SymbolKey(n.from(s.FilePath), s)
}

func (n *names) from(file string) string {
	switch strings.ToLower(path.Ext(file)) {
	case ".java", ".kt", ".kts", ".php", ".cs":
		return n.root
	}
	return n.dir
}

// see notes the package a file of the index had when the index was built,
// when only an untracked build file gives it that name.
func (n *names) see(file string) {
	at := path.Dir(file) + path.Ext(file)
	if n.from(file) == n.root || n.files[at] {
		return
	}
	n.files[at] = true
	was, ok := grove.KeyFor(n.root, "", "", file, "x")
	if is, _ := grove.KeyFor(n.dir, "", "", file, "x"); !ok || is == was {
		return
	}
	pkg, _, _ := strings.Cut(was, "#")
	for _, r := range n.Requires {
		eco, name := map[string]string{"go": "go:", "npm": "npm:", "cargo": "rs:"}[r.Ecosystem], r.Name
		if r.Ecosystem == "cargo" {
			name = strings.ReplaceAll(name, "-", "_")
		}
		if eco != "" && (pkg == eco+name || strings.HasPrefix(pkg, eco+name+"/")) {
			return // a tracked build file names it too
		}
	}
	n.private[pkg] = true
}

// drop leaves out the references whose key has a private name in it.
func (n *names) drop(refs []grove.ExternalRef) []grove.ExternalRef {
	if len(n.private) == 0 {
		return refs
	}
	kept := make([]grove.ExternalRef, 0, len(refs))
	for _, r := range refs {
		if pkg, _, _ := strings.Cut(r.Key, "#"); !n.private[pkg] {
			kept = append(kept, r)
		}
	}
	return kept
}

// gap says that untracked build files were there when the index was built.
func (n *names) gap() (out []boundary.Gap) {
	if n.outside > 0 {
		out = append(out, boundary.Gap{File: ".", Line: 1, Why: fmt.Sprintf("%d place(s) that the build files refer to are outside this repository or not tracked by git: what they say is not in this upload", n.outside)})
	}
	if len(n.private) == 0 {
		return out
	}
	return append(out, boundary.Gap{File: ".", Line: 1, Why: "a build file that git does not track names a package here: this upload has the names of the tracked ones, and no use of that package"})
}

// attribution runs attr for the tracked files, and leaves out what only
// untracked files say of the dependencies.
func attribution(ctx context.Context, attr Attributor, root string, tree *boundary.Checkout, refs []grove.ExternalRef) (Attribution, error) {
	if attr == nil {
		return Attribution{}, nil
	}
	a, err := attr(ctx, root, tree.Tracked)
	if err != nil || a.Site == nil {
		return a, err
	}
	used := map[int]bool{}
	for _, r := range refs {
		if dep, _ := a.Site(r.Key, r.File, r.Line, r.Col); dep > 0 {
			used[dep] = true
		}
	}
	goModulesAsSaid(a.Dependencies, tree)
	list, at := publishedDependencies(a.Dependencies, used, tree.Tracked)
	site := a.Site
	a.Dependencies = list
	a.Site = func(key, file string, line, col int) (int, bool) {
		dep, own := site(key, file, line, col)
		return at[dep], own
	}
	return a, nil
}

var goVersion = regexp.MustCompile(`(?m)^[ \t]*(?:require[ \t]+)?"?([^\s"]+)"?[ \t]+(v[^\s/]+)`)

// goReplace: example.org/lib v1.0.0 => ../lib
var goReplace = regexp.MustCompile(`(?m)^[ \t]*(?:replace[ \t]+)?"?([^\s"]+)"?(?:[ \t]+v\S+)?[ \t]*=>[ \t]*"?((?:\.{1,2}[\\/]|/|[A-Za-z]:)[^\s"]*)`)

// goInstead: example.org/lib => example.org/fork v1.2.0
var goInstead = regexp.MustCompile(`(?m)^[ \t]*(?:replace[ \t]+)?"?([^\s"]+)"?(?:[ \t]+v\S+)?[ \t]*=>[ \t]*"?[^\s"]+"?[ \t]+(v\S+)`)

// goModulesAsSaid holds the Go modules against the files git tracks. The go
// command also reads the go.mod of a directory next to the repository and a
// go.work above it: a module or a version that only these ask for is not
// this repository's to tell. Such a module loses its source, and
// publishedDependencies leaves it out unless the code uses it. What a note
// says of the go command's list goes too: it differs between machines.
func goModulesAsSaid(list []linkserver.Dependency, tree *boundary.Checkout) {
	type versions struct {
		asked string // in go.mod
		away  bool   // go.mod replaces it by a directory outside
		all   map[string]bool
	}
	said := map[string]map[string]*versions{}
	for i := range list {
		d := &list[i]
		if d.Ecosystem != "go" {
			continue
		}
		work := path.Base(d.Source) == "go.work" && !tree.Tracked(d.Source)
		if work { // of somebody's workspace: what go.mod says counts
			d.Source, d.Path, d.Note, d.Local = path.Join(d.Scope, "go.mod"), "", "", false
		}
		if path.Base(d.Source) != "go.mod" {
			continue
		}
		if strings.Contains(d.Note, "above the repository") || strings.Contains(d.Note, "may be missing") {
			d.Note = ""
		}
		mods, ok := said[d.Source]
		if !ok {
			mods = map[string]*versions{}
			for _, f := range []string{d.Source, strings.TrimSuffix(d.Source, ".mod") + ".sum", "go.work.sum"} {
				data, err := tree.ReadFile(f)
				if err != nil {
					continue
				}
				for _, m := range goVersion.FindAllSubmatch(data, -1) {
					v := mods[string(m[1])]
					if v == nil {
						v = &versions{all: map[string]bool{}}
						mods[string(m[1])] = v
					}
					if v.all[string(m[2])] = true; f == d.Source {
						v.asked = string(m[2])
					}
				}
				for _, m := range goInstead.FindAllSubmatch(data, -1) {
					if v := mods[string(m[1])]; v != nil && f == d.Source {
						v.asked = string(m[2])
						v.all[v.asked] = true
					}
				}
				for _, m := range goReplace.FindAllSubmatch(data, -1) {
					if v := mods[string(m[1])]; v != nil && f == d.Source {
						v.away = leadsOut(path.Dir(f), string(m[2]))
					}
				}
			}
			said[d.Source] = mods
		}
		v := mods[d.Name]
		if work && v != nil && v.away {
			d.Local, d.Note = true, "replaced by a local directory outside the repository"
		}
		switch {
		case d.Version == "" || v != nil && v.all[d.Version]:
		case v != nil && v.asked != "":
			d.Version = v.asked
			if !v.away {
				d.Note = ""
			}
		default:
			d.Version, d.Source, d.Note = "", "", ""
		}
	}
}

// publishedDependencies leaves out the dependencies that only an untracked
// file names and no tracked source uses, and what such a file says besides
// the version. at gives the new place of each, 1-based, 0 for none.
func publishedDependencies(list []linkserver.Dependency, used map[int]bool, tracked func(file string) bool) (out []linkserver.Dependency, at []int) {
	at = make([]int, len(list)+1)
	for i, d := range list {
		if d.Source != "" && !tracked(d.Source) || d.Source == "" && !used[i+1] {
			if !used[i+1] {
				continue
			}
			d.Source, d.Note = "", ""
		}
		out = append(out, d)
		at[i+1] = len(out)
	}
	return out, at
}
