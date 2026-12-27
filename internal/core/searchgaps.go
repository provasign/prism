package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/provasign/prism/v2/internal/textsearch"
)

const searchGapsShown = 5

// dropCompleteNote takes back the "every match line is shown" of a list of
// hits when some file was not read.
func dropCompleteNote(hits any) {
	for _, g := range anyMaps(hits) {
		note, _ := g["note"].(string)
		if rest, ok := strings.CutPrefix(note, "COMPLETE — every match line is shown above"); ok {
			g["note"] = "every match line of the files searched is shown above" + rest
		}
	}
}

// searchText is a text search and what it left unread (searchGaps). An
// exhaustive one, which promises every line, reads the large files that hold
// the term as well.
func (h *Handler) searchText(ctx context.Context, q string, opts textsearch.Options) (textsearch.Result, string) {
	r := textsearch.Search(ctx, h.Root, q, opts)
	if !opts.Exhaustive || opts.AnySize {
		return r, h.searchGaps(ctx, q, opts, r.Unreadable)
	}
	large, _ := textsearch.LargeFiles(ctx, h.Root, q, opts)
	more := opts
	more.Paths, more.Glob, more.AnySize = nil, nil, true
	for _, f := range large {
		if f.Matches > 0 {
			more.Paths = append(more.Paths, "./"+f.File)
		}
	}
	if len(more.Paths) == 0 {
		return r, h.searchGaps(ctx, q, opts, r.Unreadable)
	}
	add := textsearch.Search(ctx, h.Root, q, more)
	r.Hits = append(r.Hits, add.Hits...)
	r.TotalHits += add.TotalHits
	r.FilesMatched += add.FilesMatched
	r.Truncated = r.Truncated || add.Truncated
	r.TimedOut = r.TimedOut || add.TimedOut
	r.Unreadable = append(r.Unreadable, add.Unreadable...)
	return r, gapsText(nil, true, r.Unreadable)
}

// searchGaps says what a text search did not read and that bears on its
// answer: files past the size limit that hold the term, or could not be
// looked at, and files that could not be opened. "" when there is nothing to
// say, which is nearly always: a large file without the term is not named.
func (h *Handler) searchGaps(ctx context.Context, q string, opts textsearch.Options, unreadable []string) string {
	large, listed := textsearch.LargeFiles(ctx, h.Root, q, opts)
	return gapsText(large, listed, unreadable)
}

func gapsText(large []textsearch.LargeFile, listed bool, unreadable []string) string {
	var parts []string
	if names := largeFileNames(large); names != "" {
		parts = append(parts, "NOT searched, over 2 MB: "+names+"; paths=<file> searches one")
	}
	if !listed {
		parts = append(parts, "files over 2 MB are not searched, and there was no time to list them")
	}
	if len(unreadable) > 0 {
		parts = append(parts, fmt.Sprintf("NOT searched, could not be read: %s", namesUpTo(unreadable, searchGapsShown)))
	}
	return strings.Join(parts, ". ")
}

func largeFileNames(large []textsearch.LargeFile) string {
	names := make([]string, 0, len(large))
	for _, f := range large {
		what := fmt.Sprintf("%d matching line(s)", f.Matches)
		if f.Matches < 0 {
			what = "not looked at"
		}
		names = append(names, fmt.Sprintf("%s (%.1f MB, %s)", f.File, float64(f.Bytes)/(1<<20), what))
	}
	return namesUpTo(names, searchGapsShown)
}

func namesUpTo(names []string, n int) string {
	if len(names) <= n {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:n], ", "), len(names)-n)
}
