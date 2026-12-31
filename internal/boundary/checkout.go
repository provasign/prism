package boundary

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Checkout reads the files of one repository. What it reads may leave this
// machine, so a link is followed only to a file of the repository: not out
// of it, not into .git (where a CI job keeps its token), and not to a file
// git does not track.
//
// One made by OpenPublished reads the files git tracks and no others,
// whichever way a file is asked for. One made by OpenCheckout is for
// answers on this machine: it also reads a new file, and a directory that
// is no git checkout.
type Checkout struct {
	root, real string
	published  bool

	once   sync.Once
	listed map[string]entryKind // nil: git gave no list
	err    error

	mu     sync.Mutex
	refuse map[string]error
}

type entryKind byte

const (
	aFile entryKind = iota
	aLink
	aModule // a repository of its own
	// aPrivate: git was told not to look at its changes (skip-worktree,
	// assume-unchanged), so what is on disk may be nobody else's.
	aPrivate
)

var (
	ErrOutside    = errors.New("a link to a file outside the repository")
	ErrNotTracked = errors.New("a file that git does not track")
	ErrPrivate    = errors.New("a file whose changes git is told to ignore")
)

// OpenCheckout opens the checkout at root for answers on this machine.
func OpenCheckout(root string) *Checkout {
	c := &Checkout{root: root, real: root, refuse: map[string]error{}}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		c.real = real
	}
	return c
}

// OpenPublished opens the checkout at root for what is published. It fails
// when git cannot say which files it tracks.
func OpenPublished(root string) (*Checkout, error) {
	c := OpenCheckout(root)
	c.published = true
	if c.list(); c.err != nil {
		return nil, c.err
	}
	return c, nil
}

// InGit reports whether root seems to be in a git checkout, whether or not
// git can read it.
func InGit(root string) bool {
	if os.Getenv("GIT_DIR") != "" {
		return true
	}
	dir, err := filepath.Abs(root)
	if err != nil {
		return true
	}
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil || !errors.Is(err, fs.ErrNotExist) {
			return true
		}
		up := filepath.Dir(dir)
		if up == dir {
			return false
		}
		dir = up
	}
}

// list reads git's list once: every answer of one Checkout is of the same.
func (c *Checkout) list() map[string]entryKind {
	c.once.Do(func() {
		out, err := exec.Command("git", "-C", c.root, "ls-files", "-s", "-v", "-z").Output()
		if err != nil {
			why := err.Error()
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				why, _, _ = strings.Cut(strings.TrimSpace(string(exit.Stderr)), "\n")
			}
			c.err = fmt.Errorf("git does not say which files of %s it tracks: %s", c.root, why)
			return
		}
		c.listed = map[string]entryKind{}
		for _, l := range bytes.Split(out, []byte{0}) {
			// H 100644 <object> 0<tab>name
			head, name, ok := strings.Cut(string(l), "\t")
			if !ok || len(head) < 8 {
				continue
			}
			kind := aFile
			switch mode := head[2:8]; {
			case mode == "120000":
				kind = aLink
			case mode == "160000":
				kind = aModule
			case head[0] == 'S' || head[0] >= 'a' && head[0] <= 'z':
				kind = aPrivate
			}
			c.listed[name] = kind
		}
	})
	return c.listed
}

// Tracked reports whether git tracks a file, and shows its changes; true
// for every file outside a git checkout.
func (c *Checkout) Tracked(file string) bool { return c.member(file) == nil }

func (c *Checkout) member(file string) error {
	listed := c.list()
	if listed == nil {
		if c.published {
			return ErrNotTracked
		}
		return nil
	}
	kind, ok := listed[file]
	switch {
	case !ok || kind == aModule:
		return ErrNotTracked
	case kind == aPrivate && c.published:
		return ErrPrivate
	}
	return nil
}

// Files lists the files whose name ends in one of exts, sorted: those git
// tracks, or for a directory that is not a git checkout every one outside
// its build directories. An asterisk in an ending stands for any text.
func (c *Checkout) Files(exts ...string) []string {
	var ends []string
	var globs []*regexp.Regexp
	for _, e := range exts {
		if strings.Contains(e, "*") {
			globs = append(globs, regexp.MustCompile("(?s)"+strings.ReplaceAll(regexp.QuoteMeta(e), `\*`, ".*")+"$"))
		} else {
			ends = append(ends, e)
		}
	}
	match := func(name string) bool {
		for _, e := range ends {
			if strings.HasSuffix(name, e) {
				return true
			}
		}
		for _, g := range globs {
			if g.MatchString(name) {
				return true
			}
		}
		return false
	}
	out := []string{}
	if listed := c.list(); listed != nil || c.published {
		for f, kind := range listed {
			if kind != aModule && match(f) {
				out = append(out, f)
			}
		}
		sort.Strings(out)
		return out
	}
	skip := map[string]bool{".git": true, "node_modules": true, "target": true, "build": true, "dist": true, "out": true,
		"vendor": true, ".grove": true, ".prism": true, ".gradle": true, ".idea": true}
	_ = filepath.WalkDir(c.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skip[d.Name()] && p != c.root {
				return filepath.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(p); match(strings.TrimSuffix(p, ext)+strings.ToLower(ext)) || match(p) {
			if rel, err := filepath.Rel(c.root, p); err == nil {
				out = append(out, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// CheckLinks resolves the links git tracks whose name ends in one of exts,
// so that Refused has those that lead somewhere else.
func (c *Checkout) CheckLinks(exts ...string) {
	for file, kind := range c.list() {
		if kind != aLink {
			continue
		}
		for _, e := range exts {
			if strings.HasSuffix(strings.ToLower(file), e) {
				_, _ = c.Resolve(file)
				break
			}
		}
	}
}

// Refused lists the files that were asked for and not read because they
// are no files of the repository, with the reason.
func (c *Checkout) Refused() map[string]error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.refuse)
}

// Resolve gives the file of the repository that file is, itself or by
// links.
func (c *Checkout) Resolve(file string) (string, error) {
	rel, err := c.resolve(file)
	c.note(file, err)
	return rel, err
}

func (c *Checkout) note(file string, err error) {
	if errors.Is(err, ErrOutside) || errors.Is(err, ErrNotTracked) || errors.Is(err, ErrPrivate) {
		c.mu.Lock()
		c.refuse[file] = err
		c.mu.Unlock()
	}
}

// resolve looks at the disk each time: a directory can be replaced by a
// link between two files.
func (c *Checkout) resolve(file string) (string, error) {
	file = filepath.ToSlash(filepath.Clean(filepath.FromSlash(file)))
	if file == ".." || strings.HasPrefix(file, "../") || filepath.IsAbs(file) || strings.HasPrefix(file, "/") {
		return "", ErrOutside
	}
	real, err := filepath.EvalSymlinks(filepath.Join(c.real, filepath.FromSlash(file)))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(c.real, real)
	if err != nil {
		return "", ErrOutside
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
		return "", ErrOutside
	}
	if inGit(rel) {
		return "", ErrNotTracked
	}
	if rel != file || c.published {
		if err := c.member(rel); err != nil {
			return "", err
		}
	}
	return rel, nil
}

func inGit(file string) bool {
	return strings.EqualFold(file, ".git") || len(file) > 5 && strings.EqualFold(file[:5], ".git/")
}

// Open opens a file of the repository.
func (c *Checkout) Open(file string) (*os.File, error) {
	rel, err := c.Resolve(file)
	if err != nil {
		return nil, err
	}
	f, err := c.openPlain(rel)
	c.note(file, err)
	return f, err
}

// openPlain opens a file by its own path. It goes down one directory at a
// time and holds each, so that no link is followed, also not one that took
// the place of a directory after Resolve looked.
func (c *Checkout) openPlain(rel string) (*os.File, error) {
	dir, err := os.OpenRoot(c.real)
	if err != nil {
		return nil, err
	}
	defer func() { dir.Close() }()
	parts := strings.Split(rel, "/")
	for _, name := range parts[:len(parts)-1] {
		is, err := dir.Lstat(name)
		if err != nil {
			return nil, err
		}
		if !is.IsDir() {
			return nil, ErrNotTracked
		}
		next, err := dir.OpenRoot(name)
		if err != nil {
			return nil, err
		}
		dir.Close()
		dir = next
		if got, err := dir.Stat("."); err != nil || !os.SameFile(is, got) {
			return nil, ErrNotTracked
		}
	}
	name := parts[len(parts)-1]
	is, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if is.Mode()&os.ModeSymlink != 0 {
		return nil, ErrNotTracked
	}
	if !is.Mode().IsRegular() {
		return nil, errors.New("not a file")
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, err
	}
	if got, err := f.Stat(); err != nil || !os.SameFile(is, got) {
		f.Close()
		return nil, ErrNotTracked
	}
	return f, nil
}

// ReadFile reads a file of the repository.
func (c *Checkout) ReadFile(file string) ([]byte, error) {
	f, err := c.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}
