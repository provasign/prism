package core

import (
	"context"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/grove"
)

// A repository with a pom.xml and a Gradle build at its root is built
// either way. The index asks Maven, so the SBOM lists Maven's classpath;
// Gradle can resolve other packages (the platforms a build imports, a
// version Gradle's conflict resolution picks, a compile-only dependency).
// With --resolve the Gradle build is asked too, as the index asks one,
// and the packages only it resolves are added, marked resolved.

// gradleAsk asks the Gradle build at root for its projects' resolutions.
type gradleAsk func(ctx context.Context, root string) ([]grove.JavaModuleResolution, string)

// sbomGradleBeside adds the packages the Gradle build file (beside the
// root pom.xml) resolves that the SBOM does not list yet. It returns the
// line for the report's resolved list, or for its failed list.
func sbomGradleBeside(ctx context.Context, root, file string, ask gradleAsk, lr *licenseReader, byRef map[string]*SBOMComponent, add sbomAdder, now time.Time) (done, failed string) {
	mods, note := ask(ctx, root)
	if len(mods) == 0 {
		if note == "" {
			note = "Gradle resolved nothing"
		}
		return "", file + " (gradle: " + note + ")"
	}
	day := now.UTC().Format("2006-01-02")
	why := "resolved by the Gradle build on " + day + "; Maven's classpath, from pom.xml, does not hold it"
	for _, m := range mods {
		source := file
		if m.Dir != "" {
			source = path.Join(m.Dir, "build.gradle")
		}
		for _, p := range gradlePackages(m) {
			c := SBOMComponent{Ecosystem: "maven", Group: p.group, Name: p.artifact, Version: p.version, Evidence: EvidenceResolved, POMOnly: p.file == ""}
			if byRef[purlOf(c)] != nil {
				continue // Maven's classpath holds it at this version
			}
			if p.file != "" {
				var licNote string
				c.Licenses, licNote = lr.jarLicenses(p.file, p.group, p.artifact, p.version)
				c.Notes = appendUnique(c.Notes, licNote)
			}
			add(c, dirOrDot(m.Dir), "", source, why, p.direct, !p.main)
		}
	}
	if note != "" {
		return "", file + " (gradle: " + note + ")"
	}
	return file + " (gradle, versions as of " + day + ")", ""
}

type gradlePackage struct {
	group, artifact, version string
	file                     string // the artifact; "" for a platform or a POM-only module
	direct                   bool   // a project depends on it
	main                     bool   // on a classpath of the main source set
}

// gradlePackages lists the module components of one project's
// resolution: the nodes of its edges and the components with a file.
func gradlePackages(m grove.JavaModuleResolution) []gradlePackage {
	byNode := map[string]*gradlePackage{}
	node := func(raw, config string) *gradlePackage {
		rest, ok := strings.CutPrefix(raw, "m:")
		parts := strings.SplitN(rest, ":", 3)
		if !ok || len(parts) != 3 || parts[1] == "" {
			return nil
		}
		p := byNode[raw]
		if p == nil {
			p = &gradlePackage{group: parts[0], artifact: parts[1], version: parts[2]}
			byNode[raw] = p
		}
		p.main = p.main || gradleMainConfig(config)
		return p
	}
	for _, f := range m.Files {
		if p := node(f.Node, f.Config); p != nil && p.file == "" {
			p.file = f.File
		}
	}
	for _, e := range m.Edges {
		if e.Failed != "" {
			continue
		}
		node(e.From, e.Config)
		if p := node(e.To, e.Config); p != nil && strings.HasPrefix(e.From, "p:") {
			p.direct = true
		}
	}
	out := make([]gradlePackage, 0, len(byNode))
	for _, p := range byNode {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.group != b.group {
			return a.group < b.group
		}
		if a.artifact != b.artifact {
			return a.artifact < b.artifact
		}
		return a.version < b.version
	})
	return out
}

// gradleMainConfig reports whether a Gradle configuration is a classpath
// of the main source set. Every other source set's (test, jmh,
// integrationTest) is code the project does not ship.
func gradleMainConfig(config string) bool {
	return config == "compileClasspath" || config == "runtimeClasspath"
}
