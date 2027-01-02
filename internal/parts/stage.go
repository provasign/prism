package parts

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
)

// PUBLICATION is the last file written. A bundle describes exactly one
// public revision. An empty parent seeds a new history.
type publication struct {
	Version                      int
	Repository, Parent, Snapshot string
}

var repositoryID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,95}$`)

// The builder alone needs the correspondence between local and public IDs.
// Receipts contain no source and are never placed in the upload directory.
type receipt struct {
	Local, Repository, Policy string
	Objects                   map[string]string
	Pages                     []string
}

// This is the complete object vocabulary for a public v4 manifest. Reference
// positions determine types, including the two pre-compiler link overlays.
func visitObjects(m *Manifest, visit func(kind, id string) string) {
	for i := range m.Parts {
		p := &m.Parts[i]
		p.Text = visit("text", p.Text)
		p.Facts = visit("facts", p.Facts)
		p.Links = visit("links", p.Links)
		p.Grams = visit("grams", p.Grams)
		if p.Routing != "" {
			p.Routing = visit("routing", p.Routing)
			p.Declarations, p.References = nil, nil
		}
	}
	if j := m.Java; j != nil {
		for i := range j.Targets {
			t := &j.Targets[i]
			t.Object = visit("java", t.Object)
		}
		for part, id := range j.Structural {
			j.Structural[part] = visit("links", id)
		}
	}
	if n := m.Native; n != nil {
		for i := range n.Targets {
			t := &n.Targets[i]
			t.Object = visit("native", t.Object)
		}
		for part, id := range n.Structural {
			n.Structural[part] = visit("links", id)
		}
		if n.LocalObject != "" {
			n.LocalObject = visit("locals", n.LocalObject)
		}
	}
}

func objectKinds(m *Manifest) (map[string]string, error) {
	kinds := map[string]string{}
	var err error
	visitObjects(m, func(kind, id string) string {
		if !valid(id) || kinds[id] != "" && kinds[id] != kind {
			err = errors.New("invalid or conflicting publication reference")
		}
		kinds[id] = kind
		return id
	})
	return kinds, err
}

// Stage writes one checkpoint or direct child into a fresh directory.
// base is the accepted public ID. key is a local snapshot, defaulting to CURRENT.
func (s *Store) Stage(ctx context.Context, dir, repository, key, base string) (Transfer, error) {
	return s.stage(ctx, dir, repository, key, base, nil)
}

// A recovery build has no private parent. It converts every local object
// and omits only IDs from the exact public inventory verified by CI.
func (s *Store) stage(ctx context.Context, dir, repository, key, base string, recovery *CIBase) (Transfer, error) {
	var result Transfer
	if s.view != nil || !repositoryID.MatchString(repository) || base != "" && !valid(base) {
		return result, errors.New("invalid publication source, repository or base")
	}
	key, m, err := s.Snapshot(key)
	if err != nil {
		return result, err
	}
	if err := checkPublication(m); err != nil {
		return result, err
	}
	out, err := Open(dir)
	if err != nil {
		return result, err
	}
	if !filepath.IsAbs(m.Repository) || within(s.dir, out.dir) || within(m.Repository, out.dir) {
		return result, errors.New("stage outside the local store and checkout")
	}
	receipts := &Store{dir: filepath.Join(s.dir, "publication-v1")}
	var prior receipt
	reused := map[string]bool{}
	if recovery != nil {
		if m.Parent != "" || m.Policy != recovery.Manifest.Policy || (recovery.Manifest.Analyzers != "" && m.Analyzers != recovery.Manifest.Analyzers) ||
			(m.Java == nil && recovery.Manifest.Java != nil) || (m.Native == nil && recovery.Manifest.Native != nil) {
			return result, errors.New("recovery requires the same policy and retained compiler models")
		}
		if err := recovery.inventory(repository, base, reused); err != nil {
			return result, err
		}
	} else if base != "" {
		data, err := os.ReadFile(filepath.Join(receipts.dir, base))
		if err != nil {
			return result, err
		}
		if json.Unmarshal(data, &prior) != nil || prior.Repository != repository || prior.Policy != m.Policy || !valid(prior.Local) || prior.Local != m.Parent {
			return result, errors.New("expected the direct child of the same repository and screening policy")
		}
		for _, id := range prior.Objects {
			reused[id] = true
		}
		for _, id := range prior.Pages {
			reused[id] = true
		}
	}
	if m.Java != nil {
		for _, t := range m.Java.Targets {
			if prior.Objects[t.Object] == "" {
				if err := s.checkJavaPublication(t); err != nil {
					return result, err
				}
			}
		}
	}
	if m.Native != nil {
		for _, t := range m.Native.Targets {
			if prior.Objects[t.Object] == "" {
				if err := s.checkNativePublication(t); err != nil {
					return result, err
				}
			}
		}
	}
	kinds, err := objectKinds(&m)
	if err != nil {
		return result, err
	}
	if err := os.Mkdir(out.dir, 0700); err != nil {
		return result, err
	}
	next := receipt{Local: key, Repository: repository, Policy: m.Policy, Objects: map[string]string{}}
	ids := slices.Collect(maps.Keys(kinds))
	converted := make([]string, len(ids))
	err = parallel(ctx, len(ids), 4, func(i int) error {
		id := ids[i]
		if prev := prior.Objects[id]; prev != "" {
			if !valid(prev) {
				return errors.New("invalid publication receipt")
			}
			converted[i] = prev
			return nil
		}
		b, err := s.publicObject(id, kinds[id])
		if err != nil {
			return err
		}
		converted[i] = digest(b)
		if reused[converted[i]] {
			return nil
		}
		return out.atomic(converted[i], b)
	})
	if err != nil {
		return result, err
	}
	for i, id := range ids {
		next.Objects[id] = converted[i]
	}
	visitObjects(&m, func(_, id string) string { return next.Objects[id] })
	m.Repository, m.Parent = repository, base
	if recovery != nil {
		// Compare the entire rebuilt public graph at the existing parent.
		// Recreate the receipt without adding an identical child revision.
		m.Parent = recovery.Manifest.Parent
		id, err := encodeManifest(m, func(data []byte) (string, error) { return digest(data), nil })
		if err != nil {
			return result, err
		}
		if id != base {
			m.Parent = base
		}
	}
	pub := publication{Version: 1, Repository: repository, Parent: base}
	pub.Snapshot, err = encodeManifest(m, func(data []byte) (string, error) {
		id := digest(data)
		next.Pages = append(next.Pages, id)
		if reused[id] {
			return id, nil
		}
		return out.put(data)
	})
	if err != nil {
		return result, err
	}
	if err := os.MkdirAll(receipts.dir, 0700); err != nil {
		return result, err
	}
	b, err := json.Marshal(next)
	if err != nil {
		return result, err
	}
	if err := receipts.atomic(pub.Snapshot, b); err != nil {
		return result, err
	}
	if err := receipts.sync(); err != nil {
		return result, err
	}
	if recovery != nil && pub.Snapshot == base {
		return Transfer{Snapshot: base}, ctx.Err()
	}
	return out.finishBundle(ctx, pub)
}

func (out *Store) finishBundle(ctx context.Context, pub publication) (Transfer, error) {
	var result Transfer
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := out.sync(); err != nil {
		return result, err
	}
	header, err := json.Marshal(pub)
	if err != nil {
		return result, err
	}
	if err := out.atomic("PUBLICATION", header); err != nil {
		return result, err
	}
	if err := out.sync(); err != nil {
		return result, err
	}
	result.Snapshot, result.Revisions = pub.Snapshot, 1
	entries, err := os.ReadDir(out.dir)
	if err != nil {
		return result, err
	}
	for _, ent := range entries {
		info, err := ent.Info()
		if err != nil {
			return result, err
		}
		result.Bytes += info.Size()
		result.Objects++
	}
	return result, nil
}
