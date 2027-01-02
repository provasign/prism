package parts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"syscall"

	"github.com/provasign/prism/v2/internal/parts/budget"
	"github.com/provasign/prism/v2/internal/policy"
)

// The operator chooses a private directory per repository. Neither the
// authenticated OS identity nor the access rules come from the upload.
type access struct {
	Repository       string
	Readers, Writers []int
}

type publicationView struct {
	pin        string
	guard      func() error
	next       acceptedState
	checking   bool
	rules      exclusions
	base       *Store
	reuse      map[string]string
	priorText  map[string]Part
	javaTasks  map[string]bool
	validation *validationIndex // private, populated only during admission
	storage    *objectChecks    // writer only, never consulted by published readers
}

func (s *Store) authorize(repository string, write bool) (*Store, exclusions, error) {
	var rules exclusions
	if s.view != nil || !repositoryID.MatchString(repository) {
		return nil, rules, os.ErrPermission
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, rules, err
	}
	defer root.Close()
	b, err := root.ReadFile("access.json")
	var a struct {
		access
		Storage string
	}
	if err != nil || json.Unmarshal(b, &a) != nil || a.Repository != repository {
		return nil, rules, os.ErrPermission
	}
	allowed := a.Readers
	if write {
		allowed = a.Writers
	}
	// The local receiver requires a real POSIX identity. Windows reports -1.
	if os.Geteuid() < 0 || !slices.Contains(allowed, os.Geteuid()) {
		return nil, rules, os.ErrPermission
	}
	rules, err = readExclusions(root)
	rules.settings = policy.Along(s.dir, "", untrackedSetting)
	db := &Store{dir: filepath.Join(s.dir, "objects"), view: &publicationView{rules: rules}}
	if write {
		if a.Storage != "" && a.Storage != "strict" && a.Storage != "sealed" {
			return nil, rules, errors.New("unknown receiver storage mode")
		}
		db.view.storage = &objectChecks{sealed: a.Storage == "sealed", repository: repository, policy: rules.id}
	}
	return db, rules, err
}

// Published grants a read-only, single-snapshot view. Only ACCEPTED and
// its accepted ancestors are addressable, even by an explicit digest.
func (s *Store) Published(ctx context.Context, repository, key string) (*Store, error) {
	db, rules, err := s.authorize(repository, false)
	if err != nil {
		return nil, err
	}
	state, err := db.acceptance(false)
	id := state.Head
	if err != nil {
		return nil, err
	}
	for id != "" {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b, err := db.read(id)
		if err != nil {
			return nil, err
		}
		m, err := db.readManifest(b, nil)
		if err != nil {
			return nil, err
		}
		if m.Repository != repository || m.Policy != rules.id {
			return nil, os.ErrPermission
		}
		if key == "" || id == key {
			db.view = &publicationView{pin: id, guard: s.pinGuard(repository, rules, state.Root)}
			return db, nil
		}
		id = m.Parent
	}
	return nil, errors.New("no such accepted snapshot")
}

// Read through an OS root and copy bytes into receiver-owned storage. Never
// install a link to an uploader's inode, even when staging on the same disk.
func uploadFile(root *os.Root, name string, limit int64) ([]byte, error) {
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return nil, errors.New("missing, irregular or oversized upload file")
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) || !opened.Mode().IsRegular() {
		return nil, errors.New("upload file changed")
	}
	b, err := io.ReadAll(io.LimitReader(f, st.Size()+1))
	if err != nil || int64(len(b)) != st.Size() {
		return nil, errors.New("short or changed upload")
	}
	return b, nil
}

// Check the exact canonical root and page boundaries independently of the
// supplied filenames. A manifest cannot carry ignored JSON fields or append
// additional pages to an otherwise valid snapshot.
func (s *Store) inventory(id, repository, policy string) (Manifest, map[string]string, error) {
	var m Manifest
	b, err := s.read(id)
	if err != nil {
		return m, nil, err
	}
	var header manifestRoot
	if len(b) > maxManifest || json.Unmarshal(b, &header) != nil || header.Size > maxManifest {
		return m, nil, errors.New("invalid public manifest root")
	}
	m, err = s.readManifest(b, nil)
	if err != nil {
		return m, nil, err
	}
	if m.Format != format || m.Policy != policy || m.Repository != repository || !valid(m.Inventory) || m.Parent != "" && !valid(m.Parent) {
		return m, nil, errors.New("wrong repository, policy or manifest format")
	}
	if err := m.validateNative(); err != nil {
		return m, nil, err
	}
	if err := checkPublication(m); err != nil {
		return m, nil, err
	}
	if err := validateMetadata(m); err != nil {
		return m, nil, err
	}
	refs, err := objectKinds(&m)
	if err != nil {
		return m, nil, err
	}
	canonical, err := encodeManifest(m, func(p []byte) (string, error) {
		key := digest(p)
		if kind := refs[key]; kind != "" && kind != "page" {
			return "", errors.New("conflicting page type")
		}
		refs[key] = "page"
		return key, nil
	})
	if err != nil || canonical != id {
		return m, nil, errors.New("noncanonical public manifest")
	}
	refs[id] = "manifest"
	return m, refs, nil
}

// Receive validates a frozen copy before updating the receiver's public
// pointer. A retry must describe the exact same closure as the first attempt.
func (s *Store) Receive(ctx context.Context, dir, repository string, jobs int) (Transfer, error) {
	return s.receive(ctx, dir, repository, jobs, nil, nil, "")
}

// ReceiveWithStats reports receiver object I/O separately from upload size.
func (s *Store) ReceiveWithStats(ctx context.Context, dir, repository string, jobs int) (Transfer, StorageStats, error) {
	var stats StorageStats
	tr, err := s.receive(ctx, dir, repository, jobs, &stats, nil, "")
	return tr, stats, err
}

func (s *Store) receive(ctx context.Context, dir, repository string, jobs int, stats *StorageStats, plan *CIPlan, resetFrom string) (Transfer, error) {
	var tr Transfer
	db, _, err := s.authorize(repository, true)
	if err != nil {
		return tr, err
	}
	if jobs < 0 || jobs > 128 {
		return tr, errors.New("jobs must be 0..128")
	}
	stage, err := Open(dir)
	if err != nil {
		return tr, err
	}
	if within(s.dir, stage.dir) || within(stage.dir, s.dir) {
		return tr, errors.New("upload must be separate from receiver storage")
	}
	root, err := os.OpenRoot(stage.dir)
	if err != nil {
		return tr, err
	}
	defer root.Close()
	header, err := uploadFile(root, "PUBLICATION", 1024)
	if err != nil {
		return tr, err
	}
	var pub publication
	if canonicalJSON(header, &pub) != nil || pub.Version != 1 || pub.Repository != repository || !valid(pub.Snapshot) || pub.Parent != "" && !valid(pub.Parent) {
		return tr, errors.New("invalid publication or wrong repository")
	}
	unlock, err := db.lock()
	if err != nil {
		return tr, err
	}
	defer unlock()
	// Repeat authorization under the writer lock. The reset request is
	// supplied by this writer, never by the uploaded envelope.
	db, rules, err := s.authorize(repository, true)
	if err != nil {
		return tr, err
	}
	state, err := db.acceptance(resetFrom != "")
	if err != nil {
		return tr, err
	}
	accepted := state
	head := state.Head
	if err = state.advance(pub, resetFrom, rules); err != nil {
		return tr, err
	}
	if plan == nil {
		db.startChecks(head, false)
	}
	if stats != nil {
		defer func() { *stats = db.view.storage.stats }()
	}
	v := &publicationView{pin: pub.Snapshot, checking: true, base: db, rules: rules, next: state}
	var prior Manifest
	if pub.Parent != "" {
		prior, v.reuse, err = db.inventory(pub.Parent, repository, rules.id)
		if err != nil {
			return tr, err
		}
		v.priorText = make(map[string]Part, len(prior.Parts))
		for _, p := range prior.Parts {
			v.priorText[p.Name] = p
		}
	}
	work, err := os.MkdirTemp(s.dir, ".receiving-*")
	if err != nil {
		return tr, err
	}
	defer os.RemoveAll(work)
	tmp := &Store{dir: work, view: v}
	sent, report, err := tmp.freezeUpload(ctx, root, pub, len(header), jobs, plan != nil)
	if err != nil {
		return tr, err
	}
	m, refs, err := tmp.inventory(pub.Snapshot, repository, rules.id)
	if err != nil {
		return tr, err
	}
	// Ancestors can predate the receiver. A new offer or upload cannot.
	if m.Engine != m.currentEngine() {
		return tr, errors.New("upload requires the current engine")
	}
	if m.Parent != pub.Parent || prior.Analyzers != "" && m.Analyzers != prior.Analyzers || prior.Java != nil && m.Java == nil || prior.Native != nil && m.Native == nil {
		return tr, errors.New("invalid public history or dropped compiler model")
	}
	if m.Settings != "" && !valid(m.Settings) {
		return tr, errors.New("invalid sensitive path policy")
	}
	// The writer can notify us through a manifest-only offer or a direct
	// upload. Fence reads before returning the reset requirement, even if
	// the job never uploads another byte. Do not install the proposed head.
	if pub.Parent != "" && prior.Settings != m.Settings {
		accepted.Suspended = true
		if err := db.commitAcceptance(accepted, repository); err != nil {
			return tr, err
		}
		return tr, errors.New("sensitive paths changed, reads suspended until a fresh policy checkpoint is accepted")
	}
	if plan != nil {
		// Stop before payload validation or publication. Receive repeats the
		// complete parent and closure checks after the missing objects arrive.
		need := []string{}
		for id := range sent {
			if refs[id] != "manifest" && refs[id] != "page" {
				return tr, errors.New("CI offer must contain only the envelope, root and new pages")
			}
		}
		for id, kind := range refs {
			if old := v.reuse[id]; old != "" {
				if kind != old {
					return tr, errors.New("mistyped parent object in CI offer")
				}
			} else if !sent[id] {
				need = append(need, id)
			}
		}
		if len(need)+report.Objects > maxEntries {
			return tr, errors.New("too many objects in proposed publication")
		}
		slices.Sort(need)
		*plan = CIPlan{Repository: repository, Action: "upload", Base: pub.Parent, Policy: rules.id, Snapshot: pub.Snapshot, Need: need}
		return tr, ctx.Err()
	}
	return tmp.acceptUpload(ctx, head, prior, m, refs, sent, jobs, report)
}

// Freeze uploaded bytes under the receiver's control before inspecting the manifest.
func (tmp *Store) freezeUpload(ctx context.Context, root *os.Root, pub publication, headerSize, jobs int, offer bool) (map[string]bool, Transfer, error) {
	var tr Transfer
	entries, err := root.Open(".")
	if err != nil {
		return nil, tr, err
	}
	names, err := entries.ReadDir(maxEntries + 1)
	entries.Close()
	if err != nil || len(names) > maxEntries {
		return nil, tr, errors.New("invalid upload directory or too many files")
	}
	sent := map[string]bool{}
	var size atomic.Int64
	size.Store(int64(headerSize))
	for _, ent := range names {
		if err := ctx.Err(); err != nil {
			return nil, tr, err
		}
		id := ent.Name()
		if id == "PUBLICATION" {
			continue
		}
		if !valid(id) || sent[id] || tmp.view.reuse[id] != "" {
			return nil, tr, errors.New("unexpected object name or redundant upload")
		}
		sent[id] = true
	}
	if !sent[pub.Snapshot] {
		return nil, tr, errors.New("missing public root")
	}
	if offer && len(sent) > 1+maxManifest/minPage+1 {
		return nil, tr, errors.New("oversized CI offer")
	}
	err = parallel(ctx, len(names), min(8, jobs), func(i int) error {
		id := names[i].Name()
		if id == "PUBLICATION" {
			return nil
		}
		limit := int64(maxObject)
		if offer {
			limit = maxPage
			if id == pub.Snapshot {
				limit = maxManifest
			}
		}
		b, err := uploadFile(root, id, limit)
		if err != nil {
			return err
		}
		if size.Add(int64(len(b))) > maxBundle || digest(b) != id {
			return errors.New("oversized upload or digest mismatch")
		}
		return tmp.atomic(id, b)
	})
	if err != nil {
		return nil, tr, err
	}
	report := Transfer{Snapshot: pub.Snapshot, Objects: 1 + len(sent), Bytes: size.Load()}
	return sent, report, nil
}

// The caller holds the writer lock through validation and head installation.
func (tmp *Store) acceptUpload(ctx context.Context, head string, prior, m Manifest, refs map[string]string, sent map[string]bool, jobs int, report Transfer) (Transfer, error) {
	var tr Transfer
	v := tmp.view
	db := v.base
	if m.Java != nil {
		v.javaTasks = make(map[string]bool, len(m.Java.Targets))
		for _, t := range m.Java.Targets {
			v.javaTasks[t.Task] = true
		}
	}
	for id, kind := range refs {
		if !sent[id] && v.reuse[id] != kind {
			return tr, fmt.Errorf("missing or mistyped %s object", kind)
		}
	}
	for id := range sent {
		if refs[id] == "" {
			return tr, errors.New("unreferenced object in publication")
		}
	}
	// A lost acknowledgement can repeat a large publication. The envelope,
	// frozen uploads and exact closure were checked above. The same validated
	// head needs only a check that its installed objects are still intact.
	if head != report.Snapshot || db.validationFor(head) == nil {
		if err := tmp.checkCandidate(ctx, prior, m, refs, jobs); err != nil {
			return tr, err
		}
	}
	if head == report.Snapshot {
		ids := make([]string, 0, len(refs))
		for id := range refs {
			ids = append(ids, id)
		}
		if err := parallel(ctx, len(ids), jobs, func(i int) error { return db.checkStored(ids[i]) }); err != nil {
			return tr, err
		}
		db.saveValidation(v.validation)
		_ = db.saveChecks(head, refs)
		return report, nil
	}
	for id := range sent {
		if err := ctx.Err(); err != nil {
			return tr, err
		}
		if err := db.installPublic(tmp.dir, id); err != nil {
			return tr, err
		}
	}
	if err := db.sync(); err != nil {
		return tr, err
	}
	if err := ctx.Err(); err != nil {
		return tr, err
	}
	if err := budget.Commit(ctx); err != nil {
		return tr, err
	}
	if err := db.commitAcceptance(v.next, m.Repository); err != nil {
		return tr, err
	}
	report.Revisions = 1
	// A missing or stale acceleration file only costs a full verification.
	// Write under the lock, after publication. Readers never consult it.
	db.saveValidation(v.validation)
	_ = db.saveChecks(report.Snapshot, refs)
	return report, nil
}
