package textsearch

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// What a search does not read has to be said, or "no matches" and "COMPLETE"
// claim more than was looked at. A file over sizeLimit is left out for speed,
// and a file may not be readable.

// sizeLimit is the largest file a search reads: past it are data exports and
// bundles. Options.AnySize lifts it, and so does naming the file as a path.
const (
	sizeLimit     = 2 << 20
	sizeLimitFlag = "2M"
)

// LargeFile is a file over sizeLimit that a search left out.
type LargeFile struct {
	File  string `json:"file"`
	Bytes int64  `json:"bytes"`
	// Matches is how many of its lines match, or -1 when it was not looked
	// at (too many of them, or no time left).
	Matches int `json:"matches"`
}

const (
	largeListBudget = 1500 * time.Millisecond
	largeCountMax   = 200       // files
	largeCountBytes = 512 << 20 // in all
)

// LargeFiles lists the files a search with these options left out for their
// size and that match, or could not be looked at. complete is false when the
// files could not be listed in time.
func LargeFiles(ctx context.Context, root, pattern string, opts Options) (out []LargeFile, complete bool) {
	if opts.AnySize || Backend() == "grep" { // grep has no such limit
		return nil, true
	}
	ctx, cancel := context.WithTimeout(ctx, 2*largeListBudget)
	defer cancel()
	all, complete := listLarge(ctx, root, opts)
	if len(all) == 0 {
		return nil, complete
	}
	var total int64
	paths := make([]string, len(all))
	for i, f := range all {
		total += f.Bytes
		paths[i] = "./" + f.File
	}
	counted := CountResult{}
	if len(all) <= largeCountMax && total <= largeCountBytes {
		o := opts
		// The list is already of files the scope and the globs select.
		o.Paths, o.Glob, o.AnySize = paths, nil, true
		counted = Count(ctx, root, pattern, o)
	}
	for _, f := range all {
		f.Matches = -1
		if counted.Complete {
			f.Matches = 0
			for _, c := range counted.Files {
				if c.File == f.File {
					f.Matches = c.Count
				}
			}
		}
		if f.Matches != 0 {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Matches != out[j].Matches {
			return out[i].Matches > out[j].Matches
		}
		return out[i].File < out[j].File
	})
	return out, complete
}

var largeLists struct {
	sync.Mutex
	key      string
	at       time.Time
	files    []LargeFile
	complete bool
}

// listLarge lists the files over sizeLimit that the scope and the ignore
// rules select. One search asks for several terms, so the list is kept for a
// few seconds.
func listLarge(ctx context.Context, root string, opts Options) ([]LargeFile, bool) {
	key := strings.Join(append(append([]string{root, strings.Join(searchExcludes(opts), ",")}, opts.Paths...), append([]string{"\x00"}, opts.Glob...)...), "\x00")
	largeLists.Lock()
	if largeLists.key == key && time.Since(largeLists.at) < 5*time.Second {
		defer largeLists.Unlock()
		return append([]LargeFile(nil), largeLists.files...), largeLists.complete
	}
	// Linked repositories have independent deadlines. Never hold the
	// cache lock while walking another repository or waiting for a child.
	largeLists.Unlock()
	caller := ctx
	ctx, cancel := context.WithTimeout(ctx, largeListBudget)
	defer cancel()
	var files []LargeFile
	complete := true
	if Backend() == "rg" {
		files, complete = rgLarge(ctx, root, opts)
	} else {
		_, files, _ = walkFiles(ctx, root, opts)
		complete = ctx.Err() == nil
	}
	// A listing that used up its own budget would do so again for the next
	// term. One the caller cut short says nothing about the next.
	if complete || caller.Err() == nil {
		largeLists.Lock()
		largeLists.key, largeLists.at, largeLists.files, largeLists.complete = key, time.Now(), files, complete
		largeLists.Unlock()
	}
	return append([]LargeFile(nil), files...), complete
}

func rgLarge(ctx context.Context, root string, opts Options) ([]LargeFile, bool) {
	args := []string{"--no-config", "--no-messages", "--files", "--null", "--no-require-git", "--hidden"}
	args = append(args, rgScope(root, opts)...)
	operands, _ := scopeArgs(root, opts.Paths)
	if len(operands) == 0 {
		return nil, true
	}
	cmd := exec.CommandContext(ctx, bin("rg"), append(append(args, "--"), operands...)...)
	cmd.Dir = root
	listing, _ := cmd.Output() // exit 1: no files; 2: a folder it may not read
	if ctx.Err() != nil {
		return nil, false
	}
	var out []LargeFile
	for i, name := range strings.Split(string(listing), "\x00") {
		if i%512 == 0 && ctx.Err() != nil {
			return out, false
		}
		if name == "" {
			continue
		}
		// A link is not followed by the search either.
		fi, err := os.Lstat(filepath.Join(root, name))
		if err != nil || !fi.Mode().IsRegular() || fi.Size() <= sizeLimit {
			continue
		}
		rel := filepath.ToSlash(filepath.Clean(name))
		if namesFile(opts.Paths, rel) {
			continue // given by name, so it was searched
		}
		out = append(out, LargeFile{File: rel, Bytes: fi.Size()})
	}
	return out, true
}

// namesFile reports whether one of the scopes is this very file.
func namesFile(paths []string, rel string) bool {
	for _, p := range paths {
		if path.Clean(filepath.ToSlash(p)) == rel {
			return true
		}
	}
	return false
}

// rgScope is the part of a ripgrep command line that selects files: the
// excluded directories, .groveignore and the caller's globs.
func rgScope(root string, opts Options) []string {
	var args []string
	// --hidden would otherwise descend into the VCS dir and prism's state.
	for _, d := range searchExcludes(opts) {
		args = append(args, "--glob", "!"+d+"/")
	}
	args = append(args, groveIgnoreArgs(root)...)
	for _, g := range opts.Glob {
		args = append(args, "--glob", g)
	}
	return args
}

// readFailure matches the line a searcher writes for one file it could not
// read. It goes on with the rest and exits 2, as it does when it could not
// run at all.
var readFailure = regexp.MustCompile(`^\S*(?:rg|grep)(?:\.exe)?: (.+?): (?:.*\(os error \d+\)|Permission denied|Is a directory|No such file or directory|Input/output error|Operation not permitted)\s*$`)

// readFailures lists the files stderr says were not read. ok is false when
// it says anything else: then the search itself failed.
func readFailures(stderr string) (files []string, ok bool) {
	for _, line := range strings.Split(strings.TrimSpace(stderr), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		m := readFailure.FindStringSubmatch(line)
		if m == nil {
			return nil, false
		}
		files = append(files, filepath.ToSlash(filepath.Clean(m[1])))
	}
	return files, len(files) > 0
}

// walkFiles lists what the built-in scanner reads for these options, and the
// files it leaves out for their size.
func walkFiles(ctx context.Context, root string, opts Options) (files []string, large []LargeFile, rejected []string) {
	resolvedRoot := root
	if rr, err := filepath.EvalSymlinks(root); err == nil {
		resolvedRoot = rr
	}
	skip := map[string]bool{}
	anywhere, anchored := gitignoreDirs(root)
	for _, d := range append(append([]string{}, searchExcludes(opts)...), anywhere...) {
		skip[d] = true
	}
	roots, rejected := scopeArgs(root, opts.Paths)
	for _, scoped := range roots {
		scanRoot := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(scoped, "./")))
		_ = filepath.WalkDir(scanRoot, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if ctx.Err() != nil {
				return filepath.SkipAll
			}
			rel, relErr := filepath.Rel(root, p)
			if relErr != nil {
				rel = d.Name()
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if p != root && (skip[d.Name()] || anchored[rel]) {
					return filepath.SkipDir
				}
				return nil
			}
			// A symlinked FILE entry can point anywhere; WalkDir already refuses
			// to descend into symlinked directories, but without this check a
			// repository symlink would expose external file contents through
			// search results. Reject any entry whose resolved target escapes root
			// (same containment rule as Grove's indexer).
			if d.Type()&fs.ModeSymlink != 0 {
				resolved, resolveErr := filepath.EvalSymlinks(p)
				if resolveErr != nil {
					return nil
				}
				if r, relErr := filepath.Rel(resolvedRoot, resolved); relErr != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
					return nil
				}
			}
			if len(opts.Glob) > 0 && !MatchAnyGlob(opts.Glob, rel) {
				return nil
			}
			info, infoErr := d.Info()
			if infoErr != nil {
				return nil
			}
			if info.Size() > sizeLimit && !opts.AnySize && !namesFile(opts.Paths, rel) {
				large = append(large, LargeFile{File: rel, Bytes: info.Size()})
				return nil
			}
			files = append(files, p)
			return nil
		})
	}
	return files, large, rejected
}
