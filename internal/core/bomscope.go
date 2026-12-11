package core

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/grove"
)

// bomScope decides which files an SBOM and a CBOM count. Two rules, and no
// directory name is assumed to hold test code:
//   - a file under a testdata directory of a Go module: the go command
//     ignores testdata, so nothing the module builds includes it;
//   - a file prism.yaml's bom_exclude names.
//
// A file left out does not make the report incomplete; the report says how
// many were left out, and why.
type bomScope struct {
	root     string
	patterns []string
	goMod    map[string]bool // directory -> it or a parent holds go.mod
	left     []string        // the files filter left out
}

const (
	leftOutGoTestdata = "Go testdata"
	leftOutConfigured = "bom_exclude"
)

func newBOMScope(root string) *bomScope {
	s := &bomScope{root: root, goMod: map[string]bool{}}
	if cfg, err := config.LoadFromDir(root); err == nil {
		for _, p := range cfg.BOMExclude {
			if p = strings.Trim(path.Clean("/"+strings.ReplaceAll(p, "\\", "/")), "/"); p != "" {
				s.patterns = append(s.patterns, p)
			}
		}
	}
	return s
}

// leftOut is why file (repository-relative, slash-separated) is not
// counted, or "".
func (s *bomScope) leftOut(file string) string {
	if s.excluded(file) {
		return leftOutConfigured
	}
	parts := strings.Split(file, "/")
	for i, d := range parts[:len(parts)-1] {
		if d == "testdata" && s.inGoModule(strings.Join(parts[:i], "/")) {
			return leftOutGoTestdata
		}
	}
	return ""
}

// excluded: a bom_exclude pattern matches file or a directory above it.
func (s *bomScope) excluded(file string) bool {
	if len(s.patterns) == 0 {
		return false
	}
	parts := strings.Split(file, "/")
	for _, p := range s.patterns {
		if !strings.Contains(p, "/") {
			for _, part := range parts {
				if ok, _ := path.Match(p, part); ok {
					return true
				}
			}
			continue
		}
		for i := range parts {
			if ok, _ := path.Match(p, strings.Join(parts[:i+1], "/")); ok {
				return true
			}
		}
	}
	return false
}

// inGoModule: dir (repository-relative) or a directory above it, up to the
// root, holds a go.mod.
func (s *bomScope) inGoModule(dir string) bool {
	if v, ok := s.goMod[dir]; ok {
		return v
	}
	_, err := os.Stat(filepath.Join(s.root, filepath.FromSlash(dir), "go.mod"))
	v := err == nil
	if !v && dir != "" {
		parent := path.Dir(dir)
		if parent == "." {
			parent = ""
		}
		v = s.inGoModule(parent)
	}
	s.goMod[dir] = v
	return v
}

// filter splits imports into the files counted and a note on those left
// out ("" when none are).
func (s *bomScope) filter(imports map[string][]string) (map[string][]string, string) {
	out := make(map[string][]string, len(imports))
	var left []string
	for f, v := range imports {
		if s.leftOut(f) == "" {
			out[f] = v
		} else {
			left = append(left, f)
		}
	}
	s.left = left
	return out, s.note(left)
}

// noteWith is the note for the files filter left out and more, each file
// counted once.
func (s *bomScope) noteWith(more []string) string {
	seen := map[string]bool{}
	var all []string
	for _, f := range append(append([]string{}, s.left...), more...) {
		if !seen[f] {
			seen[f] = true
			all = append(all, f)
		}
	}
	return s.note(all)
}

// note counts files left out by reason, naming the first directories.
func (s *bomScope) note(files []string) string {
	n := map[string]int{}
	dirs := map[string]map[string]bool{}
	for _, f := range files {
		why := s.leftOut(f)
		n[why]++
		if dirs[why] == nil {
			dirs[why] = map[string]bool{}
		}
		dirs[why][leftOutDir(f, why, s)] = true
	}
	var parts []string
	for _, why := range []string{leftOutGoTestdata, leftOutConfigured} {
		if n[why] == 0 {
			continue
		}
		var ds []string
		for d := range dirs[why] {
			ds = append(ds, d)
		}
		sort.Strings(ds)
		more := ""
		if len(ds) > 3 {
			more = fmt.Sprintf(" and %d more", len(ds)-3)
			ds = ds[:3]
		}
		label := "under Go testdata"
		if why == leftOutConfigured {
			label = "excluded by bom_exclude in prism.yaml"
		}
		parts = append(parts, fmt.Sprintf("%d file(s) %s (%s%s)", n[why], label, strings.Join(ds, ", "), more))
	}
	return strings.Join(parts, "; ")
}

// leftOutDir is the directory a note names for a file left out: the
// testdata directory, or the shallowest directory bom_exclude matches.
func leftOutDir(file, why string, s *bomScope) string {
	parts := strings.Split(file, "/")
	for i := range parts[:len(parts)-1] {
		d := strings.Join(parts[:i+1], "/")
		if why == leftOutGoTestdata && parts[i] == "testdata" {
			return d
		}
		if why == leftOutConfigured && s.excluded(d) {
			return d
		}
	}
	return file
}

// bomCoverage is the coverage of the files an SBOM or CBOM counts, the
// scope that chose them, and a note on the files it left out.
func bomCoverage(ctx context.Context, root string, imports map[string][]string) ([]DepsCoverage, *bomScope, string) {
	scope := newBOMScope(root)
	counted, note := scope.filter(imports)
	cov, _ := depsCoverageOf(ctx, root, counted)
	return cov, scope, note
}

// unlockedGaps names the build files no lockfile pins, other than those
// the scope leaves out.
func unlockedGaps(unlocked []grove.UnlockedManifest, scope *bomScope) []string {
	var gaps []string
	for _, u := range unlocked {
		if scope.leftOut(u.File) == "" {
			gaps = append(gaps, u.File+" ("+u.Reason+")")
		}
	}
	return gaps
}
