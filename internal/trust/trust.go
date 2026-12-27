// Package trust decides whether Prism may run a repository's own build
// tools while indexing it (SEC-01). Indexing a trusted repository runs its
// Maven or Gradle build, its own typescript, rust-analyzer (build scripts,
// proc macros) and a pinned go toolchain; an untrusted one runs none.
//
// The decision is per user, never per repository: the trust file lives in
// the user's config directory, so a hostile prism.yaml cannot grant itself
// trust. Default: trusted, with a one-time notice per repository.
package trust

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// State values stored per root.
const (
	Trusted        = "trusted"
	Untrusted      = "untrusted"
	TrustedDefault = "trusted-default" // never asked; the notice was shown
	// UntrustedIndex: the last `prism index` said --untrusted. Every later
	// command that brings the index up to date keeps to it, until one says
	// --trusted or `prism trust` is run: a person who chose not to run a
	// repository's build tools has not agreed to the next command doing so.
	UntrustedIndex = "untrusted-index"
)

var mu sync.Mutex

// override is set by --trusted/--untrusted on the running command.
var override string

// SetOverride applies a command-line --trusted or --untrusted.
func SetOverride(state string) { override = state }

// Path is the trust file: $XDG_CONFIG_HOME/prism/trusted.json, else
// ~/.config/prism/trusted.json.
func Path() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "prism", "trusted.json")
	}
	if testing.Testing() {
		// Test binaries index hundreds of temp repositories; they must
		// never write the user's own trust file.
		return filepath.Join(os.TempDir(), fmt.Sprintf("prism-test-trust-%d", os.Getpid()), "trusted.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "prism", "trusted.json")
}

type file struct {
	Roots map[string]string `json:"roots"`
}

// errDamaged: the trust file is there and cannot be read as one. Nothing
// is known then, "untrusted" included, so nothing is trusted.
type errDamaged struct{ why error }

func (e errDamaged) Error() string {
	return fmt.Sprintf("the trust file %s cannot be read (%v): every repository is treated as untrusted until it is repaired or removed", Path(), e.why)
}

func load() (file, error) {
	f := file{Roots: map[string]string{}}
	p := Path()
	if p == "" {
		return f, nil
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	if err != nil {
		return file{Roots: map[string]string{}}, errDamaged{err}
	}
	if f.Roots == nil {
		f.Roots = map[string]string{}
	}
	return f, nil
}

// update changes the trust file under a lock: two commands at once each
// wrote the file from what they had read, and one decision was lost.
// change reports whether there is something to write.
func update(change func(file) bool) error {
	p := Path()
	if p == "" {
		return fmt.Errorf("no home directory for the trust file")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	unlock, err := lock(p + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	f, err := load()
	if err != nil {
		return err // writing would drop the decisions it held
	}
	if !change(f) {
		return nil
	}
	b, _ := json.MarshalIndent(f, "", "  ")
	tmp, err := os.CreateTemp(filepath.Dir(p), "trusted-*.tmp") // 0600
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(b, '\n'))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), p)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// lock holds name for one short write. One left by a process that died is
// taken over after ten seconds.
func lock(name string) (func(), error) {
	for start := time.Now(); ; time.Sleep(5 * time.Millisecond) {
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			return func() { _ = os.Remove(name) }, nil
		}
		// Windows says "access denied" for a file being deleted.
		if !os.IsExist(err) && !os.IsPermission(err) {
			return nil, err
		}
		if fi, serr := os.Stat(name); serr == nil && time.Since(fi.ModTime()) > 10*time.Second {
			_ = os.Remove(name)
			continue
		}
		if time.Since(start) > 15*time.Second {
			return nil, fmt.Errorf("the trust file is locked by %s: %w", name, err)
		}
	}
}

func key(root string) string {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return filepath.Clean(root)
}

// LastIndex is the source of a decision an earlier index made.
const LastIndex = "last index used --untrusted"

// RememberIndex records how an index with --trusted or --untrusted was
// asked for. A decision made with `prism trust` or `prism untrust` is not
// touched: the flag was for that run.
func RememberIndex(root string, untrusted bool) error {
	mu.Lock()
	defer mu.Unlock()
	k := key(root)
	return update(func(f file) bool {
		switch was := f.Roots[k]; {
		case was == Trusted || was == Untrusted:
			return false
		case untrusted && was != UntrustedIndex:
			f.Roots[k] = UntrustedIndex
		case !untrusted && was == UntrustedIndex:
			f.Roots[k] = TrustedDefault
		default:
			return false
		}
		return true
	})
}

// Decision is the effective trust for a root and why.
type Decision struct {
	Untrusted bool
	Source    string // "--untrusted", "PRISM_UNTRUSTED", "trust file", "default"
}

// String is "trusted (default)" or "untrusted (PRISM_UNTRUSTED)".
func (d Decision) String() string {
	state := "trusted"
	if d.Untrusted {
		state = "untrusted"
	}
	return state + " (" + d.Source + ")"
}

// For returns the effective trust for root: flag, then PRISM_UNTRUSTED,
// then the trust file, then trusted.
func For(root string) Decision {
	switch override {
	case Untrusted:
		return Decision{true, "--untrusted"}
	case Trusted:
		return Decision{false, "--trusted"}
	}
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("PRISM_UNTRUSTED"))); v == "1" || v == "true" || v == "yes" {
		return Decision{true, "PRISM_UNTRUSTED"}
	}
	mu.Lock()
	defer mu.Unlock()
	f, err := load()
	if err != nil {
		warnDamaged.Do(func() { fmt.Fprintln(os.Stderr, "prism:", err) })
		return Decision{true, "trust file cannot be read"}
	}
	k := key(root)
	if d, ok := f.decided(k); ok {
		return d
	}
	// A work tree is the repository it was made from. Only a refusal is
	// taken from there: the file that names it is in the checkout.
	if main := mainWorkTree(k); main != "" && main != k {
		if d, ok := f.decided(main); ok && d.Untrusted {
			return d
		}
	}
	return Decision{false, "default"}
}

var warnDamaged sync.Once

// decided is what the user said of dir, or of the nearest directory above
// it they said anything of. A repository chooses where its prism.yaml is,
// and with it which directory is asked about here; it does not choose what
// is above.
func (f file) decided(dir string) (Decision, bool) {
	for d := dir; ; {
		switch f.state(d) {
		case Untrusted:
			return Decision{true, "trust file"}, true
		case UntrustedIndex:
			return Decision{true, LastIndex}, true
		case Trusted:
			return Decision{false, "trust file"}, true
		}
		parent := filepath.Dir(d)
		if parent == d {
			return Decision{}, false
		}
		d = parent
	}
}

// state is the record of dir, under whatever letter case it was made: on
// macOS and Windows both name one directory.
func (f file) state(dir string) string {
	if s, ok := f.Roots[dir]; ok {
		return s
	}
	for r, s := range f.Roots {
		if !strings.EqualFold(r, dir) {
			continue
		}
		a, aerr := os.Stat(r)
		b, berr := os.Stat(dir)
		if aerr == nil && berr == nil && os.SameFile(a, b) {
			return s
		}
	}
	return ""
}

// mainWorkTree is the checkout a git work tree at or above dir belongs to;
// "" when dir is in none. The .git of a work tree is a file, "gitdir:
// <main>/.git/worktrees/<name>".
func mainWorkTree(dir string) string {
	for d := dir; ; {
		git := filepath.Join(d, ".git")
		if fi, err := os.Lstat(git); err == nil {
			if !fi.Mode().IsRegular() || fi.Size() > 4096 {
				return ""
			}
			b, err := os.ReadFile(git)
			at, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
			if err != nil || !ok {
				return ""
			}
			at = filepath.FromSlash(strings.TrimSpace(at))
			if !filepath.IsAbs(at) {
				at = filepath.Join(d, at)
			}
			if filepath.Base(filepath.Dir(at)) != "worktrees" {
				return "" // a submodule's
			}
			return key(filepath.Dir(filepath.Dir(filepath.Dir(at))))
		}
		parent := filepath.Dir(d)
		if parent == d {
			return ""
		}
		d = parent
	}
}

// Set records root as trusted or untrusted.
func Set(root, state string) error {
	mu.Lock()
	defer mu.Unlock()
	return update(func(f file) bool {
		f.Roots[key(root)] = state
		return true
	})
}

// NoticeOnce returns the one-time notice for a root indexed with default
// trust, and records that it was shown. "" when the user decided already,
// or the root is untrusted.
// shownTemp records the temp-directory roots whose notice this process
// printed; guarded by mu.
var shownTemp = map[string]bool{}

func NoticeOnce(root string) string {
	d := For(root)
	if d.Untrusted || d.Source != "default" {
		return ""
	}
	mu.Lock()
	defer mu.Unlock()
	f, _ := load()
	k := key(root)
	if _, seen := f.Roots[k]; seen {
		return ""
	}
	// Scratch checkouts under the temp directory (benchmark cells, CI) are
	// not recorded, so they cannot grow the file. They get the note once:
	// a marker in the temp directory carries it across processes, since
	// every CLI call is a new process. Without it each search and lookup of
	// an agent session repeated the ~300-byte note (2026-11-27 replay).
	if underTemp(k) {
		if shownTemp[k] || !claimTempNotice(k) {
			shownTemp[k] = true
			return ""
		}
		shownTemp[k] = true
	} else {
		_ = update(func(f file) bool {
			if _, seen := f.Roots[k]; seen {
				return false
			}
			f.Roots[k] = TrustedDefault
			return true
		})
	}
	return "prism: indexing " + k + " runs this repository's own build tools (its Maven or Gradle build, its typescript, rust-analyzer build scripts and proc macros, a pinned go toolchain).\n" +
		"       For a repository you do not trust, run `prism untrust " + k + "` (or set PRISM_UNTRUSTED=1); `prism trust` silences this note."
}

// claimTempNotice creates the marker for a temp root's notice; false when
// another process already created it. A marker that cannot be written
// (read-only temp) leaves the note to the per-process map.
func claimTempNotice(root string) bool {
	dir := filepath.Join(os.TempDir(), "prism-trust-notices")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return true
	}
	sum := sha256.Sum256([]byte(root))
	f, err := os.OpenFile(filepath.Join(dir, hex.EncodeToString(sum[:12])), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return !os.IsExist(err)
	}
	_ = f.Close()
	return true
}

func underTemp(root string) bool {
	for _, t := range []string{os.TempDir(), "/tmp", "/private/tmp", "/private/var/folders", "/var/folders"} {
		if real, err := filepath.EvalSymlinks(t); err == nil {
			t = real
		}
		t = filepath.Clean(t)
		if root == t || strings.HasPrefix(root, t+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// Roots lists the recorded roots and their state, sorted.
func Roots() [][2]string {
	mu.Lock()
	defer mu.Unlock()
	f, _ := load()
	out := make([][2]string, 0, len(f.Roots))
	for k, v := range f.Roots {
		out = append(out, [2]string{k, v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}
