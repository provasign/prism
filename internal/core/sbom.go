package core

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/grove"
)

// A software bill of materials: the third-party packages the repository's
// build units resolve, at the versions their build files state now: Go
// modules (each go.mod; a go.work inside the repository, never one above
// it), npm packages (package-lock, pnpm and yarn locks), Cargo, Composer,
// NuGet and Python locks, and for Java the classpath the Java pass gave
// javac. No package manager runs. The index tells which languages the
// repository has, for completeness.

// SBOMComponent is one package at one version, however many build units
// or install paths use it.
type SBOMComponent struct {
	Ref       string `json:"ref"`
	Ecosystem string `json:"ecosystem"` // go, npm, maven, cargo, composer, nuget, pypi
	Group     string `json:"group,omitempty"`
	Name      string `json:"name"`
	Version   string `json:"version,omitempty"`
	PURL      string `json:"purl,omitempty"`
	// Replaces: Go module paths the code imports and a replace directive
	// builds with this module.
	Replaces []string `json:"replaces,omitempty"`
	// Evidence: how the version is known (locked, declared, observed,
	// unknown), the weakest of the instances.
	Evidence string `json:"evidence"`
	Direct   bool   `json:"direct,omitempty"`
	// Dev: every instance is a development dependency (npm devDependencies).
	Dev   bool `json:"dev,omitempty"`
	Local bool `json:"local,omitempty"`
	// POMOnly: a Maven-repository module without an artifact (a platform or
	// BOM Gradle resolved); its purl says type=pom.
	POMOnly bool `json:"pomOnly,omitempty"`
	// Scopes: the build units (repo-relative directories, "." the root)
	// that use it;
	// Paths: npm's install locations; Sources: the files the versions
	// were read from.
	Scopes  []string `json:"scopes,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	Sources []string `json:"sources,omitempty"`
	// Licenses: as the package's own metadata on this machine states them
	// (see licenseReader); empty when not read, with a note saying why.
	Licenses []string `json:"licenses,omitempty"`
	Notes    []string `json:"notes,omitempty"`
	// Qualifiers: purl qualifiers the lockfile fixes (rrev,
	// repository_revision). They distinguish otherwise identical revisions.
	Qualifiers map[string]string `json:"qualifiers,omitempty"`
	// Crypto: with --crypto, what the CBOM says the repository's own code
	// does through this package (sbomcrypto.go); nil when not asked or
	// when no crypto site goes through it.
	Crypto *SBOMCrypto `json:"crypto,omitempty"`
}

// SBOMReport is what an SBOM is written from.
type SBOMReport struct {
	Source     *BOMSource      `json:"source,omitempty"`
	Components []SBOMComponent `json:"components"`
	Coverage   []DepsCoverage  `json:"coverage"`
	// Complete: every package's version is pinned (a lockfile, go.mod, the
	// recorded classpath) and every language present has its dependencies
	// resolved.
	Complete   bool   `json:"complete"`
	Incomplete string `json:"incomplete,omitempty"`
	// Units: the repository's build units (directories) the graph starts
	// from; Edges: which unit or package depends on which, by Ref.
	Units []SBOMUnit `json:"units,omitempty"`
	Edges []SBOMEdge `json:"edges,omitempty"`
	// GraphIncomplete: the files whose dependency edges are not all known;
	// empty when every component's dependencies are.
	GraphIncomplete string `json:"graphIncomplete,omitempty"`
	// LicenseLookup: with SBOMOptions.FetchLicenses, what the lookup could
	// not do; empty when it answered for every package asked.
	LicenseLookup          string `json:"licenseLookup,omitempty"`
	LicenseLookupRequested bool   `json:"licenseLookupRequested,omitempty"`
	// NotCounted: the source files left out of the report (bomScope), by
	// reason; they do not make it incomplete.
	NotCounted string `json:"notCounted,omitempty"`
	// Resolved: with SBOMOptions.Resolve, the build files a package
	// manager resolved now; ResolveFailed: the ones it could not, and why.
	Resolved      []string `json:"resolved,omitempty"`
	ResolveFailed []string `json:"resolveFailed,omitempty"`
	// Vulnerabilities: with SBOMOptions.Vulnerabilities, the known
	// vulnerabilities of the listed versions; VulnerabilityLookup says
	// what was asked, of whom and when. Nil when not asked: unknown, not
	// none.
	Vulnerabilities     []SBOMVulnerability `json:"vulnerabilities,omitempty"`
	VulnerabilityLookup *SBOMVulnLookup     `json:"vulnerabilityLookup,omitempty"`
	// NotRead: directories holding build files that are left out on
	// purpose (test fixtures, dot-directories other than .github and
	// tools' own); they do not make the SBOM incomplete.
	NotRead []grove.SkippedDir `json:"notRead,omitempty"`
	// Crypto: set when the SBOM was matched against the CBOM.
	Crypto *SBOMCryptoSummary `json:"crypto,omitempty"`
}

// SBOMUnit is a build unit: a directory with a build file and lockfile.
type SBOMUnit struct {
	Ref        string   `json:"ref"`
	Dir        string   `json:"dir"`
	Ecosystems []string `json:"ecosystems"`
	// Component: the unit is a local component of the list (a workspace
	// member, a module of this repository), whose Ref it has.
	Component bool `json:"component,omitempty"`
}

var (
	linkedTo   = regexp.MustCompile(`^linked to (.+)$`)
	inThisRepo = regexp.MustCompile(`the directory (.+) in this repository`)
)

// localUnitDir is the repository directory a local dependency is built
// from, as its note states it: an npm link or workspace, a Go replacement.
func localUnitDir(d grove.ResolvedDependency) (string, bool) {
	if m := linkedTo.FindStringSubmatch(d.Note); m != nil {
		dir := path.Clean(path.Join(d.Scope, m[1]))
		if dir != ".." && !strings.HasPrefix(dir, "../") {
			return dir, true
		}
	}
	if m := inThisRepo.FindStringSubmatch(d.Note); m != nil {
		return path.Clean(m[1]), true
	}
	return "", false
}

// SBOMEdge is one "depends on" between build units and components.
type SBOMEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind,omitempty"` // dev, optional, peer, provided, indirect
	Note string `json:"note,omitempty"`
}

// unitRef is a build unit's ref: its directory.
func unitRef(dir string) string {
	return "prism:unit:" + strings.TrimPrefix(dir, "./")
}

// graphComponent is the SBOM component a package node names (its ref and
// purl are the component's).
func graphComponent(n grove.DependencyGraphNode) SBOMComponent {
	c := SBOMComponent{Ecosystem: n.Ecosystem, Name: n.Name, Version: n.Version}
	switch {
	case n.Ecosystem == "npm" && strings.HasPrefix(n.Name, "@"):
		c.Group, c.Name, _ = strings.Cut(n.Name, "/")
	case n.Ecosystem == "maven":
		c.Group, c.Name, _ = strings.Cut(n.Name, ":")
	}
	c.PURL = purlOf(c)
	c.Ref = c.PURL
	if c.Ref == "" {
		c.Ref = c.Ecosystem + ":" + n.Name + "@" + n.Version
	}
	return c
}

// purlRefOf is the ref add gives a component.
func purlRefOf(c SBOMComponent) string {
	if r := purlOf(c); r != "" {
		return r
	}
	r := c.Ecosystem + ":" + c.Name
	if c.Version != "" {
		r += "@" + c.Version
	}
	return r
}

// EvidenceResolved: the version a package manager chose when asked now
// (SBOMOptions.Resolve); the repository pins none.
const EvidenceResolved = "resolved"

var evidenceRank = map[string]int{grove.EvidenceLocked: 0, EvidenceResolved: 1, grove.EvidenceDeclared: 2, grove.EvidenceObserved: 3, grove.EvidenceUnknown: 4}

// sbomAdder records one component under a scope, path and source.
type sbomAdder func(c SBOMComponent, scope, path, source, note string, direct, dev bool)

type sbomGraphInput struct {
	root          string
	byRef         map[string]*SBOMComponent
	unitComponent map[string]string // unit dir -> the local component it is
	add           sbomAdder
	lr            *licenseReader
	javaRecorded  bool
}

// sbomGraph records the dependency graph's units and edges in rep, and
// what the graph does not know.
func sbomGraph(rep *SBOMReport, g DepGraph, in sbomGraphInput) {
	root, byRef, unitComponent, add, lr, javaRecorded := in.root, in.byRef, in.unitComponent, in.add, in.lr, in.javaRecorded
	// The dependency graph; a Java package only the graph names (a Gradle
	// runtime-only dependency, not on javac's classpath) is a component too.
	units := map[string]*SBOMUnit{}
	seenEdge := map[string]int{}
	// Grove graph endpoints can lack revision qualifiers. Only bind those
	// endpoints when there is a unique component for the coordinate.
	qualified := map[string][]string{}
	for ref, c := range byRef {
		if len(c.Qualifiers) > 0 {
			base, _, _ := strings.Cut(ref, "?")
			qualified[base] = append(qualified[base], ref)
		}
	}
	var notListed missing
	for _, e := range g.Edges {
		ends := [2]string{}
		ok := true
		for i, n := range []grove.DependencyGraphNode{e.From, e.To} {
			if n.Unit != "" {
				r := unitRef(n.Unit)
				u := units[r]
				if u == nil {
					u = &SBOMUnit{Ref: r, Dir: n.Unit}
					if cr, ok := unitComponent[n.Unit]; ok && byRef[cr] != nil {
						u.Ref, u.Component = cr, true
					}
					units[r] = u
				}
				r = u.Ref
				u.Ecosystems = appendUnique(u.Ecosystems, n.Ecosystem)
				ends[i] = r
				continue
			}
			c := graphComponent(n)
			if refs := qualified[c.Ref]; len(refs) > 0 {
				if len(refs) > 1 || byRef[c.Ref] != nil {
					notListed.add(c.Ref + " (ambiguous revision)")
					ok = false
					continue
				}
				c.Ref = refs[0]
			}
			if byRef[c.Ref] == nil {
				if f := g.Files[c.Ref]; f != "" && n.Ecosystem == "maven" {
					c.Evidence = grove.EvidenceLocked
					var licNote string
					c.Licenses, licNote = lr.jarLicenses(f, c.Group, c.Name, c.Version)
					c.Notes = appendUnique(c.Notes, licNote)
					add(c, "", "", ".grove/java-classpath-used.json", "on a runtime or test classpath only", false, false)
				} else if g.POMOnly[c.Ref] && n.Ecosystem == "maven" {
					c.Evidence = grove.EvidenceLocked
					c.POMOnly = true
					add(c, "", "", ".grove/java-classpath-used.json",
						"no artifact: a platform (BOM) or POM-only module Gradle resolved; on no classpath", false, false)
				} else {
					notListed.add(c.Ref)
					ok = false
					continue
				}
			}
			ends[i] = c.Ref
		}
		if !ok {
			continue
		}
		k := ends[0] + "\x00" + ends[1]
		if i, dup := seenEdge[k]; dup {
			if e.Kind == "" || rep.Edges[i].Kind == "dev" && e.Kind != "dev" {
				rep.Edges[i].Kind = e.Kind
			}
			continue
		}
		seenEdge[k] = len(rep.Edges)
		rep.Edges = append(rep.Edges, SBOMEdge{From: ends[0], To: ends[1], Kind: e.Kind, Note: e.Note})
	}
	for _, u := range units {
		rep.Units = append(rep.Units, *u)
	}
	sort.Slice(rep.Units, func(i, j int) bool { return rep.Units[i].Dir < rep.Units[j].Dir })
	var graphGaps []string
	for _, gp := range g.Gaps {
		graphGaps = append(graphGaps, gp.File+" ("+gp.Reason+")")
	}
	if notListed.n() > 0 {
		graphGaps = append(graphGaps, itoa(notListed.n())+" graph nodes not in the package list"+notListed.list())
	}
	if javaRecorded {
		if _, ok := grove.JavaModuleResolutions(root); !ok {
			graphGaps = append(graphGaps, "java (no per-module resolution recorded: run prism index)")
		}
	}
	rep.GraphIncomplete = strings.Join(graphGaps, ", ")
	markJavaScope(rep, byRef)
}

// A classpath by itself does not establish production use. Walk the recorded
// unit graph both with and without development edges. An unreachable jar
// has unknown scope. A production path wins across units.
func markJavaScope(rep *SBOMReport, components map[string]*SBOMComponent) {
	out := map[string][]SBOMEdge{}
	for _, e := range rep.Edges {
		out[e.From] = append(out[e.From], e)
	}
	reach := func(dev bool) map[string]bool {
		seen := map[string]bool{}
		var q []string
		for _, u := range rep.Units {
			q = append(q, u.Ref)
		}
		for len(q) > 0 {
			r := q[0]
			q = q[1:]
			if seen[r] {
				continue
			}
			seen[r] = true
			for _, e := range out[r] {
				if dev || e.Kind != "dev" {
					q = append(q, e.To)
				}
			}
		}
		return seen
	}
	all, prod := reach(true), reach(false)
	for r, c := range components {
		if c.Ecosystem != "maven" || c.Local || !all[r] {
			continue
		}
		c.Dev = !prod[r]
		if c.Dev && rep.GraphIncomplete != "" {
			c.Notes = appendUnique(c.Notes, "only development paths recorded in a partial graph")
		}
	}
}

// SBOMOptions widens what an SBOM reads.
type SBOMOptions struct {
	// FetchLicenses looks up, at deps.dev, the license of a package whose
	// license is not on this machine (sbomlicense_fetch.go). Off: nothing
	// leaves the machine.
	FetchLicenses bool
	// Resolve asks each package manager, for a build file no lockfile
	// pins and nothing installed answers for, which versions it would
	// install now (sbomresolve.go). It runs in a temporary copy of the
	// build files; the repository is not written to. Off: no package
	// manager runs.
	Resolve bool
	// Vulnerabilities looks up, at OSV, the known vulnerabilities of each
	// listed package version (sbomvuln.go). Off: nothing leaves the machine.
	Vulnerabilities bool
	// Fixtures reads the build files below test-fixture directories
	// (fixtures, __fixtures__) too. Off: they are left out and named in
	// NotRead, since a fixture's lockfile lists what a test installs, not
	// what the project ships.
	Fixtures bool
	// Sources, when not nil, is the repository's source files as
	// SBOMSourcesUnindexed listed them: the repository has no index and
	// its SBOM needs none, so nothing is read from one.
	Sources map[string][]string

	gradle     gradleAsk // tests: the Gradle build's answer
	licenseAPI string    // tests: the services' addresses
	vulnAPI    string
	now        func() time.Time
}

func (o SBOMOptions) time() time.Time {
	if o.now != nil {
		return o.now()
	}
	return time.Now()
}

// hasJVMCode: the coverage counts Java or Kotlin files. Per-module
// resolution matters only where there is JVM code to build.
func hasJVMCode(cov []DepsCoverage) bool {
	for _, c := range cov {
		if c.Files > 0 && (c.Language == "java" || c.Language == "kotlin") {
			return true
		}
	}
	return false
}

// asFetched names Go modules as the build fetches them: with a replace
// directive that is another module than the one the code imports, and the
// imported path at the replacement's version is no module at all. A build
// unit has its own replacements: another may use the module itself.
func asFetched(deps []grove.ResolvedDependency, g *DepGraph) ([]grove.ResolvedDependency, map[string][]string) {
	fetched := map[[3]string]string{} // unit, imported path, version
	replaces := map[string][]string{} // fetched path@version -> the paths imported
	out := slices.Clone(deps)
	for i := range out {
		if d := &out[i]; d.Fetched != "" {
			fetched[[3]string{d.Scope, d.Name, d.Version}] = d.Fetched
			at := d.Fetched + "@" + d.Version
			replaces[at] = appendUnique(replaces[at], d.Name)
			d.Note = "in place of " + d.Name + ", which the code imports (replace)"
			d.Name = d.Fetched
		}
	}
	if len(fetched) == 0 {
		return deps, nil
	}
	edges := slices.Clone(g.Edges)
	for i := range edges {
		for _, n := range []*grove.DependencyGraphNode{&edges[i].From, &edges[i].To} {
			if f := fetched[[3]string{edges[i].Scope, n.Name, n.Version}]; f != "" && n.Ecosystem == "go" {
				n.Name = f
			}
		}
	}
	g.Edges = edges
	return out, replaces
}

// SBOM lists the repository's resolved third-party packages.
func SBOM(ctx context.Context, root string, opts SBOMOptions) (SBOMReport, error) {
	rep := SBOMReport{Components: []SBOMComponent{}}
	grove.ReadFixtureBuilds(root, opts.Fixtures)
	imports := opts.Sources
	if imports == nil {
		var err error
		if imports, err = grove.ReadFileImports(ctx, root); err != nil {
			return rep, err
		}
	}
	var scope *bomScope
	rep.Coverage, scope, rep.NotCounted = bomCoverage(ctx, root, imports)
	if opts.Sources != nil {
		unindexedCoverage(rep.Coverage)
	}
	byRef := map[string]*SBOMComponent{}
	var gaps []string
	add := func(c SBOMComponent, scope, path, source, note string, direct, dev bool) {
		if c.Version == "" && !c.Local {
			c.Evidence = grove.EvidenceUnknown
		}
		c.PURL = purlOf(c)
		c.Ref = c.PURL
		if c.POMOnly && c.PURL != "" {
			c.PURL += "?type=pom"
		}
		if c.PURL != "" && len(c.Qualifiers) > 0 {
			c.PURL += purlQualifiers(c.Qualifiers)
			c.Ref = c.PURL
		}
		if c.Ref == "" {
			c.Ref = c.Ecosystem + ":" + c.Name
			if c.Version != "" {
				c.Ref += "@" + c.Version
			}
		}
		e := byRef[c.Ref]
		if e == nil {
			e = &c
			e.Dev = true
			byRef[c.Ref] = e
		} else if evidenceRank[c.Evidence] > evidenceRank[e.Evidence] {
			e.Evidence = c.Evidence
		}
		e.Direct = e.Direct || direct
		e.Dev = e.Dev && dev
		e.Scopes = appendUnique(e.Scopes, scope)
		e.Paths = appendUnique(e.Paths, path)
		e.Sources = appendUnique(e.Sources, source)
		e.Notes = appendUnique(e.Notes, note)
	}
	lr := newLicenseReader(root)
	unitComponent := map[string]string{} // unit dir -> the local component it is
	deps, g, unlocked := grove.RepositoryDependencies(root), DependencyGraph(root), grove.UnlockedManifests(root)
	if opts.Resolve {
		res := resolveUnpinned(ctx, root, deps, unlocked, opts.time(), opts.Fixtures)
		deps, unlocked = res.deps, res.unlocked
		res.graph(&g)
		rep.Resolved, rep.ResolveFailed = res.done, res.failed
		lr.resolved = res.licenses
		lr.npmPublic = res.npmPublic
	}
	deps, replaces := asFetched(deps, &g)
	if opts.FetchLicenses || opts.Vulnerabilities {
		if lr.npmPublic == nil {
			lr.npmPublic = make(map[string]bool)
		}
		for _, d := range deps {
			if d.Ecosystem == "npm" && d.Evidence != EvidenceResolved {
				lr.recordNPM(d)
			}
		}
	}
	javaNamed, javaLocked := sbomPackages(deps, lr, add, unitComponent)
	javaNote, javaRecorded := sbomJava(root, g, lr, add, unitComponent, javaNamed, javaLocked)
	gradleRead := false
	if file := gradleBesidePOM(root); opts.Resolve && file != "" {
		ask := opts.gradle
		if ask == nil {
			ask = grove.GradleBuildResolution
		}
		done, failed := sbomGradleBeside(ctx, root, file, ask, lr, byRef, add, opts.time())
		if gradleRead = done != ""; gradleRead {
			rep.Resolved = append(rep.Resolved, done)
			g.Gaps = append(g.Gaps, grove.DependencyGraphGap{File: file, Reason: "the edges are Maven's, from pom.xml: what the Gradle build's packages depend on is not in the graph"})
			sortGraph(&g)
		} else {
			rep.ResolveFailed = append(rep.ResolveFailed, failed)
		}
	}
	sbomGraph(&rep, g, sbomGraphInput{root: root, byRef: byRef, unitComponent: unitComponent, add: add, lr: lr, javaRecorded: javaRecorded && hasJVMCode(rep.Coverage)})
	gaps = append(gaps, unlockedGaps(unlocked, scope)...)
	for _, f := range rep.ResolveFailed {
		gaps = append(gaps, "not resolved: "+f)
	}
	gaps = append(gaps, sbomLanguageGaps(root, rep.Coverage, javaNote, javaRecorded, gradleRead)...)
	gaps = append(gaps, unnamedImportGaps(root, imports, scope, byRef, unlocked)...)
	if opts.FetchLicenses || opts.Vulnerabilities {
		comps := make([]*SBOMComponent, 0, len(byRef))
		for _, c := range byRef {
			comps = append(comps, c)
		}
		if opts.FetchLicenses {
			rep.LicenseLookupRequested = true
			rep.LicenseLookup = fetchLicenses(ctx, lr, opts.licenseAPI, comps)
		}
		if opts.Vulnerabilities {
			rep.Vulnerabilities, rep.VulnerabilityLookup = lookupVulnerabilities(ctx, lr, opts.vulnAPI, comps, opts.time())
		}
	}
	for _, c := range byRef {
		if c.Ecosystem == "go" {
			c.Replaces = replaces[c.Name+"@"+c.Version]
		}
		rep.Components = append(rep.Components, *c)
	}
	gaps = append(gaps, unpinnedGaps(rep.Components)...)
	sort.Slice(rep.Components, func(i, j int) bool { return rep.Components[i].Ref < rep.Components[j].Ref })
	rep.Complete = len(gaps) == 0
	rep.Incomplete = strings.Join(gaps, ", ")
	rep.NotRead = grove.SkippedBuildDirs(root)
	return rep, nil
}

// sbomPackages adds the packages the build files and lockfiles give. Java
// packages come from the recorded classpath: what the build files name
// (named) says which of them are direct, and is listed itself only where
// the classpath does not hold the package; locked are gradle.lockfile's.
func sbomPackages(deps []grove.ResolvedDependency, lr *licenseReader, add sbomAdder, unitComponent map[string]string) (javaNamed, javaLocked []grove.ResolvedDependency) {
	for _, d := range deps {
		if d.Ecosystem == "maven" {
			if d.Asks != "" {
				javaNamed = append(javaNamed, d)
			} else {
				javaLocked = append(javaLocked, d)
			}
			continue
		}
		c := SBOMComponent{Ecosystem: d.Ecosystem, Name: d.Name, Version: d.Version, Evidence: d.Evidence, Local: d.Local, Qualifiers: d.Qualifiers}
		var licNote string
		c.Licenses, licNote = lr.licensesOf(d)
		c.Notes = appendUnique(c.Notes, licNote)
		if d.Ecosystem == "npm" && strings.HasPrefix(d.Name, "@") {
			c.Group, c.Name, _ = strings.Cut(d.Name, "/")
		}
		note := d.Note
		if d.Asks != "" {
			note = asksNote(d)
		}
		unit := d.Scope
		if unit == "" {
			unit = "." // the repository's root build unit
		}
		add(c, unit, d.Path, d.Source, note, d.Direct, d.Dev)
		if d.Local {
			if dir, ok := localUnitDir(d); ok {
				if _, dup := unitComponent[dir]; !dup {
					unitComponent[dir] = purlRefOf(c)
				}
			}
		}
	}
	return javaNamed, javaLocked
}

// sbomJava adds the recorded Java classpath's packages, then
// gradle.lockfile's modules and the packages only a pom.xml or
// build.gradle names where no classpath holds them. It returns the
// classpath record's note and whether there is a record.
func sbomJava(root string, g DepGraph, lr *licenseReader, add sbomAdder, unitComponent map[string]string, javaNamed, javaLocked []grove.ResolvedDependency) (string, bool) {
	entries, javaNote, javaRecorded := grove.JavaClasspath(root)
	javaDirect := map[string]bool{} // group:artifact a build file names
	for _, d := range javaNamed {
		javaDirect[d.Name] = true
	}
	onClasspath := map[string]bool{}
	for _, e := range entries {
		if e.Directory {
			continue // a module's own build output
		}
		onClasspath[e.Group+":"+e.Artifact] = true
		c := SBOMComponent{Ecosystem: "maven", Group: e.Group, Name: e.Artifact, Version: e.Version, Evidence: e.Evidence}
		if c.Name == "" {
			// Coordinates unknown: the jar's file name (its path is
			// machine-local and is never written).
			c.Name, c.Group, c.Version = filepath.Base(e.Entry), "", ""
		}
		var licNote string
		c.Licenses, licNote = lr.jarLicenses(e.Entry, e.Group, e.Artifact, e.Version)
		c.Notes = appendUnique(c.Notes, licNote)
		if e.Classifier != "" {
			c.Notes = append(c.Notes, "classifier "+e.Classifier)
		}
		if dir, ok := g.Modules[purlRefOf(c)]; ok {
			// A module of this repository, installed: first-party.
			c.Local = true
			c.Notes = appendUnique(c.Notes, "a module of this repository ("+dir+"), from the local Maven repository")
			if _, dup := unitComponent[dir]; !dup {
				unitComponent[dir] = purlRefOf(c)
			}
		}
		add(c, "", "", ".grove/java-classpath-used.json", e.Note, javaDirect[e.Group+":"+e.Artifact] && !c.Local, false)
	}
	// gradle.lockfile's modules, and the packages only a pom.xml or
	// build.gradle names where no classpath holds them.
	for _, d := range append(javaLocked, javaNamed...) {
		if d.Asks != "" && onClasspath[d.Name] {
			continue
		}
		c := SBOMComponent{Ecosystem: "maven", Version: d.Version, Evidence: d.Evidence}
		c.Group, c.Name, _ = strings.Cut(d.Name, ":")
		if _, own := g.Modules[purlRefOf(c)]; own {
			continue // a module of this repository
		}
		note := d.Note
		if d.Asks != "" {
			note = asksNote(d)
		} else {
			onClasspath[d.Name] = true
		}
		unit := d.Scope
		if unit == "" {
			unit = "."
		}
		add(c, unit, "", d.Source, note, d.Direct || javaDirect[d.Name], d.Dev)
	}
	return javaNote, javaRecorded
}

// sbomLanguageGaps names the languages present whose packages are not
// all known.
func sbomLanguageGaps(root string, coverage []DepsCoverage, javaNote string, javaRecorded, gradleRead bool) []string {
	var gaps []string
	for _, c := range coverage {
		if c.Files == 0 {
			continue
		}
		switch c.Language {
		// Packages come from these languages' lockfiles, checked against
		// Syft; a build file no lockfile covers is a gap above.
		case "go", "typescript", "javascript", "rust", "php", "csharp", "python", "swift", "objective-c":
		case "java":
			switch {
			case !javaRecorded:
				gaps = append(gaps, "java (no classpath recorded"+map[bool]string{true: ": " + javaNote, false: ""}[javaNote != ""]+")")
			case strings.HasPrefix(javaNote, "no JDK"):
				gaps = append(gaps, "java (no classpath: "+javaNote+")")
			case javaNote != "":
				// A classpath recorded empty or in part (no Gradle or
				// Maven to ask, a module that did not resolve): the
				// packages it would have named are missing.
				gaps = append(gaps, "java (the classpath is not whole: "+javaNote+")")
			}
			// The index takes Maven's classpath when the root has a
			// pom.xml; a Gradle build beside it can bring other packages.
			// --resolve asks it (sbomGradleBeside).
			if g := gradleBesidePOM(root); g != "" && !gradleRead {
				gaps = append(gaps, "java (the Gradle build "+g+" is not read: the classpath is Maven's, from pom.xml; --resolve asks Gradle too)")
			}
		default:
			gaps = append(gaps, c.Language+" (dependencies not verified)")
		}
	}
	return gaps
}

// unpinnedGaps counts the packages no lockfile pins: with no version at
// all (only a build file names them), at the version a build file states
// (a requirements.txt "==", a csproj), at the version installed on this
// machine, or at the version a package manager chose when asked now.
func unpinnedGaps(comps []SBOMComponent) []string {
	unversioned, declared, installed, resolved := 0, 0, 0, 0
	for _, c := range comps {
		if c.Evidence == grove.EvidenceLocked || (c.Ecosystem == "go" && c.Evidence == grove.EvidenceDeclared) || c.Local {
			continue
		}
		switch {
		case c.Version == "":
			unversioned++
		case c.Evidence == grove.EvidenceObserved:
			installed++
		case c.Evidence == EvidenceResolved:
			resolved++
		default:
			declared++
		}
	}
	var gaps []string
	if unversioned > 0 {
		gaps = append(gaps, fmt.Sprintf("%d package(s) without a pinned version", unversioned))
	}
	if declared > 0 {
		gaps = append(gaps, fmt.Sprintf("%d package(s) at a version a build file states, not one a lockfile pins", declared))
	}
	if installed > 0 {
		gaps = append(gaps, fmt.Sprintf("%d package(s) at the version installed on this machine, not one a lockfile pins", installed))
	}
	if resolved > 0 {
		gaps = append(gaps, fmt.Sprintf("%d package(s) at the version a package manager chose now, not one a lockfile pins", resolved))
	}
	return gaps
}

// asksNote says what a build file asks for, for a package nothing pins.
func asksNote(d grove.ResolvedDependency) string {
	if d.Version != "" && d.Ecosystem == "maven" {
		return "the build file asks for this version; no resolved classpath holds it, so the build may select another"
	}
	if d.Version != "" {
		return "the build file asks for exactly this version; no lockfile pins it"
	}
	if d.Ecosystem == "maven" && d.Asks == "any version" {
		// The version is a property, or a parent or imported BOM sets it.
		return "the build file names it and sets its version elsewhere (a property, a parent or a BOM); no resolved classpath holds it"
	}
	if d.Ecosystem == "maven" {
		return "the build file asks for " + d.Asks + "; no resolved classpath holds it"
	}
	return "the build file asks for " + d.Asks + "; no lockfile or installed copy says which version"
}

// gradleBesidePOM is the Gradle build file at root when root also has a
// pom.xml; "" otherwise.
func gradleBesidePOM(root string) string {
	if _, err := os.Stat(filepath.Join(root, "pom.xml")); err != nil {
		return ""
	}
	for _, f := range []string{"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"} {
		if _, err := os.Stat(filepath.Join(root, f)); err == nil {
			return f
		}
	}
	return ""
}

// notReadText is "fixtures (test fixtures), .devcontainer (a
// dot-directory)".
func notReadText(dirs []grove.SkippedDir) string {
	var parts []string
	for _, d := range dirs {
		parts = append(parts, d.Dir+" ("+d.Reason+")")
	}
	return strings.Join(parts, ", ")
}

func appendUnique(list []string, v string) []string {
	if v == "" {
		return list
	}
	for _, x := range list {
		if x == v {
			return list
		}
	}
	list = append(list, v)
	sort.Strings(list)
	return list
}

// purlOf is a component's package URL (github.com/package-url/purl-spec),
// or "" when its ecosystem has none Prism writes.
func purlOf(c SBOMComponent) string {
	esc := func(s string) string {
		// The characters purl reserves; '/' separates a namespace's parts.
		return strings.NewReplacer("%", "%25", "@", "%40", "?", "%3F", "#", "%23", "+", "%2B", " ", "%20").Replace(s)
	}
	ver := ""
	if c.Version != "" {
		ver = "@" + esc(c.Version)
	}
	switch c.Ecosystem {
	case "go":
		return "pkg:golang/" + strings.ReplaceAll(esc(c.Name), "%2B", "+") + ver
	case "npm":
		if c.Group != "" {
			return "pkg:npm/" + esc(c.Group) + "/" + esc(c.Name) + ver
		}
		return "pkg:npm/" + esc(c.Name) + ver
	case "maven":
		if c.Group == "" {
			return ""
		}
		return "pkg:maven/" + esc(c.Group) + "/" + esc(c.Name) + ver
	case "cargo":
		return "pkg:cargo/" + esc(c.Name) + ver
	case "composer":
		return "pkg:composer/" + esc(strings.ToLower(c.Name)) + ver
	case "nuget":
		return "pkg:nuget/" + esc(c.Name) + ver
	case "pypi":
		return "pkg:pypi/" + esc(strings.ReplaceAll(strings.ToLower(c.Name), "_", "-")) + ver
	case "swift":
		// The name is the repository: its host and owner are the namespace.
		return "pkg:swift/" + esc(c.Name) + ver
	case "cocoapods":
		return "pkg:cocoapods/" + esc(c.Name) + ver
	case "conan":
		return "pkg:conan/" + esc(c.Name) + ver
	case "vcpkg":
		return "pkg:vcpkg/" + esc(c.Name) + ver
	case "github":
		// A repository CMake fetches: the name is owner/repo, the version
		// the tag or commit.
		return "pkg:github/" + esc(c.Name) + ver
	case "generic":
		// Fetched from elsewhere: the address is a qualifier.
		return "pkg:generic/" + esc(c.Name) + ver
	}
	return ""
}

// purlQualifiers writes "?k=v&..." sorted by key, values percent-encoded.
func purlQualifiers(q map[string]string) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i == 0 {
			b.WriteByte('?')
		} else {
			b.WriteByte('&')
		}
		b.WriteString(k + "=" + strings.ReplaceAll(url.QueryEscape(q[k]), "+", "%20"))
	}
	return b.String()
}

var spdxTokenRe = regexp.MustCompile(`\(|\)|[A-Za-z0-9.+:-]+`)

// cdxLicense writes a license as CycloneDX takes it: an SPDX id, a valid
// SPDX expression of ids, or a name.
func cdxLicense(s string) []CDXLicenseChoice {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if spdxLicenseIDs[s] {
		return []CDXLicenseChoice{{License: &CDXLicense{ID: s}}}
	}
	if spdxExpression(s) {
		return []CDXLicenseChoice{{Expression: s}}
	}
	return []CDXLicenseChoice{{License: &CDXLicense{Name: s}}}
}

// cdxLicenses writes a package's licenses. CycloneDX takes a list of
// licenses or one expression, never both in one list: with several
// entries, an expression is written as a license named by it.
func cdxLicenses(ls []string) []CDXLicenseChoice {
	var out []CDXLicenseChoice
	for _, l := range ls {
		out = append(out, cdxLicense(l)...)
	}
	if len(out) < 2 {
		return out
	}
	for i, c := range out {
		if c.Expression != "" {
			out[i] = CDXLicenseChoice{License: &CDXLicense{Name: c.Expression}}
		}
	}
	return out
}

// spdxExpression reports a valid SPDX license expression (SPDX 2.3 annex
// D) of known ids: compound := simple | compound (AND|OR) compound |
// "(" compound ")", simple := id["+"] | LicenseRef-x, each optionally
// "WITH" an exception (CycloneDX's SPDX list holds the exceptions too). AND binds tighter than OR; validity does not
// depend on it.
func spdxExpression(s string) bool {
	toks := spdxTokenRe.FindAllString(s, -1)
	if strings.Join(toks, "") != strings.Join(strings.Fields(s), "") {
		return false // characters no token covers
	}
	i := 0
	var compound func() bool
	simple := func() bool {
		if i >= len(toks) {
			return false
		}
		t := toks[i]
		if t == "(" {
			i++
			if !compound() || i >= len(toks) || toks[i] != ")" {
				return false
			}
			i++
			return true
		}
		id := strings.TrimSuffix(t, "+")
		if !spdxLicenseIDs[id] && !strings.HasPrefix(id, "LicenseRef-") && !strings.HasPrefix(id, "DocumentRef-") {
			return false
		}
		i++
		if i < len(toks) && toks[i] == "WITH" {
			i++
			if i >= len(toks) || !spdxExceptionIDs[toks[i]] {
				return false
			}
			i++
		}
		return true
	}
	compound = func() bool {
		if !simple() {
			return false
		}
		for i < len(toks) && (toks[i] == "AND" || toks[i] == "OR") {
			i++
			if !simple() {
				return false
			}
		}
		return true
	}
	return compound() && i == len(toks)
}

// sbomScopeProps: what the SBOM does not cover, and what it left out.
func sbomScopeProps(rep SBOMReport) []CDXProperty {
	var props []CDXProperty
	for _, p := range [][2]string{{"prism:sbom:incomplete", rep.Incomplete}, {"prism:sbom:not-read", notReadText(rep.NotRead)}, {"prism:sbom:not-counted", rep.NotCounted}} {
		if p[1] != "" {
			props = append(props, CDXProperty{Name: p[0], Value: p[1]})
		}
	}
	return props
}

// newSBOMDocument starts the document: an SBOM made before the build,
// the vulnerabilities when they were looked up, and what was asked of a
// package manager.
func newSBOMDocument(rep SBOMReport, name, toolVersion string) CDXBOM {
	bom := newCDXBOM(name, toolVersion)
	bom.Metadata.Lifecycles = []CDXLifecycle{{Phase: "pre-build"}}
	if rep.VulnerabilityLookup != nil {
		v := cdxVulnerabilities(rep)
		bom.Vulnerabilities = &v
		bom.Metadata.Properties = append(bom.Metadata.Properties, vulnLookupProps(rep.VulnerabilityLookup)...)
	}
	if len(rep.Resolved) > 0 {
		bom.Metadata.Properties = append(bom.Metadata.Properties, CDXProperty{Name: "prism:sbom:resolved", Value: strings.Join(rep.Resolved, ", ")})
	}
	return bom
}

// CycloneDXSBOM writes the report as a CycloneDX 1.6 SBOM.
func CycloneDXSBOM(rep SBOMReport, name, toolVersion string) CDXBOM {
	bom := newSBOMDocument(rep, name, toolVersion)
	var direct []string
	for _, c := range rep.Components {
		x := CDXComponent{Type: "library", BOMRef: c.Ref, Group: c.Group, Name: c.Name, Version: c.Version, PURL: c.PURL}
		x.Licenses = cdxLicenses(c.Licenses)
		if c.Dev {
			x.Scope = "excluded"
		}
		prop := func(n, v string) {
			if v != "" {
				x.Properties = append(x.Properties, CDXProperty{Name: "prism:" + n, Value: v})
			}
		}
		prop("evidence", c.Evidence)
		for _, r := range c.Replaces {
			prop("replaces", r)
		}
		if c.Direct {
			prop("direct", "true")
			direct = append(direct, c.Ref)
		}
		if c.Local {
			prop("local", "true")
		}
		for _, s := range c.Scopes {
			prop("build-unit", "/"+strings.TrimPrefix(s, "."))
		}
		for _, p := range c.Paths {
			prop("install-path", p)
		}
		for _, s := range c.Sources {
			prop("source", s)
		}
		for _, n := range c.Notes {
			prop("note", n)
		}
		x.Properties = append(x.Properties, cdxSBOMCryptoProps(c)...)
		bom.Components = append(bom.Components, x)
	}
	agg := "complete"
	if !rep.Complete {
		agg = "incomplete"
	}
	bom.Compositions = []CDXComposition{{Aggregate: agg, Assemblies: []string{cdxRootRef}}}
	addSBOMMetadata(&bom, rep)
	return addSBOMDependencies(bom, rep, direct)
}

func addSBOMMetadata(bom *CDXBOM, rep SBOMReport) {
	if rep.LicenseLookupRequested {
		bom.Metadata.Properties = append(bom.Metadata.Properties, CDXProperty{Name: "prism:licenses:requested", Value: "true"})
	}
	bom.Metadata.Properties = append(bom.Metadata.Properties, sbomScopeProps(rep)...)
	bom.Metadata.Properties = append(bom.Metadata.Properties, rep.Source.properties()...)
	if rep.Crypto != nil {
		bom.Metadata.Properties = append(bom.Metadata.Properties, rep.Crypto.properties()...)
	}
	if rep.LicenseLookup != "" {
		bom.Metadata.Properties = append(bom.Metadata.Properties, CDXProperty{Name: "prism:licenses:lookup", Value: rep.LicenseLookup})
	}
	if rep.GraphIncomplete != "" {
		bom.Metadata.Properties = append(bom.Metadata.Properties, CDXProperty{Name: "prism:dependencies:incomplete", Value: rep.GraphIncomplete})
	}
}

func addSBOMDependencies(bom CDXBOM, rep SBOMReport, direct []string) CDXBOM {
	if len(rep.Edges) == 0 {
		// No graph: which package needs which is known only for the
		// repository's direct dependencies.
		bom.Dependencies = []CDXDependency{{Ref: cdxRootRef, DependsOn: direct}}
		bom.Compositions = append(bom.Compositions, CDXComposition{Aggregate: "incomplete_first_party_only", Dependencies: []string{cdxRootRef}})
		return bom
	}
	// Each build unit is an application component; the repository depends
	// on the units no other unit depends on (and any not otherwise reached).
	for _, u := range rep.Units {
		if u.Component {
			continue // listed above as the local component it is
		}
		x := CDXComponent{Type: "application", BOMRef: u.Ref, Name: u.Dir}
		for _, e := range u.Ecosystems {
			x.Properties = append(x.Properties, CDXProperty{Name: "prism:build-unit-ecosystem", Value: e})
		}
		bom.Components = append(bom.Components, x)
	}
	out := map[string][]string{}
	isUnit := map[string]bool{}
	for _, u := range rep.Units {
		isUnit[u.Ref] = true
	}
	// A Go module's // indirect requirement is not something it depends on
	// directly; CycloneDX has no edge kind to say so, and readers take a
	// unit's dependsOn as its direct dependencies. Such an edge is left out
	// when a package already depends on the target; one nothing else
	// reaches (its parent's go.mod not in the module cache) is kept.
	fromPackage := map[string]bool{}
	for _, e := range rep.Edges {
		if !isUnit[e.From] {
			fromPackage[e.To] = true
		}
	}
	hasUnitParent := map[string]bool{}
	for _, e := range rep.Edges {
		if e.Kind == "indirect" && isUnit[e.From] && fromPackage[e.To] {
			continue
		}
		out[e.From] = appendUnique(out[e.From], e.To)
		if isUnit[e.From] && isUnit[e.To] {
			hasUnitParent[e.To] = true
		}
	}
	var top []string
	for _, u := range rep.Units {
		if !hasUnitParent[u.Ref] {
			top = append(top, u.Ref)
		}
	}
	reached := map[string]bool{}
	var walk func(r string)
	walk = func(r string) {
		if reached[r] {
			return
		}
		reached[r] = true
		for _, t := range out[r] {
			walk(t)
		}
	}
	for _, t := range top {
		walk(t)
	}
	for _, u := range rep.Units {
		if !reached[u.Ref] {
			top = append(top, u.Ref) // units that only depend on each other
			walk(u.Ref)
		}
	}
	for _, ref := range direct {
		if !reached[ref] {
			top = append(top, ref)
			walk(ref)
		}
	}
	bom.Dependencies = []CDXDependency{{Ref: cdxRootRef, DependsOn: top}}
	// An entry with no dependsOn states the component has none: written
	// for every component only when every edge is known.
	complete := rep.GraphIncomplete == ""
	refs := make([]string, 0, len(rep.Units)+len(rep.Components))
	for _, u := range rep.Units {
		if !u.Component {
			refs = append(refs, u.Ref)
		}
	}
	for _, c := range rep.Components {
		refs = append(refs, c.Ref)
	}
	for _, r := range refs {
		if len(out[r]) > 0 || complete {
			bom.Dependencies = append(bom.Dependencies, CDXDependency{Ref: r, DependsOn: out[r]})
		}
	}
	gagg := "complete"
	if !complete {
		gagg = "incomplete"
	}
	bom.Compositions = append(bom.Compositions, CDXComposition{Aggregate: gagg, Dependencies: []string{cdxRootRef}})
	return bom
}

// FormatSBOMText summarizes an SBOM report for a reader.
func FormatSBOMText(rep SBOMReport, name string) string {
	var b strings.Builder
	b.WriteString(rep.Source.text())
	eco := map[string]int{}
	for _, c := range rep.Components {
		eco[c.Ecosystem]++
	}
	var parts []string
	for _, e := range []string{"go", "npm", "maven", "cargo", "composer", "nuget", "pypi", "swift", "cocoapods", "conan", "vcpkg", "github", "generic"} {
		if eco[e] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", e, eco[e]))
		}
	}
	fmt.Fprintf(&b, "%s: %d package(s) (%s)\n", name, len(rep.Components), strings.Join(parts, ", "))
	if rep.Incomplete != "" {
		fmt.Fprintf(&b, "incomplete: %s\n", rep.Incomplete)
	}
	if len(rep.NotRead) > 0 {
		fmt.Fprintf(&b, "not read, on purpose: %s\n", notReadText(rep.NotRead))
	}
	if rep.NotCounted != "" {
		fmt.Fprintf(&b, "not counted: %s\n", rep.NotCounted)
	}
	licensed, third := 0, 0
	for _, c := range rep.Components {
		if !c.Local {
			third++
			if len(c.Licenses) > 0 {
				licensed++
			}
		}
	}
	if third > 0 {
		fmt.Fprintf(&b, "licenses: known for %d of %d third-party package(s)", licensed, third)
		if rep.LicenseLookupRequested {
			b.WriteString(", deps.dev lookup requested")
		}
		if rep.LicenseLookup != "" {
			fmt.Fprintf(&b, "; %s", rep.LicenseLookup)
		}
		b.WriteString("\n")
	}
	if third == 0 && rep.LicenseLookup != "" {
		fmt.Fprintln(&b, rep.LicenseLookup)
	}
	if len(rep.Resolved) > 0 {
		fmt.Fprintf(&b, "asked of the package manager: %s\n", strings.Join(rep.Resolved, ", "))
	}
	b.WriteString(formatVulnerabilities(rep))
	b.WriteString(sbomCryptoText(rep))
	if len(rep.Edges) > 0 {
		fmt.Fprintf(&b, "dependency graph: %d build unit(s), %d edge(s)", len(rep.Units), len(rep.Edges))
		if rep.GraphIncomplete != "" {
			fmt.Fprintf(&b, "; not known: %s", rep.GraphIncomplete)
		}
		b.WriteString(" (prism deps --tree, --why <package>)\n")
	}
	for _, c := range rep.Components {
		n := c.Name
		if c.Group != "" {
			sep := ":"
			if c.Ecosystem == "npm" {
				sep = "/"
			}
			n = c.Group + sep + c.Name
		}
		flags := c.Evidence
		if c.Direct {
			flags += " direct"
		}
		if c.Dev {
			flags += " dev"
		}
		if len(c.Licenses) > 0 {
			flags += "  " + strings.Join(c.Licenses, ", ")
		}
		flags += sbomCryptoFlag(c)
		fmt.Fprintf(&b, "  %-6s %-50s %-24s %s\n", c.Ecosystem, n, c.Version, flags)
	}
	return b.String()
}
