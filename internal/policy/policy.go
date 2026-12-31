// Package policy says what of a repository's files stays on the machine.
// There is one answer for a file. The reader of lines and the links both ask
// here, so that neither can show what the other keeps back.
package policy

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/sensitive"
)

// MaxSettings is how large a prism.yaml may be, in bytes.
const MaxSettings = 256 << 10

// Policy is what a repository keeps to itself: the files that its settings
// name in sensitive_paths. The settings of a folder are about what is in it. Settings that
// cannot be read, or not for sure, may name any file of their folder.
type Policy struct {
	list     []rule
	problems []string
	held     sync.Map // file -> bool, what Held has said
}

type rule struct {
	dir, above string // with a slash at the end; above is where dir "" is, seen from the settings
	paths      []string
	all        bool // which files are meant is not known
}

// names reports whether the settings name the file.
func (n rule) names(file string) bool {
	in, ok := strings.CutPrefix(file, n.dir)
	return ok && (sensitive.MatchAny(n.above+in, n.paths) || sensitive.MatchAny(file, n.paths))
}

// Add takes the settings of a folder ("" or "a/b/"), nil when they are there
// and cannot be read.
func (p *Policy) Add(dir string, c *config.Config) { p.add(dir, "", c) }

func (p *Policy) add(dir, above string, c *config.Config) {
	n := rule{dir: dir, above: above, all: c == nil}
	if c != nil {
		n.paths, n.all = c.SensitivePaths, c.SensitiveUnclear
	}
	if len(n.paths) > 0 || n.all {
		p.list = append(p.list, n)
		p.held.Clear()
	}
}

// Held reports whether the settings name a file as sensitive, or may.
func (p *Policy) Held(file string) bool {
	if p == nil || len(p.list) == 0 {
		return false
	}
	if held, ok := p.held.Load(file); ok {
		return held.(bool)
	}
	held := slices.ContainsFunc(p.list, func(n rule) bool { return n.all && strings.HasPrefix(file, n.dir) || n.names(file) })
	p.held.Store(file, held)
	return held
}

// Unclear reports whether it is not known which files the settings mean.
func (p *Policy) Unclear(file string) bool {
	return p != nil && slices.ContainsFunc(p.list, func(n rule) bool { return n.all && strings.HasPrefix(file, n.dir) })
}

// Text reports whether a line of a file, or a text taken from it, may leave
// the machine. The links ask this: they say that a file uses or declares
// something, and where, of every file.
func (p *Policy) Text(file string) bool { return !p.Held(file) && !sensitive.ByDefault(file) }

// String has all that the policy says, to tell it from another.
func (p *Policy) String() string {
	var out strings.Builder
	if p != nil {
		for _, n := range p.list {
			fmt.Fprintf(&out, "%q %q %q %v\n", n.dir, n.above, n.paths, n.all)
		}
	}
	return out.String()
}

// Problems are what the settings say that could not be read, by file.
func (p *Policy) Problems() []string { return p.problems }

var settingNames = [2]string{"prism.yaml", "prism.yml"}

// For reads the policy of the checkout at root, whose files tree lists:
// the settings in every folder that has a file of the repository, and in
// every folder above the root. A file of settings counts as it is on the
// disk, committed or not, from wherever a command runs. One that git tracks
// and that is not there, or that cannot be read, may name any file.
func For(root string, tree *boundary.Checkout) *Policy {
	p := &Policy{}
	tracked := map[string]bool{}
	dirs := map[string]bool{"": true}
	for _, f := range tree.Files("") {
		if base := path.Base(f); base == settingNames[0] || base == settingNames[1] {
			tracked[f] = true
		}
		for d := path.Dir(f); d != "." && !dirs[d+"/"]; d = path.Dir(d) {
			dirs[d+"/"] = true
		}
	}
	list := make([]string, 0, len(dirs))
	for d := range dirs {
		list = append(list, d)
	}
	sort.Strings(list)
	for _, dir := range list {
		p.folder(filepath.Join(root, filepath.FromSlash(dir)), dir, "", func(name string) bool { return tracked[dir+name] })
	}
	p.above(root)
	return p
}

// Along is For of one file: the settings on the disk in every folder from
// the root to that of the file, and above the root. tracked says of the
// settings in those folders (see Settings) which git tracks.
func Along(root, file string, tracked func(settings string) bool) *Policy {
	p := &Policy{}
	for _, dir := range folders(file) {
		p.folder(filepath.Join(root, filepath.FromSlash(dir)), dir, "", func(name string) bool { return tracked(dir + name) })
	}
	p.above(root)
	return p
}

// folders are those from the root to the folder of a file, "" and "a/b/".
func folders(file string) []string {
	dirs := []string{""}
	for i, c := range file {
		if c == '/' {
			dirs = append(dirs, file[:i+1])
		}
	}
	return dirs
}

// Settings are the files that may have settings about a file, two for each
// folder from the root to its own.
func Settings(file string) (names []string) {
	for _, dir := range folders(file) {
		names = append(names, dir+settingNames[0], dir+settingNames[1])
	}
	return names
}

// above reads the settings of every folder above the root.
func (p *Policy) above(root string) {
	top, err := filepath.Abs(root)
	if err != nil {
		return
	}
	if real, err := filepath.EvalSymlinks(top); err == nil {
		top = real
	}
	below := ""
	for d := top; filepath.Dir(d) != d; d = filepath.Dir(d) {
		below = filepath.Base(d) + "/" + below
		p.folder(filepath.Dir(d), "", below, func(string) bool { return false })
	}
}

// Of is For of a checkout that is opened for it.
func Of(root string) (*Policy, error) {
	tree, err := boundary.OpenPublished(root)
	if err != nil {
		if boundary.InGit(root) {
			return nil, err
		}
		tree = boundary.OpenCheckout(root)
	}
	return For(root, tree), nil
}

// folder reads the settings of one folder on the disk.
func (p *Policy) folder(disk, dir, above string, tracked func(name string) bool) {
	var data [2][]byte
	found, hidden, named := false, "", ""
	for k, name := range settingNames {
		file := filepath.Join(disk, name)
		text, err := readSettings(file)
		switch {
		case err == nil:
			if data[k], found = text, true; named == "" {
				named = file
			}
		case errors.Is(err, syscall.ENOTDIR): // the folder is a file
		case !errors.Is(err, fs.ErrNotExist):
			hidden = file
		default:
			if _, err := os.Lstat(file); err == nil || tracked(name) {
				hidden = file // a link that leads nowhere, or a sparse checkout left it out
			}
		}
	}
	if hidden != "" {
		p.add(dir, above, nil)
		p.problems = append(p.problems, hidden+": these settings cannot be read; until they can, no text of this folder is uploaded, and commands here hold back only the files it surely names")
	}
	if found {
		c := config.ParseBoth(data[0], data[1])
		p.add(dir, above, c)
		for _, problem := range c.Problems {
			if strings.Contains(problem, "sensitive_paths") || strings.Contains(problem, "not text") {
				p.problems = append(p.problems, named+": "+problem)
			}
		}
	}
}

func readSettings(file string) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxSettings+1))
	if err == nil && len(data) > MaxSettings {
		err = errors.New("too large")
	}
	return data, err
}
