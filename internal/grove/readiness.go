package grove

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	groveeng "github.com/provasign/grove/pkg/grove"
)

// ReadinessIssue is a language whose compiler-backed (native) analysis did
// not run or did not complete. Without it prism's call and reference
// resolution for that language is name-based: still useful, measurably less
// accurate (TypeScript field renames: 1 of 44 sites confirmed name-based,
// 44 of 44 with the compiler -- hono ConnInfo.remote, 2026-09-27).
type ReadinessIssue struct {
	Language string `json:"language"`
	Problem  string `json:"problem"`
	Fix      string `json:"fix"`
	// Stale: the pass ran before and has not got through the files changed
	// since, so what the index holds for them is old, not name-based.
	Stale bool `json:"stale,omitempty"`
}

var goMissingModule = regexp.MustCompile(`could not import ([A-Za-z0-9._-]+\.[A-Za-z0-9._/-]+) \(`)

// goImportFailure captures the import path and go/types' reason from a
// "could not import <path> (<reason>)" diagnostic.
// The diagnostic may be clipped ("…") before the closing parenthesis.
var goImportFailure = regexp.MustCompile(`could not import (\S+) \((.*?)(?:\)\s*|…)$`)

// goPartialPackage names the package of a "project import <pkg> type-checked
// partially" diagnostic.
var goPartialPackage = regexp.MustCompile(`^project import (\S+) type-checked partially`)

// goTooOld matches the go command refusing a go.mod/go.work newer than itself
// under GOTOOLCHAIN=local: "go.mod requires go >= 1.27 (running go 1.26.3; ...".
var goTooOld = regexp.MustCompile(`requires go >= (\S+) \(running go (\S+?)[;)]`)

func clipReadiness(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Readiness reads grove's native-analyzer diagnostics for one index run and
// names each language that fell back to name-based resolution, with the
// command that fixes it. Benign skips (nothing changed, previous compiler
// results carried forward) are not issues. pending is what the index records
// as still to be analyzed: it holds for every analyzer, whatever its messages
// say, and also when the run at hand had nothing to do.
func Readiness(root string, native []string, pending ...groveeng.PendingAnalysis) []ReadinessIssue {
	out := pendingIssues(pending)
	named := map[string]bool{}
	for _, issue := range out {
		named[issue.Language] = true
	}
	for _, issue := range nativeIssues(root, native) {
		if !named[issue.Language] {
			out = append(out, issue)
			continue
		}
		// What stopped the pass has a better remedy than running it again.
		for i := range out {
			if out[i].Language == issue.Language && !strings.Contains(issue.Problem, "timed out") {
				out[i].Problem += ": " + issue.Problem
				out[i].Fix = issue.Fix
				break
			}
		}
	}
	return out
}

func pendingIssues(pending []groveeng.PendingAnalysis) []ReadinessIssue {
	var out []ReadinessIssue
	for _, p := range pending {
		languages := p.Languages
		if p.Analyzer == "js-ts" {
			languages = []string{"typescript"}
		}
		files := "the changed files"
		if p.Files > 0 {
			files = fmt.Sprintf("%d changed file(s)", p.Files)
		}
		for _, lang := range languages {
			issue := ReadinessIssue{Language: lang, Stale: p.Stale,
				Problem: "the " + p.Analyzer + " pass did not finish (" + clipReadiness(p.Reason, 200) + ")",
				Fix:     "run `prism index` again"}
			if p.Stale {
				issue.Problem = "the " + p.Analyzer + " pass has not got through " + files + " (" + clipReadiness(p.Reason, 200) + "), so relationships there are missing or from before the change"
			}
			if p.TimedOut {
				issue.Fix += "; the pass gets more time on each try"
			}
			out = append(out, issue)
		}
	}
	return out
}

func nativeIssues(root string, native []string) []ReadinessIssue {
	var out []ReadinessIssue
	seen := map[string]bool{}
	addKey := func(key, lang, problem, fix string) {
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, ReadinessIssue{Language: lang, Problem: problem, Fix: fix})
	}
	add := func(lang, problem, fix string) { addKey(lang, lang, problem, fix) }
	var goModules []string
	goModulesRead := false
	for _, d := range native {
		switch {
		case strings.Contains(d, "no changed files in its languages"), strings.Contains(d, "disabled by config"),
			// The analyzer does not apply (a plain JavaScript project that never
			// used typescript): tree-sitter is the whole analysis, nothing to fix.
			strings.Contains(d, "skipped: not applicable:"):
			continue
		case strings.HasPrefix(d, "js-ts: "):
			reason := strings.TrimPrefix(d, "js-ts: ")
			switch {
			case strings.Contains(reason, "is the native (Go) compiler"):
				add("typescript", "the project's TypeScript is version 7, the native compiler, which has no JavaScript API for prism to drive",
					"run `"+jsAddDevCommand(root, "typescript@5")+"` in "+root+", or install typescript@5 globally (`npm install -g typescript@5`) or name one with GROVE_TYPESCRIPT, then `prism index`")
			case strings.Contains(reason, "typescript not resolvable") && !packageJSONNamesTypeScript(root):
				add("typescript", "the project has a tsconfig.json or jsconfig.json but no typescript dependency",
					"run `"+jsAddDevCommand(root, "typescript")+"` in "+root+", then `prism index`")
			case strings.Contains(reason, "typescript not resolvable"):
				add("typescript", "the project's own TypeScript compiler is not installed (dependencies missing)",
					"run `"+jsInstallCommand(root)+"` in "+root+", then `prism index`")
			case strings.Contains(reason, "node executable not found"):
				add("typescript", "Node.js is not on PATH, so the TypeScript compiler cannot run",
					"install Node.js and the project's dependencies (`"+jsInstallCommand(root)+"`), then `prism index`")
			case strings.Contains(reason, "ran out of memory"):
				// The Node process hit its heap limit. `tsc --noEmit` passes on
				// such a project (it checks one config at a time), so the advice
				// below this case sent people the wrong way.
				add("typescript", "TypeScript compiler analysis ran out of memory: "+reason,
					"set GROVE_TS_HEAP_MB to a larger heap limit in MB (the message names a value), then `prism index`")
			case strings.Contains(reason, "timed out"), strings.Contains(reason, "bootstrap failed"),
				strings.Contains(reason, "no edges produced"), strings.Contains(reason, "decode failed"):
				add("typescript", "TypeScript compiler analysis did not complete: "+reason,
					"check that `npx tsc --noEmit -p .` runs in "+root+", then `prism index`")
			}
		case strings.HasPrefix(d, "java: "):
			reason := strings.TrimPrefix(d, "java: ")
			// A pass that ran without the library classpath counts as a
			// completed pass, so an index with no file change does not run it
			// again: the classpath fixes below say --force.
			switch {
			case strings.Contains(reason, "no JDK"):
				add("java", "no JDK 11+ found (JAVA_HOME, PATH, macOS java_home, Homebrew openjdk), so javac cannot resolve calls",
					"install the JDK the project builds with (see its pom.xml/build.gradle) or set JAVA_HOME to it, then `prism index`")
			case strings.Contains(reason, "Maven classpath not resolvable"):
				add("java", "the project's Maven dependencies are not in the local repository, so types from libraries are unresolved",
					"build the project once (`mvn -q -DskipTests compile` in "+root+")"+mavenHint(reason)+", then `prism index --force`")
			case strings.Contains(reason, "Gradle classpath not resolvable"):
				add("java", "the project's Gradle dependencies could not be resolved, so types from libraries are unresolved",
					"build the project once (`./gradlew classes` in "+root+"), then `prism index --force`")
			case strings.Contains(reason, "mvn not found"):
				add("java", "Maven is not on PATH, so the project's library classpath is unavailable",
					"install Maven, build the project once (`mvn -q -DskipTests compile`), then `prism index --force`")
			case strings.Contains(reason, "no Gradle wrapper or gradle executable"):
				add("java", "neither a Gradle wrapper nor gradle is available, so the project's library classpath is unavailable",
					"install Gradle, build the project once, then `prism index --force`")
			case strings.Contains(reason, "javac resolver failed"), strings.Contains(reason, "javac resolver JSON decode failed"):
				add("java", "javac resolution did not complete: "+reason,
					"check that the project compiles (`mvn -q -o compile` or `gradle compileJava`), then `prism index`")
			}
		case strings.HasPrefix(d, "rust: rust-analyzer "):
			// The pass runs only where a macro invoked at item level can
			// generate items; without it those items and every call inside
			// them are missing (ripgrep: 663 rgtest! tests).
			reason := strings.TrimPrefix(d, "rust: ")
			switch {
			case strings.Contains(reason, "rust-analyzer not found"):
				add("rust", "rust-analyzer is not installed, so items generated by macros (and the calls inside them) are missing",
					"run `rustup component add rust-analyzer`, then `prism index`")
			case strings.Contains(reason, "scip failed"), strings.Contains(reason, "scip decode failed"):
				add("rust", "rust-analyzer analysis did not complete: "+reason,
					"check that `cargo check` succeeds in "+root+", then `prism index`")
			}
		case strings.HasPrefix(d, "rust: ") && strings.Contains(d, "cargo executable not found"):
			add("rust", "cargo is not on PATH, so paths between crates and modules are not resolved",
				"install Rust (https://rustup.rs) or put cargo on PATH, then `prism index`")
		case strings.HasPrefix(d, "rust: cargo metadata ") && strings.Contains(d, "failed"):
			// Without it no path between crates and modules is resolved, and
			// crate::f(1) has no caller.
			add("rust", strings.TrimPrefix(d, "rust: "),
				"check that `cargo metadata` succeeds in "+root+", then `prism index`")
		case strings.HasPrefix(d, "go: "):
			reason := strings.TrimPrefix(d, "go: ")
			if m := goPartialPackage.FindStringSubmatch(reason); m != nil && goOutsideMainBuild(root, m[1]) {
				// An example or nested module `go build ./...` never builds
				// (chi's _examples): its own missing downloads do not make the
				// project's analysis degraded, and `go mod download` at the
				// root would not fetch them anyway.
				continue
			}
			if !goModulesRead {
				goModules, goModulesRead = goMainModules(root), true
			}
			// A failed import inside the project's own module(s) is not a
			// missing download: the package is local and `go mod download`
			// cannot change it. go/types reports `invalid package name: ""`
			// for a package it found but could not load any Go file of (a
			// cgo-only local package, astkit thirdparty/tsobjc), which is the
			// same case even when the module path is unknown.
			if m := goImportFailure.FindStringSubmatch(reason); m != nil &&
				(goPathInModules(m[1], goModules) || strings.Contains(m[2], `invalid package name: ""`)) {
				addKey("go-local", "go", "local package "+m[1]+" could not be type-checked ("+m[2]+"); packages importing it are type-checked partially",
					"no download is needed: the package is part of this project. If `go build ./...` succeeds in "+root+", this is a Go-pass limit (for example a cgo-only package) and those results are partly name-based")
				continue
			}
			if m := goTooOld.FindStringSubmatch(reason); m != nil {
				// go list refused to run: the installed go is older than go.mod
				// (or go.work) requires, and the pass never downloads a
				// toolchain. Grove uses a matching toolchain already in the
				// module cache, so one `go build` (which downloads it) fixes this.
				add("go", "the installed Go ("+m[2]+") is older than this repository requires (go "+m[1]+"), so Go type-checking did not run and Go results are name-based",
					"install Go "+m[1]+" or newer, or run `go build ./...` once in "+root+" (the go command downloads the toolchain it needs; prism then uses it from the module cache), then `prism index`")
				continue
			}
			if strings.HasPrefix(reason, "go list failed: ") {
				add("go", "`go list` failed, so Go type-checking did not run and Go results are name-based: "+clipReadiness(strings.TrimPrefix(reason, "go list failed: "), 300),
					"check that `go list ./...` runs in "+root+", then `prism index`")
				continue
			}
			if strings.HasPrefix(reason, "go export data unreadable and the dependency listing failed") {
				add("go", "this prism build cannot read the Go compiler's export data (the go on PATH is newer than the Go prism was built with), so dependency types are missing",
					"upgrade prism to the latest release, then `prism index`")
				continue
			}
			if m := goMissingModule.FindStringSubmatch(reason); m != nil && !strings.HasPrefix(m[1], "golang.org/toolchain") {
				add("go", "Go module dependencies are not downloaded (e.g. "+m[1]+"); packages importing them are type-checked partially",
					"run `go mod download` in "+root+", then `prism index`")
			} else if strings.Contains(reason, "go executable not found") || strings.Contains(reason, "skipped: ") && strings.Contains(reason, "not found") {
				add("go", "the Go toolchain is not on PATH, so Go type-checking cannot run",
					"install Go (matching go.mod), then `prism index`")
			} else if strings.Contains(reason, "timed out") {
				add("go", "Go type-checking did not complete: "+reason, "rerun `prism index`; report the timeout if it persists")
			}
		}
	}
	return out
}

// packageJSONNamesTypeScript reports whether root's package.json lists
// typescript; `npm install` brings it only then.
func packageJSONNamesTypeScript(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	return err == nil && strings.Contains(string(data), `"typescript"`)
}

// jsAddDevCommand is the command that adds pkg as a dev dependency with
// the project's package manager.
func jsAddDevCommand(root, pkg string) string {
	switch jsInstallCommand(root) {
	case "pnpm install":
		return "pnpm add -D " + pkg
	case "bun install":
		return "bun add -d " + pkg
	case "yarn install":
		return "yarn add -D " + pkg
	default:
		return "npm install -D " + pkg
	}
}

// jsInstallCommand picks the project's package manager from its lockfile.
func jsInstallCommand(root string) string {
	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(root, name))
		return err == nil
	}
	switch {
	case has("pnpm-lock.yaml"):
		return "pnpm install"
	case has("bun.lockb"), has("bun.lock"):
		return "bun install"
	case has("yarn.lock"):
		return "yarn install"
	case has("package-lock.json"):
		return "npm ci"
	default:
		return "npm install"
	}
}

// goMainModules returns the module paths of the project's main module(s):
// root/go.mod and, with a go.work, each used module's go.mod.
func goMainModules(root string) []string {
	var mods []string
	if m := goModulePath(filepath.Join(root, "go.mod")); m != "" {
		mods = append(mods, m)
	}
	work, err := os.ReadFile(filepath.Join(root, "go.work"))
	if err != nil {
		return mods
	}
	inUse := false
	for _, line := range strings.Split(string(work), "\n") {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		var dir string
		switch {
		case inUse && line == ")":
			inUse = false
		case inUse:
			dir = line
		case line == "use (":
			inUse = true
		case strings.HasPrefix(line, "use "):
			dir = strings.TrimSpace(strings.TrimPrefix(line, "use "))
		}
		if dir = strings.Trim(dir, `"`); dir == "" {
			continue
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
		if m := goModulePath(filepath.Join(dir, "go.mod")); m != "" {
			mods = append(mods, m)
		}
	}
	return mods
}

// goModulePath reads the module directive of a go.mod file.
func goModulePath(gomod string) string {
	data, err := os.ReadFile(gomod)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" {
			return strings.Trim(fields[1], `"`)
		}
	}
	return ""
}

// goPathInModules reports whether an import path belongs to one of mods.
func goPathInModules(path string, mods []string) bool {
	for _, m := range mods {
		if path == m || strings.HasPrefix(path, m+"/") {
			return true
		}
	}
	return false
}

// goOutsideMainBuild reports whether pkg, a package the Go pass named by its
// repository-relative directory, is outside the root module's build: a
// directory go ignores (a segment starting with "_" or ".", or testdata) or
// a nested module with its own go.mod. Packages go list lists are named by
// import path, which is not a directory under root.
func goOutsideMainBuild(root, pkg string) bool {
	if filepath.IsAbs(pkg) || strings.Contains(strings.SplitN(pkg, "/", 2)[0], ".") {
		return false
	}
	if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(pkg))); err != nil || !info.IsDir() {
		return false
	}
	segs := strings.Split(pkg, "/")
	for i, seg := range segs {
		if strings.HasPrefix(seg, "_") || strings.HasPrefix(seg, ".") || seg == "testdata" {
			return true
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(strings.Join(segs[:i+1], "/")), "go.mod")); err == nil {
			return true
		}
	}
	return false
}

// mavenHint says how a build that works with more on its command line, or
// in its environment, is given that here.
func mavenHint(reason string) string {
	hint := " or, when the build needs arguments of its own (a -D property, -s settings.xml), give them as maven_args in prism.yaml or in PRISM_MAVEN_ARGS"
	if i := strings.Index(reason, "the repository's Maven settings read "); i >= 0 {
		names, _, _ := strings.Cut(reason[i+len("the repository's Maven settings read "):], " from the environment")
		hint += ", and name " + names + ", which its settings read from the environment, in PRISM_BUILD_ENV"
	}
	return hint
}
