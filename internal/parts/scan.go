package parts

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/provasign/grove/pkg/backend"
	"github.com/provasign/prism/v2/internal/policy"
)

type Options struct {
	Jobs int
	// Additional repository-relative directories to treat as module roots.
	Modules []string
	// Zero sizes modules automatically. Positive values force a fixed
	// number of stable path-hash buckets per module.
	Buckets int
	// Compare the result with a fresh extraction and full resolution before publication.
	Check bool
	// JavaContext is a trusted, explicitly exported Gradle task model.
	JavaContext string
	// NativeContext selects explicit Go and TypeScript compilation units.
	NativeContext string
	// Analyzers runs Grove's compiler passes: a comma-separated list, or all.
	Analyzers string
	// TrustBuild lets those passes use the checkout and its own build tools,
	// as Grove does on a laptop. Only the operator of a job may set it.
	TrustBuild bool
	// Resolver enables persistent declaration and dependency caches with make.
	Resolver bool
}

type source struct{ Path, Hash, Part string }
type inventory struct {
	Files    []source
	Skipped  []string
	Policy   string
	Support  []source `json:",omitempty"`
	Compiler string   `json:",omitempty"`
	Settings string   `json:",omitempty"`
	excluded int
	denied   map[string]bool
	stamps   map[string]stamp
	sizes    map[string]int64
	watch    workspaceWatch
}

func (v inventory) fingerprint() string {
	b, _ := json.Marshal(v)
	return digest(b)
}

func moduleMarker(name string) bool {
	switch name {
	case "go.mod", "go.work", "package.json", "tsconfig.json", "pyproject.toml", "setup.py", "pom.xml", "build.gradle", "build.gradle.kts", "Cargo.toml", "composer.json", "Package.swift", "CMakeLists.txt", "Makefile", "BUILD.bazel":
		return true
	}
	return strings.HasSuffix(name, ".csproj") || strings.HasSuffix(name, ".xcodeproj")
}

func parallel(ctx context.Context, n, jobs int, fn func(int) error) error {
	if jobs <= 0 {
		jobs = 4
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	work := make(chan int)
	var wg sync.WaitGroup
	var once sync.Once
	var first error
	for range min(n, jobs) {
		wg.Go(func() {
			for i := range work {
				if ctx.Err() != nil {
					return
				}
				if err := fn(i); err != nil {
					once.Do(func() { first = err; cancel() })
					return
				}
			}
		})
	}
loop:
	for i := range n {
		select {
		case work <- i:
		case <-ctx.Done():
			break loop
		}
	}
	close(work)
	wg.Wait()
	if first != nil {
		return first
	}
	return ctx.Err()
}

func content(root *os.Root, rel string) ([]byte, error) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("unexpected file type: %s", rel)
	}
	b, err := io.ReadAll(io.LimitReader(f, backend.MaxFile+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > backend.MaxFile {
		return nil, fmt.Errorf("file grew during indexing: %s", rel)
	}
	return b, nil
}

// One root walk supplies the exact same ignore context to every module.
// Hash the bytes even if timestamps were preserved by a checkout or copy.
func scan(ctx context.Context, dir string, opt Options) (inventory, error) {
	return scanCached(ctx, dir, opt, nil)
}

func scanCached(ctx context.Context, dir string, opt Options, prior cache) (inventory, error) {
	return scanSelected(ctx, dir, opt, prior, nil, nil)
}

// For a freshness probe, walk only the paths leading to changed
// directories. Enter ancestors in order to load nested ignore rules.
// An index always passes nil and discovers the complete inventory.
func scanSelected(ctx context.Context, dir string, opt Options, prior cache, probe *directoryProbe, screened *screenedHashes) (inventory, error) {
	var v inventory
	v.stamps = make(map[string]stamp)
	if opt.Buckets == 0 {
		v.sizes = make(map[string]int64)
	}
	if opt.Jobs < 0 || opt.Jobs > 128 || opt.Buckets < 0 || opt.Buckets > 1024 {
		return v, fmt.Errorf("jobs must be 0..128 and buckets 0..1024")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return v, err
	}
	defer root.Close()
	rules, err := readExclusions(root)
	if err != nil {
		return v, err
	}
	rules.settings, err = policy.Of(dir)
	if err != nil {
		return v, err
	}
	v.Settings = digest([]byte(rules.settings.String()))
	v.Policy = rules.id
	// A Git inventory can omit untracked directories that the source walk visits.
	local := map[string]*policy.Policy{}
	if screened != nil && screened.policy != v.Policy {
		return v, errors.New("CI checkpoint screening policy changed")
	}
	v.watch.Paths = make(map[string]stamp)
	v.watch.Review = make(map[string][]stamp)
	v.denied = make(map[string]bool)
	roots := map[string]bool{}
	for _, r := range opt.Modules {
		if !fs.ValidPath(r) {
			return v, fmt.Errorf("invalid module directory %q", r)
		}
		info, err := root.Stat(r)
		if err != nil || !info.IsDir() {
			return v, fmt.Errorf("missing module directory %q", r)
		}
		roots[r] = true
	}
	filter := backend.NewFilter(dir)
	// Ignore rules accumulate in walk order. Only parallelize the
	// metadata reads after pruning and checking symlink destinations.
	var entries []scanEntry
	var candidates []string
	err = filepath.WalkDir(dir, func(abs string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if abs == dir {
			v.watch.record(".", d)
			return nil
		}
		rel, err := filepath.Rel(dir, abs)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !utf8.ValidString(rel) {
			return fmt.Errorf("non UTF-8 path %q", rel)
		}
		if d.Name() == "prism.yaml" || d.Name() == "prism.yml" {
			v.watch.record(rel, d)
			if probe != nil {
				return rediscover
			}
		}
		if probe != nil {
			if d.IsDir() {
				if !probe.visit(rel) {
					return filepath.SkipDir
				}
			} else if !probe.changed[path.Dir(rel)] {
				return nil
			} else if d.Name() == ".gitignore" || d.Name() == ".groveignore" || d.Name() == "pyvenv.cfg" {
				if _, known := probe.known[rel]; !known {
					return rediscover
				}
			}
		}
		if d.Name() == ".gitignore" || d.Name() == ".groveignore" {
			v.watch.record(rel, d)
		}
		parent := path.Dir(rel)
		if local[parent] == nil {
			local[parent] = policy.Along(dir, rel, untrackedSetting)
		}
		if rules.deny(rel, d.IsDir()) || !local[parent].Text(rel) || d.Type()&os.ModeSymlink != 0 {
			v.denied[rel] = true
			v.excluded++
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if !filter.Enter(abs) {
				if probe != nil {
					if _, known := probe.known[rel]; known {
						return rediscover
					}
				} else {
					// Removing a virtual environment marker exposes this tree
					// without touching the parent we walked. Watch the marker
					// itself, leaving the environment's contents unexamined.
					marker := filepath.Join(rel, "pyvenv.cfg")
					if info, err := root.Lstat(marker); err == nil {
						v.watch.Paths[filepath.ToSlash(marker)] = fileStamp(info)
					}
				}
				return filepath.SkipDir
			}
			v.watch.record(rel, d)
			if strings.HasSuffix(rel, ".xcodeproj") {
				roots[path.Dir(rel)] = true
			}
			return nil
		}
		supported := backend.Supported(abs) || searchableDocument(d.Name())
		if !d.Type().IsRegular() || filter.FileIgnored(abs) {
			return nil
		}
		if !supported && opt.Analyzers != "" && !opt.TrustBuild {
			candidates = append(candidates, rel)
		}
		if !supported && !moduleMarker(d.Name()) {
			return nil
		}
		entries = append(entries, scanEntry{rel: rel, file: d, supported: supported})
		return nil
	})
	if err != nil {
		return v, err
	}
	v, err = v.screenEntries(ctx, root, entries, roots, opt, prior, screened)
	if err == nil && len(candidates) > 0 {
		err = v.buildSupport(ctx, root, candidates)
	}
	return v, err
}

type scanEntry struct {
	rel       string
	file      fs.DirEntry
	supported bool
	info      fs.FileInfo
}

func (v inventory) screenEntries(ctx context.Context, root *os.Root, entries []scanEntry, roots map[string]bool, opt Options, prior cache, screened *screenedHashes) (inventory, error) {
	var err error
	const batch = 32
	if err = parallel(ctx, (len(entries)+batch-1)/batch, opt.Jobs, func(i int) error {
		for j := i * batch; j < min((i+1)*batch, len(entries)); j++ {
			item := &entries[j]
			var err error
			item.info, err = item.file.Info()
			if err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return v, err
	}
	for _, item := range entries {
		st, rel := item.info, item.rel
		if !st.Mode().IsRegular() {
			continue
		}
		if moduleMarker(item.file.Name()) {
			roots[path.Dir(rel)] = true
		}
		if !item.supported {
			continue
		}
		if st.Size() > backend.MaxFile {
			v.watch.review(rel, fileStamp(st))
			v.Skipped = append(v.Skipped, rel)
			continue
		}
		stampNow := fileStamp(st)
		if v.sizes != nil {
			v.sizes[rel] = st.Size()
		}
		v.stamps[rel] = stampNow
		f := source{Path: rel}
		if old, found := prior[rel]; found && stampNow != (stamp{}) && old.Stamp == stampNow && valid(old.Hash) {
			f.Hash = old.Hash
		}
		v.Files = append(v.Files, f)
	}
	slices.SortFunc(v.Files, func(a, b source) int { return strings.Compare(a.Path, b.Path) })
	err = parallel(ctx, len(v.Files), opt.Jobs, func(i int) error {
		f := &v.Files[i]
		dir := path.Dir(f.Path)
		for dir != "." && !roots[dir] {
			dir = path.Dir(dir)
		}
		if dir == "." && !roots["."] {
			if first, _, ok := strings.Cut(f.Path, "/"); ok {
				dir = first
			}
		}
		f.Part = dir
		if opt.Buckets > 1 {
			h := sha256.Sum256([]byte(f.Path))
			f.Part = fmt.Sprintf("%s#%d", dir, binary.BigEndian.Uint32(h[:])%uint32(opt.Buckets))
		}
		if f.Hash != "" {
			return nil
		}
		b, err := content(root, f.Path)
		if err != nil {
			return err
		}
		hash := digest(b)
		if (screened != nil && screened.files[f.Path] == hash) || !unsafeContent(f.Path, b) {
			f.Hash = hash
		}
		return nil
	})
	if err == nil {
		v.Files = slices.DeleteFunc(v.Files, func(f source) bool {
			if f.Hash != "" {
				return false
			}
			v.watch.review(f.Path, v.stamps[f.Path])
			delete(v.stamps, f.Path)
			v.denied[f.Path] = true
			delete(v.sizes, f.Path)
			v.excluded++
			return true
		})
	}
	if err == nil && opt.Analyzers != "" && !opt.TrustBuild {
		v.Compiler, err = compilerIdentity(ctx, opt.Analyzers)
	}
	return v, err
}
func within(root, name string) bool {
	rel, err := filepath.Rel(root, name)
	return err == nil && filepath.IsLocal(rel)
}
