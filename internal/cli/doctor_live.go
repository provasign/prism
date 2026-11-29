package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Live checks for `prism doctor` (ENG-10): each probes the machine now,
// before an index records the failure, and ends with a one-line fix.

// toolchainWarnings checks the tools a repository's compiler-backed analysis
// needs, for the build files it has. Only what the repository uses is
// probed, and only with cheap version commands.
func toolchainWarnings(root string) []string {
	var out []string
	if req := goModVersion(filepath.Join(root, "go.mod")); req != "" {
		have, err := toolOutput("go", "env", "GOVERSION")
		switch {
		case err != nil:
			out = append(out, "go.mod needs go "+req+" but no go is on PATH: Go analysis is name-based. Fix: install Go "+req+" or newer")
		case versionLess(strings.TrimPrefix(have, "go"), req) && os.Getenv("GOTOOLCHAIN") == "local":
			out = append(out, fmt.Sprintf("go.mod needs go %s, installed %s, and GOTOOLCHAIN=local forbids a download: Go analysis is name-based. Fix: install Go %s or unset GOTOOLCHAIN", req, have, req))
		}
	}
	if exists(root, "tsconfig.json") || exists(root, "jsconfig.json") {
		if _, err := exec.LookPath("node"); err != nil {
			out = append(out, "tsconfig.json present but no node on PATH: TypeScript analysis is name-based. Fix: install Node.js 18 or newer")
		} else if !exists(root, "node_modules/typescript/package.json") {
			out = append(out, "tsconfig.json present but node_modules/typescript is missing: TypeScript analysis is name-based. Fix: install the project's dependencies (npm install, pnpm install or yarn)")
		}
	}
	if exists(root, "pom.xml") {
		if _, err := exec.LookPath("mvn"); err != nil && !exists(root, "mvnw") {
			out = append(out, "pom.xml present but neither mvn nor ./mvnw is available: Java analysis cannot resolve dependencies. Fix: install Maven")
		}
	}
	if exists(root, "build.gradle") || exists(root, "build.gradle.kts") {
		if _, err := exec.LookPath("gradle"); err != nil && !exists(root, "gradlew") {
			out = append(out, "build.gradle present but neither gradle nor ./gradlew is available: Java/Kotlin analysis cannot resolve dependencies. Fix: install Gradle")
		}
	}
	if exists(root, "pom.xml") || exists(root, "build.gradle") || exists(root, "build.gradle.kts") {
		if _, err := exec.LookPath("javac"); err != nil {
			out = append(out, "Java build files present but no javac on PATH: Java analysis is name-based. Fix: install a JDK")
		}
	}
	if exists(root, "Cargo.toml") {
		if _, err := exec.LookPath("rust-analyzer"); err != nil {
			out = append(out, "Cargo.toml present but no rust-analyzer on PATH: Rust macro-generated items are not resolved. Fix: rustup component add rust-analyzer")
		}
	}
	return out
}

// pathPrismWarnings reports more than one prism executable on PATH: the
// first one runs, and a stale one is a common cause of "the feature is
// missing" (a Homebrew build shadowing a newer install).
func pathPrismWarnings() []string {
	seen := map[string]bool{}
	var found []string
	name := "prism"
	if runtime.GOOS == "windows" {
		name = "prism.exe" // Windows has no exec bit; the extension marks it
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		p := filepath.Join(dir, name)
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() || (runtime.GOOS != "windows" && fi.Mode()&0o111 == 0) {
			continue
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			real = p
		}
		if seen[real] {
			continue
		}
		seen[real] = true
		v, _ := toolOutput(p, "--version")
		found = append(found, fmt.Sprintf("%s (%s)", p, strings.TrimSpace(strings.TrimPrefix(v, "prism "))))
	}
	if len(found) < 2 {
		return nil
	}
	return []string{fmt.Sprintf("%d prism executables on PATH; the first runs: %s. Fix: remove or reorder the others", len(found), strings.Join(found, ", "))}
}

// harnessCommandWarnings reports harness MCP configs whose prism command
// cannot be run: a plain name not on PATH, or a path that does not exist.
func harnessCommandWarnings(root string) []string {
	var out []string
	for _, c := range []struct {
		rel string
		key []string
	}{
		{".mcp.json", []string{"mcpServers"}},
		{".cursor/mcp.json", []string{"mcpServers"}},
		{".vscode/mcp.json", []string{"servers"}},
		{".gemini/settings.json", []string{"mcpServers"}},
		{".github/mcp.json", []string{"mcpServers"}},
		{".kiro/settings/mcp.json", []string{"mcpServers"}},
	} {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(c.rel)))
		if err != nil {
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			out = append(out, c.rel+" is not valid JSON ("+err.Error()+"): the agent loads no MCP servers from it. Fix: correct the file or run prism init --refresh")
			continue
		}
		servers, _ := doc[c.key[0]].(map[string]any)
		entry, _ := servers["prism"].(map[string]any)
		cmd, _ := entry["command"].(string)
		if cmd == "" {
			continue
		}
		if filepath.IsAbs(cmd) {
			continue // sharedConfigWarnings reports a machine-specific or missing path
		}
		if _, err := exec.LookPath(cmd); err != nil {
			out = append(out, c.rel+" runs "+cmd+", which is not on PATH: the agent's Prism server cannot start. Fix: put prism on PATH")
		}
	}
	return out
}

// walWarnings reports a write-ahead log far larger than the database: a
// long-running process held it open without a checkpoint.
func walWarnings(root string) []string {
	db, err1 := os.Stat(filepath.Join(root, ".grove", "grove.db"))
	wal, err2 := os.Stat(filepath.Join(root, ".grove", "grove.db-wal"))
	if err1 != nil || err2 != nil || wal.Size() < 64<<20 {
		return nil
	}
	return []string{fmt.Sprintf(".grove/grove.db-wal is %d MB (database %d MB): a process kept the index open without checkpointing. Fix: stop Prism processes for this repository; the next run truncates it",
		wal.Size()>>20, db.Size()>>20)}
}

func exists(root, rel string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

func toolOutput(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, name, args...).Output()
	return strings.TrimSpace(string(b)), err
}

var goDirective = regexp.MustCompile(`^go\s+([0-9][0-9.]*)`)

// goModVersion returns go.mod's "go" directive, or "".
func goModVersion(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if m := goDirective.FindStringSubmatch(strings.TrimSpace(sc.Text())); m != nil {
			return m[1]
		}
	}
	return ""
}

// versionLess compares dotted versions numerically ("1.25.3" < "1.26"). Each
// part counts its leading digits, so a release candidate ("1.26rc1") compares
// as its release: doctor never warns about a Go RC.
func versionLess(a, b string) bool {
	num := func(part string) int {
		n := 0
		for n < len(part) && part[n] >= '0' && part[n] <= '9' {
			n++
		}
		v, _ := strconv.Atoi(part[:n])
		return v
	}
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x = num(pa[i])
		}
		if i < len(pb) {
			y = num(pb[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}
