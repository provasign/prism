package parts

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/provasign/prism/v2/internal/policy"
)

// A Git ref describes where an index operation ran. It cannot identify
// uncommitted work, and branch names can change without a source edit.
type GitRef struct {
	Branch   string `json:",omitempty"`
	Commit   string `json:",omitempty"`
	Detached bool   `json:",omitempty"`
	Unborn   bool   `json:",omitempty"`
}

type workspaceRecord struct {
	Repository string
	IndexedAt  string
	Indexed    GitRef
}

func gitRef(ctx context.Context, dir string) GitRef {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		// A parent process (e.g. a hook) can export an unrelated GIT_DIR.
		cmd.Env = slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "GIT_") })
		cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1")
		b, err := cmd.Output()
		return strings.TrimSpace(string(b)), err
	}
	ref, err := run("rev-parse", "HEAD", "--symbolic-full-name", "HEAD")
	if err != nil {
		if ref == "HEAD" {
			name, err := run("symbolic-ref", "--quiet", "HEAD")
			if err == nil && strings.HasPrefix(name, "refs/heads/") {
				return GitRef{Branch: strings.TrimPrefix(name, "refs/heads/"), Unborn: true}
			}
		}
		return GitRef{}
	}
	sha, name, ok := strings.Cut(ref, "\n")
	if !ok || (len(sha) != 40 && len(sha) != 64) {
		return GitRef{}
	}
	if name == "HEAD" {
		return GitRef{Commit: sha, Detached: true}
	}
	branch, ok := strings.CutPrefix(name, "refs/heads/")
	if !ok {
		return GitRef{}
	}
	return GitRef{Commit: sha, Branch: branch}
}

// This small, private record is keyed by the actual pin. A successful
// no-op index reaffirms the same snapshot on the newly observed branch.
func (s *Store) recordWorkspace(ctx context.Context, dir, key string, before GitRef) {
	if after := gitRef(ctx, dir); after != before {
		before = GitRef{}
	}
	records := &Store{dir: filepath.Join(s.dir, "workspace-local")}
	if os.MkdirAll(records.dir, 0700) != nil {
		return
	}
	b, err := json.Marshal(workspaceRecord{dir, time.Now().UTC().Format(time.RFC3339Nano), before})
	if err == nil {
		_ = records.atomic(key, append([]byte(digest(b)), b...))
	}
}

// Freshness compares a local snapshot's admitted source with the working
// tree. It is independent of graph correctness and compiler availability.
type Freshness struct {
	State       string
	Reason      string        `json:",omitempty"`
	QueryImpact string        `json:",omitempty"`
	Indexed     *GitRef       `json:",omitempty"`
	Head        *GitRef       `json:",omitempty"`
	IndexedAt   string        `json:",omitempty"`
	Changes     *ChangeCounts `json:",omitempty"`
	Paths       *ChangePaths  `json:",omitempty"`
}

type ChangeCounts struct{ Modified, Added, Deleted int }
type ChangePaths struct {
	Modified, Added, Deleted []string `json:",omitempty"`
}

// SourceStatus requests the detailed comparison. A missing local index
// has a distinct status. A corrupt head remains an error.
func (s *Store) SourceStatus(ctx context.Context, key string) (Freshness, error) {
	if key == "" {
		if s.view != nil {
			key = s.view.pin
		} else {
			var err error
			key, err = s.head()
			if err != nil {
				return Freshness{}, err
			}
			if key == "" {
				return Freshness{State: "unindexed"}, nil
			}
		}
	}
	return s.checkWorkspace(ctx, key, true, nil, "", false), nil
}

// QueryFreshness is an advisory comparison for an already pinned CLI
// result. A missing or slow checkout must never block offline results.
func (s *Store) QueryFreshness(ctx context.Context, key string, hits []string, scope string, text bool) Freshness {
	ctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	return s.checkWorkspace(ctx, key, false, hits, scope, text)
}

func (s *Store) checkWorkspace(ctx context.Context, key string, details bool, hits []string, scope string, text bool) (f Freshness) {
	f.State = "unknown"
	if !details {
		f.QueryImpact = "unknown"
	}
	if s.view != nil {
		f.Reason = "published"
		return f
	}
	if !valid(key) {
		f.Reason = "invalid-pin"
		return f
	}
	b, err := os.ReadFile(filepath.Join(s.dir, "workspace-local", key))
	var rec workspaceRecord
	if err != nil || len(b) < 64 || string(b[:64]) != digest(b[64:]) || json.Unmarshal(b[64:], &rec) != nil || !filepath.IsAbs(rec.Repository) {
		f.Reason = "no-local-baseline"
		return f
	}
	if details {
		f.IndexedAt = rec.IndexedAt
	}
	if rec.Indexed != (GitRef{}) {
		f.Indexed = &rec.Indexed
	}
	dir, err := s.sourceDir(rec.Repository)
	if err != nil || dir != rec.Repository {
		f.Reason = "checkout-unavailable"
		return f
	}
	// The scan below runs git as well. Starting a process is slow on some
	// systems, and a query waits for both.
	heads := make(chan GitRef, 1)
	go func() { heads <- gitRef(ctx, dir) }()
	defer func() {
		if head := <-heads; head != (GitRef{}) && (details || head != rec.Indexed) {
			f.Head = &head
		}
	}()
	cached := s.readScanCache()
	// A recorded zero stamp forces full rediscovery in changedDirs.
	_, hasRoot := cached.Watch.Paths["."]
	if cached.Snapshot != key || cached.Repository != dir || cached.Files == nil || !hasRoot {
		f.Reason = "no-matching-scan"
		return f
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		f.Reason = "checkout-unavailable"
		return f
	}
	defer root.Close()
	rules, err := readExclusions(root)
	if err != nil {
		f.Reason = "policy-unavailable"
		return f
	}
	settings, err := policy.Of(dir)
	if err != nil {
		f.Reason = "policy-unavailable"
		return f
	}
	if rules.id != cached.Policy || cached.Settings != digest([]byte(settings.String())) {
		f.State = "stale"
		f.Reason = "screening-policy"
		return f
	}
	changes, err := cached.changes(ctx, dir)
	if err != nil || ctx.Err() != nil {
		f.Reason = "scan-incomplete"
		if ctx.Err() != nil {
			f.Reason = "check-timeout"
		}
		return f
	}
	f.State = "current"
	if len(changes.Modified)+len(changes.Added)+len(changes.Deleted) > 0 {
		f.State = "stale"
		f.Changes = &ChangeCounts{len(changes.Modified), len(changes.Added), len(changes.Deleted)}
	}
	if details {
		if f.Changes != nil {
			f.Paths = &changes
		}
	} else {
		f.QueryImpact = changes.impact(hits, scope, text)
	}
	return f
}

func (p ChangePaths) impact(hits []string, scope string, text bool) string {
	all := slices.Concat(p.Modified, p.Added, p.Deleted)
	if len(all) == 0 {
		return "none"
	}
	direct := make(map[string]bool, len(hits))
	for _, file := range hits {
		direct[file] = true
	}
	scope = strings.TrimSuffix(scope, "/")
	impact := "unlikely"
	for _, file := range all {
		if direct[file] {
			return "direct"
		}
		if !text || scope == "" || file == scope || strings.HasPrefix(file, scope+"/") {
			impact = "possible"
		}
	}
	return impact
}

// Record directory metadata to detect additions, including in previously
// empty directories. For oversized or content-screened candidates retain
// only anonymous stamps grouped by parent. Never save their names or bytes.
type workspaceWatch struct {
	Paths  map[string]stamp
	Review map[string][]stamp
}

func (w workspaceWatch) record(name string, d fs.DirEntry) {
	var st stamp
	if info, err := d.Info(); err == nil {
		st = fileStamp(info)
	}
	w.Paths[name] = st
}

func (w workspaceWatch) review(name string, st stamp) {
	parent := path.Dir(name)
	w.Review[parent] = append(w.Review[parent], st)
}

var rediscover = errors.New("rediscover screened paths")

type directoryProbe struct {
	known   map[string]stamp
	changed map[string]bool
}

// A false value marks an ancestor needed only to reach a changed
// directory. New subtrees under changed directories need full discovery.
func (p *directoryProbe) visit(rel string) bool {
	if _, ok := p.changed[rel]; ok {
		return true
	}
	if _, old := p.known[rel]; !old && p.changed[path.Dir(rel)] {
		p.changed[rel] = true
		return true
	}
	return false
}

func (c screenedCache) changedDirs(ctx context.Context, dir string) (*directoryProbe, error) {
	w := c.Watch
	probe := &directoryProbe{known: w.Paths, changed: map[string]bool{}}
	var mu sync.Mutex
	mark := func(rel string) {
		mu.Lock()
		defer mu.Unlock()
		probe.changed[rel] = true
		for rel != "." {
			rel = path.Dir(rel)
			if _, ok := probe.changed[rel]; ok {
				break
			}
			probe.changed[rel] = false
		}
	}
	err := checkPaths(ctx, w.Paths, func(rel string, want stamp) error {
		abs := filepath.Join(dir, rel)
		info, err := os.Lstat(abs)
		if err != nil || want == (stamp{}) || info.Mode()&os.ModeSymlink != 0 {
			return rediscover
		}
		if fileStamp(info) != want {
			if !info.IsDir() {
				return rediscover
			}
			mark(rel)
			return nil
		}
		if len(w.Review[rel]) == 0 {
			return nil
		}
		entries, err := os.ReadDir(abs)
		if err != nil {
			return err
		}
		remaining := map[stamp]int{}
		for _, st := range w.Review[rel] {
			remaining[st]++
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			st := fileStamp(info)
			if remaining[st] > 0 {
				remaining[st]--
				if remaining[st] == 0 {
					delete(remaining, st)
				}
			}
		}
		if len(remaining) != 0 {
			mark(rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = checkPaths(ctx, c.Files, func(name string, prior cachedFile) error {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || fileStamp(info) != prior.Stamp {
			mark(path.Dir(name))
		}
		return nil
	})
	return probe, err
}

func checkPaths[T any](ctx context.Context, paths map[string]T, check func(string, T) error) error {
	names := make([]string, 0, len(paths))
	for name := range paths {
		names = append(names, name)
	}
	const batch = 64
	return parallel(ctx, (len(names)+batch-1)/batch, 6, func(i int) error {
		for _, name := range names[i*batch : min((i+1)*batch, len(names))] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := check(name, paths[name]); err != nil {
				return err
			}
		}
		return nil
	})
}

func (c screenedCache) changes(ctx context.Context, dir string) (ChangePaths, error) {
	var result ChangePaths
	probe, err := c.changedDirs(ctx, dir)
	if err == nil && len(probe.changed) == 0 {
		return result, nil
	}
	var inv inventory
	if err == nil {
		inv, err = scanSelected(ctx, dir, Options{}, c.Files, probe, nil)
	}
	if errors.Is(err, rediscover) {
		probe = nil
		inv, err = scanCached(ctx, dir, Options{}, c.Files)
	}
	if err != nil || inv.Policy != c.Policy {
		return ChangePaths{}, rediscover
	}
	seen := make(map[string]bool, len(inv.Files))
	for _, f := range inv.Files {
		seen[f.Path] = true
		if old, ok := c.Files[f.Path]; !ok {
			result.Added = append(result.Added, f.Path)
		} else if old.Hash != f.Hash {
			result.Modified = append(result.Modified, f.Path)
		}
	}
	for name := range c.Files {
		if !seen[name] && (probe == nil || probe.changed[path.Dir(name)]) {
			result.Deleted = append(result.Deleted, name)
		}
	}
	slices.Sort(result.Deleted)
	return result, nil
}
