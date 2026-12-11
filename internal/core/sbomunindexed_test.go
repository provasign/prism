package core

import (
	"context"
	"testing"
)

// The walk lists the files an index of the tree would hold, under the
// index's ignore rules, and refuses a repository with Java or Kotlin or a
// Maven or Gradle build: its SBOM needs the classpath the index records.
func TestSBOMSourcesUnindexed(t *testing.T) {
	root := t.TempDir()
	planWrite(t, root, "package.json", `{"name":"app","dependencies":{"left-pad":"1.3.0"}}`)
	planWrite(t, root, "package-lock.json", `{"name":"app","lockfileVersion":3,"packages":{"":{"name":"app","dependencies":{"left-pad":"1.3.0"}},"node_modules/left-pad":{"version":"1.3.0"}}}`)
	planWrite(t, root, "src/a.ts", "export const a = 1\n")
	planWrite(t, root, "node_modules/left-pad/index.js", "module.exports = 1\n")
	planWrite(t, root, ".gitignore", "gen/\n")
	planWrite(t, root, "gen/b.ts", "export const b = 1\n")
	files, ok := SBOMSourcesUnindexed(root)
	if !ok {
		t.Fatal("a JavaScript repository needs no index")
	}
	if _, in := files["src/a.ts"]; !in {
		t.Errorf("src/a.ts is not listed: %v", files)
	}
	for _, f := range []string{"node_modules/left-pad/index.js", "gen/b.ts"} {
		if _, in := files[f]; in {
			t.Errorf("%s is listed; the index does not read it", f)
		}
	}
	rep, err := SBOM(context.Background(), root, SBOMOptions{Sources: files})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Components) != 1 || rep.Components[0].Name != "left-pad" || rep.Components[0].Version != "1.3.0" {
		t.Errorf("components = %+v", rep.Components)
	}
	sawTS := false
	for _, c := range rep.Coverage {
		if c.Language == "typescript" {
			sawTS = c.Files == 1 && c.State == "not-indexed"
		}
	}
	if !sawTS {
		t.Errorf("coverage = %+v, want typescript, 1 file, not-indexed", rep.Coverage)
	}

	for name, body := range map[string]string{"pom.xml": "<project/>", "settings.gradle.kts": "", "src/A.java": "class A {}", "src/B.kt": "class B"} {
		jvm := t.TempDir()
		planWrite(t, jvm, "package.json", `{"name":"app"}`)
		planWrite(t, jvm, name, body)
		if _, ok := SBOMSourcesUnindexed(jvm); ok {
			t.Errorf("%s: the repository's SBOM needs the index", name)
		}
	}
}
