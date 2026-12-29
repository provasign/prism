package linkserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"math"
	"strings"
	"sync"
	"time"
)

// Only identities go on the queue. A reader may outlive its snapshot and
// must never pass bundle bytes or an old catalog entry to a writer.
type repairTarget struct {
	sl, repo, sha, digest string
}

type repairJob struct {
	brokenRange bool
	delay       time.Duration
	next        time.Time
}

func (s *Store) requestRepair(key, sha string) {
	sl, _, ok := strings.Cut(key, "/")
	if !ok || sha == "" {
		return
	}
	e := s.entry(sl)
	if e == nil || !e.refs.names(sha) {
		return
	}
	d := e.refs.Digests[sha]
	if key != e.refs.bundle(sl, sha) && key != keysKey(sl, sha, d) {
		return
	}
	target := repairTarget{sl, e.refs.Repo, sha, d}
	broken := strings.HasSuffix(key, ".keys")
	for {
		old, loaded := s.repairs.LoadOrStore(target, repairJob{brokenRange: broken})
		if !loaded || !broken || old.(repairJob).brokenRange {
			return
		}
		// New evidence must not reset an existing retry deadline.
		job := old.(repairJob)
		job.brokenRange = true
		if s.repairs.CompareAndSwap(target, old, job) {
			return
		}
	}
}

// A transient failure reading a header leaves a usable in-memory summary.
// Try the header again without taking a write lease or rereading the bundle.
func (s *Store) retryHeader(ctx context.Context, e *repoEntry) {
	sha := defaultSHA(e.refs)
	t := repairTarget{e.slug, e.refs.Repo, sha, e.refs.Digests[sha]}
	if _, queued := s.repairs.Load(t); queued {
		return
	}
	kk := keysKey(t.sl, sha, t.digest)
	tab, head, err := s.keysStart(ctx, kk)
	if err == nil && head.Repo == t.repo && head.SHA == sha {
		s.installRepair(t, t.digest, summarise(head, tab, kk, nil))
	} else if err == nil || badIndex(err) {
		s.requestRepair(e.cur, sha)
	}
}

const repairWorkers = 4

// Run retries failed repairs on the first warmup after their deadline. A backlog
// should retain neither large bundles nor one goroutine per repository.
func (s *Store) repairPending(ctx context.Context) {
	if !s.repairing.CompareAndSwap(false, true) {
		return
	}
	defer s.repairing.Store(false)
	sem := make(chan struct{}, repairWorkers)
	var wg sync.WaitGroup
	s.repairs.Range(func(k, value any) bool {
		job := value.(repairJob)
		if time.Now().Before(job.next) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			t := k.(repairTarget)
			err := s.repairIndex(ctx, t, job.brokenRange)
			switch {
			case err == nil, errors.Is(err, errNothingToDo):
				s.repairs.CompareAndDelete(t, job)
			case !errors.Is(err, errBusy) && ctx.Err() == nil:
				s.deferRepair(t, err)
			}
		}()
		return true
	})
	wg.Wait()
}

func (s *Store) deferRepair(t repairTarget, err error) {
	for {
		old, ok := s.repairs.Load(t)
		if !ok {
			return
		}
		job := old.(repairJob)
		first := job.delay == 0
		job.delay = min(time.Hour, max(30*time.Second, 2*job.delay))
		job.next = time.Now().Add(job.delay)
		if s.repairs.CompareAndSwap(t, old, job) {
			if first && s.Log != nil {
				s.Log.Warn("could not repair search index", "repo", t.repo, "commit", t.sha, "err", err, "retryAfter", job.delay)
			}
			return
		}
	}
}

const repairPrefix = "keys-"

// Repair reservations live in the same CAS as uploads. Unlike an upload,
// a repair must never recreate files after an explicit deletion.
func (r *refsFile) repairActive(commit string) bool {
	for id, l := range r.Uploads {
		if strings.HasPrefix(id, repairPrefix) && (commit == "" || l.Commit == commit) && (removal{At: l.At}).live() {
			return true
		}
	}
	return false
}

func (t repairTarget) current(r *refsFile) bool {
	return !r.leaving() && r.Repo == t.repo && r.names(t.sha) && r.Digests[t.sha] == t.digest
}

func (s *Store) repairIndex(parent context.Context, t repairTarget, brokenRange bool) error {
	// Leave ample time for the release. A killed worker expires just like
	// a killed upload, and retention can then reclaim its unused objects.
	ctx, cancel := context.WithTimeout(parent, removalLease/2)
	defer cancel()
	// Another replica may already have completed this job. A valid header
	// alone is insufficient if a query failed to decode a later range.
	if !brokenRange && t.digest != "" {
		kk := keysKey(t.sl, t.sha, t.digest)
		tab, head, err := s.keysStart(ctx, kk)
		if err != nil && !badIndex(err) {
			return err
		}
		if err == nil && head.Repo == t.repo && head.SHA == t.sha {
			s.installRepair(t, t.digest, summarise(head, tab, kk, nil))
			return nil
		}
	}
	id := repairPrefix + rand.Text()
	err := s.editMarks(ctx, t.sl, func(r *refsFile) error {
		if !t.current(r) {
			return errNothingToDo
		}
		if r.removing(t.sha) || r.repairActive(t.sha) {
			return errBusy
		}
		if r.Uploads == nil {
			r.Uploads = make(map[string]uploadLease)
		}
		r.Uploads[id] = uploadLease{Commit: t.sha, At: time.Now().UnixMilli()}
		return nil
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, errNothingToDo) {
		// A peer may have supplied a legacy digest or replaced the commit.
		if err := s.rereadOne(ctx, t.sl); err != nil {
			return err
		}
		return errNothingToDo
	}
	if err != nil {
		return err
	}

	sm, digest, buildErr := s.rebuildIndex(ctx, t)
	cleanup, stop := context.WithTimeout(context.WithoutCancel(parent), 30*time.Second)
	defer stop()
	var pending, current bool
	err = s.editMarks(cleanup, t.sl, func(r *refsFile) error {
		if _, ok := r.Uploads[id]; !ok {
			return errNothingToDo
		}
		current = t.current(r)
		if !current || (buildErr != nil && t.digest == "" && digest != "") {
			// A replacement won, or a legacy write lost its reply before
			// the digest was recorded. Sweep only unreferenced objects.
			r.retireUpload(id)
		} else {
			delete(r.Uploads, id)
			if buildErr == nil && t.digest == "" {
				if r.Digests == nil {
					r.Digests = make(map[string]string)
				}
				r.Digests[t.sha] = digest
			}
		}
		pending = r.Reclaim[t.sha]
		return nil
	})
	if err != nil {
		return err
	}
	if pending {
		if _, err := s.prune(cleanup, t.sl, math.MaxInt, false); err != nil {
			return err
		}
	}
	if !current {
		return errNothingToDo
	}
	if buildErr != nil {
		return buildErr
	}
	s.installRepair(t, digest, sm)
	return nil
}

func (s *Store) rebuildIndex(ctx context.Context, t repairTarget) (*summary, string, error) {
	key := objectKey(t.sl, t.sha, t.digest)
	data, leave, err := s.readBundle(ctx, key)
	if err != nil {
		return nil, "", err
	}
	defer leave()
	ix := parseBundle(data)
	if ix == nil || ix.bundle.Repo != t.repo || ix.bundle.SHA != t.sha || !matchesDigest(data, t.digest) {
		return nil, "", errNotABundle
	}
	digest := t.digest
	if digest == "" {
		// A full digest would change the JSON path. Use the legacy quoted
		// ETag so old bundles stay exactly where they were.
		digest = etagOf(data)
	}
	obj, tab := buildKeys(ix)
	if obj == nil {
		return nil, "", errNothingToDo // offsets do not fit the index format
	}
	kk := keysKey(t.sl, t.sha, digest)
	// A peer or an identical upload may already have repaired the object.
	old, _, err := s.blob.Get(ctx, kk, "")
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, "", err
	}
	if !bytes.Equal(old, obj) {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if err := s.blob.Put(ctx, kk, obj); err != nil {
			return nil, digest, err
		}
	}
	return summarise(&ix.bundle, tab, kk, nil), digest, nil
}

func (s *Store) installRepair(t repairTarget, digest string, sm *summary) {
	// Bad ranges may already be cached, including on non-default branches.
	s.ranges.mu.Lock()
	for k, item := range s.ranges.items {
		if strings.HasPrefix(k, sm.keys+"@") {
			delete(s.ranges.items, k)
			s.ranges.size -= len(item.data)
		}
	}
	s.ranges.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.repos[t.sl]
	if e == nil || e.refs.Repo != t.repo || e.refs.Digests[t.sha] != digest {
		return
	}
	s.uncacheLocked(e.refs.bundle(t.sl, t.sha))
	if defaultSHA(e.refs) == t.sha {
		if old := e.sum.Load(); old != nil {
			s.unindexLocked(old, e.id)
		}
		s.indexLocked(e, sm)
	}
}
