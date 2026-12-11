package core

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

// Swift packages and pods have their licenses read from the copies their
// tools keep in the unit: SwiftPM's checkout, the Pods directory. A copy
// of another version is not the dependency's.
func TestLicensesOfMoreEcosystems(t *testing.T) {
	isolateCaches(t)
	root := t.TempDir()
	w := func(name, body string) {
		writeCacheFile(t, filepath.Join(root, filepath.FromSlash(name)), []byte(body))
	}
	w(".build/workspace-state.json", `{"object":{"dependencies":[{"packageRef":{"identity":"swift-nio","location":"https://github.com/apple/swift-nio.git"},"state":{"checkoutState":{"revision":"aaa","version":"2.62.0"}},"subpath":"swift-nio"}]}}`)
	w(".build/checkouts/swift-nio/LICENSE.txt", mitText)
	w("Pods/Manifest.lock", "PODS:\n  - Alamofire (5.8.1)\n  - Firebase/Core (10.0.0):\n    - Firebase/CoreOnly\n  - Local (1.0.0)\n")
	w("Pods/Alamofire/LICENSE", mitText)
	w("Pods/Local Podspecs/Local.podspec.json", `{"name":"Local","version":"1.0.0","license":{"type":"BSD-3-Clause","file":"LICENSE"}}`)

	lr := newLicenseReader(root)
	for _, tc := range []struct{ eco, name, version, want, note string }{
		{"swift", "github.com/apple/swift-nio", "2.62.0", "MIT", ""},
		{"swift", "github.com/apple/swift-nio", "2.63.0", "", "not checked out"},
		{"cocoapods", "Alamofire", "5.8.1", "MIT", ""},
		{"cocoapods", "Local", "1.0.0", "BSD-3-Clause", ""},
		{"cocoapods", "Alamofire", "5.9.0", "", "not installed"},
		{"conan", "zlib", "1.3.1", "", "not read for conan"},
	} {
		got, note := lr.licensesOf(grove.ResolvedDependency{Ecosystem: tc.eco, Name: tc.name, Version: tc.version})
		if strings.Join(got, ",") != tc.want || !strings.Contains(note, tc.note) || (tc.note == "" && note != "") {
			t.Errorf("%s %s@%s: licenses %v, note %q; want %q, note containing %q", tc.eco, tc.name, tc.version, got, note, tc.want, tc.note)
		}
	}
}

// The new ecosystems reach the SBOM with their package URLs, and a
// repository whose only build files are theirs is complete when each is
// locked.
func TestSBOMMoreEcosystems(t *testing.T) {
	isolateCaches(t)
	dir := cbomFixture(t, map[string]string{
		"ios/App.swift":        "print(1)\n",
		"ios/Package.resolved": `{"pins":[{"identity":"swift-nio","kind":"remoteSourceControl","location":"https://github.com/apple/swift-nio.git","state":{"revision":"aaa","version":"2.62.0"}}],"version":2}`,
		"ios/Podfile.lock":     "PODS:\n  - Alamofire (5.8.1)\n  - Firebase/Core (10.0.0):\n    - Alamofire\n\nDEPENDENCIES:\n  - Firebase/Core\n",
		"native/conan.lock":    `{"version":"0.5","requires":["zlib/1.3.1#f52e%1708"]}`,
		"native/vcpkg.json":    `{"dependencies":["fmt","gtest"],"builtin-baseline":"3426db05b996481ca31e95fff3734cf23e0f51bc","overrides":[{"name":"fmt","version":"10.1.1"}]}`,
		// A vcpkg checkout at the baseline: the registry's version.
		"vcpkg/.git/HEAD":              "3426db05b996481ca31e95fff3734cf23e0f51bc\n",
		"vcpkg/versions/baseline.json": `{"default":{"gtest":{"baseline":"1.15.2","port-version":0}}}`,
	}, nil)
	t.Setenv("VCPKG_ROOT", "")
	rep, err := SBOM(context.Background(), dir, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range rep.Components {
		got = append(got, c.PURL)
	}
	// Conan's recipe revision and vcpkg's registry baseline are qualifiers.
	want := []string{"pkg:cocoapods/Alamofire@5.8.1", "pkg:cocoapods/Firebase@10.0.0", "pkg:conan/zlib@1.3.1?rrev=f52e",
		"pkg:swift/github.com/apple/swift-nio@2.62.0", "pkg:vcpkg/fmt@10.1.1",
		"pkg:vcpkg/gtest@1.15.2?repository_revision=3426db05b996481ca31e95fff3734cf23e0f51bc"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("components:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !rep.Complete {
		t.Errorf("incomplete: %s", rep.Incomplete)
	}
	edges := map[string]bool{}
	for _, e := range rep.Edges {
		edges[e.From+" -> "+e.To] = true
	}
	if !edges["pkg:cocoapods/Firebase@10.0.0 -> pkg:cocoapods/Alamofire@5.8.1"] {
		t.Errorf("the pod's edge is missing: %v", edges)
	}
	// The document has the packages and one component per build unit.
	bom := CycloneDXSBOM(rep, "more", "test")
	libraries := 0
	for _, c := range bom.Components {
		if c.PURL != "" {
			libraries++
		}
	}
	if libraries != len(want) {
		t.Errorf("CycloneDX has %d packages, want %d", libraries, len(want))
	}
}

// The projects a CMake file fetches reach the SBOM: a GitHub repository as
// pkg:github, another address as pkg:generic with the address a qualifier.
// The SBOM is not complete: what a fetched project fetches is not known.
func TestSBOMCMakeFetch(t *testing.T) {
	isolateCaches(t)
	dir := cbomFixture(t, map[string]string{
		"main.cpp": "int main() { return 0; }\n",
		"CMakeLists.txt": `include(FetchContent)
FetchContent_Declare(fmt GIT_REPOSITORY https://github.com/fmtlib/fmt.git GIT_TAG 10.2.1)
FetchContent_Declare(gtest GIT_REPOSITORY https://github.com/google/googletest.git GIT_TAG 52eb8108c5bdec04579160ae17225d66034bd723)
FetchContent_Declare(inhouse GIT_REPOSITORY https://git.example.com/libs/inhouse.git GIT_TAG v2)
`,
	}, nil)
	rep, err := SBOM(context.Background(), dir, SBOMOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range rep.Components {
		got = append(got, c.PURL+" "+c.Evidence)
	}
	want := []string{
		"pkg:generic/inhouse@v2?vcs_url=git%2Bhttps%3A%2F%2Fgit.example.com%2Flibs%2Finhouse.git declared",
		"pkg:github/fmtlib/fmt@10.2.1 declared",
		"pkg:github/google/googletest@52eb8108c5bdec04579160ae17225d66034bd723 locked",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("components:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if rep.Complete || !strings.Contains(rep.Incomplete, "CMake fetches the 3 projects it names") {
		t.Errorf("complete=%v incomplete=%q", rep.Complete, rep.Incomplete)
	}
}

// A lockfile that no longer matches its build file, one cut short, and a
// package manager that is not read each make the SBOM incomplete: none of
// them reads as the whole list.
func TestSBOMLockfileNotWhole(t *testing.T) {
	isolateCaches(t)
	for _, c := range []struct {
		name  string
		files map[string]string
		why   string
		lists string // a package the build file names and the lockfile does not hold
	}{
		{"a package added after the lockfile was written", map[string]string{
			"index.js":     "module.exports = 1\n",
			"package.json": `{"name":"app","dependencies":{"a":"^1","b":"^2"}}`,
			"package-lock.json": `{"lockfileVersion":3,"packages":{"":{"name":"app","dependencies":{"a":"^1"}},
				"node_modules/a":{"version":"1.0.0","resolved":"https://registry.npmjs.org/a/-/a-1.0.0.tgz"}}}`,
		}, "names 1 package package-lock.json does not hold (b)", "pkg:npm/b"},
		{"a lockfile cut short", map[string]string{
			"src/main.rs": "fn main() {}\n",
			"Cargo.toml":  "[package]\nname = \"demo\"\nversion = \"0.1.0\"\n[dependencies]\nserde = \"1\"\n",
			"Cargo.lock": "version = 3\n\n[[package]]\nname = \"demo\"\nversion = \"0.1.0\"\ndependencies = [\"serde\"]\n\n[[package]]\nname = \"serde\"\nversion = \"1.0.200\"\n" +
				"source = \"registry+https://github.com/rust-lang/crates.io-index\"\ndependencies = [\n \"serde_derive\",\n]\n",
		}, "Cargo.lock (names 1 package it does not hold (serde_derive)", ""},
		{"a go.mod that does not parse", map[string]string{
			"main.go": "package main\n\nfunc main() {}\n",
			"go.mod":  "module example.org/m\n\ngo 1.22\n\nrequire (\n\tgithub.com/a/b v1.0.0\n",
		}, "go.mod (not readable", ""},
		{"a package manager that is not read", map[string]string{
			"main.go":      "package main\n\nfunc main() {}\n",
			"go.mod":       "module example.org/m\n\ngo 1.22\n",
			"Gemfile.lock": "GEM\n  specs:\n    rake (13.0.6)\n",
		}, "Gemfile.lock (Ruby gems are not read", ""},
	} {
		dir := cbomFixture(t, c.files, nil)
		rep, err := SBOM(context.Background(), dir, SBOMOptions{})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if rep.Complete || !strings.Contains(rep.Incomplete, c.why) {
			t.Errorf("%s: complete=%v incomplete=%q, want %q", c.name, rep.Complete, rep.Incomplete, c.why)
		}
		if c.lists != "" {
			found := false
			for _, comp := range rep.Components {
				found = found || strings.HasPrefix(comp.PURL, c.lists)
			}
			if !found {
				t.Errorf("%s: %s is not listed", c.name, c.lists)
			}
		}
	}
}

// A JavaScript project indexed without the TypeScript compiler has no
// call sites: the CBOM says what reads them.
func TestCBOMSaysWhatReadsJavaScript(t *testing.T) {
	_, why := cbomComplete([]DepsCoverage{{Language: "javascript", Files: 3, State: "absent", Detail: "the js-ts compiler pass has not completed (see prism doctor)"}})
	for _, want := range []string{"javascript (call sites not read", "typescript@5", "GROVE_TYPESCRIPT", "prism index --force"} {
		if !strings.Contains(why, want) {
			t.Errorf("no %q in %q", want, why)
		}
	}
}
