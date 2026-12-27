package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/grove"
)

// Resolving what nothing pins. By default no package manager runs: a build
// file with no lockfile, and nothing installed beside it, gives only the
// packages it names. With SBOMOptions.Resolve the ecosystem's own package
// manager is asked which versions it would install now:
//
//	npm      npm install --package-lock-only --ignore-scripts
//	         (pnpm install --lockfile-only in a pnpm workspace)
//	Cargo    cargo generate-lockfile
//	Composer composer update --no-install --no-scripts --no-plugins
//	Python   uv lock, or uv pip compile for requirements.txt
//	NuGet    dotnet restore --use-lock-file
//	Swift    swift package resolve
//	Go       go list -m all (a go.mod that does not hold its build list)
//
// Each runs in a temporary copy of the repository's build files, with
// install scripts and plugins off; the repository is not written to and
// nothing is installed. The package manager contacts the registries the
// project is configured for, as an install would. The answer is today's:
// the packages are marked resolved, not locked, with the date.

const resolveTimeout = 5 * time.Minute

// resolveFiles are the build files copied: what a package manager reads
// to resolve, and the lockfiles that already answer for other units.
var resolveFiles = map[string]bool{
	"package.json": true, "package-lock.json": true, "npm-shrinkwrap.json": true, "pnpm-lock.yaml": true,
	"pnpm-workspace.yaml": true, "yarn.lock": true, "bun.lock": true, ".npmrc": true,
	"Cargo.toml": true, "Cargo.lock": true, "rust-toolchain.toml": true, "rust-toolchain": true,
	"composer.json": true, "composer.lock": true,
	"pyproject.toml": true, "Pipfile": true, "Pipfile.lock": true, "poetry.lock": true, "uv.lock": true,
	"setup.py": true, "setup.cfg": true, ".python-version": true,
	"packages.lock.json": true, "packages.config": true, "Directory.Packages.props": true, "Directory.Build.props": true,
	"Directory.Build.targets": true, "global.json": true,
	"Package.swift": true, "Package.resolved": true, "Podfile": true, "Podfile.lock": true, "Cartfile": true,
	"Cartfile.resolved": true, "conanfile.txt": true, "conanfile.py": true, "conan.lock": true, "vcpkg.json": true,
	"vcpkg-configuration.json": true, "go.mod": true, "go.sum": true,
	"pom.xml": true, "build.gradle": true, "build.gradle.kts": true, "settings.gradle": true, "settings.gradle.kts": true,
	"gradle.lockfile": true,
	// Where the packages come from. Without its own registry a private
	// package's name is asked for at the public one, which tells the name
	// and takes what anyone published there under it.
	"uv.toml": true, "auth.json": true, ".yarnrc.yml": true, ".yarnrc": true, "bunfig.toml": true,
}

// resolveSubFiles are build files a tool reads from a directory of its own
// beside the others.
var resolveSubFiles = []string{".cargo/config.toml", ".cargo/config"}

// foreignRegistry says why a unit cannot be asked about: its registry is set
// for a package manager other than the one that would be run, which would ask
// the public registry instead. "" when nothing says so.
func foreignRegistry(shadow, dir, eco string) string {
	for d := dir; ; d = filepath.Dir(d) {
		text := func(name string) string {
			b, _ := os.ReadFile(filepath.Join(d, name))
			return string(b)
		}
		switch eco {
		case "npm":
			if strings.Contains(strings.ToLower(text(".npmrc")), "registry") {
				return ""
			}
			for _, f := range []string{".yarnrc.yml", ".yarnrc", "bunfig.toml"} {
				if strings.Contains(strings.ToLower(text(f)), "registry") {
					return "the registry is set in " + f + ", which npm does not read: private names would be asked for at the public registry"
				}
			}
		case "pypi":
			if strings.Contains(text("pyproject.toml"), "[[tool.uv.index]]") || text("uv.toml") != "" {
				return ""
			}
			for _, f := range []string{"pyproject.toml", "Pipfile"} {
				for _, m := range pySource.FindAllStringSubmatch(text(f), -1) {
					if !strings.Contains(m[1], "://pypi.org/") && !strings.Contains(m[1], "://pypi.python.org/") {
						return "the package index is set in " + f + " for another tool than uv: private names would be asked for at the public index"
					}
				}
			}
		}
		if d == shadow || d == filepath.Dir(d) {
			return ""
		}
	}
}

// pySource is the address of a Poetry source or a Pipfile one.
var pySource = regexp.MustCompile(`(?s)\[\[(?:tool\.poetry\.)?source\]\][^\[]*?url\s*=\s*["']([^"']+)`)

func resolveFile(name string) bool {
	if resolveFiles[name] || strings.EqualFold(name, "nuget.config") {
		return true // NuGet takes its file in any letter case
	}
	ext := filepath.Ext(name)
	// MSBuild files a project imports (a shared .props or .targets).
	return ext == ".csproj" || ext == ".props" || ext == ".targets" || (strings.HasPrefix(name, "requirements") && (ext == ".txt" || ext == ".in")) ||
		(strings.HasPrefix(name, "constraints") && ext == ".txt") || (strings.HasPrefix(name, "pylock") && ext == ".toml")
}

type unitKey struct{ scope, eco string }

type resolveOutcome struct {
	deps     []grove.ResolvedDependency
	unlocked []grove.UnlockedManifest
	done     []string // "web/package.json (npm, versions as of 2026-12-11)"
	failed   []string // "api/composer.json (composer is not installed)"

	taken   map[unitKey]bool // the copy's units whose packages were taken
	dropped map[unitKey]bool // the repository's units they replace
	sources map[string]bool  // the build files of the dropped units
	// licenses: what the copy's lockfiles recorded, by licenseKey.
	licenses  map[string][]string
	npmPublic map[string]bool
	edges     []grove.DependencyGraphEdge
	gaps      []grove.DependencyGraphGap
}

// graph replaces, in g, the edges and gaps of the units that were
// resolved with the resolution's own.
func (r resolveOutcome) graph(g *DepGraph) {
	if len(r.dropped) == 0 {
		return
	}
	edges := g.Edges[:0:0]
	for _, e := range g.Edges {
		if !r.dropped[unitKey{e.Scope, e.To.Ecosystem}] {
			edges = append(edges, e)
		}
	}
	gaps := g.Gaps[:0:0]
	for _, gp := range g.Gaps {
		if !r.sources[gp.File] {
			gaps = append(gaps, gp)
		}
	}
	g.Edges, g.Gaps = append(edges, r.edges...), append(gaps, r.gaps...)
	mergeEdges(g)
	sortGraph(g)
}

// resolveTool is how one ecosystem's unit is resolved in the copy.
type resolveTool struct {
	name string
	// locks: a lockfile at or above the unit in the copy already answers
	// (a workspace's root was resolved first).
	locks []string
	run   func(ctx context.Context, shadow, dir string) error
}

var resolveTools = map[string]resolveTool{
	"npm":      {name: "npm", locks: []string{"package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock"}, run: resolveNPM},
	"cargo":    {name: "cargo", locks: []string{"Cargo.lock"}, run: resolveCargo},
	"composer": {name: "composer", run: resolveComposer},
	"pypi":     {name: "uv", locks: []string{"uv.lock"}, run: resolvePython},
	"nuget":    {name: "dotnet", run: resolveNuGet},
	"swift":    {name: "swift", run: resolveSwift},
	"go":       {name: "go", run: resolveGo},
}

// resolveUnpinned asks the package managers about the units of the
// repository that nothing pins and nothing installed answers for.
func resolveUnpinned(ctx context.Context, root string, deps []grove.ResolvedDependency, unlocked []grove.UnlockedManifest, now time.Time, fixtures bool) resolveOutcome {
	out := resolveOutcome{deps: deps, unlocked: unlocked, taken: map[unitKey]bool{}, dropped: map[unitKey]bool{}, sources: map[string]bool{}}
	units, file, also := resolveCandidates(deps, unlocked)
	if len(units) == 0 {
		return out
	}
	fail := func(k unitKey, why string) { out.failed = append(out.failed, file[k]+" ("+why+")") }
	failAll := func(why string) resolveOutcome {
		for _, k := range units {
			fail(k, why)
		}
		return out
	}
	if grove.Trust.Untrusted(root) {
		return failAll("no package manager runs for a repository marked untrusted")
	}
	shadow, err := os.MkdirTemp("", "prism-resolve-")
	if err != nil {
		return failAll(err.Error())
	}
	defer removeAllWritable(shadow)
	if fixtures {
		grove.ReadFixtureBuilds(shadow, true)
		defer grove.ReadFixtureBuilds(shadow, false)
	}
	if err := copyBuildFiles(root, shadow); err != nil {
		return failAll(err.Error())
	}
	failedWhy := runResolvers(ctx, shadow, units, lockfilesIn(shadow))
	candidate := map[unitKey]bool{}
	for _, k := range units {
		candidate[k] = true
	}
	// Read the copy as the repository is read.
	sdeps := grove.RepositoryDependencies(shadow)
	pinned := map[unitKey]int{}
	for _, d := range sdeps {
		if d.Evidence == grove.EvidenceLocked && !d.Local {
			pinned[unitKey{d.Scope, d.Ecosystem}]++
		}
	}
	day := now.UTC().Format("2006-01-02")
	manifest := map[unitKey]string{} // a unit taken from the copy -> the build file it answers for
	for _, k := range units {
		// The unit's own lockfile, or the one of a workspace above it
		// that was resolved now. A unit above that the repository's own
		// lockfile pins does not answer for this one: it did not when
		// the repository was read (a sample project below a locked
		// root is no member of it).
		at, found := k, false
		for s := k.scope; ; s = path.Dir(s) {
			if s == "." {
				s = ""
			}
			if u := (unitKey{s, k.eco}); pinned[u] > 0 && (u == k || candidate[u]) {
				at, found = u, true
				break
			}
			if s == "" {
				break
			}
		}
		if why := failedWhy[k]; why != "" || !found {
			if why == "" {
				why = resolveTools[k.eco].name + " listed no packages"
			}
			fail(k, why)
			continue
		}
		out.dropped[k], out.sources[file[k]] = true, true
		for _, f := range also[k] {
			out.sources[f] = true
		}
		if !out.taken[at] {
			out.taken[at], manifest[at] = true, file[k]
			if k.eco == "go" {
				out.done = append(out.done, file[k]+" (go list -m all: the build list go.mod implies)")
			} else {
				out.done = append(out.done, fmt.Sprintf("%s (%s, versions as of %s)", file[k], resolveTools[k.eco].name, day))
			}
		}
	}
	if len(out.dropped) > 0 {
		out.merge(deps, sdeps, unlocked, manifest, day, shadow)
		sedges, sgaps := grove.RepositoryDependencyGraph(shadow)
		for _, e := range sedges {
			if out.taken[unitKey{e.Scope, e.To.Ecosystem}] {
				out.edges = append(out.edges, e)
			}
		}
		for _, gp := range sgaps {
			for k := range out.taken {
				if d := path.Dir(gp.File); d == k.scope || (d == "." && k.scope == "") {
					out.gaps = append(out.gaps, gp)
					break
				}
			}
		}
	}
	sort.Strings(out.done)
	sort.Strings(out.failed)
	return out
}

// resolveCandidates is the units to resolve, a workspace's root before
// its members, and the build file of each. A unit qualifies when every
// package of it is only named or stated by a build file; a Go module when
// its go.mod does not hold its build list.
func resolveCandidates(deps []grove.ResolvedDependency, unlocked []grove.UnlockedManifest) ([]unitKey, map[unitKey]string, map[unitKey][]string) {
	only := map[unitKey]bool{}
	file := map[unitKey]string{}
	also := map[unitKey][]string{} // a unit's other build files with a stated gap
	for _, d := range deps {
		k := unitKey{d.Scope, d.Ecosystem}
		if _, ok := resolveTools[d.Ecosystem]; !ok || d.Ecosystem == "go" || d.Local {
			continue
		}
		if _, seen := only[k]; !seen {
			only[k], file[k] = true, d.Source
		}
		if d.Evidence != grove.EvidenceDeclared {
			only[k] = false
		}
	}
	for _, u := range unlocked {
		// An import no required module provides needs the source to
		// settle: the go command is not asked, and the gap stays.
		if path.Base(u.File) == "go.mod" && !strings.Contains(u.Reason, "no required module provides") &&
			!strings.Contains(u.Reason, "updates to go.mod needed") {
			k := unitKey{strings.TrimSuffix(strings.TrimSuffix(u.File, "go.mod"), "/"), "go"}
			only[k], file[k] = true, u.File
		}
	}
	// The file that names a unit's gap (a project file whose versions sit
	// in a shared props file) is the unit's too.
	for _, u := range unlocked {
		dir := path.Dir(u.File)
		if dir == "." {
			dir = ""
		}
		k := unitKey{dir, buildFileEcosystem(path.Base(u.File))}
		if !only[k] || u.File == file[k] {
			continue
		}
		if buildFileEcosystem(path.Base(file[k])) != k.eco {
			// Name the unit by its project file.
			also[k], file[k] = append(also[k], file[k]), u.File
			continue
		}
		also[k] = append(also[k], u.File)
	}
	var units []unitKey
	for k, yes := range only {
		if yes {
			units = append(units, k)
		}
	}
	depth := func(s string) int {
		if s == "" {
			return 0
		}
		return strings.Count(s, "/") + 1
	}
	sort.Slice(units, func(i, j int) bool {
		if a, b := depth(units[i].scope), depth(units[j].scope); a != b {
			return a < b
		}
		if units[i].scope != units[j].scope {
			return units[i].scope < units[j].scope
		}
		return units[i].eco < units[j].eco
	})
	return units, file, also
}

// buildFileEcosystem is the ecosystem a build file belongs to; "" for
// another file.
func buildFileEcosystem(name string) string {
	switch name {
	case "package.json":
		return "npm"
	case "Cargo.toml":
		return "cargo"
	case "composer.json":
		return "composer"
	case "pyproject.toml", "requirements.txt", "Pipfile":
		return "pypi"
	case "Package.swift":
		return "swift"
	case "go.mod":
		return "go"
	}
	switch path.Ext(name) {
	case ".csproj", ".fsproj", ".vbproj":
		return "nuget"
	}
	return ""
}

// runResolvers runs each unit's package manager in the copy and returns
// why, for the units it could not resolve.
func runResolvers(ctx context.Context, shadow string, units []unitKey, had map[string]bool) map[unitKey]string {
	failedWhy := map[unitKey]string{}
	for _, k := range units {
		tool := resolveTools[k.eco]
		dir := filepath.Join(shadow, filepath.FromSlash(k.scope))
		// A lockfile a resolver wrote above the unit answers for it (its
		// workspace was resolved first). One the repository came with
		// does not: the unit is here because nothing pins it.
		if lock := lockAt(shadow, dir, tool.locks); lock != "" && !had[lock] {
			continue
		}
		if why := foreignRegistry(shadow, dir, k.eco); why != "" {
			failedWhy[k] = "not asked: " + why
			continue
		}
		if _, err := exec.LookPath(tool.name); err != nil {
			failedWhy[k] = tool.name + " is not installed"
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, resolveTimeout)
		err := tool.run(rctx, shadow, dir)
		cancel()
		if err != nil {
			failedWhy[k] = tool.name + ": " + resolveError(err)
		}
	}
	return failedWhy
}

// resolveError is err's text, with npm's ERESOLVE said in words: the
// build file asks for versions that cannot be installed together, so
// there is no answer to give, and `npm install` stops the same way.
func resolveError(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "ERESOLVE") {
		return "ERESOLVE: the versions the build file asks for conflict, so npm install stops the same way"
	}
	return msg
}

// merge replaces the repository's packages of the resolved units with the
// copy's, marked resolved, and drops those units' build files from the
// unlocked list.
func (r *resolveOutcome) merge(deps, sdeps []grove.ResolvedDependency, unlocked []grove.UnlockedManifest, manifest map[unitKey]string, day, shadow string) {
	lr := newLicenseReader(shadow) // the copy's lockfiles record licenses (npm, Composer)
	r.npmPublic = make(map[string]bool)
	lr.npmPublic = r.npmPublic
	r.licenses = map[string][]string{}
	answered := map[[2]string]bool{} // scope and name of the Python packages the copy lists
	for _, d := range sdeps {
		if d.Ecosystem == "pypi" && r.taken[unitKey{d.Scope, "pypi"}] {
			answered[[2]string{d.Scope, d.Name}] = true
		}
	}
	var merged []grove.ResolvedDependency
	left := map[string][]string{} // build file -> packages the tool was not asked about
	for _, d := range deps {
		if !r.dropped[unitKey{d.Scope, d.Ecosystem}] {
			merged = append(merged, d)
			continue
		}
		// A Python project can have two build files: uv reads pyproject.toml,
		// and what only the requirements.txt beside it names is not in the
		// answer. It was listed before the question, and stays.
		if d.Ecosystem == "pypi" && !d.Local && !heldAbove(answered, d.Scope, d.Name) {
			merged = append(merged, d)
			left[d.Source] = append(left[d.Source], d.Name)
		}
	}
	for file, names := range left {
		r.gaps = append(r.gaps, grove.DependencyGraphGap{File: file, Reason: fmt.Sprintf("names %d package(s) that %s was not asked about (%s): what they depend on is not in the graph",
			len(names), resolveTools["pypi"].name, namesUpTo(uniqueSorted(names), 3))})
	}
	for _, d := range sdeps {
		k := unitKey{d.Scope, d.Ecosystem}
		if !r.taken[k] {
			continue
		}
		// Go's build list follows from go.mod alone (minimal version
		// selection): asking again gives the same answer, so it is pinned.
		if !d.Local && d.Evidence == grove.EvidenceLocked && d.Ecosystem != "go" {
			d.Evidence = EvidenceResolved
			d.Note = strings.TrimPrefix(d.Note+"; resolved by "+resolveTools[d.Ecosystem].name+" on "+day+
				": the repository pins no version, so a later install can differ", "; ")
		}
		if d.Ecosystem == "npm" || d.Ecosystem == "composer" {
			if l, _ := lr.licensesOf(d); len(l) > 0 {
				r.licenses[licenseKey(d)] = l
			}
		}
		if d.Ecosystem == "npm" {
			lr.recordNPM(d)
		}
		d.Source = manifest[k]
		merged = append(merged, d)
	}
	r.deps = merged
	var still []grove.UnlockedManifest
	for _, u := range unlocked {
		if !r.sources[u.File] {
			still = append(still, u)
		}
	}
	r.unlocked = still
}

// heldAbove: name is in the list of scope or of a directory above it.
func heldAbove(names map[[2]string]bool, scope, name string) bool {
	for s := scope; ; s = path.Dir(s) {
		if s == "." {
			s = ""
		}
		if names[[2]string{s, name}] {
			return true
		}
		if s == "" {
			return false
		}
	}
}

// lockAt is the path of the first of names found in dir or a directory
// above it in shadow; "" when there is none.
func lockAt(shadow, dir string, names []string) string {
	for d := dir; ; d = filepath.Dir(d) {
		for _, n := range names {
			if _, err := os.Stat(filepath.Join(d, n)); err == nil {
				return filepath.Join(d, n)
			}
		}
		if d == shadow || !strings.HasPrefix(d, shadow) {
			return ""
		}
	}
}

// lockfilesIn lists the lockfiles the copy starts with: the repository's
// own, before any package manager ran.
func lockfilesIn(shadow string) map[string]bool {
	names := map[string]bool{}
	for _, t := range resolveTools {
		for _, n := range t.locks {
			names[n] = true
		}
	}
	had := map[string]bool{}
	_ = filepath.WalkDir(shadow, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && names[d.Name()] {
			had[p] = true
		}
		return nil
	})
	return had
}

// copyBuildFiles copies the repository's build files, and no source, to
// shadow, each at its own relative path.
func copyBuildFiles(root, shadow string) error {
	// A build file is read with the ones above it: MSBuild takes
	// Directory.Build.props, Directory.Packages.props and nuget.config
	// from every directory up to the root, and such a directory need hold
	// no project of its own (tests/Directory.Build.props).
	seen := map[string]bool{root: true}
	dirs := []string{root}
	for _, dir := range grove.BuildDirs(root) {
		for d := dir; !seen[d] && strings.HasPrefix(d, root+string(filepath.Separator)); d = filepath.Dir(d) {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	for _, dir := range dirs {
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, name := range resolveSubFiles {
			from := filepath.Join(dir, filepath.FromSlash(name))
			if info, err := os.Lstat(from); err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
				continue
			}
			to := filepath.Join(shadow, rel, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
				return err
			}
			if err := copyFile(from, to); err != nil {
				return err
			}
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || !resolveFile(e.Name()) {
				continue
			}
			if info, err := e.Info(); err != nil || info.Size() > 32<<20 {
				continue
			}
			to := filepath.Join(shadow, rel, e.Name())
			if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
				return err
			}
			if err := copyFile(filepath.Join(dir, e.Name()), to); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// removeAllWritable removes dir; a checkout or module cache below it can
// hold read-only directories.
func removeAllWritable(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(dir)
}

// runTool runs a package manager in dir and returns its last line of
// error output when it fails.
func runTool(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("did not finish in %s", resolveTimeout)
		}
		return nil, fmt.Errorf("%s", lastLine(stderr.String()+"\n"+stdout.String(), err))
	}
	return stdout.Bytes(), nil
}

// lastLine is the most telling line of a failed tool's output: the first
// that speaks of an error, else the first.
func lastLine(output string, err error) string {
	var lines []string
	for _, l := range strings.Split(output, "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return err.Error()
	}
	pick := lines[0]
	for _, l := range lines {
		low := strings.ToLower(l)
		if strings.Contains(low, "error") || strings.Contains(low, "err!") || strings.Contains(low, "could not") ||
			strings.Contains(low, "failed") || strings.Contains(low, "fatal") || strings.Contains(l, "×") {
			pick = l
			break
		}
	}
	if len(pick) > 240 {
		pick = pick[:240]
	}
	return pick
}

func resolveNPM(ctx context.Context, shadow, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, "pnpm-workspace.yaml")); err == nil {
		if _, err := exec.LookPath("pnpm"); err == nil {
			_, err := runTool(ctx, dir, nil, "pnpm", "install", "--lockfile-only", "--ignore-scripts")
			return err
		}
	}
	_, err := runTool(ctx, dir, []string{"npm_config_update_notifier=false"}, "npm", "install", "--package-lock-only",
		"--ignore-scripts", "--no-audit", "--no-fund")
	return err
}

// resolveCargo gives every crate of the copy a target (Cargo refuses a
// manifest with none; the sources are not copied), then asks for the
// lockfile. No build script or proc macro runs.
func resolveCargo(ctx context.Context, shadow, dir string) error {
	_ = filepath.WalkDir(shadow, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "Cargo.toml" {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || !strings.Contains(string(data), "[package]") {
			return nil
		}
		lib := filepath.Join(filepath.Dir(p), "src", "lib.rs")
		if _, err := os.Stat(lib); err != nil {
			_ = os.MkdirAll(filepath.Dir(lib), 0o700)
			_ = os.WriteFile(lib, nil, 0o600)
		}
		return nil
	})
	_, err := runTool(ctx, dir, nil, "cargo", "generate-lockfile")
	return err
}

func resolveComposer(ctx context.Context, shadow, dir string) error {
	_, err := runTool(ctx, dir, []string{"COMPOSER_ALLOW_SUPERUSER=1"}, "composer", "update", "--no-install", "--no-scripts",
		"--no-plugins", "--no-interaction", "--no-progress", "--ignore-platform-reqs")
	return err
}

// resolvePython locks a pyproject.toml project with uv, or compiles
// requirements.txt to pins (the file every "# via" names is the copy of
// the original). No package is built: one whose metadata needs a build
// fails the resolution, which is then reported.
func resolvePython(ctx context.Context, shadow, dir string) error {
	env := []string{"UV_NO_BUILD=1", "UV_NO_PROGRESS=1"}
	if data, err := os.ReadFile(filepath.Join(dir, "pyproject.toml")); err == nil &&
		(strings.Contains(string(data), "[project]") || strings.Contains(string(data), "[tool.poetry")) {
		if _, err := runTool(ctx, dir, env, "uv", "lock"); err == nil {
			return nil
		} else if _, rerr := os.Stat(filepath.Join(dir, "requirements.txt")); rerr != nil {
			return err
		}
	}
	req := filepath.Join(dir, "requirements.txt")
	if _, err := os.Stat(req); err != nil {
		return fmt.Errorf("no pyproject.toml or requirements.txt to resolve")
	}
	in := filepath.Join(dir, "requirements.in")
	if _, err := os.Stat(in); err != nil {
		if err := os.Rename(req, in); err != nil {
			return err
		}
	}
	_, err := runTool(ctx, dir, env, "uv", "pip", "compile", "requirements.in", "-o", "requirements.txt")
	return err
}

func resolveNuGet(ctx context.Context, shadow, dir string) error {
	_, err := runTool(ctx, dir, []string{"DOTNET_CLI_TELEMETRY_OPTOUT=1", "DOTNET_NOLOGO=1"}, "dotnet", "restore", "--use-lock-file")
	return err
}

func resolveSwift(ctx context.Context, shadow, dir string) error {
	_, err := runTool(ctx, dir, nil, "swift", "package", "resolve")
	return err
}

// resolveGo asks the go command for the module's build list, letting it
// fetch what go.mod and go.sum lack (in the copy), and records it where
// the dependency reader looks.
func resolveGo(ctx context.Context, shadow, dir string) error {
	out, err := runTool(ctx, dir, []string{"GOFLAGS=-mod=mod", "GOWORK=off", "GOTOOLCHAIN=local"}, "go", "list", "-m", "-json", "all")
	if err != nil {
		return err
	}
	var rec grove.GoModules
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var m struct {
			Path, Version  string
			Main, Indirect bool
			Replace        *struct{ Path, Version string }
		}
		if err := dec.Decode(&m); err != nil {
			break
		}
		if m.Main || m.Path == "" {
			continue
		}
		u := grove.GoModuleUsed{Path: m.Path, Version: m.Version, Indirect: m.Indirect}
		if m.Replace != nil {
			u.Version, u.Dir = m.Replace.Version, m.Replace.Version == ""
		}
		rec.Modules = append(rec.Modules, u)
	}
	if len(rec.Modules) == 0 {
		return fmt.Errorf("go list -m all listed no modules")
	}
	grove.RecordGoModules(dir, rec)
	return nil
}
