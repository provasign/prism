package core

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/workspace"
)

// BOMSource records provenance when serving or exporting a report. The
// working tree can include local edits. A missing revision means unknown.
type BOMSource struct {
	Head      string `json:"head,omitempty"`
	Dirty     *bool  `json:"dirty,omitempty"`
	IndexHead string `json:"indexHead,omitempty"`
	IndexedAt string `json:"indexedAt,omitempty"`
	Resolver  string `json:"resolver,omitempty"`
}

func ReadBOMSource(ctx context.Context, root string, indexed bool) *BOMSource {
	tree := workspace.CurrentTree(root)
	s := &BOMSource{Head: tree.Head}
	if tree.Head != "" {
		dirty := len(tree.Changed) > 0
		s.Dirty = &dirty
	}
	if indexed {
		if state, err := grove.ReadIndexState(ctx, root); err == nil {
			s.IndexHead, s.IndexedAt, s.Resolver = state.Head, state.Finished, state.Resolver
		}
	}
	return s
}

func (s *BOMSource) properties() []CDXProperty {
	if s == nil {
		return nil
	}
	var p []CDXProperty
	add := func(key, value string) {
		if value != "" {
			p = append(p, CDXProperty{Name: "prism:source:" + key, Value: value})
		}
	}
	add("head", s.Head)
	if s.Dirty != nil {
		add("dirty", fmt.Sprint(*s.Dirty))
	}
	add("index-head", s.IndexHead)
	add("indexed-at", s.IndexedAt)
	add("resolver", s.Resolver)
	return p
}

func (s *BOMSource) text() string {
	var b strings.Builder
	for _, p := range s.properties() {
		fmt.Fprintf(&b, "  %s %s\n", strings.TrimPrefix(p.Name, "prism:source:"), p.Value)
	}
	return b.String()
}

// BOMStamp invalidates the graph's cached reports on file additions,
// removals, edits or an external reindex. No build tool runs on a read.
// This is a metadata check, not a content attestation.
func BOMStamp(root string) string {
	h := sha256.New()
	files := cbomRepoFiles(root)
	for _, f := range files {
		if strings.HasPrefix(f, ".grove/") || strings.HasPrefix(f, ".prism/") {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(f)))
		if err == nil {
			fmt.Fprintf(h, "%s\x00%d %d %d\n", f, info.Mode(), info.Size(), info.ModTime().UnixNano())
		}
	}
	state, err := grove.ReadIndexState(context.Background(), root)
	if err != nil || state.Resolver != grove.ResolverVersion || state.Unfinished {
		return ""
	}
	fmt.Fprint(h, state.Head, state.Finished)
	return fmt.Sprintf("%x", h.Sum(nil))
}
