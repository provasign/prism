package textsearch

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// FileCount is the exact number of matching lines in one file.
type FileCount struct {
	File  string `json:"file"`
	Count int    `json:"count"`
}

// CountResult describes a compact count-only pass. Complete is false when the
// deadline fires; callers must then treat TotalHits as a lower bound.
type CountResult struct {
	Backend       string      `json:"backend"`
	TotalHits     int         `json:"totalHits"`
	FilesMatched  int         `json:"filesMatched"`
	Files         []FileCount `json:"files,omitempty"`
	Complete      bool        `json:"complete"`
	TimedOut      bool        `json:"timedOut,omitempty"`
	RejectedPaths []string    `json:"rejectedPaths,omitempty"`
	// Unreadable are files the search could not open.
	Unreadable []string `json:"unreadable,omitempty"`
}

// Count counts matching lines without retaining their source text. It uses the
// same backend, ignore rules, path scopes, globs, and regex semantics as Search.
func Count(ctx context.Context, root, pattern string, opts Options) CountResult {
	opts = opts.withDefaults()
	if strings.TrimSpace(pattern) == "" {
		return CountResult{Backend: Backend(), Complete: true}
	}
	switch Backend() {
	case "rg":
		if r, ok := runRgCount(ctx, root, pattern, opts); ok {
			return r
		}
	case "grep":
		if r, ok := runGrepCount(ctx, root, pattern, opts); ok {
			return r
		}
	}
	return nativeCount(ctx, root, pattern, opts)
}

func runRgCount(ctx context.Context, root, pattern string, opts Options) (CountResult, bool) {
	args := []string{
		// --no-config, as in runRg: a user's --glob=!tests/ made a term found
		// only there "no matches, search completed".
		"--no-config", "--count", "--with-filename", "--color", "never",
		caseFlagRg(opts), "--no-require-git", "--hidden",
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
		return CountResult{Backend: "rg", Complete: true, RejectedPaths: rejected}, true
	}
	args = append(args, "-e", pattern, "--")
	args = append(args, operands...)
	r, ok := runCountTool(ctx, root, bin("rg"), args, nil, "")
	r.RejectedPaths = rejected
	return r, ok
}

func runGrepCount(ctx context.Context, root, pattern string, opts Options) (CountResult, bool) {
	mode := "-F"
	if regexUsable(pattern, opts) {
		mode = "-E"
	}
	args := []string{"-rHIc", mode}
	if !opts.CaseSensitive {
		args = append(args, "-i")
	}
	if opts.Word {
		args = append(args, "-w")
	}
	scope, operands, rejected := grepScope(root, opts)
	args = append(args, scope...)
	if len(operands) == 0 {
		return CountResult{Backend: "grep", Complete: true, RejectedPaths: rejected}, true
	}
	how, stdin := grepPattern(pattern)
	args = append(append(args, how...), "--")
	args = append(args, operands...)
	r, ok := runCountTool(ctx, root, bin("grep"), args, []string{"LC_ALL=C"}, stdin)
	r.RejectedPaths = rejected
	kept := r.Files[:0]
	r.TotalHits = 0
	keep := grepKeeps(root, opts)
	for _, f := range r.Files {
		if keep(f.File) {
			kept = append(kept, f)
			r.TotalHits += f.Count
		}
	}
	r.Files, r.FilesMatched = kept, len(kept)
	return r, ok
}

func runCountTool(ctx context.Context, root, executable string, args, extraEnv []string, stdin string) (CountResult, bool) {
	cmd := exec.CommandContext(ctx, executable, args...)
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
	r := CountResult{Backend: filepath.Base(executable)}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		sep := strings.LastIndexByte(line, ':')
		if sep < 0 {
			return r, false
		}
		n, parseErr := strconv.Atoi(strings.TrimSpace(line[sep+1:]))
		if parseErr != nil || n < 0 {
			return r, false
		}
		if n == 0 {
			continue
		}
		file := filepath.ToSlash(filepath.Clean(line[:sep]))
		r.Files = append(r.Files, FileCount{File: file, Count: n})
		r.TotalHits += n
	}
	sort.Slice(r.Files, func(i, j int) bool { return PathLess(r.Files[i].File, r.Files[j].File) })
	r.FilesMatched = len(r.Files)
	if ctx.Err() != nil {
		r.TimedOut = true
		return r, true
	}
	if err != nil {
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
			unread, ok := readFailures(stderr.String())
			if !ok {
				return r, false
			}
			r.Unreadable = unread
		}
	}
	r.Complete = true
	return r, true
}

func nativeCount(ctx context.Context, root, pattern string, opts Options) CountResult {
	r := CountResult{Backend: "native"}
	match := countMatcher(pattern, opts)
	files, _, rejected := walkFiles(ctx, root, opts)
	r.RejectedPaths = rejected
	sort.Strings(files)
	for _, path := range files {
		if ctx.Err() != nil {
			r.TimedOut = true
			return r
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			rel = path
		}
		n, err := countFile(path, match)
		if err != nil {
			r.Unreadable = append(r.Unreadable, filepath.ToSlash(rel))
		}
		if n == 0 {
			continue
		}
		r.Files = append(r.Files, FileCount{File: filepath.ToSlash(rel), Count: n})
		r.TotalHits += n
	}
	r.FilesMatched = len(r.Files)
	r.Complete = true
	return r
}

func countMatcher(pattern string, opts Options) func(string) bool {
	if opts.Word {
		// grep -w: the match is preceded and followed by a non-word
		// character or a line edge.
		inner := regexp.QuoteMeta(pattern)
		if regexUsable(pattern, opts) {
			inner = pattern
		}
		flags := "(?i)"
		if opts.CaseSensitive {
			flags = ""
		}
		re := regexp.MustCompile(flags + `(?:^|[^\w])(?:` + inner + `)(?:[^\w]|$)`)
		return re.MatchString
	}
	if regexUsable(pattern, opts) {
		if opts.CaseSensitive {
			return regexp.MustCompile(pattern).MatchString
		}
		re := regexp.MustCompile("(?i)" + pattern)
		return re.MatchString
	}
	if opts.CaseSensitive {
		return func(line string) bool { return strings.Contains(line, pattern) }
	}
	needle := strings.ToLower(pattern)
	return func(line string) bool { return strings.Contains(strings.ToLower(line), needle) }
}

func countFile(path string, match func(string) bool) (count int, err error) {
	err = eachLine(path, func(_ int, line string) bool {
		if match(line) {
			count++
		}
		return true
	})
	return count, err
}

// eachLine calls fn for each line of a text file until it returns false; a
// binary file (a NUL byte in its first 1KB) has none. Lines have no length
// limit: one long line used to end the scan of its file unsaid.
func eachLine(path string, fn func(n int, line string) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64<<10)
	if head, _ := br.Peek(1024); bytes.IndexByte(head, 0) >= 0 {
		return nil
	}
	for n := 1; ; n++ {
		line, err := br.ReadString('\n')
		if line != "" && !fn(n, strings.TrimRight(line, "\r\n")) {
			return nil
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
