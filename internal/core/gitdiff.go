package core

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/provasign/prism/v2/internal/trust"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// verify, api-diff, test-plan, change-impact --diff and prism ci all ask the
// same question: what changed since a base revision. They read git's answer
// here and nowhere else, because a change this file does not see is a change
// every one of them calls clean.
//
// Git's diff is written for people, and the user's settings shape it:
// diff.noprefix, diff.mnemonicPrefix, diff.relative, an external differ, a
// "-diff" attribute, quoted path names. So the list of files comes from the
// NUL-separated form no setting touches, and the hunks are matched to that
// list; a file in the list without hunks is asked for again.

type lineRange struct{ start, end int }

// gitRefRe constrains a caller-supplied git base to characters that appear in
// real revision specifiers (branches, tags, SHAs, HEAD~3, origin/main,
// v1.2.3^{commit}). It deliberately EXCLUDES a leading '-' and the '=' and
// whitespace that git-diff option injection needs.
var gitRefRe = regexp.MustCompile(`^[A-Za-z0-9_./^~@{}:-]+$`)

// validGitBase rejects a base ref before it is placed on a git command line.
// `base` is an agent/MCP-controlled parameter (prism_verify / prism_prepare);
// without this, a value like "--output=/path" is parsed by `git diff` as an
// option (it sits before the "--" separator) and truncates/overwrites an
// arbitrary file — an arbitrary-write primitive from untrusted input. The
// leading-'-' rejection is the load-bearing check; the charset is hardening.
func validGitBase(base string) bool {
	return base != "" && !strings.HasPrefix(base, "-") && gitRefRe.MatchString(base)
}

// ErrGitBase is wrapped by errors that say the base given cannot be compared
// with: not a repository, no such revision, a range that ends elsewhere.
var ErrGitBase = errors.New("git base")

type gitBaseError struct{ msg string }

func (e gitBaseError) Error() string        { return e.msg }
func (e gitBaseError) Is(target error) bool { return target == ErrGitBase }

// gitBase is one revision to compare the working tree with.
type gitBase struct {
	root string
	name string // as the caller wrote it
	rev  string // the commit (or tree) it stands for
	// prefix is root's path inside the git repository, "" when they
	// coincide. Git names files from the top of the repository and Prism
	// from root: a corpus rooted in a subdirectory (guava/guava) mismatched
	// every path without this (measured: verify passed "complete" on guava
	// with 38 forgotten files).
	prefix string
}

// openGitBase resolves name once, so every later read is of the same
// revision. "A..B" and "A...B" are taken as the pull request they usually
// describe, when B is what is checked out: git diff understood them, and
// reading a file at "A..B" failed, which made every file look new.
func openGitBase(ctx context.Context, root, name string) (*gitBase, error) {
	if !validGitBase(name) {
		return nil, gitBaseError{"invalid git base ref"}
	}
	out, err := gitOutput(ctx, root, "rev-parse", "--show-prefix")
	if err != nil {
		if _, lookErr := exec.LookPath("git"); lookErr != nil {
			return nil, fmt.Errorf("git: %w", lookErr)
		}
		return nil, gitBaseError{fmt.Sprintf("not a git repository: %s (verify and test-plan compare the working tree with a git ref)", root)}
	}
	b := &gitBase{root: root, name: name, prefix: strings.TrimRight(string(out), "\r\n")}
	from, to, isRange := strings.Cut(name, "..")
	if !isRange {
		b.rev, err = gitRevision(ctx, root, name)
		return b, err
	}
	mergeBase := strings.HasPrefix(to, ".")
	to = strings.TrimPrefix(to, ".")
	if from == "" {
		from = "HEAD"
	}
	if to == "" {
		to = "HEAD"
	}
	revs := map[string]string{}
	for _, n := range []string{from, to, "HEAD"} {
		if revs[n], err = gitRevision(ctx, root, n); err != nil {
			return nil, err
		}
	}
	if revs[to] != revs["HEAD"] {
		return nil, gitBaseError{fmt.Sprintf("%q ends at %s, which is not checked out: Prism compares the working tree with one revision. Check %s out, or pass --base %s", name, to, to, from)}
	}
	b.rev = revs[from]
	if mergeBase {
		out, err := gitOutput(ctx, root, "merge-base", revs[from], revs[to])
		if err != nil {
			return nil, gitBaseError{fmt.Sprintf("%s and %s have no common commit here (a shallow clone?); fetch the history, or pass one revision with --base", from, to)}
		}
		b.rev = strings.TrimSpace(string(out))
	}
	return b, nil
}

// gitRevision is the commit name stands for, or the tree when it names one.
func gitRevision(ctx context.Context, root, name string) (string, error) {
	for _, kind := range []string{"^{commit}", "^{tree}"} {
		out, err := gitOutput(ctx, root, "rev-parse", "--verify", "--quiet", name+kind)
		if rev := strings.TrimSpace(string(out)); err == nil && rev != "" {
			return rev, nil
		}
	}
	return "", gitBaseError{fmt.Sprintf("unknown revision %q: pass a branch, tag or commit with --base", name)}
}

// gitOutput runs git in root; the error carries git's own first line.
func gitOutput(ctx context.Context, root string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	cmd.Env = trust.GitEnv(root)
	out, err := cmd.Output()
	if err != nil {
		what := args[0]
		for i := 0; what == "-c" && i+2 < len(args); i += 2 {
			what = args[i+2]
		}
		return nil, gitCommandError(what, err)
	}
	return out, nil
}

func gitCommandError(what string, err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if msg, _, _ := strings.Cut(strings.TrimSpace(string(ee.Stderr)), "\n"); msg != "" {
			return fmt.Errorf("git %s: %s", what, msg)
		}
	}
	return fmt.Errorf("git %s: %w", what, err)
}

// show returns a file's content at the base. (nil, nil) means the base has no
// such file, and only that: a read that failed is an error. The two used to
// be one answer, and "new file, nothing to check" was the one it gave.
func (b *gitBase) show(ctx context.Context, rel string) ([]byte, error) {
	out, err := gitOutput(ctx, b.root, "show", "--end-of-options", b.rev+":"+b.prefix+rel)
	if err == nil {
		return out, nil
	}
	entry, lerr := gitOutput(ctx, b.root, "ls-tree", "-z", "--full-tree", b.rev, "--", b.prefix+rel)
	if lerr != nil {
		return nil, fmt.Errorf("%s at %s could not be read: %w", rel, b.name, lerr)
	}
	// "<mode> <type> <id>\t<path>": a commit entry is a submodule, whose
	// files are in another repository.
	if fields := strings.Fields(string(entry)); len(fields) == 0 || fields[1] == "commit" {
		return nil, nil
	}
	return nil, fmt.Errorf("%s at %s could not be read: %w", rel, b.name, err)
}

// showAsNow is show with the line ends the file has on disk.
func (b *gitBase) showAsNow(ctx context.Context, rel string) ([]byte, error) {
	old, err := b.show(ctx, rel)
	if now, readErr := os.ReadFile(filepath.Join(b.root, filepath.FromSlash(rel))); err == nil && readErr == nil {
		old = alignLineEnds(old, string(now))
	}
	return old, err
}

// alignLineEnds gives the base's text the line ends the file has now. With
// core.autocrlf, usual on Windows, git keeps "\n" and writes "\r\n", and a
// signature over two lines read as changed.
func alignLineEnds(base []byte, now string) []byte {
	if base == nil || now == "" {
		return base
	}
	lf := bytes.ReplaceAll(base, []byte("\r\n"), []byte("\n"))
	if strings.Contains(now, "\r\n") {
		return bytes.ReplaceAll(lf, []byte("\n"), []byte("\r\n"))
	}
	return lf
}

// gitChanges is the difference between a base and the working tree. Paths are
// relative to root.
type gitChanges struct {
	// status has git's letter for every changed file: A (also untracked), M,
	// T, D. A renamed file is a D and an A.
	status map[string]string
	// ranges has the lines of the working tree's side that changed, for
	// every file in status but the deleted ones. A pure deletion is an empty
	// range between the two lines it sat between. A file whose mode alone
	// changed has none.
	ranges map[string][]lineRange
	// submodules are the paths whose recorded commit changed, and nested the
	// repositories in the tree that this one does not track. Their files are
	// not compared.
	submodules, nested []string
	// untracked marks a file the base has, still on disk, that git no longer
	// tracks (git rm --cached): gone from the repository and not from here.
	untracked map[string]bool
}

// notCompared says what changed that no file here shows.
func (c *gitChanges) notCompared() []string {
	var out []string
	for _, m := range c.submodules {
		out = append(out, "submodule "+m+" points at another commit: what changed in it was NOT checked")
	}
	for _, m := range c.nested {
		out = append(out, "untracked repository "+m+": its files were NOT checked")
	}
	return out
}

// deleted lists the files the base has and the working tree does not.
func (c *gitChanges) deleted() []string {
	var out []string
	for f, st := range c.status {
		if st == "D" {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

// diffArgs turns off what the user's configuration, the repository's
// attributes and the environment do to a patch.
func diffArgs(rev string, extra ...string) []string {
	args := []string{"-c", "diff.relative=false", "-c", "core.quotePath=false", "diff", "--no-color",
		"--no-ext-diff", "--no-textconv", "--no-renames", "--submodule=short", "--ignore-submodules=dirty"}
	return append(append(args, extra...), "--end-of-options", rev, "--")
}

// changes reads the difference between the base and the working tree,
// untracked files included.
func (b *gitBase) changes(ctx context.Context) (*gitChanges, error) {
	out, err := gitOutput(ctx, b.root, append(diffArgs(b.rev, "--raw", "-z"), ".")...)
	if err != nil {
		return nil, err
	}
	c := &gitChanges{status: map[string]string{}, ranges: map[string][]lineRange{}, untracked: map[string]bool{}}
	parts := strings.Split(string(out), "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		// ":<old mode> <new mode> <old id> <new id> <letter>"
		head := strings.Fields(strings.TrimPrefix(parts[i], ":"))
		if len(head) < 5 {
			return nil, fmt.Errorf("git diff --raw: unexpected line %q", parts[i])
		}
		rel, st := strings.TrimPrefix(parts[i+1], b.prefix), head[4][:1]
		if head[0] == "160000" || head[1] == "160000" {
			c.submodules = append(c.submodules, rel)
			continue
		}
		if st == "U" && c.status[rel] != "" {
			continue // an unmerged path is listed again with its real letter
		}
		c.status[rel] = st
		if st != "D" {
			c.ranges[rel] = nil
		}
	}
	if err := b.addHunks(ctx, c, []string{"."}); err != nil {
		return nil, err
	}
	// Git writes "Binary files differ" for a file it takes for binary, and a
	// "-diff" attribute makes any file that. Text is asked for again as text;
	// a real binary is not, which would compare images line by line.
	var again []string
	for f, st := range c.status {
		if st != "D" && len(c.ranges[f]) == 0 && (languageOfFile(f) != "" || !holdsNUL(filepath.Join(b.root, filepath.FromSlash(f)))) {
			again = append(again, ":(top,literal)"+b.prefix+f)
		}
	}
	sort.Strings(again)
	for len(again) > 0 {
		n := min(len(again), 200) // command lines have a limit
		if err := b.addHunks(ctx, c, again[:n], "--text"); err != nil {
			return nil, err
		}
		again = again[n:]
	}
	return c, b.addUntracked(ctx, c)
}

// holdsNUL is git's own test for a binary file: a NUL in its first bytes.
// True when the file cannot be read.
func holdsNUL(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	head := make([]byte, 8000)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	return bytes.IndexByte(head[:n], 0) >= 0
}

// addHunks reads a patch and records each changed range. The patch is read as
// a stream, line by line and only as far into a line as its first bytes: one
// minified line used to end the scan, and the files after it were dropped.
func (b *gitBase) addHunks(ctx context.Context, c *gitChanges, paths []string, extra ...string) error {
	args := diffArgs(b.rev, append([]string{"--unified=0", "--inter-hunk-context=0", "--src-prefix=a/", "--dst-prefix=b/"}, extra...)...)
	cmd := exec.CommandContext(ctx, "git", append(append([]string{"-C", b.root}, args...), paths...)...)
	cmd.Env = trust.GitEnv(b.root)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git diff: %w", err)
	}
	perr := parsePatch(stdout, func(path string, r lineRange) error {
		rel := strings.TrimPrefix(path, b.prefix)
		if slices.Contains(c.submodules, rel) {
			return nil // "Subproject commit ...": no file of this repository
		}
		if _, listed := c.ranges[rel]; !listed {
			return fmt.Errorf("git diff: the patch names %q, which the list of changed files does not", path)
		}
		c.ranges[rel] = append(c.ranges[rel], r)
		return nil
	})
	if perr != nil {
		_, _ = io.Copy(io.Discard, stdout)
	}
	if err := cmd.Wait(); err != nil {
		if msg, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); msg != "" {
			return fmt.Errorf("git diff: %s", msg)
		}
		return fmt.Errorf("git diff: %w", err)
	}
	return perr
}

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// parsePatch reports each run of changed lines of a unified patch, by its
// position in the new file. Lines inside a hunk are counted off, so a source
// line that reads like a header ("++ b/other.go" shows as "+++ b/other.go")
// is not taken for one, and context lines, which GIT_DIFF_OPTS can bring
// back, are not taken for changes.
func parsePatch(r io.Reader, found func(path string, r lineRange) error) error {
	br := bufio.NewReaderSize(r, 64<<10)
	path := ""
	oldLeft, newLeft, line := 0, 0, 0
	run := lineRange{} // the run being read: start 0 is none
	flush := func() error {
		if run.start == 0 || path == "" {
			run = lineRange{}
			return nil
		}
		done := run
		run = lineRange{}
		return found(path, done)
	}
	for {
		text, err := br.ReadSlice('\n')
		head := string(text)
		for errors.Is(err, bufio.ErrBufferFull) {
			_, err = br.ReadSlice('\n')
		}
		if len(head) == 0 && err != nil {
			if errors.Is(err, io.EOF) {
				if oldLeft > 0 || newLeft > 0 {
					return errors.New("git diff: the patch ends inside a hunk")
				}
				return flush()
			}
			return err
		}
		if oldLeft > 0 || newLeft > 0 {
			switch head[0] {
			case '-':
				oldLeft--
				if run.start == 0 {
					run = lineRange{line, line - 1}
				}
			case '+':
				newLeft--
				if run.start == 0 {
					run.start = line
				}
				run.end = line
				line++
			case '\\': // "\ No newline at end of file"
			default:
				if err := flush(); err != nil {
					return err
				}
				oldLeft, newLeft, line = oldLeft-1, newLeft-1, line+1
			}
			if oldLeft <= 0 && newLeft <= 0 {
				if err := flush(); err != nil {
					return err
				}
			}
			continue
		}
		switch {
		case strings.HasPrefix(head, "diff --git "):
			path = ""
		case strings.HasPrefix(head, "+++ "):
			path = patchPath(head[len("+++ "):])
		case strings.HasPrefix(head, "@@ "):
			m := hunkHeader.FindStringSubmatch(head)
			if m == nil {
				return fmt.Errorf("git diff: unexpected hunk header %q", strings.TrimSpace(head))
			}
			oldLeft, newLeft = hunkCount(m[1]), hunkCount(m[3])
			line, _ = strconv.Atoi(m[2])
			if newLeft == 0 {
				line++ // "+c,0": the lines went after line c
			}
		}
	}
}

func hunkCount(s string) int {
	if s == "" {
		return 1
	}
	n, _ := strconv.Atoi(s)
	return n
}

// patchPath is the file a "+++ " line names, "" for a deleted file. Git adds
// a tab after a name with a space in it, and quotes a name with a quote, a
// backslash or a control character.
func patchPath(s string) string {
	s = strings.TrimSuffix(strings.TrimRight(s, "\n"), "\t")
	if s == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(s, `"`) {
		s = unquoteGitPath(s)
	}
	return strings.TrimPrefix(s, "b/")
}

// unquoteGitPath undoes git's C-style quoting.
func unquoteGitPath(s string) string {
	s = strings.TrimSuffix(strings.TrimPrefix(s, `"`), `"`)
	var out []byte
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			out = append(out, s[i])
			continue
		}
		i++
		if s[i] >= '0' && s[i] <= '3' && i+2 < len(s) {
			if n, err := strconv.ParseUint(s[i:i+3], 8, 8); err == nil {
				out = append(out, byte(n))
				i += 2
				continue
			}
		}
		if j := strings.IndexByte(`abtnvfr`, s[i]); j >= 0 {
			out = append(out, "\a\b\t\n\v\f\r"[j])
			continue
		}
		out = append(out, s[i])
	}
	return string(out)
}

// addUntracked adds the files git does not track and does not ignore, whole.
func (b *gitBase) addUntracked(ctx context.Context, c *gitChanges) error {
	names, err := gitUntracked(ctx, b.root)
	if err != nil {
		return err
	}
	for _, rel := range names {
		if rel == ".grove" || strings.HasPrefix(rel, ".grove/") {
			continue // the index, created by the refresh before this
		}
		full := filepath.Join(b.root, filepath.FromSlash(rel))
		lines := 1
		// A nested repository is listed as a directory and a link may point
		// nowhere: neither has lines of its own.
		if fi, err := os.Lstat(full); err != nil {
			return fmt.Errorf("read untracked file %s: %w", rel, err)
		} else if fi.Mode().IsRegular() {
			content, err := os.ReadFile(full)
			if err != nil {
				return fmt.Errorf("read untracked file %s: %w", rel, err)
			}
			lines = bytes.Count(content, []byte("\n")) + 1
		} else if fi.IsDir() {
			c.nested = append(c.nested, strings.TrimSuffix(rel, "/"))
			continue
		}
		// A file taken out of git and still on disk is not deleted.
		c.untracked[rel] = c.status[rel] == "D"
		c.status[rel] = "A"
		c.ranges[rel] = []lineRange{{start: 1, end: lines}}
	}
	return nil
}

// gitUntracked lists files git does not track and does not ignore, relative
// to root.
func gitUntracked(ctx context.Context, root string) ([]string, error) {
	out, err := gitOutput(ctx, root, "ls-files", "--others", "--exclude-standard", "-z", "--", ".")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, n := range strings.Split(string(out), "\x00") {
		if n != "" {
			names = append(names, n)
		}
	}
	return names, nil
}
