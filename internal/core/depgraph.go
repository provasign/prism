package core

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// The dependency graph: which build unit or package depends on which. The
// lockfile ecosystems and Go come from grove (the files themselves; nothing
// runs). Java comes from the resolution the Java pass recorded: for Gradle
// the build tool's own edges; for Maven the versions Maven selected (the
// classpath) with each selected artifact's dependencies read from its POM
// and the POMs it inherits from.

// DepGraph is the repository's dependency graph.
type DepGraph struct {
	Edges []grove.DependencyGraphEdge
	Gaps  []grove.DependencyGraphGap
	// Files: a Java package's jar, for one the classpath javac used does
	// not hold (a Gradle runtime-only dependency). Machine-local.
	Files map[string]string
	// Modules: a Maven module's own published coordinates (purl, without
	// version) -> its directory; its jar on a sibling's classpath is the
	// module, not a third-party package.
	Modules map[string]string
	// POMOnly: Java packages Gradle resolved that have no artifact: a
	// platform (BOM) or a POM-only module. They ship no code and are on no
	// classpath, but they are part of the resolution (a BOM chooses
	// versions), as gradle dependencies shows them.
	POMOnly map[string]bool
}

// DependencyGraph reads the repository's dependency graph.
func DependencyGraph(root string) DepGraph {
	edges, gaps := grove.RepositoryDependencyGraph(root)
	g := DepGraph{Edges: edges, Gaps: gaps, Files: map[string]string{}, Modules: map[string]string{}, POMOnly: map[string]bool{}}
	mods, ok := grove.JavaModuleResolutions(root)
	if !ok {
		return g
	}
	lr := newLicenseReader(root)
	jg := &javaGraph{root: root, lr: lr, g: &g, seen: map[string]bool{}}
	jg.reactor(mods)
	for _, m := range mods {
		jg.gradleEdges = jg.gradleEdges || (m.Tool == "gradle" && len(m.Edges) > 0)
	}
	for ga, dir := range jg.modules {
		if e, err := jg.module(dir); err == nil {
			g.Modules[mavenRef(javaPackage(strings.Split(ga, ":")[0], strings.Split(ga, ":")[1], e.version))] = dir
		}
	}
	for _, m := range mods {
		for _, f := range m.Failed {
			jg.gap(path.Join(dirOrDot(m.Dir), map[string]string{"maven": "pom.xml", "gradle": "build.gradle"}[m.Tool]),
				"the build tool could not resolve the classpath: "+f)
		}
		if m.Tool == "gradle" {
			jg.gradle(m)
		} else {
			jg.maven(m)
		}
	}
	mergeEdges(&g)
	sortGraph(&g)
	return g
}

// mergeEdges keeps one edge per from and to: the same dependency read for
// several build units (a Gradle project's resolution holds its project
// dependencies' edges too), or for runtime and test, is one edge, a
// runtime one when any is.
func mergeEdges(g *DepGraph) {
	idx := map[string]int{}
	out := g.Edges[:0]
	for _, e := range g.Edges {
		k := nodeID(e.From) + "\x01" + nodeID(e.To)
		if i, ok := idx[k]; ok {
			if e.Kind == "" || (out[i].Kind == "dev" && e.Kind != "dev") {
				out[i].Kind = e.Kind
			}
			if out[i].Note != "" && e.Note == "" {
				out[i].Note = "" // unconditional somewhere
			}
			continue
		}
		idx[k] = len(out)
		out = append(out, e)
	}
	g.Edges = out
}

func dirOrDot(d string) string {
	if d == "" {
		return "."
	}
	return d
}

func sortGraph(g *DepGraph) {
	key := func(n grove.DependencyGraphNode) string {
		return n.Ecosystem + "\x00" + n.Unit + "\x00" + n.Name + "\x00" + n.Version
	}
	sort.SliceStable(g.Edges, func(i, j int) bool {
		a, b := g.Edges[i], g.Edges[j]
		if a.Scope != b.Scope {
			return a.Scope < b.Scope
		}
		if ka, kb := key(a.From), key(b.From); ka != kb {
			return ka < kb
		}
		return key(a.To) < key(b.To)
	})
	sort.SliceStable(g.Gaps, func(i, j int) bool { return g.Gaps[i].File < g.Gaps[j].File })
}

type javaGraph struct {
	root string
	lr   *licenseReader
	g    *DepGraph
	seen map[string]bool
	// modules: a reactor module's or project's group:artifact -> its dir.
	modules map[string]string
	poms    map[string]*mavenPOM // cache: path or g:a:v -> parsed POM
	modEff  map[string]*effectivePOM
	// gradleEdges: some Gradle project's edges were recorded, so the pass
	// that wrote the resolution records them.
	gradleEdges bool
}

func (jg *javaGraph) add(e grove.DependencyGraphEdge) {
	k := e.Scope + "\x00" + e.From.Unit + "\x00" + e.From.Name + "@" + e.From.Version + "\x00" + e.To.Unit + "\x00" + e.To.Name + "@" + e.To.Version
	if jg.seen[k] || (e.From == e.To) {
		return
	}
	jg.seen[k] = true
	jg.g.Edges = append(jg.g.Edges, e)
}

func (jg *javaGraph) gap(file, reason string) {
	jg.g.Gaps = append(jg.g.Gaps, grove.DependencyGraphGap{File: file, Reason: reason})
}

func javaUnit(dir string) grove.DependencyGraphNode {
	return grove.DependencyGraphNode{Ecosystem: "maven", Unit: dirOrDot(dir)}
}

func gradleUnit(dir string) grove.DependencyGraphNode {
	return grove.DependencyGraphNode{Ecosystem: "gradle", Unit: dirOrDot(dir)}
}

func javaPackage(group, artifact, version string) grove.DependencyGraphNode {
	return grove.DependencyGraphNode{Ecosystem: "maven", Name: group + ":" + artifact, Version: version}
}

// ---- Gradle: the recorded resolution ----

// gradleNode reads a recorded node: "m:group:module:version" or
// "p:<dir>".
func gradleNode(s string) (grove.DependencyGraphNode, bool) {
	if d, ok := strings.CutPrefix(s, "p:"); ok {
		if strings.HasPrefix(d, ":") {
			return grove.DependencyGraphNode{}, false // a project path not mapped to a directory
		}
		return gradleUnit(d), true
	}
	if m, ok := strings.CutPrefix(s, "m:"); ok {
		parts := strings.SplitN(m, ":", 3)
		if len(parts) == 3 {
			return javaPackage(parts[0], parts[1], parts[2]), true
		}
	}
	return grove.DependencyGraphNode{}, false
}

func (jg *javaGraph) gradle(m grove.JavaModuleResolution) {
	source := path.Join(dirOrDot(m.Dir), "build.gradle")
	if len(m.Edges) == 0 && len(m.Failed) == 0 {
		// A project that only groups others has nothing on its classpath
		// and no edges: complete. Only a classpath without edges, from a
		// pass that recorded none anywhere, is an older index.
		if len(m.Artifacts) > 0 && !jg.gradleEdges {
			jg.gap(source, "Gradle's dependency edges were not recorded: run prism index")
		}
		return
	}
	hasFile := map[string]string{}
	for _, f := range m.Files {
		if _, ok := hasFile[f.Node]; !ok {
			hasFile[f.Node] = f.File
		}
	}
	// Which configurations each edge is in: one only in test classpaths
	// is a test (dev) dependency.
	type rec struct {
		from, to string
		test     bool
	}
	var edges []rec
	inMain := map[[2]string]bool{}
	var failed missing
	for _, e := range m.Edges {
		if e.Failed != "" {
			failed.add(e.Failed + " (" + e.Config + ")")
			continue
		}
		k := [2]string{e.From, e.To}
		if !strings.HasPrefix(e.Config, "test") {
			inMain[k] = true
		}
		edges = append(edges, rec{from: e.From, to: e.To})
	}
	unmapped := 0
	for _, e := range edges {
		from, ok := gradleNode(e.from)
		to, ok2 := gradleNode(e.to)
		if !ok || !ok2 {
			unmapped++
			continue
		}
		kind := ""
		if !inMain[[2]string{e.from, e.to}] {
			kind = "dev"
		}
		// A module component with no file is a platform (BOM) or a
		// POM-only module: a node of the resolution without an artifact.
		for raw, n := range map[string]grove.DependencyGraphNode{e.from: from, e.to: to} {
			if !strings.HasPrefix(raw, "m:") {
				continue
			}
			if f := hasFile[raw]; f != "" {
				jg.g.Files[mavenRef(n)] = f
			} else {
				jg.g.POMOnly[mavenRef(n)] = true
			}
		}
		jg.add(grove.DependencyGraphEdge{Scope: m.Dir, From: from, To: to, Kind: kind, Source: source})
	}
	if failed.n() > 0 {
		jg.gap(source, itoa(failed.n())+" dependencies Gradle could not resolve"+failed.list())
	}
	if unmapped > 0 {
		jg.gap(source, itoa(unmapped)+" edges to components that are neither a module nor a project")
	}
}

// mavenRef is the SBOM ref (purl) of a Java package node.
func mavenRef(n grove.DependencyGraphNode) string {
	g, a, _ := strings.Cut(n.Name, ":")
	return purlOf(SBOMComponent{Ecosystem: "maven", Group: g, Name: a, Version: n.Version})
}

// ---- Maven: selected versions from the classpath, edges from POMs ----

type mavenDep struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Scope      string `xml:"scope"`
	Type       string `xml:"type"`
	Classifier string `xml:"classifier"`
	Optional   string `xml:"optional"`
	Exclusions []struct {
		GroupID    string `xml:"groupId"`
		ArtifactID string `xml:"artifactId"`
	} `xml:"exclusions>exclusion"`
}

type mavenPOM struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Packaging  string `xml:"packaging"`
	Parent     struct {
		GroupID      string  `xml:"groupId"`
		ArtifactID   string  `xml:"artifactId"`
		Version      string  `xml:"version"`
		RelativePath *string `xml:"relativePath"`
	} `xml:"parent"`
	Properties struct {
		Entries []struct {
			XMLName xml.Name
			Value   string `xml:",chardata"`
		} `xml:",any"`
	} `xml:"properties"`
	Dependencies []mavenDep `xml:"dependencies>dependency"`
	Managed      []mavenDep `xml:"dependencyManagement>dependencies>dependency"`
	Modules      []string   `xml:"modules>module"`
}

func decodeMavenPOM(data []byte) (*mavenPOM, error) {
	var p mavenPOM
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	dec.CharsetReader = pomCharsetReader
	if err := dec.Decode(&p); err != nil {
		return nil, err
	}
	return &p, nil
}

// effectivePOM is a POM with what it inherits: its parents' properties
// and dependencies (Maven's inheritance; dependencyManagement and profiles
// are not read: versions come from the classpath).
type effectivePOM struct {
	group, artifact, version string
	props                    map[string]string
	deps                     []mavenDep
	// managed: dependencyManagement by group:artifact, the chain's and
	// the BOMs it imports; a declared dependency with no scope or optional
	// of its own takes the managed one.
	managed map[string]mavenDep
	note    string // why the parent chain stopped short
}

// apply gives a dependency the scope and optional its management states
// when it states none itself.
func (e *effectivePOM) apply(d mavenDep) mavenDep {
	m, ok := e.managed[e.interp(d.GroupID)+":"+e.interp(d.ArtifactID)]
	if !ok {
		return d
	}
	if strings.TrimSpace(d.Scope) == "" {
		d.Scope = strings.TrimSpace(e.interp(m.Scope))
	}
	if strings.TrimSpace(d.Optional) == "" {
		d.Optional = strings.TrimSpace(e.interp(m.Optional))
	}
	if len(d.Exclusions) == 0 {
		d.Exclusions = m.Exclusions
	}
	return d
}

var mavenProp = regexp.MustCompile(`\$\{([^}]+)\}`)

func (e *effectivePOM) interp(s string) string {
	for i := 0; i < 8 && strings.Contains(s, "${"); i++ {
		s = mavenProp.ReplaceAllStringFunc(s, func(m string) string {
			k := m[2 : len(m)-1]
			switch k {
			case "project.groupId", "pom.groupId", "groupId", "project.parent.groupId":
				return e.group
			case "project.artifactId", "pom.artifactId", "artifactId":
				return e.artifact
			case "project.version", "pom.version", "version", "project.parent.version":
				return e.version
			}
			if v, ok := e.props[k]; ok {
				return v
			}
			return m
		})
	}
	return s
}

// effective reads a POM and its parent chain: a parent in the repository
// (its relativePath, by default ../pom.xml) when that file is the parent,
// else the local Maven repository or Gradle cache.
func (jg *javaGraph) effective(data []byte, file, jar string) (*effectivePOM, error) {
	return jg.effectiveDepth(data, file, jar, 0)
}

func (jg *javaGraph) effectiveDepth(data []byte, file, jar string, imports int) (*effectivePOM, error) {
	e := &effectivePOM{props: map[string]string{}, managed: map[string]mavenDep{}}
	seen := map[string]bool{}
	var chain []*mavenPOM
	cur, curFile := data, file
	for depth := 0; depth < 16; depth++ {
		p, err := decodeMavenPOM(cur)
		if err != nil {
			if depth == 0 {
				return nil, err
			}
			e.note = "a parent POM is not readable: " + err.Error()
			break
		}
		chain = append(chain, p)
		pp := p.Parent
		if pp.ArtifactID == "" {
			break
		}
		coord := pp.GroupID + ":" + pp.ArtifactID + ":" + pp.Version
		if seen[coord] {
			e.note = "the parent POMs form a cycle at " + coord
			break
		}
		seen[coord] = true
		cur = nil
		if curFile != "" {
			rel := "../pom.xml"
			if pp.RelativePath != nil {
				rel = strings.TrimSpace(*pp.RelativePath)
			}
			if rel != "" {
				f := filepath.Join(filepath.Dir(curFile), filepath.FromSlash(rel))
				if st, err := os.Stat(f); err == nil && st.IsDir() {
					f = filepath.Join(f, "pom.xml")
				}
				if b, err := os.ReadFile(f); err == nil {
					if q, err := decodeMavenPOM(b); err == nil && q.ArtifactID == pp.ArtifactID {
						cur, curFile = b, f
					}
				}
			}
		}
		if cur == nil {
			curFile = ""
			for _, r := range jg.lr.pomRepositories(jar, pp.GroupID, pp.ArtifactID, pp.Version) {
				if b := r(pp.GroupID, pp.ArtifactID, pp.Version); b != nil {
					cur = b
					break
				}
			}
		}
		if cur == nil {
			e.note = "parent POM " + coord + " is not in the local Maven repository or Gradle cache"
			break
		}
	}
	// The outermost parent first: a child's properties and dependencies
	// override and add to its parent's.
	byKey := map[string]int{}
	for i := len(chain) - 1; i >= 0; i-- {
		p := chain[i]
		if p.GroupID != "" {
			e.group = p.GroupID
		} else if p.Parent.GroupID != "" && i == 0 {
			e.group = p.Parent.GroupID
		}
		if p.Version != "" {
			e.version = p.Version
		} else if p.Parent.Version != "" && i == 0 {
			e.version = p.Parent.Version
		}
		e.artifact = p.ArtifactID
		for _, pr := range p.Properties.Entries {
			e.props[pr.XMLName.Local] = strings.TrimSpace(pr.Value)
		}
		for _, d := range p.Dependencies {
			k := d.GroupID + ":" + d.ArtifactID + ":" + d.Classifier + ":" + d.Type
			if j, ok := byKey[k]; ok {
				e.deps[j] = d
				continue
			}
			byKey[k] = len(e.deps)
			e.deps = append(e.deps, d)
		}
	}
	// dependencyManagement: the outermost parent first, so a child's entry
	// replaces its parent's; an imported BOM's entries come under the
	// chain's own.
	var imported []mavenDep
	for i := len(chain) - 1; i >= 0; i-- {
		for _, d := range chain[i].Managed {
			if d.Scope == "import" && d.Type == "pom" {
				imported = append(imported, d)
				continue
			}
			e.managed[e.interp(d.GroupID)+":"+e.interp(d.ArtifactID)] = d
		}
	}
	if imports < 4 {
		for _, d := range imported {
			g, a, v := e.interp(d.GroupID), e.interp(d.ArtifactID), e.interp(d.Version)
			for _, r := range jg.lr.pomRepositories(jar, g, a, v) {
				b := r(g, a, v)
				if b == nil {
					continue
				}
				if bom, err := jg.effectiveDepth(b, "", jar, imports+1); err == nil {
					for k, m := range bom.managed {
						if _, ok := e.managed[k]; !ok {
							m.Scope, m.Optional = bom.interp(m.Scope), bom.interp(m.Optional)
							e.managed[k] = m
						}
					}
				}
				break
			}
		}
	}
	if len(chain) > 0 {
		// The POM's own coordinates win over what a parent set.
		p := chain[0]
		if p.GroupID != "" {
			e.group = p.GroupID
		} else if p.Parent.GroupID != "" {
			e.group = p.Parent.GroupID
		}
		if p.Version != "" {
			e.version = p.Version
		} else if p.Parent.Version != "" {
			e.version = p.Parent.Version
		}
		e.artifact = p.ArtifactID
	}
	return e, nil
}

// reactor maps each Maven module's and Gradle project's coordinates to its
// directory, so a dependency on a sibling module is an edge to its unit.
func (jg *javaGraph) reactor(mods []grove.JavaModuleResolution) {
	jg.modules = map[string]string{}
	jg.poms = map[string]*mavenPOM{}
	jg.modEff = map[string]*effectivePOM{}
	for _, m := range mods {
		if m.Tool != "maven" {
			continue
		}
		f := filepath.Join(jg.root, filepath.FromSlash(m.Dir), "pom.xml")
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if e, err := jg.effective(b, f, ""); err == nil {
			jg.modules[e.group+":"+e.interp(e.artifact)] = m.Dir
		}
	}
}

// moduleOfDir is the module a class directory (target/classes,
// target/test-classes) is the build output of.
func (jg *javaGraph) moduleOfDir(entry string) (string, bool) {
	rel, err := filepath.Rel(jg.root, entry)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	for _, suf := range []string{"/target/classes", "/target/test-classes", "target/classes", "target/test-classes"} {
		if d, ok := strings.CutSuffix(rel, suf); ok {
			d = strings.TrimSuffix(d, "/")
			for _, md := range jg.modules {
				if md == d {
					return d, true
				}
			}
		}
	}
	return "", false
}

// jarPOM is the POM a jar was published with: the copy inside the jar,
// else the .pom beside it, else the Maven repository or Gradle cache.
func (jg *javaGraph) jarPOM(a grove.JavaArtifact) []byte {
	if zr, err := zip.OpenReader(a.Entry); err == nil {
		defer zr.Close()
		for _, f := range zr.File {
			if f.Name == "META-INF/maven/"+a.Group+"/"+a.Artifact+"/pom.xml" {
				if rc, err := f.Open(); err == nil {
					b, _ := io.ReadAll(io.LimitReader(rc, 4<<20))
					rc.Close()
					return b
				}
			}
		}
	}
	if b, err := os.ReadFile(strings.TrimSuffix(a.Entry, ".jar") + ".pom"); err == nil {
		return b
	}
	for _, r := range jg.lr.pomRepositories(a.Entry, a.Group, a.Artifact, a.Version) {
		if b := r(a.Group, a.Artifact, a.Version); b != nil {
			return b
		}
	}
	return nil
}

// mavenKind is a declared dependency's edge kind; ok is false for one that
// is never on a classpath (an import-scoped BOM, a POM).
func mavenKind(d mavenDep) (string, bool) {
	if d.Scope == "import" || d.Type == "pom" {
		return "", false
	}
	switch {
	case strings.TrimSpace(d.Optional) == "true":
		return "optional", true
	case d.Scope == "test":
		return "dev", true
	case d.Scope == "provided":
		return "provided", true
	}
	return "", true
}

func (jg *javaGraph) maven(m grove.JavaModuleResolution) {
	source := path.Join(dirOrDot(m.Dir), "pom.xml")
	// The versions Maven selected for this module, by group:artifact.
	selected := map[string]grove.JavaArtifact{}
	for _, a := range m.Artifacts {
		if a.Directory || a.Artifact == "" {
			continue
		}
		k := a.Group + ":" + a.Artifact
		if prev, ok := selected[k]; !ok || (prev.Classifier != "" && a.Classifier == "") {
			selected[k] = a
		}
	}
	mod, err := jg.module(m.Dir)
	if err != nil {
		jg.gap(source, "not readable: "+err.Error())
		return
	}
	if mod.note != "" {
		jg.gap(source, "its declared dependencies may be incomplete: "+mod.note)
	}
	// Each node's candidate edges: a module's declared dependencies (every
	// scope) and a selected artifact's (the ones Maven passes on), each to
	// the version this module selected, with the exclusions it declares.
	cands := map[string][]mavenCand{}
	nodeOf := func(key string) grove.DependencyGraphNode {
		if d, ok := strings.CutPrefix(key, "unit:"); ok {
			return javaUnit(d)
		}
		a := selected[key]
		return javaPackage(a.Group, a.Artifact, a.Version)
	}
	// sibling: a reactor module's coordinates, built from the repository
	// (a class directory, or its own version installed); a published
	// version of the same artifact on the classpath is a package.
	sibling := func(ga string) (string, bool) {
		dir, ok := jg.modules[ga]
		if !ok {
			return "", false
		}
		if a, onCP := selected[ga]; onCP {
			if e, err := jg.module(dir); err != nil || e.version != a.Version {
				return "", false
			}
		}
		return dir, true
	}
	target := func(ga string) (string, bool) {
		if dir, ok := sibling(ga); ok {
			return "unit:" + dir, true
		}
		_, ok := selected[ga]
		return ga, ok
	}
	exclusions := func(e *effectivePOM, d mavenDep) []string {
		var out []string
		for _, x := range d.Exclusions {
			out = append(out, e.interp(x.GroupID)+":"+e.interp(x.ArtifactID))
		}
		return out
	}
	var notOnClasspath, noPOM, partial missing
	declared := func(dir string, e *effectivePOM, record bool) {
		from := "unit:" + dir
		for _, d := range e.deps {
			d = e.apply(d)
			kind, ok := mavenKind(d)
			if !ok {
				continue
			}
			ga := e.interp(d.GroupID) + ":" + e.interp(d.ArtifactID)
			t, ok := target(ga)
			if !ok {
				if record && len(m.Failed) == 0 && d.Scope != "system" {
					notOnClasspath.add(ga)
				}
				continue
			}
			cands[from] = append(cands[from], mavenCand{to: t, kind: kind, excl: exclusions(e, d)})
		}
	}
	declared(dirOrDot(m.Dir), mod, true)
	for _, dir := range jg.moduleDirs() {
		if dir != m.Dir {
			if e, err := jg.module(dir); err == nil {
				declared(dirOrDot(dir), e, false)
			}
		}
	}
	for k, a := range selected {
		if _, ok := sibling(k); ok {
			continue // a sibling module's own jar: its pom.xml gave its edges
		}
		data := jg.jarPOM(a)
		if data == nil {
			noPOM.add(k + ":" + a.Version)
			continue
		}
		e, err := jg.effective(data, "", a.Entry)
		if err != nil {
			noPOM.add(k + ":" + a.Version)
			continue
		}
		if e.note != "" {
			partial.add(k + ":" + a.Version)
		}
		for _, d := range e.deps {
			d = e.apply(d)
			if d.Scope == "test" || d.Scope == "provided" || d.Scope == "system" || d.Scope == "import" ||
				strings.TrimSpace(d.Optional) == "true" || d.Type == "pom" {
				continue
			}
			ga := e.interp(d.GroupID) + ":" + e.interp(d.ArtifactID)
			if t, ok := target(ga); ok && ga != k {
				cands[k] = append(cands[k], mavenCand{to: t, excl: exclusions(e, d)})
			}
		}
	}
	root := "unit:" + dirOrDot(m.Dir)
	mavenWalk(cands, root, func(from, to, kind string) {
		jg.add(grove.DependencyGraphEdge{Scope: m.Dir, From: nodeOf(from), To: nodeOf(to), Kind: kind, Source: source})
	})
	if notOnClasspath.n() > 0 {
		jg.gap(source, itoa(notOnClasspath.n())+" declared dependencies not on the recorded classpath"+notOnClasspath.list())
	}
	if noPOM.n() > 0 {
		jg.gap(source, itoa(noPOM.n())+" artifacts whose POM is not readable: their dependencies are not known"+noPOM.list())
	}
	if partial.n() > 0 {
		jg.gap(source, itoa(partial.n())+" artifacts whose parent POMs are not all readable: inherited dependencies may be missing"+partial.list())
	}
}

// module is a reactor module's effective POM, read once.
func (jg *javaGraph) module(dir string) (*effectivePOM, error) {
	if e, ok := jg.modEff[dir]; ok {
		return e, nil
	}
	f := filepath.Join(jg.root, filepath.FromSlash(dir), "pom.xml")
	b, err := os.ReadFile(f)
	if err != nil {
		return nil, err
	}
	e, err := jg.effective(b, f, "")
	if err != nil {
		return nil, err
	}
	jg.modEff[dir] = e
	return e, nil
}

func (jg *javaGraph) moduleDirs() []string {
	out := make([]string, 0, len(jg.modules))
	for _, d := range jg.modules {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// missing collects names for a gap message.
type missing map[string]bool

func (m *missing) add(s string) {
	if *m == nil {
		*m = missing{}
	}
	(*m)[s] = true
}

func (m missing) n() int { return len(m) }

func (m missing) list() string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 3 {
		keys = append(keys[:3], "...")
	}
	return " (" + strings.Join(keys, ", ") + ")"
}

func itoa(n int) string { return strconv.Itoa(n) }

// DepGraphReport is the graph as `prism deps --tree` and `--why` answer.
type DepGraphReport struct {
	Edges []grove.DependencyGraphEdge `json:"edges"`
	Gaps  []grove.DependencyGraphGap  `json:"gaps"`
	// Package: what --why or --tree was asked about; Matches: the
	// packages (name@version) that name matched.
	Package string   `json:"package,omitempty"`
	Matches []string `json:"matches,omitempty"`
	// Paths: for --why, the shortest chain from each build unit that
	// reaches a match: unit, the packages in between, the match.
	Paths [][]string `json:"paths,omitempty"`
}

// NodeLabel is how a graph node is written: a package as
// name@version, a build unit as its directory and ecosystem.
func NodeLabel(n grove.DependencyGraphNode) string {
	if n.Unit != "" {
		return n.Unit + " (" + n.Ecosystem + " build unit)"
	}
	return n.Name + "@" + n.Version
}

func nodeID(n grove.DependencyGraphNode) string {
	if n.Unit != "" {
		return n.Ecosystem + "\x00unit\x00" + n.Unit
	}
	return n.Ecosystem + "\x00" + n.Name + "\x00" + n.Version
}

// matchesPackage: name alone, name@version, or for Maven group:artifact or
// the artifact alone.
func matchesPackage(n grove.DependencyGraphNode, q string) bool {
	if n.Unit != "" || q == "" {
		return false
	}
	name, ver := q, ""
	if i := strings.LastIndexByte(q, '@'); i > 0 {
		name, ver = q[:i], q[i+1:]
	}
	if ver != "" && ver != n.Version {
		return false
	}
	if strings.EqualFold(n.Name, name) {
		return true
	}
	if n.Ecosystem == "maven" {
		_, a, _ := strings.Cut(n.Name, ":")
		return strings.EqualFold(a, name)
	}
	return false
}

// DependencyWhy answers why a package is in the build: for each build unit
// that reaches it, the shortest chain of dependencies that brings it in.
func DependencyWhy(root, pkg string) DepGraphReport {
	g := DependencyGraph(root)
	rep := DepGraphReport{Gaps: nonNilGaps(g.Gaps), Package: pkg, Edges: []grove.DependencyGraphEdge{}}
	nodes := map[string]grove.DependencyGraphNode{}
	rev := map[string][]string{}
	for _, e := range g.Edges {
		f, t := nodeID(e.From), nodeID(e.To)
		nodes[f], nodes[t] = e.From, e.To
		rev[t] = append(rev[t], f)
	}
	var targets []string
	for id, n := range nodes {
		if matchesPackage(n, pkg) {
			targets = append(targets, id)
		}
	}
	sort.Strings(targets)
	for _, t := range targets {
		rep.Matches = append(rep.Matches, NodeLabel(nodes[t]))
		// Breadth-first from the package towards the units: next[x] is
		// the node after x on a shortest chain to t.
		next := map[string]string{t: ""}
		queue := []string{t}
		var units []string
		for len(queue) > 0 {
			x := queue[0]
			queue = queue[1:]
			if nodes[x].Unit != "" {
				units = append(units, x)
			}
			preds := append([]string{}, rev[x]...)
			sort.Strings(preds)
			for _, p := range preds {
				if _, ok := next[p]; !ok {
					next[p] = x
					queue = append(queue, p)
				}
			}
		}
		sort.Strings(units)
		for _, u := range units {
			var p []string
			for x := u; x != ""; x = next[x] {
				p = append(p, NodeLabel(nodes[x]))
			}
			if len(p) > 1 {
				rep.Paths = append(rep.Paths, p)
			}
		}
	}
	for _, e := range g.Edges {
		for _, t := range targets {
			if nodeID(e.To) == t {
				rep.Edges = append(rep.Edges, e)
			}
		}
	}
	return rep
}

// DependencyTree is the whole graph, or with pkg the part below the
// packages it names.
func DependencyTree(root, pkg string) DepGraphReport {
	g := DependencyGraph(root)
	rep := DepGraphReport{Edges: g.Edges, Gaps: nonNilGaps(g.Gaps), Package: pkg}
	if rep.Edges == nil {
		rep.Edges = []grove.DependencyGraphEdge{}
	}
	if pkg == "" {
		return rep
	}
	adj := map[string][]grove.DependencyGraphEdge{}
	var starts []string
	seenStart := map[string]bool{}
	for _, e := range g.Edges {
		adj[nodeID(e.From)] = append(adj[nodeID(e.From)], e)
		for _, n := range []grove.DependencyGraphNode{e.From, e.To} {
			if id := nodeID(n); matchesPackage(n, pkg) && !seenStart[id] {
				seenStart[id] = true
				starts = append(starts, id)
				rep.Matches = append(rep.Matches, NodeLabel(n))
			}
		}
	}
	sort.Strings(rep.Matches)
	rep.Edges = []grove.DependencyGraphEdge{}
	seen := map[string]bool{}
	stack := starts
	for len(stack) > 0 {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[x] {
			continue
		}
		seen[x] = true
		for _, e := range adj[x] {
			rep.Edges = append(rep.Edges, e)
			stack = append(stack, nodeID(e.To))
		}
	}
	return rep
}

func nonNilGaps(g []grove.DependencyGraphGap) []grove.DependencyGraphGap {
	if g == nil {
		return []grove.DependencyGraphGap{}
	}
	return g
}

// FormatDependencyWhy writes --why for a reader.
func FormatDependencyWhy(rep DepGraphReport) string {
	var b strings.Builder
	if len(rep.Matches) == 0 {
		fmt.Fprintf(&b, "%s: no package of that name in the dependency graph\n", rep.Package)
	}
	for _, p := range rep.Paths {
		b.WriteString(strings.Join(p, " -> "))
		b.WriteByte('\n')
	}
	writeGraphGaps(&b, rep.Gaps)
	return b.String()
}

// FormatDependencyTree writes --tree for a reader: each build unit (or
// each package asked about) with what it depends on below it; a package
// already shown is marked (*) and not expanded again.
func FormatDependencyTree(rep DepGraphReport) string {
	var b strings.Builder
	adj := map[string][]grove.DependencyGraphEdge{}
	nodes := map[string]grove.DependencyGraphNode{}
	hasParent := map[string]bool{}
	for _, e := range rep.Edges {
		f, t := nodeID(e.From), nodeID(e.To)
		adj[f] = append(adj[f], e)
		nodes[f], nodes[t] = e.From, e.To
		if e.From.Unit == "" || e.To.Unit != "" {
			hasParent[t] = true
		}
	}
	for k := range adj {
		sort.SliceStable(adj[k], func(i, j int) bool { return NodeLabel(adj[k][i].To) < NodeLabel(adj[k][j].To) })
	}
	var roots []string
	for id, n := range nodes {
		if rep.Package != "" {
			if matchesPackage(n, rep.Package) {
				roots = append(roots, id)
			}
		} else if n.Unit != "" && !hasParent[id] {
			roots = append(roots, id)
		}
	}
	sort.Slice(roots, func(i, j int) bool { return NodeLabel(nodes[roots[i]]) < NodeLabel(nodes[roots[j]]) })
	if len(roots) == 0 && rep.Package != "" {
		fmt.Fprintf(&b, "%s: no package of that name in the dependency graph\n", rep.Package)
	}
	shown := map[string]bool{}
	repeated := false
	var walk func(id, prefix string)
	walk = func(id, prefix string) {
		for i, e := range adj[id] {
			last := i == len(adj[id])-1
			branch, cont := "├── ", "│   "
			if last {
				branch, cont = "└── ", "    "
			}
			t := nodeID(e.To)
			line := NodeLabel(e.To)
			if e.Kind != "" {
				line += " [" + e.Kind + "]"
			}
			if e.Note != "" {
				line += " (" + e.Note + ")"
			}
			if shown[t] && len(adj[t]) > 0 {
				b.WriteString(prefix + branch + line + " (*)\n")
				repeated = true
				continue
			}
			b.WriteString(prefix + branch + line + "\n")
			shown[t] = true
			walk(t, prefix+cont)
		}
	}
	for _, r := range roots {
		b.WriteString(NodeLabel(nodes[r]) + "\n")
		shown[r] = true
		walk(r, "")
	}
	if repeated {
		b.WriteString("(*) shown above\n")
	}
	writeGraphGaps(&b, rep.Gaps)
	return b.String()
}

func writeGraphGaps(b *strings.Builder, gaps []grove.DependencyGraphGap) {
	if len(gaps) == 0 {
		return
	}
	b.WriteString("not known:\n")
	for _, g := range gaps {
		fmt.Fprintf(b, "  %s: %s\n", g.File, g.Reason)
	}
}

// mavenCand is one candidate edge of a Maven module's graph.
type mavenCand struct {
	to   string // a selected group:artifact, or "unit:<dir>"
	kind string
	excl []string
}

// mavenWalk emits the edges reached from root.
func mavenWalk(cands map[string][]mavenCand, root string, emit func(from, to, kind string)) {
	// Walk from the module carrying the exclusions each path accumulates:
	// an edge is the build's when some path reaches its node without
	// excluding where it leads (an exclusion holds only below the
	// dependency that declares it).
	excluded := func(set map[string]bool, ga string) bool {
		g, a, _ := strings.Cut(ga, ":")
		return set[ga] || set[g+":*"] || set["*:"+a] || set["*:*"]
	}
	type state struct {
		node string
		excl map[string]bool
	}
	stateKey := func(s state) string {
		keys := make([]string, 0, len(s.excl))
		for k := range s.excl {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return s.node + "|" + strings.Join(keys, ",")
	}
	queue := []state{{node: root, excl: map[string]bool{}}}
	visited := map[string]bool{stateKey(queue[0]): true}
	for len(queue) > 0 && len(visited) < 200000 {
		s := queue[0]
		queue = queue[1:]
		for _, c := range cands[s.node] {
			if !strings.HasPrefix(c.to, "unit:") && excluded(s.excl, c.to) {
				continue
			}
			if s.node == root || !strings.HasPrefix(s.node, "unit:") {
				// A sibling module's own edges are its call's.
				kind := ""
				if s.node == root {
					kind = c.kind
				}
				emit(s.node, c.to, kind)
			}
			next := state{node: c.to, excl: s.excl}
			if len(c.excl) > 0 {
				next.excl = map[string]bool{}
				for k := range s.excl {
					next.excl[k] = true
				}
				for _, x := range c.excl {
					next.excl[x] = true
				}
			}
			if k := stateKey(next); !visited[k] {
				visited[k] = true
				queue = append(queue, next)
			}
		}
	}
}
