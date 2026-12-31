package linkserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// What is stored under which name, and how it is written and removed.
//
//	<place>/refs.json                 branches and commits of one repository
//	<place>/<commit>=<digest>.json    an immutable bundle (legacy: <commit>.json)
//	<place>/<commit>.<digest>.keys    its keyed object (keys.go)
//	<place>/<commit>.<digest>.parts   the fingerprints of its parts, when it
//	                                  was put together from parts (parts.go)
//
// Refs say whose a place is, and exist before anything else is written to
// it. An upload writes its objects and names them in refs last. A removal
// goes the other way: it takes the commits out of refs and marks them as
// being removed in the same compare-and-swap, deletes their objects, and
// drops the mark. So the two can cross at any point:
//
//   - A removal decides from the refs it swaps, never from the catalog in
//     memory, so it cannot take a commit that was uploaded since.
//   - A mark has an owner, and there is one for a commit at a time. The owner
//     renews it while it works, and stops when it finds it gone.
//   - An upload that finds its commit marked waits for the mark to go. One
//     that finds refs of another generation than before it wrote its objects
//     looks whether they are still there: a removal of them has ended, as
//     nothing is marked, and one that begins later fails the upload's swap.
//   - A removal that failed, or whose process died, leaves its mark. It is in
//     nobody's way once it is expired, and the next retention finishes it.

func plainChar(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_'
}

// slug is the place of a repository, unless that is another's already:
// "a/b" and "a:b" have the same.
func slug(repo string) string {
	var b strings.Builder
	for _, r := range repo {
		if plainChar(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('~')
		}
	}
	return b.String()
}

// ownSlug is the place of a repository whose slug is taken. slug never
// produces "=".
func ownSlug(repo string) string {
	sum := sha256.Sum256([]byte(repo))
	return slug(repo) + "=" + hex.EncodeToString(sum[:8])
}

func refsKey(sl string) string        { return sl + "/refs.json" }
func bundleKey(sl, sha string) string { return sl + "/" + slug(sha) + ".json" }

// Earlier stores use a quoted, shortened ETag or no digest at all.
// '=' cannot occur in a commit id, including one containing dots.
func objectKey(sl, sha, digest string) string {
	if len(digest) == sha256.Size*2 {
		return sl + "/" + slug(sha) + "=" + slug(digest) + ".json"
	}
	return bundleKey(sl, sha)
}

func (r refsFile) bundle(sl, sha string) string {
	return objectKey(sl, sha, r.Digests[sha])
}

func bundleDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func matchesDigest(data []byte, digest string) bool {
	if digest == "" {
		return true
	}
	if len(digest) == sha256.Size*2 {
		return digest == bundleDigest(data)
	}
	return digest == etagOf(data)
}

func objectCommit(name string) (string, bool) {
	if c, ok := besideCommit(name); ok {
		return c, true
	}
	base, ok := strings.CutSuffix(name, ".json")
	commit, _, _ := strings.Cut(base, "=")
	return commit, ok && name != "refs.json"
}

var errDifferent = errors.New("existing object has different content")

// Stored bundles are immutable, even when a retry finds damaged bytes.
// Report newly created objects so a failed backup can discard only its own writes.
func createObject(ctx context.Context, b Blob, key string, data []byte) (bool, error) {
	_, err := b.PutIf(ctx, key, data, "")
	if !errors.Is(err, ErrConflict) {
		return err == nil, err
	}
	have, _, err := b.Get(ctx, key, "")
	if err != nil {
		return false, err
	}
	if !bytes.Equal(have, data) {
		return false, fmt.Errorf("%s: %w", key, errDifferent)
	}
	return false, nil
}

// place is where a repository is stored, with its refs. With ErrNotFound it
// is stored nowhere, and the place is one it may take; with errBadRefs the
// refs there cannot be read, and whose they are is not known.
func (s *Store) place(ctx context.Context, repo string) (string, refsFile, error) {
	sl := slug(repo)
	r, _, err := s.readRefs(ctx, sl)
	if err == nil && r.Repo == repo || err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, errBadRefs) {
		return sl, r, err
	}
	first := err // nil: it is another's
	own := ownSlug(repo)
	r, _, err = s.readRefs(ctx, own)
	if errors.Is(err, ErrNotFound) && first != nil {
		return sl, refsFile{}, first
	}
	if err == nil && r.Repo != repo {
		err = errBadRefs
	}
	return own, r, err
}

// checkNames refuses names that would be stored as something else.
func checkNames(b *Bundle) error {
	if strings.EqualFold(slug(b.Repo)+"/", logPrefix) || b.Repo == "." || b.Repo == ".." || strings.EqualFold(b.Repo+"/", probePrefix) {
		return fmt.Errorf("bundle field repo: the name %q is reserved", b.Repo)
	}
	for _, r := range b.SHA {
		if !plainChar(r) {
			return fmt.Errorf("bundle field sha is not a commit id: %q", b.SHA)
		}
	}
	// Compared without case: the store may be a directory that does.
	if strings.EqualFold(b.SHA, "refs") {
		return fmt.Errorf("bundle field sha is not a commit id: %q", b.SHA)
	}
	return nil
}

type refsFile struct {
	Repo   string            `json:"repo"`
	Refs   map[string]string `json:"refs"`   // branch -> sha
	Latest string            `json:"latest"` // sha of the most recent upload
	// Ordered branches have been published conditionally. An older client
	// cannot subsequently move one without an expected head.
	Ordered map[string]bool `json:"ordered,omitempty"`
	// History lists uploaded commits, newest first; retention trims it.
	History []string `json:"history,omitempty"`
	// Digests holds, per commit in History, a digest of the bundle as last
	// uploaded. A commit can be uploaded again with other content (the
	// pipeline re-run with a newer Prism); the digest is how another
	// replica learns that the bundle it holds is no longer the stored one.
	Digests map[string]string `json:"digests,omitempty"`
	// Uploads reserves a commit during object writes. Concurrent uploads
	// have independent leases, even when writing identical content.
	Uploads map[string]uploadLease `json:"uploads,omitempty"`
	// Reclaim lists commits whose superseded objects need cleanup. The
	// last overlapping writer can finish work deferred by another writer.
	Reclaim map[string]bool `json:"reclaim,omitempty"`
	// Generation changes when refs are created or a commit is removed.
	// Cleaning up unreferenced objects does not invalidate branch checks.
	Generation int64 `json:"generation,omitempty"`
	// Removing marks commits (as object names spell them), or wholeRepo,
	// whose objects are being deleted.
	Removing map[string]removal `json:"removing,omitempty"`
	// Sweep is set by an upload that replaced a repository whose removal was
	// not finished: what is left of it is to be looked for.
	Sweep bool `json:"sweep,omitempty"`
}

// removal is the mark of a removal: whose it is, and the time of its last
// sign of life in Unix milliseconds, 0 when it was given up.
type removal struct {
	By string `json:"by"`
	At int64  `json:"at"`
}

func (m removal) live() bool {
	d := time.Since(time.UnixMilli(m.At))
	return d < removalLease && d > -removalLease
}

const wholeRepo = "*"

var (
	// removalLease is how long a mark counts without being renewed.
	removalLease = 5 * time.Minute
	// removalWait is how long an upload or a removal waits for another
	// removal. An upload does so with others behind it; its client sends it
	// again.
	removalWait = 3 * time.Second
)

var (
	errBadRefs = errors.New("its refs are unreadable; run prism link-server check")
	// errBusy may be tried again.
	errBusy = errors.New("being deleted at this moment; try again")
	// errMoved: refs are not this repository's any more.
	errMoved = errors.New("the repository was removed during the upload")
	// errOvertaken ends a removal that was taken for dead.
	errOvertaken = errors.New("the deletion took too long and was given up")
)

// leaving reports whether the whole repository is being removed, or a
// removal of it was given up halfway: it is not to be answered from.
func (r *refsFile) leaving() bool { _, ok := r.Removing[wholeRepo]; return ok }

// removing reports whether a live removal holds the commit.
func (r *refsFile) removing(commit string) bool {
	return r.Removing[commit].live() || r.Removing[wholeRepo].live()
}

// names reports whether refs name the commit anywhere.
func (r *refsFile) names(commit string) bool {
	if r.Latest != "" && slug(r.Latest) == commit {
		return true
	}
	for _, sha := range r.Refs {
		if slug(sha) == commit {
			return true
		}
	}
	for _, sha := range r.History {
		if slug(sha) == commit {
			return true
		}
	}
	return false
}

// lockRefs serialises everything this process does to one repository's refs
// and to its catalog entry, so that a refresh never puts back what it read
// before an upload.
func (s *Store) lockRefs(sl string) func() {
	m, _ := s.refsMu.LoadOrStore(sl, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// readRefs reads a repository's refs: ErrNotFound when it has none,
// errBadRefs, with the ETag, when they are not refs.
func (s *Store) readRefs(ctx context.Context, sl string) (refsFile, string, error) {
	data, tag, err := s.blob.Get(ctx, refsKey(sl), "")
	if err != nil {
		return refsFile{}, "", err
	}
	r, ok := parseRefs(data)
	if !ok {
		return refsFile{}, tag, fmt.Errorf("%s: %w", sl, errBadRefs)
	}
	return r, tag, nil
}

func parseRefs(data []byte) (r refsFile, ok bool) {
	ok = json.Unmarshal(data, &r) == nil && r.Repo != ""
	return r, ok
}

func (s *Store) swapRefs(ctx context.Context, sl string, r refsFile, tag string) (string, error) {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	return s.blob.PutIf(ctx, refsKey(sl), data, tag)
}

const swapAttempts = 20

func swapPause(attempt int) { time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond) }

// editRefs applies fn to a repository's refs with compare-and-swap. fn may
// run several times, each on the refs as they are; an error from it ends the
// edit with nothing written.
func (s *Store) editRefs(ctx context.Context, sl string, fn func(*refsFile) error) error {
	if err := s.editMarks(ctx, sl, fn); err != nil {
		return err
	}
	s.note(ctx, sl)
	return nil
}

// editMarks is editRefs for a change other replicas need not hear of.
func (s *Store) editMarks(ctx context.Context, sl string, fn func(*refsFile) error) error {
	defer s.lockRefs(sl)()
	for attempt := 0; ; attempt++ {
		r, tag, err := s.readRefs(ctx, sl)
		if err != nil {
			return err
		}
		if err := fn(&r); err != nil {
			return err
		}
		etag, err := s.swapRefs(ctx, sl, r, tag)
		if err == nil {
			s.catalogue(sl, r, etag)
			return nil
		}
		if !errors.Is(err, ErrConflict) || attempt >= swapAttempts {
			return err
		}
		swapPause(attempt)
	}
}

// catalogue puts refs as stored into the catalog. The caller holds lockRefs.
func (s *Store) catalogue(sl string, r refsFile, etag string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.badRefs.Delete(sl)
	if r.leaving() {
		s.dropEntryLocked(sl)
		return
	}
	s.setEntryLocked(sl, r, etag, true)
}

// Put stores a bundle and moves its branch to it. The refs update is a
// compare-and-swap, retried when another writer moved them first.
func (s *Store) Put(b Bundle) error { return s.PutContext(context.Background(), b) }

// incoming is one bundle on its way into the store.
type incoming struct {
	expected  *branchState
	id        string
	reclaim   bool
	sl, key   string
	repo, sha string
	ref       string // the branch it moves, "" for none
	data      []byte
	digest    string
	keys      string // its keyed object, "" for none
	keyed     []byte
	sm        *summary
	ix        *indexed // kept only when there is no keyed object

	// Of an upload in parts (partsstore.go): the fingerprints and their object.
	manifest *PartsManifest
	parts    string
	partsObj []byte
	limit    int64 // the size the bundle may have, 0 for any
}

// PutContext is Put with a context.
func (s *Store) PutContext(ctx context.Context, b Bundle) error {
	_, err := s.put(ctx, b, nil, nil)
	return err
}

// put stores a bundle. expected, when set, is the state its branch must
// still be in. with, when set, carries what an upload in parts adds.
func (s *Store) put(ctx context.Context, b Bundle, expected *branchState, with *incoming) (*incoming, error) {
	if b.Repo == "" || b.SHA == "" {
		return nil, errors.New("bundle needs repo and sha")
	}
	if b.Dirty {
		return nil, errors.New("bundle was exported from a tree with uncommitted changes; its sha does not describe it")
	}
	if b.Format > FormatVersion {
		return nil, fmt.Errorf("bundle format %d is newer than this server accepts (up to %d); upgrade the link server", b.Format, FormatVersion)
	}
	if err := b.validate(); err != nil {
		return nil, err
	}
	if err := checkNames(&b); err != nil {
		return nil, err
	}
	var u *incoming
	sweep := false
	for try := 0; ; try++ {
		// Whose place it is comes first: writing the bundle and then finding
		// that the refs are another repository's would replace its data.
		sl, before, err := s.claim(ctx, b.Repo, slug(b.SHA), expected)
		if err != nil {
			return nil, err
		}
		if u == nil {
			if u, err = s.prepare(ctx, sl, b, before); err != nil {
				return nil, err
			}
			u.expected = expected
			b = Bundle{Repo: b.Repo, SHA: b.SHA}
			if err := u.take(with); err != nil {
				return nil, err
			}
		}
		u.putAt(sl)
		sweep, err = s.stage(ctx, u)
		if err == nil {
			break
		}
		if expected != nil && errors.Is(err, errMoved) {
			return nil, errBranchChanged
		}
		if !errors.Is(err, errMoved) || try == 5 {
			return nil, err
		}
	}
	keep := s.keep
	if keep <= 0 && (sweep || u.reclaim) {
		keep = math.MaxInt
	}
	if keep > 0 {
		// Removed by somebody since: then there is nothing to retain.
		if _, err := s.prune(ctx, u.sl, keep, sweep); err != nil && !errors.Is(err, ErrNotFound) {
			return u, fmt.Errorf("stored, but retention failed: %w", err)
		}
	}
	return u, nil
}

// claim finds the repository's place, or takes one, and returns its refs once
// no removal holds the commit.
func (s *Store) claim(ctx context.Context, repo, commit string, expected *branchState) (string, refsFile, error) {
	for deadline := time.Now().Add(removalWait); ; {
		sl, r, err := s.place(ctx, repo)
		switch {
		case errors.Is(err, ErrNotFound):
			if expected != nil && expected.Generation != absentRepo {
				return "", r, errBranchChanged
			}
			// Not stored, or the storage is not there: a first upload to the
			// directory below a volume would start a second store.
			if err := s.present(ctx); err != nil {
				return "", r, err
			}
			if r, err = s.take(ctx, sl, repo); err == nil {
				if expected != nil {
					expected.Generation = r.Generation
				}
				return sl, r, nil
			}
			if !errors.Is(err, ErrConflict) {
				return "", r, err
			}
		case err != nil:
			return "", r, err
		case !r.removing(commit):
			return sl, r, nil
		}
		if time.Now().After(deadline) {
			return "", r, fmt.Errorf("%s is %w", repo, errBusy)
		}
		if err := pause(ctx, 50*time.Millisecond); err != nil {
			return "", r, err
		}
	}
}

// take creates a repository's refs, or fails with ErrConflict when somebody
// did. It looks again first: the lock is all that keeps this process's own
// uploads apart on a store that ignores conditional writes.
func (s *Store) take(ctx context.Context, sl, repo string) (refsFile, error) {
	defer s.lockRefs(sl)()
	if _, _, err := s.readRefs(ctx, sl); err == nil {
		return refsFile{}, ErrConflict
	} else if !errors.Is(err, ErrNotFound) {
		return refsFile{}, err
	}
	r := refsFile{Repo: repo, Refs: map[string]string{}, Generation: time.Now().UnixNano()}
	_, err := s.swapRefs(ctx, sl, r, "")
	return r, err
}

func pause(ctx context.Context, d time.Duration) error {
	if !sleep(ctx, d) {
		return ctx.Err()
	}
	return nil
}

// prepare builds the objects of an upload.
func (s *Store) prepare(ctx context.Context, sl string, b Bundle, before refsFile) (*incoming, error) {
	u := &incoming{repo: b.Repo, sha: b.SHA, ref: b.Ref}
	if b.Ref == "" && before.names(slug(b.SHA)) {
		// A detached-HEAD upload (most CI checkouts) of a commit already
		// stored from a branch keeps that branch's name: the commit is the
		// same, and answers name the branch they come from. The branch itself
		// is not moved: it is at this commit already, or at a newer one.
		if data, _, err := s.blob.Get(ctx, before.bundle(sl, b.SHA), ""); err == nil && matchesDigest(data, before.Digests[b.SHA]) {
			var prev struct {
				Ref string `json:"ref"`
			}
			if json.Unmarshal(data, &prev) == nil {
				b.Ref = prev.Ref
			}
		}
	}
	data, err := plainJSON(b)
	if err != nil {
		return nil, err
	}
	u.data = data
	ix := indexBundle(b, data)
	b.Refs, b.Defs = nil, nil // ix has them; the rest of b is small
	u.digest = ix.digest
	if obj, tab := buildKeys(ix); obj != nil {
		u.keyed, u.sm = obj, summarise(&ix.bundle, tab, "", nil)
	} else {
		u.sm, u.ix = summarise(&ix.bundle, nil, "", ix), ix
	}
	return u, nil
}

// putAt names the objects of an upload for a place.
func (u *incoming) putAt(sl string) {
	u.sl, u.key = sl, objectKey(sl, u.sha, u.digest)
	if u.keyed != nil {
		u.keys = keysKey(sl, u.sha, u.digest)
		u.sm.keys = u.keys
	}
	if u.partsObj != nil {
		u.parts = partsKey(sl, u.sha, u.digest)
	}
}

type uploadLease struct {
	Commit string `json:"commit"`
	At     int64  `json:"at"`
}

// retireUpload schedules a sweep of this commit, never a blind delete of
// its files. Another writer may have published exactly the same bytes.
func (r *refsFile) retireUpload(id string) {
	lease := r.Uploads[id]
	delete(r.Uploads, id)
	if r.Reclaim == nil {
		r.Reclaim = make(map[string]bool)
	}
	r.Reclaim[lease.Commit] = true
}

// stage reserves the commit in the same CAS domain as prune, without
// changing what a reader sees. A crashed writer eventually loses its lease.
func (s *Store) stage(ctx context.Context, u *incoming) (bool, error) {
	var id [16]byte
	_, _ = rand.Read(id[:])
	u.id = hex.EncodeToString(id[:])
	var before refsFile
	reserve := func(renew bool) error {
		return s.editMarks(ctx, u.sl, func(r *refsFile) error {
			if err := u.checkBranch(r); err != nil {
				return err
			}
			if r.Repo != u.repo || r.removing(u.sha) || renew && r.Uploads[u.id].Commit != u.sha {
				return errMoved
			}
			if r.Uploads == nil {
				r.Uploads = make(map[string]uploadLease)
			}
			r.Uploads[u.id] = uploadLease{Commit: u.sha, At: time.Now().UnixMilli()}
			if !renew {
				before = *r
			}
			return nil
		})
	}
	if err := reserve(false); err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, errMoved
		}
		return false, err
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(removalLease / 4)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				if reserve(true) != nil {
					return
				}
			}
		}
	}()
	err := s.writeObjects(ctx, u)
	close(stop)
	<-done
	var sweep bool
	if err == nil {
		sweep, err = s.publish(ctx, u, before)
	}
	if err != nil {
		// Best effort on a failed write. A lost response to the final
		// CAS must never undo a publication or remove its objects.
		cleanup := context.WithoutCancel(ctx)
		released := s.editMarks(cleanup, u.sl, func(r *refsFile) error {
			if _, ok := r.Uploads[u.id]; !ok {
				return errNothingToDo
			}
			r.retireUpload(u.id)
			return nil
		})
		if released == nil {
			_, _ = s.prune(cleanup, u.sl, math.MaxInt, false)
		}
	}
	return sweep, err
}

// writeObjects writes the bundle and its keyed object together, both before
// refs: once refs name this upload's digest, readers look for the keyed
// object. It is named by that digest, so writing it disturbs no reader of an
// earlier upload of the same commit.
func (s *Store) writeObjects(ctx context.Context, u *incoming) error {
	keyed := make(chan error, 1)
	if u.keyed == nil {
		keyed <- nil
	} else {
		// A keyed object is regenerated from this exact bundle. An older
		// layout or corrupt bytes must not block an identical retry.
		go func() { keyed <- s.blob.Put(ctx, u.keys, u.keyed) }()
	}
	_, err := createObject(ctx, s.blob, u.key, u.data)
	if kerr := <-keyed; err == nil {
		err = kerr
	}
	if err == nil && u.parts != "" {
		err = s.blob.Put(ctx, u.parts, u.partsObj)
	}
	if errors.Is(err, ErrNotFound) {
		// A deletion can run between a conditional create reporting
		// an existing bundle and our read to verify its contents.
		return errMoved
	}
	return err
}

// publish names the upload in refs and answers from it at once. before are
// the refs as they were when its objects were written. sweep says that an
// unfinished removal of the whole repository was replaced.
func (s *Store) publish(ctx context.Context, u *incoming, before refsFile) (sweep bool, err error) {
	commit := slug(u.sha)
	unlock := s.lockRefs(u.sl)
	defer func() { unlock() }()
	for attempt := 0; ; attempt++ {
		refs, tag, err := s.readRefs(ctx, u.sl)
		if errors.Is(err, ErrNotFound) || err == nil && refs.Repo != u.repo {
			return false, errMoved
		}
		if err != nil {
			return false, err
		}
		if err := u.checkBranch(&refs); err != nil {
			return false, err
		}
		held := refs.removing(commit)
		if _, ok := refs.Uploads[u.id]; !ok {
			return false, errMoved
		}
		if held || refs.Generation != before.Generation {
			if attempt >= swapAttempts {
				return false, fmt.Errorf("%s is %w", u.repo, errBusy)
			}
			// Waiting and writing can take a while: not with the lock.
			unlock()
			switch {
			case held:
				err = s.waitRemoval(ctx, u.sl, commit)
			default:
				err = s.restoreObjects(ctx, u)
			}
			unlock = s.lockRefs(u.sl)
			if err != nil {
				return false, err
			}
			if !held {
				before = refs // what was there then is there now
			}
			continue
		}
		if refs.leaving() { // a removal that died: this upload starts over
			refs = refsFile{Sweep: true}
		}
		delete(refs.Uploads, u.id)
		refs.add(u)
		etag, err := s.swapRefs(ctx, u.sl, refs, tag)
		if errors.Is(err, ErrConflict) && attempt < swapAttempts {
			swapPause(attempt)
			continue
		}
		if err != nil {
			return false, err
		}
		u.reclaim = len(refs.Reclaim) > 0
		s.answerFrom(u, refs, etag)
		s.note(ctx, u.sl)
		return refs.Sweep, nil
	}
}

// waitRemoval waits until no removal holds the commit.
func (s *Store) waitRemoval(ctx context.Context, sl, commit string) error {
	for deadline := time.Now().Add(removalWait); ; {
		r, _, err := s.readRefs(ctx, sl)
		if errors.Is(err, ErrNotFound) || err == nil && !r.removing(commit) {
			return nil
		}
		if err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s is %w", r.Repo, errBusy)
		}
		if err := pause(ctx, 50*time.Millisecond); err != nil {
			return err
		}
	}
}

// restoreObjects writes an upload's objects again if a removal took them.
func (s *Store) restoreObjects(ctx context.Context, u *incoming) error {
	for _, key := range []string{u.key, u.keys, u.parts} {
		if key == "" {
			continue
		}
		if _, err := s.blob.GetRange(ctx, key, 0, 1); errors.Is(err, ErrNotFound) {
			return s.writeObjects(ctx, u)
		} else if err != nil {
			return err
		}
	}
	return nil
}

// add names an upload in refs.
func (r *refsFile) add(u *incoming) {
	// Taking over a failed or expired removal must preserve the obligation
	// to finish it, even if the commit was already dropped from history.
	_, unfinished := r.Removing[slug(u.sha)]
	if unfinished || r.Digests[u.sha] != u.digest && r.names(slug(u.sha)) {
		if r.Reclaim == nil {
			r.Reclaim = make(map[string]bool)
		}
		r.Reclaim[u.sha] = true
	}
	delete(r.Removing, slug(u.sha)) // an expired one: its objects were written since
	r.Repo = u.repo
	if r.Refs == nil {
		r.Refs = map[string]string{}
	}
	if r.Digests == nil {
		r.Digests = map[string]string{}
	}
	if r.Generation == 0 {
		r.Generation = time.Now().UnixNano()
	}
	if u.ref != "" {
		r.Refs[u.ref] = u.sha
		if u.expected != nil {
			if r.Ordered == nil {
				r.Ordered = map[string]bool{}
			}
			r.Ordered[u.ref] = true
		}
	}
	r.Latest = u.sha
	r.History = append([]string{u.sha}, without(r.History, u.sha)...)
	r.Digests[u.sha] = u.digest
}

// answerFrom puts an upload just stored into the catalog and the key index,
// so the first query after it does not read it back. An upload of another
// branch leaves the default commit's summary alone. The bundle itself is
// kept in memory only when it has no keyed object to answer from.
func (s *Store) answerFrom(u *incoming, refs refsFile, etag string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.badRefs.Delete(u.sl)
	s.uncacheLocked(u.key)
	s.setEntryLocked(u.sl, refs, etag, u.key != defaultKey(u.sl, refs))
	if u.ix != nil {
		u.ix.used.Store(s.tick.Add(1))
		s.bundles[u.key] = u.ix
		s.cached += u.ix.size
		s.evictLocked(u.key)
	}
	if e := s.repos[u.sl]; e.cur == u.key && e.sum.Load() == nil {
		s.indexLocked(e, u.sm)
	}
}

func without(list []string, x string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}

func (s *Store) entry(sl string) *repoEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.repos[sl]
}

// refsOf returns a repository's refs from the catalog.
func (s *Store) refsOf(repo string) refsFile {
	for _, sl := range []string{slug(repo), ownSlug(repo)} {
		if e := s.entry(sl); e != nil && e.refs.Repo == repo {
			return e.refs
		}
	}
	return refsFile{}
}

// Prune deletes a repository's commits beyond the newest keep that no
// branch points at, and returns the commits it deleted. It also sweeps
// abandoned and superseded objects.
func (s *Store) Prune(ctx context.Context, repo string, keep int) ([]string, error) {
	sl, err := s.stored(ctx, repo)
	if err != nil {
		return nil, err
	}
	gone, err := s.prune(ctx, sl, keep, true)
	if errors.Is(err, ErrNotFound) { // deleted since
		err = noRepository(repo)
	}
	return gone, err
}

// PruneAll is Prune for every repository in the catalog. One that is gone,
// or being deleted, is passed over; another that fails does not keep it from
// the rest.
func (s *Store) PruneAll(ctx context.Context, keep int) (deleted map[string][]string, err error) {
	deleted = map[string][]string{}
	for _, r := range s.Repos() {
		gone, perr := s.Prune(ctx, r.Repo, keep)
		if len(gone) > 0 {
			deleted[r.Repo] = gone
		}
		if perr != nil && !errors.Is(perr, errBusy) && !errors.Is(perr, errGone) {
			err = errors.Join(err, fmt.Errorf("%s: %w", r.Repo, perr))
		}
		if ctx.Err() != nil {
			break
		}
	}
	return deleted, err
}

// errGone is a repository that is not stored.
var errGone = errors.New("no repository")

func noRepository(repo string) error { return fmt.Errorf("%w %q", errGone, repo) }

// stored is the place of a repository that is there.
func (s *Store) stored(ctx context.Context, repo string) (string, error) {
	sl, r, err := s.place(ctx, repo)
	switch {
	case errors.Is(err, ErrNotFound):
		if err := s.present(ctx); err != nil {
			return "", err
		}
		return "", noRepository(repo)
	case err != nil:
		return "", err
	case r.leaving() && r.removing(wholeRepo):
		return "", fmt.Errorf("%s is %w", repo, errBusy)
	case r.leaving():
		return "", fmt.Errorf("%w %q: its deletion was not finished; delete it again", errGone, repo)
	}
	return sl, nil
}

// remover is one removal at work: the marks it holds in a repository's refs.
type remover struct {
	keep  map[string]bool // published objects of commits being swept
	s     *Store
	sl    string
	id    string
	marks []string
	at    time.Time // when they were last renewed, by the wall clock: a
	// process that was suspended is as late as one that was slow
}

func (s *Store) newRemover(sl string) *remover {
	var id [8]byte
	_, _ = rand.Read(id[:])
	return &remover{s: s, sl: sl, id: hex.EncodeToString(id[:])}
}

func wallClock() time.Time { return time.Now().Round(0) }

// take puts its marks into refs, in the edit that takes out the commits.
func (rm *remover) take(r *refsFile, marks []string) {
	rm.mark(r, marks)
	r.Generation = rm.at.UnixNano()
}

func (rm *remover) mark(r *refsFile, marks []string) {
	rm.marks, rm.at = marks, wallClock()
	if r.Removing == nil {
		r.Removing = map[string]removal{}
	}
	for _, m := range marks {
		r.Removing[m] = removal{By: rm.id, At: rm.at.UnixMilli()}
	}
}

// renew keeps the marks from expiring. It fails when they are not there any
// more: then somebody took this removal for dead, and what it would delete
// may have been uploaded since.
func (rm *remover) renew(ctx context.Context) error {
	now := wallClock()
	err := rm.s.editMarks(ctx, rm.sl, func(r *refsFile) error {
		for _, m := range rm.marks {
			if r.Removing[m].By != rm.id {
				return errOvertaken
			}
			r.Removing[m] = removal{By: rm.id, At: now.UnixMilli()}
		}
		return nil
	})
	if errors.Is(err, ErrNotFound) {
		err = errOvertaken
	}
	if err == nil {
		rm.at = now
	}
	return err
}

// run deletes the objects whose name match accepts, and returns how many.
func (rm *remover) run(ctx context.Context, match func(name string) bool) (int, error) {
	keys, err := rm.s.blob.List(ctx, rm.sl+"/")
	if err != nil {
		return 0, err
	}
	n := 0
	for _, k := range keys {
		if !match(strings.TrimPrefix(k, rm.sl+"/")) {
			continue
		}
		if wallClock().Sub(rm.at) > removalLease/5 {
			if err := rm.renew(ctx); err != nil {
				return n, err
			}
		}
		if err := rm.s.blob.Delete(ctx, k); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// end drops the marks, or after a failure leaves them as given up.
func (rm *remover) end(ctx context.Context, failed error) error {
	err := rm.s.editMarks(ctx, rm.sl, func(r *refsFile) error {
		for _, m := range rm.marks {
			switch {
			case r.Removing[m].By != rm.id:
			case failed != nil:
				r.Removing[m] = removal{By: rm.id}
			default:
				delete(r.Removing, m)
			}
		}
		return nil
	})
	if failed != nil {
		return failed
	}
	if errors.Is(err, ErrNotFound) {
		return nil // the repository was removed meanwhile
	}
	return err
}

// commits deletes the objects of the marked commits. It goes on when the
// caller is gone: what is marked is to be removed.
func (rm *remover) commits(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx)
	of := map[string]bool{}
	for _, c := range rm.marks {
		of[c] = true
	}
	_, err := rm.run(ctx, func(name string) bool {
		c, ok := objectCommit(name)
		return ok && of[c] && !rm.keep[name]
	})
	return rm.end(ctx, err)
}

var errNothingToDo = errors.New("nothing to remove")

// Routine retention takes its work from refs. Only explicit prune and
// whole-repository recovery search the store for other abandoned objects.
func (s *Store) prune(ctx context.Context, sl string, keep int, unlisted bool) ([]string, error) {
	if keep <= 0 {
		return nil, nil
	}
	var listed []string
	if unlisted {
		var err error
		listed, err = s.blob.List(ctx, sl+"/")
		if err != nil {
			return nil, err
		}
	}
	rm := s.newRemover(sl)
	var gone []string
	err := s.editRefs(ctx, sl, func(r *refsFile) error {
		if r.leaving() {
			return ErrNotFound
		}
		active := map[string]bool{}
		expired := false
		for id, lease := range r.Uploads {
			if (removal{At: lease.At}).live() {
				active[lease.Commit] = true
			} else {
				expired = true
				r.retireUpload(id)
			}
		}
		gone = nil
		var marks []string
		for _, sha := range r.surplus(keep) {
			if active[slug(sha)] || r.removing(slug(sha)) {
				continue
			}
			gone = append(gone, sha)
			r.History = without(r.History, sha)
			delete(r.Digests, sha)
			marks = append(marks, slug(sha))
		}
		for c, m := range r.Removing {
			if !m.live() && !active[c] && !has(marks, c) {
				marks = append(marks, c)
			}
		}
		// Take the same exclusion mark as deletion, but keep every object
		// still named by these refs. Never delete directly from a writer's
		// old snapshot: another writer could have republished that digest.
		for c := range r.Reclaim {
			if active[c] || r.removing(c) {
				continue
			}
			if !has(marks, c) {
				marks = append(marks, c)
			}
			delete(r.Reclaim, c)
		}
		if len(marks) == 0 && len(listed) == 0 && !expired && !(unlisted && r.Sweep) {
			return errNothingToDo
		}
		// Recompute on every CAS retry. A racing writer either reserved
		// the commit first or will wait for our removal mark.
		rm.keep = map[string]bool{}
		for _, name := range r.objects() {
			rm.keep[name] = true
		}
		for _, k := range listed {
			name := strings.TrimPrefix(k, sl+"/")
			c, ok := objectCommit(name)
			if !ok || rm.keep[name] || active[c] || r.removing(c) || has(marks, c) {
				continue
			}
			marks = append(marks, c)
			if !r.names(c) {
				gone = append(gone, c)
			}
		}
		if len(marks) == 0 && !expired && !(unlisted && r.Sweep) {
			return errNothingToDo
		}
		if unlisted {
			r.Sweep = false
		}
		if len(gone) == 0 {
			// No published commit was removed. The CAS excludes all live
			// uploads of these commits and expired leases cannot publish.
			rm.mark(r, marks)
		} else {
			rm.take(r, marks)
		}
		return nil
	})
	if errors.Is(err, errNothingToDo) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return gone, rm.commits(ctx)
}

// surplus lists the commits beyond the newest keep. A commit a branch points
// at, and the last upload, are kept and counted.
func (r *refsFile) surplus(keep int) []string {
	pinned := map[string]bool{}
	for _, sha := range r.Refs {
		pinned[sha] = true
	}
	if r.Latest != "" {
		pinned[r.Latest] = true
	}
	var out []string
	kept := len(pinned)
	for _, sha := range r.History {
		switch {
		case pinned[sha]:
		case kept < keep:
			kept++
		default:
			out = append(out, sha)
		}
	}
	return out
}

// DeleteRepo removes everything stored for a repository.
func (s *Store) DeleteRepo(ctx context.Context, repo string) (int, error) {
	sl, _, err := s.place(ctx, repo)
	if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, errBadRefs) {
		return 0, err
	}
	rm := s.newRemover(sl)
	if err := rm.repo(ctx, repo); err != nil {
		return 0, err
	}
	ctx = context.WithoutCancel(ctx) // a repository half removed is no use to anyone
	n, err := rm.run(ctx, func(name string) bool { return name != "refs.json" })
	if err == nil {
		// refs last: until they are gone, every upload waits. The marks are
		// this removal's as of now, so nothing can have been written to them
		// and an unconditional delete is safe.
		err = rm.renew(ctx)
	}
	if err == nil {
		err = rm.dropRefs(ctx)
	}
	if err != nil {
		return n, rm.end(ctx, err)
	}
	return n + 1, nil
}

func (rm *remover) dropRefs(ctx context.Context) error {
	s := rm.s
	defer s.lockRefs(rm.sl)()
	if err := s.blob.Delete(ctx, refsKey(rm.sl)); err != nil {
		return err
	}
	s.badRefs.Delete(rm.sl)
	s.mu.Lock()
	s.dropEntryLocked(rm.sl)
	s.mu.Unlock()
	s.note(ctx, rm.sl)
	return nil
}

// repo replaces a repository's refs by a mark that it is being removed, once
// no other removal is at work in it.
func (rm *remover) repo(ctx context.Context, repo string) error {
	for deadline := time.Now().Add(removalWait); ; {
		done, err := rm.tryRepo(ctx, repo)
		if done || err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s is %w", repo, errBusy)
		}
		if err := pause(ctx, 50*time.Millisecond); err != nil {
			return err
		}
	}
}

func (rm *remover) tryRepo(ctx context.Context, repo string) (done bool, err error) {
	s := rm.s
	defer s.lockRefs(rm.sl)()
	r, tag, err := s.readRefs(ctx, rm.sl)
	switch {
	case errors.Is(err, ErrNotFound):
		keys, err := s.blob.List(ctx, rm.sl+"/")
		if err != nil {
			return false, err
		}
		if len(keys) == 0 {
			if err := s.present(ctx); err != nil {
				return false, err
			}
			return false, noRepository(repo)
		}
	case errors.Is(err, errBadRefs): // to be deleted all the same, if it is this one's
		if other, err := s.ownerByBundle(ctx, rm.sl); err != nil {
			return false, err
		} else if other != "" && other != repo {
			return false, fmt.Errorf("%w %q: its place holds uploads of %q", errGone, repo, other)
		}
	case err != nil:
		return false, err
	case r.Repo != repo:
		return false, noRepository(repo)
	}
	if r.repairActive("") {
		return false, nil
	}
	for _, m := range r.Removing {
		if m.live() {
			return false, nil
		}
	}
	gone := refsFile{Repo: repo, Refs: map[string]string{}}
	rm.take(&gone, []string{wholeRepo})
	etag, err := s.swapRefs(ctx, rm.sl, gone, tag)
	if errors.Is(err, ErrConflict) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	s.catalogue(rm.sl, gone, etag)
	s.note(ctx, rm.sl)
	return true, nil
}

// ownerByBundle is the repository a place's bundles name, for one whose refs
// do not say; "" when none can be read.
func (s *Store) ownerByBundle(ctx context.Context, sl string) (string, error) {
	keys, err := s.blob.List(ctx, sl+"/")
	if err != nil {
		return "", err
	}
	for _, k := range keys {
		if !strings.HasSuffix(k, ".json") || k == refsKey(sl) {
			continue
		}
		data, leave, err := s.readBundle(ctx, k)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return "", err
		}
		var b struct {
			Repo string `json:"repo"`
		}
		ok := json.Unmarshal(data, &b) == nil && b.Repo != ""
		leave()
		if ok {
			return b.Repo, nil
		}
	}
	return "", nil
}

// DeleteCommit removes one commit's bundle. Branches that pointed at it
// are removed too, so answers fall back to the repository's other branches
// or its latest remaining upload.
func (s *Store) DeleteCommit(ctx context.Context, repo, sha string) error {
	sl, err := s.stored(ctx, repo)
	if err != nil {
		return err
	}
	commit := slug(sha)
	if commit != sha {
		return fmt.Errorf("invalid commit %q", sha)
	}
	if err := s.waitRemoval(ctx, sl, commit); err != nil {
		return err
	}
	missing := false
	current, _, err := s.readRefs(ctx, sl)
	if errors.Is(err, ErrNotFound) {
		return noRepository(repo)
	}
	if err != nil {
		return err
	}
	if _, err := s.blob.GetRange(ctx, current.bundle(sl, sha), 0, 1); errors.Is(err, ErrNotFound) {
		missing = true // refs may still name it: then this is how to put them right
	} else if err != nil {
		return err
	}
	rm := s.newRemover(sl)
	if err := s.editRefs(ctx, sl, func(r *refsFile) error {
		if r.Repo != repo || r.leaving() || missing && !r.names(commit) || strings.EqualFold(sha, "refs") {
			return fmt.Errorf("no commit %s in %q", sha, repo)
		}
		if r.removing(commit) || r.repairActive(commit) {
			return fmt.Errorf("%s is %w", repo, errBusy)
		}
		for ref, v := range r.Refs {
			if v == sha {
				delete(r.Refs, ref)
				delete(r.Ordered, ref)
			}
		}
		r.History = without(r.History, sha)
		delete(r.Digests, sha)
		delete(r.Reclaim, commit)
		if r.Latest == sha {
			r.Latest = ""
			if len(r.History) > 0 {
				r.Latest = r.History[0]
			}
		}
		rm.take(r, []string{commit})
		return nil
	}); err != nil {
		if errors.Is(err, ErrNotFound) {
			err = noRepository(repo)
		}
		return err
	}
	return rm.commits(ctx)
}
