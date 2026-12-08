package core

import (
	"archive/zip"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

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
	// Evidence: how the version is known (locked, declared, observed,
	// unknown), the weakest of the instances.
	Evidence string `json:"evidence"`
	Direct   bool   `json:"direct,omitempty"`
	// Dev: every instance is a development dependency (npm devDependencies).
	Dev   bool `json:"dev,omitempty"`
	Local bool `json:"local,omitempty"`
	// Scopes: the build units (repo-relative directories, "." the root)
	// that use it;
	// Paths: npm's install locations; Sources: the files the versions
	// were read from.
	Scopes  []string `json:"scopes,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	Sources []string `json:"sources,omitempty"`
	// License: as the package's own metadata states it (npm package.json,
	// a jar's POM); empty when not read.
	License string   `json:"license,omitempty"`
	Notes   []string `json:"notes,omitempty"`
}

// SBOMReport is what an SBOM is written from.
type SBOMReport struct {
	Components []SBOMComponent `json:"components"`
	Coverage   []DepsCoverage  `json:"coverage"`
	// Complete: every package's version is pinned (a lockfile, go.mod, the
	// recorded classpath) and every language present has its dependencies
	// resolved.
	Complete   bool   `json:"complete"`
	Incomplete string `json:"incomplete,omitempty"`
}

var evidenceRank = map[string]int{grove.EvidenceLocked: 0, grove.EvidenceDeclared: 1, grove.EvidenceObserved: 2, grove.EvidenceUnknown: 3}

// SBOM lists the repository's resolved third-party packages.
func SBOM(ctx context.Context, root string) (SBOMReport, error) {
	rep := SBOMReport{Components: []SBOMComponent{}}
	imports, err := grove.ReadFileImports(ctx, root)
	if err != nil {
		return rep, err
	}
	rep.Coverage, _ = depsCoverageOf(ctx, root, imports)
	byRef := map[string]*SBOMComponent{}
	var gaps []string
	add := func(c SBOMComponent, scope, path, source, note string, direct, dev bool) {
		if c.Version == "" && !c.Local {
			c.Evidence = grove.EvidenceUnknown
		}
		c.PURL = purlOf(c)
		c.Ref = c.PURL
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
	for _, d := range grove.RepositoryDependencies(root) {
		c := SBOMComponent{Ecosystem: d.Ecosystem, Name: d.Name, Version: d.Version, Evidence: d.Evidence, Local: d.Local}
		if d.Ecosystem == "npm" {
			c.License = npmLicense(filepath.Join(root, filepath.FromSlash(d.Scope), filepath.FromSlash(d.Path)))
		}
		if d.Ecosystem == "npm" && strings.HasPrefix(d.Name, "@") {
			c.Group, c.Name, _ = strings.Cut(d.Name, "/")
		}
		note := d.Note
		unit := d.Scope
		if unit == "" {
			unit = "." // the repository's root build unit
		}
		add(c, unit, d.Path, d.Source, note, d.Direct, d.Dev)
	}
	entries, javaNote, javaRecorded := grove.JavaClasspath(root)
	for _, e := range entries {
		if e.Directory {
			continue // a module's own build output
		}
		c := SBOMComponent{Ecosystem: "maven", Group: e.Group, Name: e.Artifact, Version: e.Version, Evidence: e.Evidence}
		if c.Name == "" {
			// Coordinates unknown: the jar's file name (its path is
			// machine-local and is never written).
			c.Name, c.Group, c.Version = filepath.Base(e.Entry), "", ""
		}
		c.License = jarLicense(e.Entry, e.Group, e.Artifact)
		if e.Classifier != "" {
			c.Notes = append(c.Notes, "classifier "+e.Classifier)
		}
		add(c, "", "", ".grove/java-classpath-used.json", e.Note, false, false)
	}
	for _, c := range rep.Coverage {
		if c.Files == 0 {
			continue
		}
		switch c.Language {
		case "go", "typescript", "javascript":
		case "java":
			if !javaRecorded {
				gaps = append(gaps, "java (no classpath recorded"+map[bool]string{true: ": " + javaNote, false: ""}[javaNote != ""]+")")
			}
		default:
			gaps = append(gaps, c.Language+" (dependencies not verified)")
		}
	}
	unpinned := 0
	for _, c := range byRef {
		if c.Evidence != grove.EvidenceLocked && !(c.Ecosystem == "go" && c.Evidence == grove.EvidenceDeclared) && !c.Local {
			unpinned++
		}
		rep.Components = append(rep.Components, *c)
	}
	if unpinned > 0 {
		gaps = append(gaps, fmt.Sprintf("%d package(s) without a pinned version", unpinned))
	}
	sort.Slice(rep.Components, func(i, j int) bool { return rep.Components[i].Ref < rep.Components[j].Ref })
	rep.Complete = len(gaps) == 0
	rep.Incomplete = strings.Join(gaps, ", ")
	return rep, nil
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
	}
	return ""
}

// npmLicense reads an installed package's license from its package.json.
func npmLicense(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct {
		License  json.RawMessage `json:"license"`
		Licenses []struct {
			Type string `json:"type"`
		} `json:"licenses"`
	}
	if json.Unmarshal(b, &pkg) != nil {
		return ""
	}
	var s string
	if json.Unmarshal(pkg.License, &s) == nil && s != "" {
		return s
	}
	var obj struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(pkg.License, &obj) == nil && obj.Type != "" {
		return obj.Type
	}
	var types []string
	for _, l := range pkg.Licenses {
		if l.Type != "" {
			types = append(types, l.Type)
		}
	}
	if len(types) > 1 {
		return "(" + strings.Join(types, " OR ") + ")"
	}
	return strings.Join(types, "")
}

// jarLicense reads the licenses a jar's own POM declares
// (META-INF/maven/<group>/<artifact>/pom.xml), or the POM beside it in a
// Maven repository.
func jarLicense(jar, group, artifact string) string {
	var data []byte
	if group != "" && artifact != "" {
		if zr, err := zip.OpenReader(jar); err == nil {
			for _, f := range zr.File {
				if f.Name == "META-INF/maven/"+group+"/"+artifact+"/pom.xml" {
					if rc, err := f.Open(); err == nil {
						data, _ = io.ReadAll(io.LimitReader(rc, 4<<20))
						rc.Close()
					}
					break
				}
			}
			zr.Close()
		}
	}
	if data == nil {
		data, _ = os.ReadFile(strings.TrimSuffix(jar, ".jar") + ".pom")
	}
	if data == nil {
		return ""
	}
	var pom struct {
		Licenses []struct {
			Name string `xml:"name"`
			URL  string `xml:"url"`
		} `xml:"licenses>license"`
	}
	if xml.Unmarshal(data, &pom) != nil {
		return ""
	}
	var names []string
	for _, l := range pom.Licenses {
		n := strings.TrimSpace(l.Name)
		if id := spdxFromName(n, l.URL); id != "" {
			n = id
		}
		if n != "" {
			names = append(names, n)
		}
	}
	return strings.Join(names, " OR ")
}

// spdxFromName maps the license names and URLs POMs commonly write to an
// SPDX id; "" when it is not one of those.
func spdxFromName(name, url string) string {
	if spdxLicenseIDs[name] {
		return name
	}
	n := strings.ToLower(strings.Join(strings.Fields(name), " "))
	switch n {
	case "apache license, version 2.0", "the apache software license, version 2.0", "apache license 2.0", "apache 2.0",
		"apache 2", "apache-2.0", "apache license version 2.0", "the apache license, version 2.0", "asl 2.0", "apache software license - version 2.0":
		return "Apache-2.0"
	case "mit license", "the mit license", "mit":
		return "MIT"
	case "eclipse public license - v 2.0", "eclipse public license 2.0", "epl 2.0", "epl-2.0":
		return "EPL-2.0"
	case "eclipse public license - v 1.0", "eclipse public license 1.0", "epl 1.0":
		return "EPL-1.0"
	case "bsd 3-clause license", "the bsd 3-clause license", "bsd-3-clause", "new bsd license", "revised bsd license":
		return "BSD-3-Clause"
	case "bsd 2-clause license", "the bsd 2-clause license", "bsd-2-clause", "simplified bsd license":
		return "BSD-2-Clause"
	}
	u := strings.ToLower(strings.TrimSpace(url))
	switch {
	case strings.Contains(u, "apache.org/licenses/license-2.0"):
		return "Apache-2.0"
	case strings.HasSuffix(strings.TrimSuffix(u, ".php"), "opensource.org/licenses/mit"):
		return "MIT"
	}
	return ""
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
			if i >= len(toks) || !spdxLicenseIDs[toks[i]] {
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

// CycloneDXSBOM writes the report as a CycloneDX 1.6 SBOM.
func CycloneDXSBOM(rep SBOMReport, name, toolVersion string) CDXBOM {
	bom := newCDXBOM(name, toolVersion)
	var direct []string
	for _, c := range rep.Components {
		x := CDXComponent{Type: "library", BOMRef: c.Ref, Group: c.Group, Name: c.Name, Version: c.Version,
			Licenses: cdxLicense(c.License), PURL: c.PURL}
		if c.Dev {
			x.Scope = "excluded"
		}
		prop := func(n, v string) {
			if v != "" {
				x.Properties = append(x.Properties, CDXProperty{Name: "prism:" + n, Value: v})
			}
		}
		prop("evidence", c.Evidence)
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
		bom.Components = append(bom.Components, x)
	}
	bom.Dependencies = []CDXDependency{{Ref: cdxRootRef, DependsOn: direct}}
	agg := "complete"
	if !rep.Complete {
		agg = "incomplete"
	}
	// The packages are the build's; which package needs which is known
	// only for the repository's direct dependencies.
	bom.Compositions = []CDXComposition{{Aggregate: agg, Assemblies: []string{cdxRootRef}},
		{Aggregate: "incomplete_first_party_only", Dependencies: []string{cdxRootRef}}}
	if rep.Incomplete != "" {
		bom.Metadata.Properties = append(bom.Metadata.Properties, CDXProperty{Name: "prism:sbom:incomplete", Value: rep.Incomplete})
	}
	return bom
}

// FormatSBOMText summarizes an SBOM report for a reader.
func FormatSBOMText(rep SBOMReport, name string) string {
	var b strings.Builder
	eco := map[string]int{}
	for _, c := range rep.Components {
		eco[c.Ecosystem]++
	}
	var parts []string
	for _, e := range []string{"go", "npm", "maven", "cargo", "composer", "nuget", "pypi"} {
		if eco[e] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", e, eco[e]))
		}
	}
	fmt.Fprintf(&b, "%s: %d package(s) (%s)\n", name, len(rep.Components), strings.Join(parts, ", "))
	if rep.Incomplete != "" {
		fmt.Fprintf(&b, "incomplete: %s\n", rep.Incomplete)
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
		fmt.Fprintf(&b, "  %-6s %-50s %-24s %s\n", c.Ecosystem, n, c.Version, flags)
	}
	return b.String()
}
