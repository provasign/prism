package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/provasign/prism/v2/internal/grove"
)

// The Gradle build beside a pom.xml, asked with --resolve: the packages
// only it resolves are added as resolved, a platform without an artifact
// as POM-only, one of another source set as a development dependency;
// what the SBOM already lists at that version is left as it is.
func TestSBOMGradleBeside(t *testing.T) {
	mods := []grove.JavaModuleResolution{{Tool: "gradle",
		Files: []grove.JavaComponentArtifact{
			{Config: "compileClasspath", Node: "m:com.acme:kept:1.0", File: "/c/kept-1.0.jar"},
			{Config: "runtimeClasspath", Node: "m:org.osgi:annotation:2.0.0", File: "/c/annotation-2.0.0.jar"},
			{Config: "jmhRuntimeClasspath", Node: "m:org.openjdk.jmh:jmh-core:1.37", File: "/c/jmh-core-1.37.jar"},
		},
		Edges: []grove.JavaDependencyEdge{
			{Config: "compileClasspath", From: "p:", To: "m:com.acme:kept:1.0"},
			{Config: "compileClasspath", From: "p:", To: "m:org.acme:platform:4.2.0"},
			{Config: "runtimeClasspath", From: "m:com.acme:kept:1.0", To: "m:org.osgi:annotation:2.0.0"},
			{Config: "jmhRuntimeClasspath", From: "p:", To: "m:org.openjdk.jmh:jmh-core:1.37"},
			{Config: "compileClasspath", From: "p:", Failed: "x:y:1"},
		},
	}}
	byRef := map[string]*SBOMComponent{"pkg:maven/com.acme/kept@1.0": {Evidence: grove.EvidenceLocked}}
	got := map[string]SBOMComponent{}
	direct, dev := map[string]bool{}, map[string]bool{}
	add := func(c SBOMComponent, scope, path, source, note string, d, dv bool) {
		if scope != "." || source != "build.gradle" || !strings.Contains(note, "2026-12-11") {
			t.Errorf("%s: scope %q source %q note %q", c.Name, scope, source, note)
		}
		got[c.Group+":"+c.Name+"@"+c.Version] = c
		direct[c.Name], dev[c.Name] = d, dv
	}
	ask := func(context.Context, string) ([]grove.JavaModuleResolution, string) { return mods, "" }
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	done, failed := sbomGradleBeside(context.Background(), t.TempDir(), "build.gradle", ask, newLicenseReader(t.TempDir()), byRef, add, now)
	if done != "build.gradle (gradle, versions as of 2026-12-11)" || failed != "" {
		t.Errorf("done %q failed %q", done, failed)
	}
	if len(got) != 3 {
		t.Fatalf("added %v, want the three packages Maven's classpath lacks", got)
	}
	if c := got["org.acme:platform@4.2.0"]; !c.POMOnly || c.Evidence != EvidenceResolved || !direct["platform"] || dev["platform"] {
		t.Errorf("platform = %+v direct %v dev %v", c, direct["platform"], dev["platform"])
	}
	if c := got["org.osgi:annotation@2.0.0"]; c.POMOnly || direct["annotation"] || dev["annotation"] {
		t.Errorf("annotation = %+v direct %v dev %v", c, direct["annotation"], dev["annotation"])
	}
	if !dev["jmh-core"] || !direct["jmh-core"] {
		t.Errorf("jmh-core: direct %v dev %v, want a direct development dependency", direct["jmh-core"], dev["jmh-core"])
	}

	// No answer: the build file is named with the reason, nothing added.
	none := func(context.Context, string) ([]grove.JavaModuleResolution, string) { return nil, "no JDK" }
	done, failed = sbomGradleBeside(context.Background(), t.TempDir(), "build.gradle", none, newLicenseReader(t.TempDir()), byRef, add, now)
	if done != "" || failed != "build.gradle (gradle: no JDK)" {
		t.Errorf("done %q failed %q", done, failed)
	}
}

func TestSBOMGradleBesideGap(t *testing.T) {
	root := t.TempDir()
	planWrite(t, root, "pom.xml", "<project/>")
	planWrite(t, root, "build.gradle", "")
	cov := []DepsCoverage{{Language: "java", Files: 1}}
	if gaps := sbomLanguageGaps(root, cov, "", true, false); len(gaps) != 1 || !strings.Contains(gaps[0], "--resolve asks Gradle too") {
		t.Errorf("not read: %v", gaps)
	}
	if gaps := sbomLanguageGaps(root, cov, "", true, true); len(gaps) != 0 {
		t.Errorf("read: %v", gaps)
	}
}
