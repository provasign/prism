// Package textsearch gives Prism a real full-text search: the literal/substring
// search an agent would otherwise reach for grep to do. It shells out to the
// best engine present on the host — ripgrep, then grep — and falls back to a
// built-in Go scanner so the capability exists on every platform with zero
// external dependency. The backend choice is Prism's, made once per process;
// callers (and agents) never pick a binary.
//
// Safety: the pattern is always passed after `-e` and paths after `--`, so a
// pattern beginning with `-` can never be parsed as an option (same
// flag-injection posture as verify.go's git guards). Patterns are matched as
// FIXED STRINGS, case-insensitive — the semantics of an agent's search term,
// not a regex engine.
package textsearch

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/provasign/prism/v2/internal/ranking"
	"github.com/provasign/prism/v2/internal/sensitive"
)

// Hit is one matching line. File is root-relative with forward slashes.
type Hit struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
	// Before/After hold up to Options.Context lines of surrounding source,
	// oldest first. Populated by attachContext after the match search
	// itself, regardless of which backend served it — see Context's comment
	// for why.
	Before []string `json:"before,omitempty"`
	After  []string `json:"after,omitempty"`
	// Withheld: the file is a sensitive one and Text is sensitive.Withheld
	// in place of the line (Options.ShowSensitive).
	Withheld bool `json:"withheld,omitempty"`
}

// Result is the outcome of one search.
type Result struct {
	Hits    []Hit  `json:"hits"`
	Backend string `json:"backend"` // "rg" | "grep" | "native"
	// Truncated: hit caps were reached. TimedOut: the deadline fired before
	// the search finished — the distinction matters because an empty result
	// from a timeout is indistinguishable from "no matches" to a caller, and
	// silently reads as "that string is not in the repo" (measured: a native
	// scan of an unexcluded virtualenv returned nothing for a string in the
	// project's own source).
	Truncated bool `json:"truncated,omitempty"`
	TimedOut  bool `json:"timedOut,omitempty"`
	// HeavyDirs, set only on a timeout: the top-level folders holding the
	// most searchable bytes, so the warning can say where the time went
	// and what to exclude.
	HeavyDirs []HeavyDir `json:"heavyDirs,omitempty"`
	// TotalHits is how many matches the backend actually emitted and
	// FilesMatched how many files they span -- reported even when Hits is
	// capped, so truncation always carries a denominator.
	//
	// LOWER BOUND, not the exact total: the backend is invoked with a
	// per-file cap (MaxPerFile), so a file with 200 matches contributes at
	// most that many. Callers must present it as "at least N".
	TotalHits    int `json:"totalHits,omitempty"`
	FilesMatched int `json:"filesMatched,omitempty"`
	// CountComplete distinguishes an exact count from the lower bound above.
	// ResultsComplete additionally says Hits contains that entire exact set.
	// Both are set only by the bounded adaptive-count path.
	CountComplete   bool `json:"countComplete,omitempty"`
	ResultsComplete bool `json:"resultsComplete,omitempty"`
	// FileCounts is the exact per-file match count from the adaptive count
	// pass, set only with CountComplete. It names every matching file even
	// when Hits is a sample, so a caller can show where the rest live.
	FileCounts []FileCount `json:"fileCounts,omitempty"`
	// RejectedPaths lists requested scopes that resolved outside the root
	// and were dropped. Never silent: a search that quietly widened from
	// one directory to the whole tree returns plausible hits from the wrong
	// place, which is worse than an error.
	RejectedPaths []string `json:"rejectedPaths,omitempty"`
	// Unreadable are files the search could not open: it does not know what
	// they hold. LargeFiles gives the ones left out for their size.
	Unreadable []string `json:"unreadable,omitempty"`
}

// Options bound a search. Zero values get safe defaults.
type Options struct {
	MaxHits    int           // total hits cap (default 100)
	MaxPerFile int           // per-file hits cap (default 20)
	Timeout    time.Duration // default 10s
	// Regex treats pattern as a regular expression instead of a fixed
	// string. A pattern that does not compile falls back to literal — a
	// search that errors is a tool agents route around.
	Regex bool
	// Paths restricts the search to these repo-relative files or
	// directories. Empty means the whole tree.
	//
	// This exists because agents overwhelmingly search SCOPED. 511 of 946
	// mined real grep invocations named a path (v0.51.0 mining), and 12 of
	// 20 in the 2026-08-15 A/B cells did. Without it prism_search cannot
	// express `grep -n alias octodns/manager.py`, so an agent that knows
	// which file it wants reaches for grep instead — measured as the main
	// reason prism went unused in cells where the issue named its location.
	//
	// Entries that escape the root are DROPPED, and the caller is told
	// which: silently searching the whole tree after being asked for one
	// directory would return plausible hits from the wrong place.
	Paths []string
	// Glob restricts the search to files matching these shell globs
	// (rg --glob / grep --include), e.g. "*.py".
	Glob []string
	// CaseSensitive matches the pattern's exact case. The default is
	// case-insensitive (grep -i semantics). Query uses it for terms with an
	// uppercase letter, where "Errors" must not pull in every "errors"
	// import line.
	CaseSensitive bool
	// Word matches the pattern only as a whole word (grep -w).
	Word bool
	// NoDefaultExcludes searches the agent-state directories (.shale,
	// .claude, .cursor, ...) that are skipped by default. .git and .grove
	// stay excluded.
	NoDefaultExcludes bool
	// ShowSensitive keeps the text of matches in sensitive files (.env,
	// keys, credentials). Without it the match counts and shows its path
	// and line, as ripgrep would, and not the line itself (SEC-03). The
	// rule is here and not at each caller: five of them printed the text.
	ShowSensitive bool
	// Exhaustive removes both caps: every match, from every file. The agent
	// declares this -- prism does not guess. A "where is X" question wants a
	// sample and a count; "rewrite every .format() call" wants all 1,024
	// sites, and a capped answer to the second is worse than useless because
	// it looks complete. Pair with FilesOnly or Paths unless thousands of
	// lines are genuinely wanted.
	Exhaustive bool
	// AnySize reads files over sizeLimit too (LargeFiles).
	AnySize bool
	// FilesOnly is honoured by the CALLER, not by this package: rg
	// --files-with-matches and grep -l emit bare paths, which breaks the
	// path:line:text parse every backend shares. The delivery layer drops
	// the lines instead, which is where the token saving actually lands.
	FilesOnly bool
	// Context requests N lines of surrounding source on each side of a
	// match (grep -C N). Deliberately NOT implemented via each backend's
	// own -A/-B/-C: rg's context lines use a "-" separator instead of ":"
	// for the match line, GNU grep's differs again, and both insert "--"
	// group-separator lines between non-contiguous context blocks -- three
	// text formats to parse correctly, with real divergence risk between rg
	// and the native fallback (the exact failure class this package already
	// forbids for scoping and hidden-file handling). Instead, Search()
	// resolves the match set as it always has, then attachContext() reads
	// each hit's file directly and slices the window -- one code path,
	// identical behaviour on every backend, by construction.
	Context int
	// Adaptive asks Search to count first and return the complete hit set when
	// the exact total is small. Callers with a deliberately strict MaxHits cap
	// leave this false; prism_search enables it for its default limit.
	Adaptive bool
}

// scopeArgs resolves opts.Paths against root, dropping anything that escapes
// it. Returns the operands to pass to the backend (always non-empty: "." when
// nothing valid was requested) plus the rejected entries.
//
// Containment is checked on the SYMLINK-RESOLVED path, matching the native
// scanner's existing check: a path argument is attacker-reachable in an
// agent setting, and "search this directory" must not become "read /etc".
func scopeArgs(root string, paths []string) (operands []string, rejected []string) {
	// root arrives relative in CLI use ("."), and EvalSymlinks returns an
	// absolute path -- comparing the two made filepath.Rel fail and rejected
	// every legitimate scope, so a scoped search silently returned nothing.
	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}
	resolvedRoot := absRoot
	if rr, err := filepath.EvalSymlinks(absRoot); err == nil {
		resolvedRoot = rr
	}
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		abs := p
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(absRoot, p)
		}
		real := abs
		if rr, err := filepath.EvalSymlinks(abs); err == nil {
			real = rr
		}
		rel, err := filepath.Rel(resolvedRoot, real)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			rejected = append(rejected, p)
			continue
		}
		// ripgrep treats "./." differently from "." and can return no hits for
		// the former. Canonicalize scopes that resolve to the search root while
		// retaining the explicit ./ prefix for child paths.
		if rel == "." {
			operands = append(operands, ".")
		} else {
			operands = append(operands, "./"+filepath.ToSlash(rel))
		}
	}
	if len(operands) == 0 && len(rejected) > 0 {
		// Every requested scope was rejected. Do NOT fall back to the whole
		// tree: the caller asked about one place, and hits from everywhere
		// else read as an answer to the question they asked. Return nothing
		// and let RejectedPaths explain why.
		return nil, rejected
	}
	if len(operands) == 0 {
		operands = []string{"."}
	}
	return operands, rejected
}

func (o Options) withDefaults() Options {
	if o.MaxHits <= 0 {
		o.MaxHits = 100
	}
	if o.MaxPerFile <= 0 {
		o.MaxPerFile = 20
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	return o
}

// When an agent asks for a text search it is asking for grep's semantics —
// the steering says "use it exactly as you would grep", and grep -r searches
// dotfiles. Prism does NOT add its own exclusion list beyond prism state and
// the VCS dir: .gitignore'd trees are skipped (natively by rg; approximated
// for the fallbacks by gitignoreDirs), binaries are skipped, and hidden paths
// ARE searched on every backend (rg gets --hidden) — rg's default hidden-skip
// made .github/.clinerules-style configs read as "not in the repo", which is
// silent absence, the one divergence direction this package forbids.
// Agent-state directories are not source. prism was indexing its own
// session transcripts and returning them as the TOP hits for a symbol
// query -- observed 2026-08-16: `prism search stringsArg --scope text`
// returned three .shale/ log lines and no definition. HANDOFF §4 flagged
// this as a known gap; it is a measured degradation, not a cosmetic one.
// rg also gets these as --glob excludes (see runRg).
var excludeDirs = []string{".git", ".grove", ".shale", ".claude", ".cursor",
	".windsurf", ".kiro", ".devin"}

// searchExcludes is excludeDirs, or only .git and .grove with
// NoDefaultExcludes.
func searchExcludes(opts Options) []string {
	if opts.NoDefaultExcludes {
		return []string{".git", ".grove"}
	}
	return excludeDirs
}

// ExcludedDir is a default-excluded directory present at the root.
type ExcludedDir struct {
	Dir   string `json:"dir"`
	Files int    `json:"files"`
	// Matches: lines matching the search in this directory (set by the
	// caller that searched it).
	Matches int `json:"matches,omitempty"`
}

// DefaultExcludedPresent lists the agent-state directories at root that a
// search skips by default, with their file counts (counting stops at
// 10000 per directory). .git and .grove are not listed: they are never
// source. A search used to report COMPLETE while skipping them unsaid
// (BUG-10).
func DefaultExcludedPresent(root string) []ExcludedDir {
	var out []ExcludedDir
	for _, d := range excludeDirs {
		if d == ".git" || d == ".grove" {
			continue
		}
		dir := filepath.Join(root, d)
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			continue
		}
		n := 0
		_ = filepath.WalkDir(dir, func(_ string, e os.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				n++
				if n >= 10000 {
					return filepath.SkipAll
				}
			}
			return nil
		})
		if n > 0 {
			out = append(out, ExcludedDir{Dir: d, Files: n})
		}
	}
	return out
}

// gitignoreDirs approximates rg's .gitignore handling for the grep and native
// fallbacks, which have none. Read from the repo's own .gitignore so prism
// skips what the project says to skip — no prism-authored policy.
//
// Known divergence from rg, stated rather than implied: only the ROOT
// .gitignore is read, only plain directory names are honored (no globs, no
// negations, no nested ignore files). On a repo that leans on those, the
// grep/native fallbacks search MORE than rg would — never less — so the
// failure mode is extra hits, not silent absence. `prism doctor` reports
// which backend is active.
//
// anywhere are names ignored at any depth; anchored are paths ignored only
// from the root ("/prism", "build/out"), as git reads a pattern with a slash
// in it: "/prism", a binary at the root, used to hide cmd/prism as well.
func gitignoreDirs(root string) (anywhere []string, anchored map[string]bool) {
	var data []byte
	for _, name := range []string{".gitignore", ".groveignore"} {
		if b, err := os.ReadFile(filepath.Join(root, name)); err == nil {
			data = append(append(data, b...), '\n')
		}
	}
	anchored = map[string]bool{}
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "!") {
			continue
		}
		l = strings.TrimSuffix(l, "/")
		// Only plain directory names: a real glob needs a matcher, and
		// guessing at one would skip files the agent asked about.
		name := strings.TrimPrefix(l, "/")
		switch {
		case name == "" || strings.ContainsAny(name, "*?[]"):
		case strings.Contains(l, "/"):
			anchored[name] = true
		default:
			anywhere = append(anywhere, name)
		}
	}
	return anywhere, anchored
}

// maxLineLen truncates pathological lines (minified JS) so one hit cannot
// blow the token budget it exists to protect.
const maxLineLen = 250

var (
	detectOnce  sync.Once
	backend     string
	backendPath string // absolute path when PATH lookup failed but the binary exists
)

// lookup finds a binary on PATH, then at known absolute locations.
func lookup(name string, fallbacks ...string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, p := range fallbacks {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// bin returns the executable to run for name: the resolved absolute path when
// name IS the detected backend, else name itself. Returning backendPath
// unconditionally made runGrep execute ripgrep whenever rg was the detected
// backend — the two take different flags, so the call simply failed.
func bin(name string) string {
	if name == Backend() && backendPath != "" {
		return backendPath
	}
	return name
}

// Backend reports which engine this process will use: "rg", "grep", or
// "native". Detected once; the answer never changes within a process.
func Backend() string {
	detectOnce.Do(func() {
		// An MCP server is spawned by the editor, not by a login shell, so its
		// PATH can be minimal or empty — measured: a server reporting backend
		// "native" on a machine whose shell found grep fine. Fall back to the
		// usual absolute locations before giving up on the fast engines.
		if p := lookup("rg", "/opt/homebrew/bin/rg", "/usr/local/bin/rg", "/usr/bin/rg"); p != "" {
			backend, backendPath = "rg", p
			return
		}
		if p := lookup("grep", "/usr/bin/grep", "/bin/grep", "/opt/homebrew/bin/grep"); p != "" {
			backend, backendPath = "grep", p
			return
		}
		backend = "native"
	})
	return backend
}

// Search finds lines containing pattern (fixed string, case-insensitive)
// under root. It never returns an error for "no matches" — that is an empty
// Result. Engine failures fall back to the native scanner rather than
// erroring: a text search that sometimes fails is a tool agents route around.
func Search(ctx context.Context, root, pattern string, opts Options) Result {
	res := search(ctx, root, pattern, opts)
	if opts.ShowSensitive {
		return res
	}
	for i := range res.Hits {
		if h := &res.Hits[i]; sensitive.Match(h.File) {
			h.Text, h.Before, h.After, h.Withheld = sensitive.Withheld, nil, nil, true
		}
	}
	return res
}

func search(ctx context.Context, root, pattern string, opts Options) Result {
	opts = opts.withDefaults()
	if opts.Exhaustive {
		// Large rather than unlimited: a runaway pattern on a monorepo must
		// still terminate, and TotalHits reports what was actually seen.
		opts.MaxHits, opts.MaxPerFile = 100000, 10000
	}
	if strings.TrimSpace(pattern) == "" {
		return Result{Backend: Backend()}
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	var counted CountResult
	adaptive := opts.Adaptive && !opts.Exhaustive
	if adaptive {
		// Counting is a compact file:count pass, but it must not consume the
		// search's whole deadline on a very large or slow tree. If this bounded
		// probe cannot finish, the existing sampled search remains the fallback.
		budget := opts.Timeout / 4
		if budget > 2*time.Second {
			budget = 2 * time.Second
		}
		if budget > 0 {
			countCtx, countCancel := context.WithTimeout(ctx, budget)
			counted = Count(countCtx, root, pattern, opts)
			countCancel()
		}
		if counted.Complete && counted.TotalHits == 0 {
			return Result{
				Backend: counted.Backend, TotalHits: 0, FilesMatched: 0,
				CountComplete: true, ResultsComplete: len(counted.RejectedPaths) == 0,
				RejectedPaths: counted.RejectedPaths, Unreadable: counted.Unreadable,
			}
		}
	}

	// SOURCE-FIRST DELIVERY. The backend emits hits in --sort path order, so
	// on repos with early-sorting non-source trees the whole cap is spent
	// before any code is reached — measured 2026-09-02 (BACKLOG addendum #6,
	// Dubbo "triple"): .licenserc/CHANGELOG/pom.xml consumed the sample on
	// 11 consecutive searches, ~44.8kB delivered for ~1.2kB of value, and
	// the agent re-ran every one of them as a manual grep. Over-fetch past
	// the caller's cap, then deliver source files first (stable within each
	// group, so the backend's deterministic order is preserved). Exhaustive
	// searches already return everything and skip both steps.
	fetch := opts
	completeCandidate := adaptive && counted.Complete && counted.TotalHits <= adaptiveCandidateHitLimit
	if completeCandidate {
		// Fetch a bounded exact set before deciding whether to deliver it all.
		// A per-file cap equal to the total prevents one file from hiding hits.
		fetch.MaxHits = maxInt(counted.TotalHits, 1)
		fetch.MaxPerFile = maxInt(counted.TotalHits, 1)
	} else if !opts.Exhaustive && opts.MaxHits < 200 {
		fetch.MaxHits = 200
		if adaptive && fetch.MaxPerFile < opts.MaxHits {
			fetch.MaxPerFile = opts.MaxHits
		}
	}

	var res Result
	switch Backend() {
	case "rg":
		if r, ok := runRg(ctx, root, pattern, fetch); ok {
			res = r
			break
		}
		res = nativeSearch(ctx, root, pattern, fetch)
	case "grep":
		if r, ok := runGrep(ctx, root, pattern, fetch); ok {
			res = r
			break
		}
		res = nativeSearch(ctx, root, pattern, fetch)
	default:
		res = nativeSearch(ctx, root, pattern, fetch)
	}
	if adaptive && counted.Complete {
		res.TotalHits = counted.TotalHits
		res.FilesMatched = counted.FilesMatched
		res.CountComplete = true
		res.FileCounts = counted.Files
		// The line pass can still time out or fall back to a backend with
		// different availability. Only claim a complete result when its size
		// agrees with the independent exact count.
		res.ResultsComplete = completeCandidate && !res.TimedOut &&
			len(res.RejectedPaths) == 0 && len(res.Hits) == counted.TotalHits
		if len(res.Hits) < counted.TotalHits {
			res.Truncated = true
		}
	}
	if !opts.Exhaustive && len(res.Hits) > 0 {
		res.Hits = rankSourceFirst(res.Hits, pattern, opts.Regex)
	}
	contextAttached := false
	if !opts.Exhaustive && len(res.Hits) > 0 {
		// An exact set above the display cap is delivered only when its actual
		// payload is modest. A long line or large context window can therefore
		// keep even a low-count search sampled, without claiming completeness.
		if res.ResultsComplete && len(res.Hits) > opts.MaxHits {
			if !adaptiveHitsFitBudget(res.Hits) {
				res.ResultsComplete = false
			} else if opts.Context > 0 {
				attachContext(root, res.Hits, opts.Context)
				contextAttached = true
				res.ResultsComplete = adaptiveHitsFitBudget(res.Hits)
			}
		}
		if !res.ResultsComplete && len(res.Hits) > opts.MaxHits {
			res.Hits = res.Hits[:opts.MaxHits]
			res.Truncated = true
		}
	}
	if opts.Context > 0 && len(res.Hits) > 0 && !contextAttached {
		attachContext(root, res.Hits, opts.Context)
	}
	if res.TimedOut {
		res.HeavyDirs = heavyDirs(root, opts)
	}
	return res
}

// HeavyDir is a top-level folder (or "." for files at the root) and the
// searchable text it holds.
type HeavyDir struct {
	Dir   string `json:"dir"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

// heavyDirs lists the three top-level folders with the most bytes a search
// would read: rg --files with the search's own filters, then a stat per
// file, bounded at one second (it runs after a search already ran out of
// time). nil when rg is unavailable or the listing cannot finish.
func heavyDirs(root string, opts Options) []HeavyDir {
	if Backend() != "rg" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	args := append([]string{"--no-config", "--files", "--no-require-git", "--hidden", "--max-filesize", sizeLimitFlag}, rgScope(root, opts)...)
	operands, _ := scopeArgs(root, opts.Paths)
	if len(operands) == 0 {
		return nil
	}
	args = append(args, "--")
	args = append(args, operands...)
	cmd := exec.CommandContext(ctx, bin("rg"), args...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil || ctx.Err() != nil {
		return nil
	}
	byDir := map[string]*HeavyDir{}
	for _, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		if ctx.Err() != nil {
			return nil
		}
		rel := filepath.ToSlash(filepath.Clean(line))
		dir := "."
		if i := strings.IndexByte(rel, '/'); i > 0 {
			dir = rel[:i] + "/"
		}
		fi, err := os.Stat(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		d := byDir[dir]
		if d == nil {
			d = &HeavyDir{Dir: dir}
			byDir[dir] = d
		}
		d.Files++
		d.Bytes += fi.Size()
	}
	var dirs []HeavyDir
	for _, d := range byDir {
		dirs = append(dirs, *d)
	}
	sort.Slice(dirs, func(i, j int) bool {
		if dirs[i].Bytes != dirs[j].Bytes {
			return dirs[i].Bytes > dirs[j].Bytes
		}
		return dirs[i].Dir < dirs[j].Dir
	})
	if len(dirs) > 3 {
		dirs = dirs[:3]
	}
	return dirs
}

const (
	adaptiveDeliveryTokenLimit = 4000
	// Each rendered hit costs at least one estimated token, so an inventory
	// larger than the token budget cannot fit. The check below decides for all
	// smaller candidates after neighboring context lines are deduplicated.
	adaptiveCandidateHitLimit = adaptiveDeliveryTokenLimit
)

func adaptiveHitsFitBudget(hits []Hit) bool {
	files := make(map[string]map[int]string)
	withContext := make(map[string]bool)
	for _, hit := range hits {
		lines := files[hit.File]
		if lines == nil {
			lines = make(map[int]string)
			files[hit.File] = lines
		}
		if len(hit.Before) > 0 || len(hit.After) > 0 {
			withContext[hit.File] = true
		}
		for i, line := range hit.Before {
			n := hit.Line - len(hit.Before) + i
			if _, exists := lines[n]; !exists {
				lines[n] = line
			}
		}
		lines[hit.Line] = hit.Text
		for i, line := range hit.After {
			n := hit.Line + 1 + i
			if _, exists := lines[n]; !exists {
				lines[n] = line
			}
		}
	}
	// Reserve space for the result heading and completeness notes. Estimate the
	// assembled lines, as the MCP renderer does: applying the estimator to each
	// tiny fragment separately overcounts a short inventory by several times.
	tokens := 128
	for file, lines := range files {
		var rendered strings.Builder
		if withContext[file] {
			rendered.WriteString(file)
			rendered.WriteString(":\n")
		}
		nums := make([]int, 0, len(lines))
		for n := range lines {
			nums = append(nums, n)
		}
		sort.Ints(nums)
		for i, n := range nums {
			line := lines[n]
			if withContext[file] {
				if i > 0 && n != nums[i-1]+1 {
					rendered.WriteString("  --\n")
				}
				rendered.WriteString("  ")
			} else {
				rendered.WriteString(file)
				rendered.WriteByte(':')
			}
			rendered.WriteString(strconv.Itoa(n))
			rendered.WriteString(": ")
			rendered.WriteString(strings.TrimRight(line, "\r\n"))
			rendered.WriteByte('\n')
		}
		tokens += ranking.EstimateTokens(rendered.String()) + 4
		if tokens > adaptiveDeliveryTokenLimit {
			return false
		}
	}
	return true
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// sourceExts are extensions of files an agent edits as code — the files a
// code search is almost always FOR. Everything else (manifests, changelogs,
// license config, docs) still matches, but after source.
var sourceExts = map[string]bool{
	".go": true, ".java": true, ".py": true, ".ts": true, ".tsx": true,
	".js": true, ".jsx": true, ".rb": true, ".rs": true, ".c": true,
	".h": true, ".cc": true, ".cpp": true, ".hpp": true, ".cs": true,
	".php": true, ".kt": true, ".kts": true, ".scala": true, ".swift": true,
	".m": true, ".mm": true, ".sql": true, ".sh": true, ".proto": true,
}

// rankSourceFirst puts declarations before uses, source before tests, and
// source before manifests/docs/config. Backend path/line order breaks ties.
// Ranking runs before the sample cap, so a definition in a later file cannot
// be hidden by early-path uses.
func rankSourceFirst(hits []Hit, pattern string, regex bool) []Hit {
	identifier := !regex && identifierPattern(pattern)
	sort.SliceStable(hits, func(i, j int) bool {
		return textHitRank(hits[i], identifier) > textHitRank(hits[j], identifier)
	})
	return hits
}

func textHitRank(hit Hit, identifier bool) int {
	ext := strings.ToLower(filepath.Ext(hit.File))
	if !sourceExts[ext] {
		return 0
	}
	path := strings.ToLower(filepath.ToSlash(hit.File))
	if strings.HasSuffix(path, "_test.go") || strings.HasPrefix(path, "test/") ||
		strings.HasPrefix(path, "tests/") || strings.HasPrefix(path, "__tests__/") ||
		strings.Contains(path, "/test/") || strings.Contains(path, "/tests/") ||
		strings.Contains(path, "/__tests__/") || strings.HasPrefix(filepath.Base(path), "test_") ||
		strings.Contains(filepath.Base(path), ".test.") || strings.Contains(filepath.Base(path), ".spec.") {
		return 1
	}
	if isDeclarationLine(hit.Text) {
		return 3
	}
	if identifier && isCommentLine(hit.Text, ext) {
		return 1
	}
	return 2
}

func identifierPattern(pattern string) bool {
	if pattern == "" {
		return false
	}
	for i, r := range pattern {
		if r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			continue
		}
		if i > 0 && ((r >= '0' && r <= '9') || r == '.') {
			continue
		}
		return false
	}
	return true
}

func isCommentLine(line, ext string) bool {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "#") {
		return ext == ".py" || ext == ".rb" || ext == ".sh" || ext == ".php"
	}
	if strings.HasPrefix(line, "--") {
		return ext == ".sql"
	}
	return strings.HasPrefix(line, "//") ||
		strings.HasPrefix(line, "/*") || line == "*" ||
		strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "*/")
}

func isDeclarationLine(line string) bool {
	line = strings.TrimSpace(line)
	for _, prefix := range []string{
		"func ", "type ", "class ", "def ", "async def ",
		"function ", "export function ", "export class ",
		"interface ", "export interface ", "struct ", "enum ",
		"const ", "var ", "let ", "public class ", "private class ",
	} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// attachContext fills each hit's Before/After with up to n lines of
// surrounding source, read directly from disk -- one file open per unique
// file among the hits, regardless of how many hits it contains. Best-effort:
// a file that can no longer be read (deleted, permissions, binary) is left
// without context rather than failing the whole search over an enrichment.
func attachContext(root string, hits []Hit, n int) {
	cache := map[string][]string{}
	for i := range hits {
		h := &hits[i]
		lines, ok := cache[h.File]
		if !ok {
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(h.File)))
			if err != nil || len(data) > 2<<20 {
				cache[h.File] = nil
				continue
			}
			lines = strings.Split(string(data), "\n")
			if len(lines) > 0 && lines[len(lines)-1] == "" {
				lines = lines[:len(lines)-1]
			}
			cache[h.File] = lines
		}
		if lines == nil {
			continue
		}
		idx := h.Line - 1 // hits are 1-based
		if idx < 0 || idx >= len(lines) {
			continue
		}
		start := idx - n
		if start < 0 {
			start = 0
		}
		if start < idx {
			h.Before = append([]string{}, lines[start:idx]...)
		}
		end := idx + 1 + n
		if end > len(lines) {
			end = len(lines)
		}
		if end > idx+1 {
			h.After = append([]string{}, lines[idx+1:end]...)
		}
	}
}

// runRg shells out to ripgrep. ok=false means the invocation itself failed
// (not "no matches") and the caller should fall back.
func runRg(ctx context.Context, root, pattern string, opts Options) (Result, bool) {
	args := []string{
		"--no-config", "--line-number", "--null", "--no-heading", "--color=never",
		caseFlagRg(opts),
		// Force the filename onto every line. With a SINGLE FILE operand rg
		// (and grep) omit it, emitting "988:text" instead of
		// "path:988:text" -- runLineTool parses path:line:text, so a search
		// scoped to one file silently returned zero hits. Found the moment
		// path scoping landed; it is invisible for directory operands.
		"--with-filename",
		// rg honors .gitignore only INSIDE a git repository. A worktree, an
		// unpacked tarball or a subdirectory checkout has the ignore file but
		// no .git, and rg would then search everything the project asked it
		// not to — including the venv that started all of this.
		"--no-require-git",
		// The steering promises grep semantics, and grep searches dotfiles.
		// rg's default hidden-skip made .github/workflows, .clinerules and
		// every dotfile config read as "not in the repo" — silent absence,
		// the failure mode this package's own gitignore note forbids
		// (measured: an agent concluded six hidden configs did not exist).
		// .gitignore still applies, so ignored venvs stay out.
		"--hidden",
		// No --sort path: it forces rg onto one thread (grafana, 21k files:
		// 0.50s sorted vs 0.22s parallel, 2026-10-13). runLineTool reads
		// rg's whole output and sorts it in rg's path order before any cap,
		// so which hits survive the cap stays deterministic — the reason
		// --sort path was added (2026-08-26: prism_query returned different
		// anchor sets on identical inputs).
		"--max-count", strconv.Itoa(opts.MaxPerFile),
		"--max-columns", strconv.Itoa(maxLineLen), "--max-columns-preview",
	}
	if !opts.AnySize {
		args = append(args, "--max-filesize", sizeLimitFlag)
	}
	if !regexUsable(pattern, opts) {
		args = append(args, "--fixed-strings")
	}
	if opts.Word {
		args = append(args, "--word-regexp")
	}
	args = append(args, rgScope(root, opts)...)
	operands, rejected := scopeArgs(root, opts.Paths)
	if len(operands) == 0 {
		return Result{Backend: "rg", RejectedPaths: rejected}, true
	}
	args = append(args, "-e", pattern, "--")
	args = append(args, operands...)
	r, ok := runLineTool(ctx, root, bin("rg"), args, nil, "", opts, nil)
	r.RejectedPaths = rejected
	return r, ok
}

// runGrep shells out to grep, pinned to the C locale — under a UTF-8 locale
// GNU grep's multibyte path is several times slower, and byte-oriented
// matching is exactly right for fixed-string code search.
//
// Hidden paths are searched (grep's own -r semantics — the contract the
// steering promises). Backend parity with rg is kept the other way around:
// runRg passes --hidden. Only prism's state, the VCS dir, and the root
// .gitignore's plain directory names are excluded; a non-gitignored venv on
// a grep-only machine therefore surfaces as extra hits — the stated-safe
// divergence direction (never silent absence).
func runGrep(ctx context.Context, root, pattern string, opts Options) (Result, bool) {
	mode := "-F"
	if regexUsable(pattern, opts) {
		mode = "-E"
	}
	args := []string{"-rnHI", "--null", mode, "--max-count", strconv.Itoa(opts.MaxPerFile)}
	if !opts.CaseSensitive {
		args = append(args, "-i")
	}
	if opts.Word {
		args = append(args, "-w")
	}
	scope, operands, rejected := grepScope(root, opts)
	args = append(args, scope...)
	if len(operands) == 0 {
		return Result{Backend: "grep", RejectedPaths: rejected}, true
	}
	how, stdin := grepPattern(pattern)
	args = append(append(args, how...), "--")
	args = append(args, operands...)
	r, ok := runLineTool(ctx, root, bin("grep"), args, []string{"LC_ALL=C"}, stdin, opts, grepKeeps(root, opts))
	r.RejectedPaths = rejected
	return r, ok
}

// grepScope is the part of a grep command line that selects files, for the
// line and the count pass alike: what grep can express of the excluded
// directories and the globs, and the places to search. grepKeeps applies the
// rest to what comes back.
func grepScope(root string, opts Options) (args, operands, rejected []string) {
	anywhere, anchored := gitignoreDirs(root)
	for _, d := range append(append([]string{}, searchExcludes(opts)...), anywhere...) {
		args = append(args, "--exclude-dir="+d)
	}
	// grep --include matches base names only. A path-shaped glob
	// ("**/types.py", "tests/**") narrows by its last segment here and is
	// applied exactly afterwards; one that has no usable last segment
	// disables --include so nothing it selects is dropped.
	var includes []string
	for _, g := range opts.Glob {
		last := path.Base(strings.TrimSuffix(g, "/"))
		if strings.Contains(g, "/") && (last == "**" || strings.HasSuffix(g, "/")) {
			includes = nil
			break
		}
		includes = append(includes, last)
	}
	for _, g := range includes {
		args = append(args, "--include="+g)
	}
	operands, rejected = scopeArgs(root, opts.Paths)
	// --exclude-dir matches a name at any depth, so a directory ignored only
	// at the root is left out by naming the others.
	if len(operands) == 1 && operands[0] == "." && len(anchored) > 0 {
		if entries, err := os.ReadDir(root); err == nil && len(entries) < 1000 {
			skip := map[string]bool{}
			for _, d := range append(append([]string{}, searchExcludes(opts)...), anywhere...) {
				skip[d] = true
			}
			var named []string
			for _, e := range entries {
				// grep -r follows no link it finds, and every link it is given.
				if e.Type()&os.ModeSymlink != 0 || e.IsDir() && (skip[e.Name()] || anchored[e.Name()]) {
					continue
				}
				named = append(named, "./"+e.Name())
			}
			if len(named) > 0 {
				operands = named
			}
		}
	}
	return args, operands, rejected
}

// grepKeeps is the rest of the scope: whole-path globs, and directories
// ignored from the root. A path the caller names is searched either way.
func grepKeeps(root string, opts Options) func(file string) bool {
	var dirs []string
	if len(opts.Paths) == 0 {
		_, anchored := gitignoreDirs(root)
		for d := range anchored {
			dirs = append(dirs, d+"/")
		}
	}
	return func(file string) bool {
		for _, d := range dirs {
			if strings.HasPrefix(file, d) {
				return false
			}
		}
		return len(opts.Glob) == 0 || MatchAnyGlob(opts.Glob, file)
	}
}

// grepPatternOnStdin: grep gets its pattern on standard input, not on the
// command line. On Windows grep is an MSYS program (Git for Windows). Started
// by a native process it expands its command line as a shell would, and an
// argument with a wildcard character in it ("*", "[", "(") comes out with
// its backslashes removed: `\bpost\b.*[^\w$]create\b` arrived as
// `bpostb.*[^w$]createb` and matched nothing. Standard input is not parsed.
var grepPatternOnStdin = runtime.GOOS == "windows"

// grepPattern is how grep is given a pattern: the arguments, and what to
// write to its standard input.
func grepPattern(pattern string) (args []string, stdin string) {
	if grepPatternOnStdin {
		return []string{"-f", "-"}, pattern + "\n"
	}
	return []string{"-e", pattern}, ""
}

// runLineTool runs an external searcher emitting `path NUL line:text` lines
// and parses them into Hits. Exit code 1 with empty output is "no matches", a
// success, and exit code 2 may only say that some file could not be read.
// Anything else that produced no parseable output is a failure and the caller
// falls back to the native scanner. keep, when given, drops files before any
// cap counts them.
func runLineTool(ctx context.Context, root, bin string, args, extraEnv []string, stdin string, opts Options, keep func(string) bool) (Result, bool) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = root
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	if extraEnv != nil {
		cmd.Env = append(cmd.Environ(), extraEnv...)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	res := Result{Backend: filepath.Base(bin)}
	files := map[string]bool{}
	for len(out) > 0 {
		row, rest, _ := bytes.Cut(out, []byte("\n"))
		out = rest
		// The name ends at the NUL: it may hold a ":" itself.
		name, tail, ok := strings.Cut(string(row), "\x00")
		if !ok {
			if name, tail, ok = strings.Cut(string(row), ":"); !ok {
				continue
			}
		}
		number, text, ok := strings.Cut(tail, ":")
		if !ok {
			continue
		}
		ln, aerr := strconv.Atoi(number)
		if aerr != nil || ln < 1 {
			continue
		}
		// Scoped operands such as './.' can produce '././file'; graph paths
		// use the canonical repo-relative spelling, not a single-prefix trim.
		file := filepath.ToSlash(filepath.Clean(name))
		if keep != nil && !keep(file) {
			continue
		}
		// Count EVERY match, then keep the first MaxHits. The loop used to
		// break at the cap, so a truncated result reported `truncated: true`
		// with no denominator -- an agent could not tell 22-of-25 from
		// 22-of-990 (measured: "func " in this repo returns 22 hits and
		// says truncated, against 990 real occurrences). A silent narrowing
		// is the one thing this package is not allowed to do.
		res.TotalHits++
		files[file] = true
		res.Hits = append(res.Hits, Hit{File: file, Line: ln, Text: truncateLine(text)})
	}
	// The searcher emits files in completion order (rg runs unsorted for
	// speed; grep -r follows directory order). Sort in rg's --sort path
	// order before capping so the same search always keeps the same hits.
	sort.SliceStable(res.Hits, func(i, j int) bool {
		a, b := &res.Hits[i], &res.Hits[j]
		if a.File != b.File {
			return PathLess(a.File, b.File)
		}
		return a.Line < b.Line
	})
	if len(res.Hits) > opts.MaxHits {
		res.Hits = res.Hits[:opts.MaxHits]
		res.Truncated = true
	}
	res.FilesMatched = len(files)
	// A searcher can emit partial output before the deadline kills it. Those
	// hits are useful, but they must never look like a complete inventory.
	res.TimedOut = ctx.Err() != nil
	if err != nil {
		if unread, ok := readFailures(stderr.String()); ok {
			res.Unreadable = unread
			return res, true
		}
	}
	if err != nil && len(res.Hits) == 0 {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			return res, true // exit 1 = no matches: a real, empty answer
		}
		return res, false // engine failure: let the caller fall back
	}
	return res, true
}

// PathLess orders repo-relative slash paths the way rg --sort path does:
// component by component, so "a/x" sorts before "a-b/x" (a plain string
// compare puts '-' (0x2D) before '/' (0x2F) and would not).
func PathLess(a, b string) bool {
	for {
		ai, bi := strings.IndexByte(a, '/'), strings.IndexByte(b, '/')
		ac, bc := a, b
		if ai >= 0 {
			ac = a[:ai]
		}
		if bi >= 0 {
			bc = b[:bi]
		}
		if ac != bc {
			return ac < bc
		}
		if ai < 0 || bi < 0 {
			return ai < 0 && bi >= 0 // a file sorts before entries under a same-named dir
		}
		a, b = a[ai+1:], b[bi+1:]
	}
}

// groveIgnoreArgs makes rg skip what the project's root .groveignore
// excludes from the index, as it skips .gitignore'd paths: a folder a user
// keeps out of Prism (data exports, vendored copies) should not cost every
// text search a scan. Nested .groveignore files are not passed.
func groveIgnoreArgs(root string) []string {
	p := filepath.Join(root, ".groveignore")
	if _, err := os.Stat(p); err != nil {
		return nil
	}
	return []string{"--ignore-file", p}
}

// regexUsable reports whether the pattern should run as a regex: requested,
// and it compiles under Go syntax (the common denominator across rg/grep -E/
// the native scanner). A non-compiling pattern degrades to literal everywhere
// so all three backends stay behavior-identical.
func regexUsable(pattern string, opts Options) bool {
	if !opts.Regex {
		return false
	}
	_, err := regexp.Compile("(?i)" + pattern)
	return err == nil
}

func truncateLine(s string) string {
	s = strings.TrimRight(s, "\r")
	if len(s) > maxLineLen {
		return s[:maxLineLen] + "…"
	}
	return s
}

func caseFlagRg(opts Options) string {
	if opts.CaseSensitive {
		return "--case-sensitive"
	}
	return "--ignore-case"
}
