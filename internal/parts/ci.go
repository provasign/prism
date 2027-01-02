package parts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/provasign/grove/pkg/backend"
	"github.com/provasign/prism/v2/internal/parts/budget"
)

// CIBase is a receiver's public inventory, sufficient to omit existing
// objects after losing the private checkpoint. It contains no builder state.
type CIBase struct {
	Snapshot string
	Manifest Manifest
}

// CIBase exports the current authorized public manifest without expanding
// its external routing filters. The returned digest pins this observation.
func (s *Store) CIBase(ctx context.Context, repository string) (CIBase, error) {
	db, err := s.Published(ctx, repository, "")
	if err != nil {
		return CIBase{}, err
	}
	id := db.view.pin
	raw, err := db.read(id)
	if err != nil {
		return CIBase{}, err
	}
	m, err := db.readManifest(raw, nil)
	if err != nil {
		return CIBase{}, err
	}
	return CIBase{id, m}, nil
}

func (c *CIBase) inventory(repository, base string, reused map[string]bool) error {
	m := c.Manifest
	if !valid(base) || c.Snapshot != base || m.Repository != repository || m.Format != format {
		return errors.New("wrong CI recovery repository or snapshot")
	}
	id, err := encodeManifest(m, func(data []byte) (string, error) {
		key := digest(data)
		reused[key] = true
		return key, nil
	})
	if err != nil || id != base {
		return errors.New("CI recovery manifest does not match the accepted snapshot")
	}
	m.Parts = slices.Clone(m.Parts)
	// visitObjects rewrites references in place. Keep the public inventory
	// safe for callers sharing it across concurrent recovery jobs.
	if m.Java != nil {
		j := *m.Java
		j.Targets = slices.Clone(j.Targets)
		j.Structural = maps.Clone(j.Structural)
		m.Java = &j
	}
	if m.Native != nil {
		n := *m.Native
		n.Targets = slices.Clone(n.Targets)
		n.Structural = maps.Clone(n.Structural)
		m.Native = &n
	}
	refs, err := objectKinds(&m)
	if err != nil {
		return err
	}
	for id := range refs {
		reused[id] = true
	}
	return nil
}

// CIOptions selects exactly one base. Checkpoint is for an empty receiver.
// Recovery explicitly requests a clean build against an existing public base.
type CIOptions struct {
	Options
	Repository, Base string
	Checkpoint       bool
	Recovery         *CIBase
	Plan             *CIPlan
}

// CIResult.Snapshot is the public ID to cache. Index.Snapshot is private.
// Unchanged means there is no bundle to transfer.
type CIResult struct {
	Transfer
	Index     Result
	CacheKey  string
	Unchanged bool
	Offer     []string
}

const ciVersion = "ci-v1"

// Derive the previously admitted bytes from the pinned private text packs.
// A fresh checkout must still rediscover paths and hash every candidate.
// Only the exact same name, bytes and policy can skip a second content scan.
type screenedHashes struct {
	policy string
	files  map[string]string
}

func (s *Store) ciScreened(ctx context.Context, m Manifest, jobs int) (*screenedHashes, error) {
	byPart := make([]map[string]string, len(m.Parts))
	err := parallel(ctx, len(m.Parts), jobs, func(i int) error {
		var files []textFile
		if err := s.unpack(m.Parts[i].Text, &files); err != nil {
			return err
		}
		hashes := make(map[string]string, len(files))
		for _, f := range files {
			hashes[f.Path] = digest(f.Data)
		}
		byPart[i] = hashes
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := &screenedHashes{m.Policy, make(map[string]string)}
	for _, hashes := range byPart {
		maps.Copy(out.files, hashes)
	}
	return out, nil
}

// A sealed generation has no mutable CURRENT, file stamps or workspace
// records. Its receipt binds the public ID to a verified local closure.
type ciRecord struct {
	Version, Snapshot string
	Receipt           receipt
}

func ciDirectory(parent, name string) (string, error) {
	dir := filepath.Join(parent, name)
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return "", fmt.Errorf("invalid CI cache directory %s", dir)
	}
	return dir, nil
}

func (s *Store) ciRecord(repository, base string) (receipt, error) {
	var record ciRecord
	info, err := os.Lstat(s.dir)
	if err != nil || !info.IsDir() {
		return receipt{}, fmt.Errorf("missing private checkpoint for %s", base)
	}
	path := filepath.Join(s.dir, "CHECKPOINT")
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
		return receipt{}, errors.New("missing or irregular CI receipt")
	}
	b, err := os.ReadFile(path)
	if err != nil || len(b) <= 64 || digest(b[64:]) != string(b[:64]) || json.Unmarshal(b[64:], &record) != nil ||
		record.Version != ciVersion || record.Snapshot != base || record.Receipt.Repository != repository ||
		!valid(record.Receipt.Local) || !valid(record.Receipt.Policy) || record.Receipt.Objects == nil {
		return receipt{}, errors.New("damaged or incompatible private CI checkpoint")
	}
	return record.Receipt, nil
}

// Prefer hard links inside the private cache. All later writes replace
// directory entries atomically. Fall back to copying on volumes without links.
func ciLink(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("irregular CI object %s", filepath.Base(src))
	}
	if err := os.Link(src, dst); err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}

// ciCopy transfers one revision only. Hash the immutable closure on restore,
// even for an unchanged checkout. Optional accelerators validate themselves.
func (s *Store) ciCopy(ctx context.Context, dst *Store, r receipt, restore bool, jobs int) error {
	required := map[string]bool{r.Local: true}
	_, m, err := s.snapshot(r.Local, required)
	if err != nil {
		return err
	}
	expected := backend.Version
	if m.Java != nil {
		expected = javaEngine
	}
	if m.Native != nil {
		expected += typedEngine
	}
	// Restore the last screened generation solely as a publication parent.
	// The writer must rebuild it from source with the original model kinds.
	suffix := strings.TrimPrefix(expected, backend.Version)
	upgrade := restore && (m.Engine == previousEngine753+suffix || m.Engine == previousEngine757+suffix)
	if (!upgrade && m.Engine != expected) || !filepath.IsAbs(m.Repository) || m.Policy != r.Policy {
		return errors.New("incompatible CI checkpoint engine, repository or policy")
	}
	refs, err := objectKinds(&m)
	if err != nil {
		return err
	}
	if len(refs) != len(r.Objects) {
		return errors.New("incomplete CI receipt")
	}
	for id := range refs {
		if !valid(r.Objects[id]) {
			return errors.New("invalid CI object translation")
		}
		required[id] = true
	}
	ids := make([]string, 0, len(required))
	for id := range required {
		ids = append(ids, id)
	}
	if err := parallel(ctx, len(ids), min(jobs, 8), func(i int) error {
		id := ids[i]
		if err := ciLink(filepath.Join(s.dir, id), filepath.Join(dst.dir, id)); err != nil {
			return err
		}
		if restore {
			_, err := dst.read(id)
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	if upgrade {
		return ctx.Err()
	}
	// Compiled classes and resolver projections stay inside the private
	// boundary. A missing optional entry costs recomputation only.
	optional := func(name string) { _ = ciLink(filepath.Join(s.dir, name), filepath.Join(dst.dir, name)) }
	optional(resolverFile)
	for _, p := range m.Parts {
		optional(pagePrefix + p.Facts)
	}
	if m.Java != nil {
		src := filepath.Join(s.dir, javaCacheDir)
		if st, e := os.Lstat(src); e == nil && st.IsDir() && dst.javaCache() != nil {
			for _, t := range m.Java.Targets {
				optional(filepath.Join(javaCacheDir, classArchive(t.Task)))
			}
		}
	}
	return ctx.Err()
}

func (s *Store) restoreCI(ctx context.Context, work *Store, opt CIOptions) (string, error) {
	r, err := s.ciRecord(opt.Repository, opt.Base)
	if err != nil {
		return "", err
	}
	unlock, err := work.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	if err = s.ciCopy(ctx, work, r, true, opt.Jobs); err != nil {
		return "", err
	}
	receipts, err := ciDirectory(work.dir, "publication-v1")
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	if err = (&Store{dir: receipts}).atomic(opt.Base, data); err != nil {
		return "", err
	}
	return r.Local, work.atomic("CURRENT", []byte(r.Local+"\n"))
}

func (s *Store) saveCI(ctx context.Context, root, repository, public, local string, jobs int) error {
	data, err := os.ReadFile(filepath.Join(s.dir, "publication-v1", public))
	if err != nil {
		return err
	}
	var r receipt
	if json.Unmarshal(data, &r) != nil || r.Local != local || r.Repository != repository {
		return errors.New("invalid staged CI receipt")
	}
	tmp, err := os.MkdirTemp(root, ".saving-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	dest := &Store{dir: tmp}
	if err := s.ciCopy(ctx, dest, r, false, jobs); err != nil {
		return err
	}
	b, err := json.Marshal(ciRecord{ciVersion, public, r})
	if err != nil {
		return err
	}
	if err = dest.atomic("CHECKPOINT", append([]byte(digest(b)), b...)); err != nil {
		return err
	}
	if err = dest.sync(); err != nil {
		return err
	}
	if err = budget.Commit(ctx); err != nil {
		return err
	}
	target := filepath.Join(root, public)
	// Rename cannot replace an already populated generation. Identical builds
	// from two different checkout paths may legitimately have different local IDs.
	if err = os.Rename(tmp, target); err != nil {
		// Check the winner's complete closure before reporting a usable key.
		existing := &Store{dir: target}
		winner, e := existing.ciRecord(repository, public)
		if e != nil {
			return fmt.Errorf("cannot install CI checkpoint: %w", err)
		}
		verifyDir, e := os.MkdirTemp(root, ".checking-")
		if e != nil {
			return e
		}
		defer os.RemoveAll(verifyDir)
		if e = existing.ciCopy(ctx, &Store{dir: verifyDir}, winner, true, jobs); e != nil {
			return fmt.Errorf("existing CI checkpoint is damaged: %w", e)
		}
	}
	return (&Store{dir: root}).sync()
}

// CI builds in a disposable job directory. The accepted public snapshot is
// the only cache selector. Concurrent jobs never share a mutable builder head.
func (s *Store) CI(ctx context.Context, dir, out string, opt CIOptions) (CIResult, error) {
	var result CIResult
	if p := opt.Plan; p != nil {
		if opt.Checkpoint || opt.Base != "" || p.Repository != opt.Repository || !valid(p.Policy) ||
			p.Snapshot != "" || len(p.Need) != 0 ||
			!(p.Action == "checkpoint" && p.Base == "" && p.CacheKey == "" ||
				p.Action == "delta" && valid(p.Base) && p.CacheKey == filepath.Join(ciVersion, opt.Repository, p.Base)) {
			return result, errors.New("expected the initial CI plan for this repository, without -base or -checkpoint")
		}
		opt.Base = p.Base
		opt.Checkpoint = p.Action == "checkpoint"
	}
	if s.view != nil || !repositoryID.MatchString(opt.Repository) || dir == "" || out == "" ||
		opt.Checkpoint != (opt.Base == "") || opt.Base != "" && !valid(opt.Base) || opt.Checkpoint && opt.Recovery != nil {
		return result, errors.New("ci requires -repo, -repository, -to and exactly one of -checkpoint or -base PUBLIC_ID")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	dir, err := s.sourceDir(dir)
	if err != nil {
		return result, err
	}
	upload, err := Open(out)
	if err != nil {
		return result, err
	}
	if within(s.dir, upload.dir) || within(upload.dir, s.dir) || within(dir, upload.dir) || within(upload.dir, dir) {
		return result, errors.New("CI upload must be separate from private cache and checkout")
	}
	if _, err = os.Lstat(upload.dir); !errors.Is(err, os.ErrNotExist) {
		return result, errors.New("CI upload path must be new")
	}
	if err = os.MkdirAll(s.dir, 0700); err != nil {
		return result, err
	}
	for _, marker := range []string{"access.json", "ACCEPTED", "CURRENT"} {
		if _, err := os.Lstat(filepath.Join(s.dir, marker)); !errors.Is(err, os.ErrNotExist) {
			return result, errors.New("use a dedicated private CI cache, separate from the receiver and ordinary stores")
		}
	}
	version, err := ciDirectory(s.dir, ciVersion)
	if err != nil {
		return result, err
	}
	root, err := ciDirectory(version, opt.Repository)
	if err != nil {
		return result, err
	}
	tmp, err := os.MkdirTemp(root, ".building-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(tmp)
	work := &Store{dir: tmp}
	parent := ""
	if opt.Recovery != nil {
		if err := opt.Recovery.inventory(opt.Repository, opt.Base, map[string]bool{}); err != nil {
			return result, err
		}
	} else if opt.Base != "" {
		budget.Phase(ctx, "restore")
		prior := &Store{dir: filepath.Join(root, opt.Base)}
		parent, err = prior.restoreCI(ctx, work, opt)
		if err != nil {
			return result, fmt.Errorf("restore CI base %s (restore its private checkpoint or use -recover-from): %w", opt.Base, err)
		}
	}
	result.Index, err = work.index(ctx, dir, opt.Options, &parent)
	if err != nil {
		return result, err
	}
	if opt.Plan != nil {
		raw, e := work.read(result.Index.Snapshot)
		if e != nil {
			return result, e
		}
		m, e := work.readManifest(raw, nil)
		if e != nil {
			return result, e
		}
		if m.Policy != opt.Plan.Policy {
			return result, errors.New("CI screening policy differs from receiver plan")
		}
	}
	if result.Index.Snapshot == parent {
		result.Unchanged = true
		result.Snapshot = opt.Base
	} else {
		budget.Phase(ctx, "stage")
		// Keep the upload invisible until its matching private receipt is durable.
		staging, err := os.MkdirTemp(filepath.Dir(upload.dir), ".staging-")
		if err != nil {
			return result, err
		}
		defer os.RemoveAll(staging)
		bundle := filepath.Join(staging, "bundle")
		result.Transfer, err = work.stage(ctx, bundle, opt.Repository, result.Index.Snapshot, opt.Base, opt.Recovery)
		if err != nil {
			return result, err
		}
		result.Unchanged = result.Snapshot == opt.Base
		if !result.Unchanged {
			result.Offer, err = ciOffer(bundle, result.Snapshot)
			if err != nil {
				return result, err
			}
		}
		budget.Phase(ctx, "checkpoint")
		if err = work.saveCI(ctx, root, opt.Repository, result.Snapshot, result.Index.Snapshot, opt.Jobs); err != nil {
			return result, err
		}
		if err = ctx.Err(); err != nil {
			return result, err
		}
		if !result.Unchanged {
			if err = os.Rename(bundle, upload.dir); err != nil {
				return result, err
			}
		}
	}
	result.CacheKey = filepath.Join(ciVersion, opt.Repository, result.Snapshot)
	return result, nil
}
