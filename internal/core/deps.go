package core

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// DepsOptions selects what Deps reports.
type DepsOptions struct {
	// Package narrows the answer to one dependency: a Go module or package
	// path, an npm package, a Maven group:artifact or a Java package.
	Package string
	// Symbol narrows it to one key ("go:example.com/lib#Client.Do").
	Symbol string
	// Sites lists every reference site (with Package or Symbol).
	Sites bool
	// Unused lists direct dependencies with no observed source use.
	Unused bool
	// All lists dependencies with no reference sites too.
	All bool
}

// DepsCoverage says, for one language present in the repository, whether
// its reference sites were recorded.
type DepsCoverage struct {
	Language string `json:"language"`
	Files    int    `json:"files"`
	// State: complete | partial | import-scoped | absent | not-recorded |
	// unsupported.
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// DepsDependency is one dependency as a build unit uses it, with the
// reference sites attributed to it.
type DepsDependency struct {
	Scope     string `json:"scope"`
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
	// Current: what the build files say now, when they changed since the
	// index was built (Version is what the index was built against).
	Current   string `json:"current,omitempty"`
	Sites     int    `json:"sites"`
	TestSites int    `json:"testSites,omitempty"`
	Symbols   int    `json:"symbols"`
}

// DepsSymbol is one referenced key, with its sites per dependency version.
type DepsSymbol struct {
	Key       string         `json:"key"`
	Sites     int            `json:"sites"`
	TestSites int            `json:"testSites,omitempty"`
	Versions  map[string]int `json:"versions"` // "name version" -> sites
}

// DepsSite is one reference site.
type DepsSite struct {
	Key        string `json:"key"`
	File       string `json:"file"`
	Line       int    `json:"line"`
	Col        int    `json:"col,omitempty"`
	From       string `json:"from"`
	Test       bool   `json:"test,omitempty"`
	Dependency string `json:"dependency"` // "name version", or "" when unattributed
	Ecosystem  string `json:"ecosystem,omitempty"`
	Evidence   string `json:"evidence"`
}

// DepsReport is the answer of `prism deps`.
type DepsReport struct {
	Coverage     []DepsCoverage   `json:"coverage"`
	Dependencies []DepsDependency `json:"dependencies"`
	Symbols      []DepsSymbol     `json:"symbols,omitempty"`
	Sites        []DepsSite       `json:"sites,omitempty"`
	Unused       []DepsDependency `json:"unused,omitempty"`
	UnusedNote   string           `json:"unusedNote,omitempty"`
	// JavaClasspath: why the Java pass had no or a partial classpath.
	JavaClasspath string `json:"javaClasspath,omitempty"`
	// OwnSites: reference sites into the repository's own code, not a
	// dependency: a Java type it defines (javac took it from an installed
	// build of the repository, or did not resolve it, often a class
	// generated at build time); a Kotlin package, C# or PHP namespace it
	// declares; a Rust crate it builds.
	OwnSites int    `json:"ownSites,omitempty"`
	Missing  string `json:"missing,omitempty"`
}

// depsLanguage maps a file extension to the language row of the coverage
// table and the compiler pass that records its reference sites.
var depsLanguage = map[string][2]string{
	".go": {"go", "go"}, ".java": {"java", "java"},
	".ts": {"typescript", "js-ts"}, ".tsx": {"typescript", "js-ts"}, ".mts": {"typescript", "js-ts"}, ".cts": {"typescript", "js-ts"},
	".js": {"javascript", "js-ts"}, ".jsx": {"javascript", "js-ts"}, ".mjs": {"javascript", "js-ts"}, ".cjs": {"javascript", "js-ts"},
	".py": {"python", "python"}, ".pyi": {"python", "python"},
	".kt": {"kotlin", "kotlin"}, ".kts": {"kotlin", "kotlin"}, ".rs": {"rust", "import"}, ".cs": {"csharp", "unsupported"}, ".php": {"php", "import"},
	".swift": {"swift", ""}, ".c": {"c", ""}, ".h": {"c", ""}, ".cc": {"cpp", ""}, ".cpp": {"cpp", ""}, ".hpp": {"cpp", ""},
	".m": {"objective-c", ""}, ".mm": {"objective-c", ""},
}

// Deps answers `prism deps` from the existing index under root.
func Deps(ctx context.Context, root string, opts DepsOptions) (DepsReport, error) {
	var rep DepsReport
	refs, imports, err := grove.ReadAllExternalRefs(ctx, root)
	if err != nil {
		return rep, err
	}
	var javaNote string
	rep.Coverage, javaNote = depsCoverageOf(ctx, root, imports)
	rep.JavaClasspath = javaNote

	at := newDepsAttributor(root, imports)
	inst := at.inst
	instKeys := map[instKey]map[string]bool{}
	symbols := map[string]*DepsSymbol{}
	for _, r := range refs {
		k, ok, isOwn, count := at.attribute(r)
		if isOwn {
			if count {
				rep.OwnSites++
			}
			continue
		}
		if !depsMatches(opts, r.Key, inst[k]) {
			continue
		}
		test := isTestFilePath(r.File)
		inst[k].Sites++
		if test {
			inst[k].TestSites++
		}
		if instKeys[k] == nil {
			instKeys[k] = map[string]bool{}
		}
		instKeys[k][r.Key] = true
		label := strings.TrimSpace(inst[k].Name + " " + inst[k].Version)
		if !ok {
			label = ""
		}
		if opts.Package != "" || opts.Symbol != "" {
			s := symbols[r.Key]
			if s == nil {
				s = &DepsSymbol{Key: r.Key, Versions: map[string]int{}}
				symbols[r.Key] = s
			}
			s.Sites++
			if test {
				s.TestSites++
			}
			v := label
			if v == "" {
				v = "unattributed"
			}
			s.Versions[v]++
			if opts.Sites || opts.Symbol != "" {
				rep.Sites = append(rep.Sites, DepsSite{Key: r.Key, File: r.File, Line: r.Line, Col: r.Col, From: r.From,
					Test: test, Dependency: label, Ecosystem: inst[k].Ecosystem, Evidence: inst[k].Evidence})
			}
		}
	}
	rep.Dependencies = depsListed(inst, instKeys, opts)
	for _, s := range symbols {
		rep.Symbols = append(rep.Symbols, *s)
	}
	sort.Slice(rep.Symbols, func(i, j int) bool {
		if rep.Symbols[i].Sites != rep.Symbols[j].Sites {
			return rep.Symbols[i].Sites > rep.Symbols[j].Sites
		}
		return rep.Symbols[i].Key < rep.Symbols[j].Key
	})
	sort.SliceStable(rep.Sites, func(i, j int) bool {
		a, b := rep.Sites[i], rep.Sites[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	if (opts.Package != "" || opts.Symbol != "") && len(rep.Dependencies) == 0 && len(rep.Symbols) == 0 {
		what := opts.Package
		if what == "" {
			what = opts.Symbol
		}
		rep.Missing = what
	}
	if opts.Unused {
		rep.Unused, rep.UnusedNote = depsUnused(rep.Dependencies, imports)
	}
	return rep, nil
}

type instKey struct{ scope, eco, name, version, path string }

// depsListed picks the dependencies to show: those with sites; with a
// filter, the one named; otherwise direct Go modules and top-level npm
// packages too, or every one with opts.All.
func depsListed(inst map[instKey]*DepsDependency, instKeys map[instKey]map[string]bool, opts DepsOptions) []DepsDependency {
	var out []DepsDependency
	for k, d := range inst {
		d.Symbols = len(instKeys[k])
		filtered := opts.Package != "" || opts.Symbol != ""
		switch {
		case d.Sites > 0:
		case filtered:
			if !depsNameMatches(opts.Package, d) {
				continue
			}
		case opts.All:
		case d.Direct && (d.Ecosystem == "go" || d.Path == "node_modules/"+d.Name):
		default:
			continue
		}
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Scope != b.Scope {
			return a.Scope < b.Scope
		}
		if a.Ecosystem != b.Ecosystem {
			return a.Ecosystem < b.Ecosystem
		}
		if a.Sites != b.Sites {
			return a.Sites > b.Sites
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Version < b.Version
	})
	return out
}

// pythonOwnModules: the top-level module names the repository itself
// provides: every indexed .py file's name and every directory on a .py
// file's path.
func pythonOwnModules(files map[string][]string) map[string]bool {
	own := map[string]bool{}
	for f := range files {
		if !strings.HasSuffix(f, ".py") && !strings.HasSuffix(f, ".pyi") {
			continue
		}
		parts := strings.Split(f, "/")
		for _, d := range parts[:len(parts)-1] {
			own[d] = true
		}
		base := parts[len(parts)-1]
		own[strings.TrimSuffix(strings.TrimSuffix(base, ".pyi"), ".py")] = true
	}
	return own
}

// javaOwnPackageDirs: every directory holding an indexed .java file, and
// each of its suffixes ("src/main/java/com/acme" gives "com/acme" too), so
// a package path can be looked up whatever the source root.
func javaOwnPackageDirs(files map[string][]string) map[string]bool {
	own := map[string]bool{}
	for f := range files {
		if !strings.HasSuffix(f, ".java") {
			continue
		}
		dir := path.Dir(f)
		for d := dir; d != "." && d != "/"; {
			own[d] = true
			_, rest, ok := strings.Cut(d, "/")
			if !ok {
				break
			}
			d = rest
		}
	}
	return own
}

// javaOwnTypeNames: the dotted name of every indexed .java file and each
// of its suffixes ("src/main/java/com/acme/Foo.java" gives
// "com.acme.Foo", ..., "Foo"), so a type can be matched whatever the
// source root.
func javaOwnTypeNames(files map[string][]string) map[string]bool {
	own := map[string]bool{}
	for f := range files {
		name, ok := strings.CutSuffix(f, ".java")
		if !ok || strings.HasSuffix(name, "package-info") || strings.HasSuffix(name, "module-info") {
			continue
		}
		parts := strings.Split(name, "/")
		for i := range parts {
			own[strings.Join(parts[i:], ".")] = true
		}
	}
	return own
}

// javaOwnType: the top-level type of a "jvm:p#T" key is one the repository
// defines. When javac did not resolve a name, the recorder can put the type
// in the package part ("p.T#member", or "T#member" for a simple name), so
// the package itself is also tried, but a dotted package only when its
// last part is capitalized like a type.
func javaOwnType(top string, own map[string]bool) bool {
	pkg, typ, _ := strings.Cut(strings.TrimPrefix(top, "jvm:"), "#")
	if typ != "" && own[strings.TrimPrefix(pkg+"."+typ, ".")] && strings.Contains(pkg, ".") {
		return true
	}
	last := pkg[strings.LastIndex(pkg, ".")+1:]
	return last != "" && last[0] >= 'A' && last[0] <= 'Z' && own[pkg]
}

// javaTopKey reduces a jvm key to its package and top-level type, which
// decides the classpath entry.
func javaTopKey(key string) string {
	pkg, typ, _ := strings.Cut(key, "#")
	top, _, _ := strings.Cut(typ, ".")
	return pkg + "#" + top
}

func keyEcosystemPackage(key string) (string, string) {
	eco, rest, _ := strings.Cut(key, ":")
	pkg, _, _ := strings.Cut(rest, "#")
	switch eco {
	case "jvm":
		eco = "maven"
	case "py":
		eco = "pypi"
	case "rs":
		eco = "cargo"
	case "php":
		eco = "composer"
	case "cs":
		eco = "nuget"
	}
	return eco, pkg
}

// depsCoverageOf is the per-language coverage of the index under root,
// and the Java classpath note when the record has one.
func depsCoverageOf(ctx context.Context, root string, imports map[string][]string) ([]DepsCoverage, string) {
	state, _ := grove.ReadIndexState(ctx, root)
	complete := map[string]bool{}
	for _, a := range state.NativeComplete {
		complete[a] = true
	}
	_, javaNote, javaRecorded := grove.JavaClasspath(root)
	if !javaRecorded {
		javaNote = ""
	}
	cov := javaNote
	if cov == "" {
		cov = javacErrorsNote(grove.JavaCompileErrors(root))
	}
	out := depsCoverage(imports, complete, cov, javaRecorded)
	markNotInstalled(root, out, imports)
	return out, javaNote
}

// depsAttributor attributes reference sites to the dependency instances
// the build units resolve.
type depsAttributor struct {
	root      string
	deps      []grove.ResolvedDependency
	own       depsOwn
	inst      map[instKey]*DepsDependency
	javaCache map[string]grove.ResolvedDependency
	javaFound map[string]bool
}

func newDepsAttributor(root string, imports map[string][]string) *depsAttributor {
	a := &depsAttributor{root: root, deps: grove.ResolvedDependencies(root), own: newDepsOwn(root, imports),
		inst: map[instKey]*DepsDependency{}, javaCache: map[string]grove.ResolvedDependency{}, javaFound: map[string]bool{}}
	for _, d := range a.deps {
		k := instKey{d.Scope, d.Ecosystem, d.Name, d.Version, d.Path}
		a.inst[k] = &DepsDependency{Scope: d.Scope, Ecosystem: d.Ecosystem, Name: d.Name, Version: d.Version,
			Evidence: d.Evidence, Source: d.Source, Path: d.Path, Direct: d.Direct, Dev: d.Dev, Local: d.Local, Note: d.Note, Current: d.Current}
	}
	return a
}

// attribute gives the instance r goes to (ok false: unattributed, an
// "unknown" instance named after the key's package), or says r is the
// repository's own code (count: whether it is counted on the own line).
func (a *depsAttributor) attribute(r grove.ExternalRef) (k instKey, ok, own, count bool) {
	if isOwn, c := a.own.known(r.Key); isOwn {
		return instKey{}, false, true, c
	}
	var d grove.ResolvedDependency
	if strings.HasPrefix(r.Key, "jvm:") {
		top := javaTopKey(r.Key)
		// The build context (module, source set) follows the file's
		// directory.
		ck := top + "\x00" + path.Dir(r.File)
		if _, seen := a.javaCache[ck]; !seen {
			a.javaCache[ck], a.javaFound[ck] = grove.DependencyOf(a.root, a.deps, r.File, top)
		}
		d, ok = a.javaCache[ck], a.javaFound[ck]
	} else {
		d, ok = grove.DependencyOfRef(a.root, a.deps, r)
	}
	if !ok && a.own.unresolved(r.Key) {
		return instKey{}, false, true, true
	}
	if ok {
		k = instKey{d.Scope, d.Ecosystem, d.Name, d.Version, d.Path}
		if a.inst[k] == nil {
			a.inst[k] = &DepsDependency{Scope: d.Scope, Ecosystem: d.Ecosystem, Name: d.Name, Version: d.Version,
				Evidence: d.Evidence, Source: d.Source, Path: d.Path, Local: d.Local, Note: d.Note, Current: d.Current}
		}
		return k, true, false, false
	}
	eco, pkg := keyEcosystemPackage(r.Key)
	k = instKey{"", eco, pkg, "", ""}
	if a.inst[k] == nil {
		a.inst[k] = &DepsDependency{Ecosystem: eco, Name: pkg, Evidence: "unknown",
			Note: "no lockfile entry or classpath entry provides it"}
	}
	return k, false, false, false
}

// depsOwn tells the repository's own code from a dependency's.
type depsOwn struct {
	py, javaDirs, javaTypes, ns, rustMods map[string]bool
	goMods                                []string // the repository's own Go module paths
}

func newDepsOwn(root string, imports map[string][]string) depsOwn {
	o := depsOwn{py: pythonOwnModules(imports), javaDirs: javaOwnPackageDirs(imports), javaTypes: javaOwnTypeNames(imports),
		ns: ownNamespaces(root, imports), rustMods: rustModuleNames(imports)}
	for _, p := range grove.ManifestPackages(root) {
		if p.Ecosystem == "go" && p.Name != "" {
			o.goMods = append(o.goMods, p.Name)
		}
	}
	return o
}

// known: key names the repository's own code before any lookup; count is
// false for Python, whose own modules are left out silently (grove records
// them from the importing file's path alone, so a sibling script or a
// package elsewhere in the repository looks imported).
func (o depsOwn) known(key string) (own, count bool) {
	if mod, ok := strings.CutPrefix(key, "py:"); ok {
		top, _, _ := strings.Cut(mod, "#")
		top, _, _ = strings.Cut(top, ".")
		return o.py[top], false
	}
	if o.ns[keyNamespace(key)] {
		return true, true
	}
	if strings.HasPrefix(key, "jvm:") && javaOwnType(javaTopKey(key), o.javaTypes) {
		return true, true
	}
	return false, false
}

// unresolved: a key no dependency provides names the repository's own
// code: a package of one of its Go modules, a Java package it has
// sources in (a class generated at build time), or a Rust module (Rust 2018 paths are relative to the current
// module: `use media::X` names a module, not a crate).
func (o depsOwn) unresolved(key string) bool {
	if rest, ok := strings.CutPrefix(key, "go:"); ok {
		// A package of one of the repository's own modules that the go
		// command did not load with it (under testdata, or the module's
		// packages did not load): first-party code, not a dependency.
		pkg, _, _ := strings.Cut(rest, "#")
		for _, m := range o.goMods {
			if pkg == m || strings.HasPrefix(pkg, m+"/") {
				return true
			}
		}
		return false
	}
	if rest, ok := strings.CutPrefix(key, "rs:"); ok {
		crate, _, _ := strings.Cut(rest, "#")
		return o.rustMods[crate]
	}
	if rest, ok := strings.CutPrefix(key, "jvm:"); ok {
		pkg, _, _ := strings.Cut(rest, "#")
		return o.javaDirs[strings.ReplaceAll(pkg, ".", "/")]
	}
	return false
}

// rustModuleNames: the module names the repository's Rust files and
// directories give (src/actions/media.rs gives "actions" and "media").
func rustModuleNames(files map[string][]string) map[string]bool {
	mods := map[string]bool{}
	for f := range files {
		name, ok := strings.CutSuffix(f, ".rs")
		if !ok {
			continue
		}
		for _, p := range strings.Split(name, "/") {
			if p != "mod" && p != "lib" && p != "main" && p != "src" && p != "" {
				mods[strings.ReplaceAll(p, "-", "_")] = true
			}
		}
	}
	return mods
}

// keyNamespace: "<key space>:<package or namespace>" of a key, the form
// ownNamespaces lists ("rs:" gives the crate).
func keyNamespace(key string) string {
	ns, _, _ := strings.Cut(key, "#")
	return ns
}

var (
	ownDeclCS     = regexp.MustCompile(`(?m)^\s*namespace\s+([A-Za-z_][\w.]*)`)
	ownDeclPHP    = regexp.MustCompile(`(?m)^\s*namespace\s+([A-Za-z_][\w\\]*)\s*[;{]`)
	ownDeclKotlin = regexp.MustCompile(`(?m)^\s*package\s+([A-Za-z_][\w.]*)`)
)

// ownNamespaces: the namespaces (C#, PHP) and packages (Kotlin) the
// repository's own files declare, and the Rust crates it builds, as
// keyNamespace gives them. Their import-scoped reference sites are the
// repository's own code.
func ownNamespaces(root string, files map[string][]string) map[string]bool {
	own := map[string]bool{}
	for f := range files {
		var re *regexp.Regexp
		prefix := ""
		switch strings.ToLower(path.Ext(f)) {
		case ".cs":
			re, prefix = ownDeclCS, "cs:"
		case ".php":
			re, prefix = ownDeclPHP, "php:"
		case ".kt", ".kts":
			re, prefix = ownDeclKotlin, "jvm:"
		default:
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		for _, m := range re.FindAllSubmatch(data, -1) {
			own[prefix+string(m[1])] = true
		}
	}
	for _, p := range grove.ManifestPackages(root) {
		if p.Ecosystem == "cargo" {
			own["rs:"+strings.ReplaceAll(p.Name, "-", "_")] = true
		}
	}
	return own
}

// depsMatches: whether a reference falls in the selection.
func depsMatches(opts DepsOptions, key string, d *DepsDependency) bool {
	if opts.Symbol != "" {
		return key == opts.Symbol || strings.HasSuffix(key, ":"+opts.Symbol)
	}
	if opts.Package == "" {
		return true
	}
	if depsNameMatches(opts.Package, d) {
		return true
	}
	_, pkg := keyEcosystemPackage(key)
	return pkg == opts.Package || strings.HasPrefix(pkg, opts.Package+"/") || strings.HasPrefix(pkg, opts.Package+".")
}

func depsNameMatches(want string, d *DepsDependency) bool {
	if want == "" {
		return false
	}
	if d.Name == want || (d.Ecosystem == "go" && strings.HasPrefix(want, d.Name+"/")) {
		return true
	}
	// A Go module replaced by another (replace github.com/docker/docker =>
	// github.com/docker/engine): advisories and govulncheck name the module
	// that is built, the replacement.
	if r := depsReplacement(d); r != "" {
		return r == want || strings.HasPrefix(want, r+"/")
	}
	return false
}

// depsReplacement is the module a Go dependency is replaced by, from its
// note ("replaced by github.com/docker/engine v0.0.0-..."), or "".
func depsReplacement(d *DepsDependency) string {
	if d.Ecosystem != "go" {
		return ""
	}
	i := strings.Index(d.Note, "replaced by ")
	if i < 0 {
		return ""
	}
	f := strings.Fields(d.Note[i+len("replaced by "):])
	if len(f) == 0 || strings.HasPrefix(f[0], ".") || strings.HasPrefix(f[0], "/") {
		return "" // a local directory
	}
	return strings.TrimRight(f[0], ",;)")
}

func depsCoverage(imports map[string][]string, complete map[string]bool, javaNote string, javaRecorded bool) []DepsCoverage {
	files := map[string]int{}
	pass := map[string]string{}
	for f := range imports {
		ext := strings.ToLower(path.Ext(f))
		if l, ok := depsLanguage[ext]; ok {
			files[l[0]]++
			pass[l[0]] = l[1]
		}
	}
	var out []DepsCoverage
	for lang, n := range files {
		c := DepsCoverage{Language: lang, Files: n}
		switch p := pass[lang]; {
		case p == "":
			c.State, c.Detail = "not-recorded", "no reference sites are recorded for this language yet"
		case p == "unsupported":
			c.State, c.Detail = "unsupported", "C# references to packages are not supported: no sites are listed or attributed"
		case p == "kotlin":
			c.State, c.Detail = "partial", "sites come from a source pass typed by the build's classpath, not kotlinc: against compiled bytecode it found 90% of a held-out repository's library references, 95% of its sites correct; a lambda over a standard-library generic call is not followed; versions come from the build's classpath (Maven or Gradle)"
			if !complete[p] {
				c.State, c.Detail = "absent", "the kotlin pass has not completed (see prism doctor)"
			}
		case p == "python" || p == "import":
			c.State, c.Detail = "import-scoped", "sites come from import statements, not a compiler; a method called on an object a library returned is not attributed"
			switch lang {
			case "php":
				c.Detail += "; an import alias is not followed"
			}
		case !complete[p]:
			c.State, c.Detail = "absent", "the "+p+" compiler pass has not completed (see prism doctor)"
			if p == "java" && javaRecorded && strings.HasPrefix(javaNote, "no JDK") {
				c.Detail = javaNote // the reason, and what to do about it
			}
		case p == "java" && javaRecorded && javaNote != "":
			c.State, c.Detail = "partial", javaNote
		case p == "java" && !javaRecorded:
			c.State, c.Detail = "complete", "no classpath record (index from an older engine): versions unknown"
		default:
			c.State = "complete"
			if p == "go" {
				c.Detail = "references outside functions (package-level variable and struct field types) are not recorded"
			}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Language < out[j].Language })
	return out
}

// javacErrorsNote says Java's reference sites are partial when javac
// tolerated many compile errors (at least 50, and one per 20 files): code it
// could not type, from a module that did not resolve or generated sources,
// records no sites. A few errors are common and say nothing.
func javacErrorsNote(files, errors int) string {
	if errors < 50 || errors*20 < files {
		return ""
	}
	return "javac tolerated " + strconv.Itoa(errors) + " compile errors in " + strconv.Itoa(files) +
		" files: references in code it could not type are not recorded"
}

// depsUnused lists direct Go and npm dependencies of each build unit with
// no reference site and no import in any file of that unit.
func depsUnused(listed []DepsDependency, imports map[string][]string) ([]DepsDependency, string) {
	var out []DepsDependency
	for _, d := range listed {
		if !d.Direct || d.Local || d.Sites > 0 || (d.Ecosystem != "go" && d.Ecosystem != "npm") {
			continue
		}
		if d.Ecosystem == "npm" && d.Path != "node_modules/"+d.Name {
			continue
		}
		used := false
		for f, list := range imports {
			if d.Scope != "" && !strings.HasPrefix(f, d.Scope+"/") {
				continue
			}
			for _, imp := range list {
				if depsImportUses(d, imp) {
					used = true
					break
				}
			}
			if used {
				break
			}
		}
		if !used {
			out = append(out, d)
		}
	}
	note := "no observed source use: no reference site and no import in the build unit's indexed files. " +
		"Build scripts, plugins, tools, code generation and packages loaded by configuration are not seen. Java, Python and other ecosystems are not checked"
	return out, note
}

func depsImportUses(d DepsDependency, imp string) bool {
	switch d.Ecosystem {
	case "go":
		return imp == d.Name || strings.HasPrefix(imp, d.Name+"/")
	case "npm":
		name := d.Name
		if base, ok := strings.CutPrefix(name, "@types/"); ok {
			// @types/node describes node:*; @types/scope__pkg describes @scope/pkg.
			if base == "node" {
				return strings.HasPrefix(imp, "node:") || !strings.ContainsAny(imp, "./@")
			}
			if s, p, ok := strings.Cut(base, "__"); ok {
				base = "@" + s + "/" + p
			}
			name = base
		}
		return imp == name || strings.HasPrefix(imp, name+"/")
	}
	return false
}

// FormatDepsText renders a DepsReport for the terminal.
func FormatDepsText(rep DepsReport, opts DepsOptions, repo string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "// dependencies of %s\n", repo)
	var cov []string
	for _, c := range rep.Coverage {
		cov = append(cov, c.Language+" "+c.State)
	}
	if len(cov) > 0 {
		fmt.Fprintf(&b, "// reference sites: %s\n", strings.Join(cov, "; "))
	}
	for _, c := range rep.Coverage {
		if c.State != "complete" && c.Detail != "" {
			fmt.Fprintf(&b, "//   %s: %s\n", c.Language, c.Detail)
		}
	}
	if rep.Missing != "" {
		fmt.Fprintf(&b, "no reference site and no resolved dependency matches %q\n", rep.Missing)
		return b.String()
	}
	if opts.Symbol == "" {
		for _, d := range rep.Dependencies {
			scope := d.Scope
			if scope == "" {
				scope = "."
			}
			var tags []string
			switch {
			case d.Local:
				tags = append(tags, "local")
			case d.Direct:
				tags = append(tags, "direct")
			case d.Ecosystem == "go" || d.Ecosystem == "npm":
				tags = append(tags, "transitive")
			}
			if d.Dev {
				tags = append(tags, "dev")
			}
			version := d.Version
			if version == "" {
				version = "-"
			}
			line := fmt.Sprintf("%-10s %-6s %-44s %-14s %-8s %-18s", scope, d.Ecosystem, d.Name, version, d.Evidence, strings.Join(tags, ","))
			if d.Sites > 0 {
				line += fmt.Sprintf(" %d sites (%d in tests), %d symbols", d.Sites, d.TestSites, d.Symbols)
			} else {
				line += " 0 sites"
			}
			b.WriteString(strings.TrimRight(line, " "))
			if d.Path != "" && d.Path != "node_modules/"+d.Name {
				b.WriteString("  [" + d.Path + "]")
			}
			if d.Note != "" {
				b.WriteString("  (" + d.Note + ")")
			}
			b.WriteByte('\n')
		}
	}
	if len(rep.Symbols) > 0 && opts.Symbol == "" {
		b.WriteString("// symbols used:\n")
		for _, s := range rep.Symbols {
			fmt.Fprintf(&b, "  %-70s %d sites (%d in tests)  %s\n", s.Key, s.Sites, s.TestSites, formatVersions(s.Versions))
		}
	}
	if len(rep.Sites) > 0 {
		if opts.Symbol != "" && len(rep.Symbols) == 1 {
			s := rep.Symbols[0]
			fmt.Fprintf(&b, "// %s  %d sites  %s\n", s.Key, s.Sites, formatVersions(s.Versions))
		}
		for _, s := range rep.Sites {
			dep := s.Dependency
			if dep == "" {
				dep = "unattributed"
			}
			fmt.Fprintf(&b, "%s:%d  %s  [%s, %s]\n", s.File, s.Line, s.From, dep, s.Evidence)
		}
	}
	if rep.JavaClasspath != "" {
		fmt.Fprintf(&b, "// java classpath: %s\n", rep.JavaClasspath)
	}
	if rep.OwnSites > 0 {
		fmt.Fprintf(&b, "// %d reference sites name this repository's own types, packages, namespaces or crates (for Java: taken from an installed build of it, generated at build time, or not resolved); not counted as dependencies\n", rep.OwnSites)
	}
	if opts.Unused {
		fmt.Fprintf(&b, "// unused direct dependencies (%d): %s\n", len(rep.Unused), rep.UnusedNote)
		for _, d := range rep.Unused {
			scope := d.Scope
			if scope == "" {
				scope = "."
			}
			dev := ""
			if d.Dev {
				dev = " (dev)"
			}
			fmt.Fprintf(&b, "  %s %s %s %s%s\n", scope, d.Ecosystem, d.Name, d.Version, dev)
		}
	}
	return b.String()
}

func formatVersions(v map[string]int) string {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s: %d", k, v[k]))
	}
	return "[" + strings.Join(parts, "; ") + "]"
}

// DepsCoverageFor says, per language in the index under root, whether its
// reference sites into dependencies were recorded (prism doctor).
func DepsCoverageFor(ctx context.Context, root string) ([]DepsCoverage, error) {
	imports, err := grove.ReadFileImports(ctx, root)
	if err != nil {
		return nil, err
	}
	cov, _ := depsCoverageOf(ctx, root, imports)
	return cov, nil
}
