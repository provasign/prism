package policy

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Local says which files of a repository the settings on the disk name, for
// what is shown on this machine: Held, without the files that only may be
// meant. A setting that is not clear stops an upload; it does not take the
// whole folder from whoever works in it. It is read as files are asked for,
// and again after a while: a server runs for days.
type Local struct {
	root string
	mu   sync.Mutex
	read time.Time
	dirs map[string][]rule // by the folder of a file: the settings that count for it
	held map[string]bool
	now  func() time.Time
}

// localAge is how long settings count as read.
const localAge = 5 * time.Second

// NewLocal is for the repository at root.
func NewLocal(root string) *Local { return &Local{root: root, now: time.Now} }

// Named reports whether settings name the file.
func (l *Local) Named(file string) bool {
	file = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(filepath.FromSlash(file))), "./")
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := l.now(); l.dirs == nil || now.Sub(l.read) > localAge {
		l.read, l.dirs, l.held = now, map[string][]rule{}, map[string]bool{}
	}
	held, ok := l.held[file]
	if !ok {
		held = slices.ContainsFunc(l.rules(file[:strings.LastIndexByte(file, '/')+1]), func(n rule) bool { return n.names(file) })
		l.held[file] = held
	}
	return held
}

// rules are those of the folder dir ("" or "a/b/") and of all above it.
func (l *Local) rules(dir string) []rule {
	if r, ok := l.dirs[dir]; ok {
		return r
	}
	p := &Policy{}
	if dir == "" {
		p.above(l.root)
	} else {
		p.list = slices.Clone(l.rules(dir[:strings.LastIndexByte(dir[:len(dir)-1], '/')+1]))
	}
	p.folder(filepath.Join(l.root, filepath.FromSlash(dir)), dir, "", func(string) bool { return false })
	l.dirs[dir] = p.list
	return p.list
}
