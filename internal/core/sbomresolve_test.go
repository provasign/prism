package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/provasign/prism/v2/internal/grove"
)

// fakeTool puts an executable named name first on PATH that runs script
// (sh) in the directory the package manager is started in.
func fakeTool(t *testing.T, bin, name, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func repoFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// With Resolve, a build file nothing pins is resolved by its package
// manager in a copy: the packages are listed as resolved with the date,
// the repository is not written to, and a package manager that is missing
// or fails is named.
func TestResolveUnpinned(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake package managers are shell scripts")
	}
	root := t.TempDir()
	for name, body := range map[string]string{
		"web/package.json":    `{"name":"web","version":"1.0.0","dependencies":{"a":"^1.0.0"}}`,
		"web/index.js":        "require('a')\n",
		"api/composer.json":   `{"name":"acme/api","require":{"monolog/monolog":"^3.0"}}`,
		"rs/Cargo.toml":       "[package]\nname = \"demo\"\nversion = \"0.1.0\"\n[dependencies]\nserde = \"1\"\n",
		"locked/package.json": `{"name":"locked","version":"1.0.0","dependencies":{"b":"^2.0.0"}}`,
		"locked/package-lock.json": `{"name":"locked","lockfileVersion":3,"packages":{"":{"name":"locked","dependencies":{"b":"^2.0.0"}},
			"node_modules/b":{"version":"2.1.0"}}}`,
	} {
		planWrite(t, root, name, body)
	}
	before := repoFiles(t, root)
	bin := t.TempDir()
	// The repository by both of its names (a temporary directory can sit
	// behind a link). Its whole path: the copy's random name can contain
	// the repository's last element.
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	// npm resolves; it must be asked for the lockfile only, scripts off,
	// and must not be run in the repository itself.
	fakeTool(t, bin, "npm", `case "$*" in *--package-lock-only*--ignore-scripts*) ;; *) echo "npm ERR! wrong arguments: $*" >&2; exit 2;; esac
case "$PWD" in "`+root+`"*|"`+realRoot+`"*) echo "npm ERR! run in the repository" >&2; exit 3;; esac
[ -f index.js ] && { echo "npm ERR! source was copied" >&2; exit 4; }
printf '%s' '{"name":"web","lockfileVersion":3,"packages":{"":{"name":"web","dependencies":{"a":"^1.0.0"}},"node_modules/a":{"version":"1.4.0","license":"MIT","dependencies":{"c":"^3.0.0"}},"node_modules/c":{"version":"3.0.2"}}}' > package-lock.json`)
	fakeTool(t, bin, "composer", `echo "Your requirements could not be resolved to an installable set of packages." >&2; echo "  Problem 1" >&2; exit 2`)
	t.Setenv("PATH", bin) // no cargo
	deps, unlocked := grove.RepositoryDependencies(root), grove.UnlockedManifests(root)
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	res := resolveUnpinned(context.Background(), root, deps, unlocked, now, false)

	// The license the temporary lockfile recorded outlives it.
	if l := res.licenses["npm\x00a\x001.4.0"]; len(l) != 1 || l[0] != "MIT" {
		t.Errorf("licenses: %v", res.licenses)
	}
	if got := repoFiles(t, root); strings.Join(got, " ") != strings.Join(before, " ") {
		t.Errorf("the repository changed:\n%v\nwas:\n%v", got, before)
	}
	var lines []string
	for _, d := range res.deps {
		lines = append(lines, d.Scope+" "+d.Ecosystem+" "+d.Name+"@"+d.Version+" "+d.Evidence+" "+d.Source)
	}
	sort.Strings(lines)
	want := []string{
		"api composer monolog/monolog@ declared api/composer.json",
		"locked npm b@2.1.0 locked locked/package-lock.json",
		"rs cargo serde@ declared rs/Cargo.toml",
		"web npm a@1.4.0 resolved web/package.json",
		"web npm c@3.0.2 resolved web/package.json",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("dependencies:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	for _, d := range res.deps {
		if d.Evidence == EvidenceResolved && d.Note != "resolved by npm on 2026-12-11: the repository pins no version, so a later install can differ" {
			t.Errorf("%s note: %q", d.Name, d.Note)
		}
	}
	if got := strings.Join(res.done, "; "); got != "web/package.json (npm, versions as of 2026-12-11)" {
		t.Errorf("done: %s", got)
	}
	wantFailed := "api/composer.json (composer: Your requirements could not be resolved to an installable set of packages.); rs/Cargo.toml (cargo is not installed)"
	if got := strings.Join(res.failed, "; "); got != wantFailed {
		t.Errorf("failed:\n%s\nwant:\n%s", got, wantFailed)
	}
	var files []string
	for _, u := range res.unlocked {
		files = append(files, u.File)
	}
	if got := strings.Join(files, " "); got != "api/composer.json rs/Cargo.toml" {
		t.Errorf("still unlocked: %s", got)
	}
	// The graph: the resolution's edges replace the named-only one.
	g := DepGraph{Edges: []grove.DependencyGraphEdge{
		{Scope: "web", From: grove.DependencyGraphNode{Ecosystem: "npm", Unit: "web"}, To: grove.DependencyGraphNode{Ecosystem: "npm", Name: "a"}, Source: "web/package.json"},
		{Scope: "locked", From: grove.DependencyGraphNode{Ecosystem: "npm", Unit: "locked"}, To: grove.DependencyGraphNode{Ecosystem: "npm", Name: "b", Version: "2.1.0"}},
	}, Gaps: []grove.DependencyGraphGap{{File: "web/package.json", Reason: "1 packages with no lockfile edges"}, {File: "rs/Cargo.toml", Reason: "x"}}}
	res.graph(&g)
	var edges []string
	for _, e := range g.Edges {
		edges = append(edges, e.From.Unit+e.From.Name+"@"+e.From.Version+" -> "+e.To.Name+"@"+e.To.Version)
	}
	if got, want := strings.Join(edges, "; "), "locked@ -> b@2.1.0; a@1.4.0 -> c@3.0.2; web@ -> a@1.4.0"; got != want {
		t.Errorf("edges:\n%s\nwant:\n%s", got, want)
	}
	if len(g.Gaps) != 1 || g.Gaps[0].File != "rs/Cargo.toml" {
		t.Errorf("gaps: %v", g.Gaps)
	}

	// The gap wording counts them apart from locked and from named-only.
	gaps := unpinnedGaps([]SBOMComponent{{Version: "1.4.0", Evidence: EvidenceResolved}, {Version: "1", Evidence: grove.EvidenceObserved},
		{Evidence: grove.EvidenceUnknown}, {Version: "2", Evidence: grove.EvidenceDeclared}, {Version: "3", Evidence: grove.EvidenceLocked}})
	wantGaps := "1 package(s) without a pinned version; 1 package(s) at a version a build file states, not one a lockfile pins; " +
		"1 package(s) at the version installed on this machine, not one a lockfile pins; " +
		"1 package(s) at the version a package manager chose now, not one a lockfile pins"
	if got := strings.Join(gaps, "; "); got != wantGaps {
		t.Errorf("gaps:\n%s\nwant:\n%s", got, wantGaps)
	}

	// A repository marked untrusted: no package manager runs.
	old := grove.Trust
	grove.Trust = grove.TrustPolicy{IsUntrusted: func(string) bool { return true }}
	defer func() { grove.Trust = old }()
	res = resolveUnpinned(context.Background(), root, deps, unlocked, now, false)
	if len(res.done) != 0 || len(res.failed) != 3 || !strings.Contains(res.failed[0], "marked untrusted") {
		t.Errorf("untrusted: done %v failed %v", res.done, res.failed)
	}
}

// Nothing to resolve: no package manager is looked for and nothing changes.
func TestResolveNothingUnpinned(t *testing.T) {
	root := t.TempDir()
	planWrite(t, root, "package.json", `{"name":"app","dependencies":{"b":"^2.0.0"}}`)
	planWrite(t, root, "package-lock.json", `{"name":"app","lockfileVersion":3,"packages":{"":{"name":"app","dependencies":{"b":"^2.0.0"}},"node_modules/b":{"version":"2.1.0"}}}`)
	t.Setenv("PATH", t.TempDir())
	deps := grove.RepositoryDependencies(root)
	res := resolveUnpinned(context.Background(), root, deps, nil, time.Now(), false)
	if len(res.done)+len(res.failed) != 0 || len(res.deps) != len(deps) {
		t.Errorf("done %v failed %v", res.done, res.failed)
	}
}

// A C# project whose versions sit in Directory.Packages.props is one unit:
// it is named by its project file, and both files leave the unlocked list
// when it resolves.
func TestResolveCandidatesSharedProps(t *testing.T) {
	deps := []grove.ResolvedDependency{
		{Scope: "app", Ecosystem: "nuget", Name: "Serilog", Version: "4.0.0", Evidence: grove.EvidenceDeclared, Source: "app/Directory.Packages.props"},
	}
	unlocked := []grove.UnlockedManifest{{File: "app/demo.csproj", Reason: "no packages.lock.json"}}
	units, file, also := resolveCandidates(deps, unlocked)
	k := unitKey{"app", "nuget"}
	if len(units) != 1 || units[0] != k || file[k] != "app/demo.csproj" || len(also[k]) != 1 || also[k][0] != "app/Directory.Packages.props" {
		t.Errorf("units %v file %v also %v", units, file, also)
	}
}

// MSBuild reads Directory.Build.props from every directory above a
// project, and such a directory need hold no project of its own. The copy
// a package manager runs in has those files, and a shared .props a project
// imports.
func TestCopyBuildFilesParents(t *testing.T) {
	root := t.TempDir()
	planWrite(t, root, "Directory.Packages.props", `<Project><ItemGroup><PackageVersion Include="xunit" Version="2.9.0" /></ItemGroup></Project>`)
	planWrite(t, root, "tests/Directory.Build.props", `<Project><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup></Project>`)
	planWrite(t, root, "tests/shared/Common.props", `<Project />`)
	planWrite(t, root, "tests/shared/unit/Unit.csproj", `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="xunit" /></ItemGroup></Project>`)
	planWrite(t, root, "tests/shared/unit/Unit.cs", `class A {}`)
	shadow := t.TempDir()
	if err := copyBuildFiles(root, shadow); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"Directory.Packages.props", "tests/Directory.Build.props", "tests/shared/Common.props", "tests/shared/unit/Unit.csproj"} {
		if _, err := os.Stat(filepath.Join(shadow, f)); err != nil {
			t.Errorf("%s was not copied", f)
		}
	}
	if _, err := os.Stat(filepath.Join(shadow, "tests/shared/unit/Unit.cs")); err == nil {
		t.Errorf("source was copied")
	}
}

// A project below a root that has its own lockfile, and is no member of
// it (a sample, an example): the root's lockfile does not answer for it.
// It is resolved on its own, and the root's packages stay locked.
func TestResolveBelowLockedRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake package managers are shell scripts")
	}
	root := t.TempDir()
	planWrite(t, root, "package.json", `{"name":"lib","version":"1.0.0","dependencies":{"b":"^2.0.0"}}`)
	planWrite(t, root, "package-lock.json", `{"name":"lib","lockfileVersion":3,"packages":{"":{"name":"lib","dependencies":{"b":"^2.0.0"}},"node_modules/b":{"version":"2.1.0"}}}`)
	planWrite(t, root, "sample/app/package.json", `{"name":"app","version":"1.0.0","dependencies":{"a":"^1.0.0"}}`)
	planWrite(t, root, "sample/broken/package.json", `{"name":"broken","version":"1.0.0","dependencies":{"z":"^9.0.0"}}`)
	bin := t.TempDir()
	fakeTool(t, bin, "npm", `case "$PWD" in */sample/app) ;; *) echo "npm ERR! notarget No matching version found for z@^9.0.0." >&2; exit 1;; esac
printf '%s' '{"name":"app","lockfileVersion":3,"packages":{"":{"name":"app","dependencies":{"a":"^1.0.0"}},"node_modules/a":{"version":"1.4.0"}}}' > package-lock.json`)
	t.Setenv("PATH", bin)
	deps, unlocked := grove.RepositoryDependencies(root), grove.UnlockedManifests(root)
	res := resolveUnpinned(context.Background(), root, deps, unlocked, time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC), false)
	var lines []string
	for _, d := range res.deps {
		lines = append(lines, d.Scope+" "+d.Name+"@"+d.Version+" "+d.Evidence+" "+d.Source)
	}
	sort.Strings(lines)
	want := []string{
		" b@2.1.0 locked package-lock.json",
		"sample/app a@1.4.0 resolved sample/app/package.json",
		"sample/broken z@ declared sample/broken/package.json",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("dependencies:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if got := strings.Join(res.done, "; "); got != "sample/app/package.json (npm, versions as of 2026-12-11)" {
		t.Errorf("done: %s", got)
	}
	if len(res.failed) != 1 || !strings.HasPrefix(res.failed[0], "sample/broken/package.json (npm: ") {
		t.Errorf("failed: %v", res.failed)
	}
	var files []string
	for _, u := range res.unlocked {
		files = append(files, u.File)
	}
	if got := strings.Join(files, " "); got != "sample/broken/package.json" {
		t.Errorf("still unlocked: %s", got)
	}
}

func TestResolveErrorERESOLVE(t *testing.T) {
	if got := resolveError(errors.New("npm error code ERESOLVE")); !strings.Contains(got, "conflict") || !strings.Contains(got, "ERESOLVE") {
		t.Errorf("got %q", got)
	}
	if got := resolveError(errors.New("exit status 1")); got != "exit status 1" {
		t.Errorf("got %q", got)
	}
}
