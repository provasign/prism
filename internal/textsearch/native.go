package textsearch

import (
	"context"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
)

// nativeSearch is the zero-dependency fallback: a parallel walk + per-line
// case-insensitive substring scan. It is deliberately honest about what it
// is NOT — no literal prefiltering, no .gitignore parsing beyond the fixed
// exclude list — so it is slower than rg on big repos, but it behaves
// identically on every OS and needs nothing installed. prism doctor reports
// which backend is active so the difference is visible, never silent.
func nativeSearch(ctx context.Context, root, pattern string, opts Options) Result {
	res := Result{Backend: "native"}
	// One matcher for search and count: case, regex and whole-word rules.
	match := countMatcher(pattern, opts)

	// Same rule as the shelled-out engines: skip what the PROJECT says to
	// skip, not what prism assumes. Hidden paths are searched (grep -r
	// semantics, matching runRg's --hidden); only prism state, the VCS dir,
	// and root-.gitignore directory names are excluded. Paths narrow it as
	// they do rg: a wider answer looks like a successful search of the
	// directory asked for. Candidates first (cheap), then a parallel scan.
	files, _, rejected := walkFiles(ctx, root, opts)
	res.RejectedPaths = rejected

	var (
		mu      sync.Mutex
		results []fileHits
		total   int
	)
	sem := make(chan struct{}, runtime.NumCPU())
	var wg sync.WaitGroup
	for i, path := range files {
		mu.Lock()
		done := total >= opts.MaxHits
		mu.Unlock()
		if done || ctx.Err() != nil {
			res.Truncated = done
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, path string) {
			defer wg.Done()
			defer func() { <-sem }()
			hits, err := scanFile(path, root, match, opts.MaxPerFile)
			if len(hits) == 0 && err == nil {
				return
			}
			mu.Lock()
			if err != nil {
				rel, relErr := filepath.Rel(root, path)
				if relErr != nil {
					rel = path
				}
				res.Unreadable = append(res.Unreadable, filepath.ToSlash(rel))
			}
			results = append(results, fileHits{idx, hits})
			total += len(hits)
			mu.Unlock()
		}(i, path)
	}
	wg.Wait()

	// Deterministic output: walk order, not goroutine completion order.
	if ctx.Err() != nil {
		res.TimedOut = true
	}
	sort.Strings(res.Unreadable)
	sortFileHits(results)
	for _, fh := range results {
		for _, h := range fh.hits {
			if len(res.Hits) >= opts.MaxHits {
				res.Truncated = true
				return res
			}
			res.Hits = append(res.Hits, h)
		}
	}
	return res
}

type fileHits struct {
	idx  int
	hits []Hit
}

func sortFileHits(fhs []fileHits) {
	sort.Slice(fhs, func(i, j int) bool { return fhs[i].idx < fhs[j].idx })
}

// scanFile returns up to maxPerFile hits in one file, and the error when it
// could not be read.
func scanFile(path, root string, match func(string) bool, maxPerFile int) ([]Hit, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		rel = path
	}
	rel = filepath.ToSlash(rel)
	var hits []Hit
	err = eachLine(path, func(n int, line string) bool {
		if match(line) {
			hits = append(hits, Hit{File: rel, Line: n, Text: truncateLine(line)})
		}
		return len(hits) < maxPerFile
	})
	return hits, err
}
