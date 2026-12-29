package linkserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A replica learns of other replicas' uploads by re-reading refs. Reading
// every repository's refs each time costs one request per repository per
// refresh: 2,000 a second for 20,000 repositories at the default 10 s.
//
// So every change to a repository's refs also writes a small marker object
// under logPrefix naming the repository. A refresh lists the markers and
// re-reads only the repositories named by markers it has not seen. Every
// repository is still re-read at open and every Options.FullRefresh: that
// covers a marker that failed to write, one trimmed before this replica
// listed it, and replicas older than v2.16 that write none.

// logPrefix holds the change markers. slug never produces "~log" from a
// name git or a URL gives, and Put refuses a repository that would.
const logPrefix = "~log/"

// logKeep is how long a marker is kept. A replica that was away longer
// starts with a full refresh anyway.
const logKeep = time.Hour

const defaultFullRefresh = 10 * time.Minute

// note records that a repository's refs changed. A marker that cannot be
// written is not an error for the caller: the next full refresh finds the
// change.
func (s *Store) note(ctx context.Context, sl string) {
	var r [6]byte
	_, _ = rand.Read(r[:])
	key := fmt.Sprintf("%s%013d-%s", logPrefix, time.Now().UnixMilli(), hex.EncodeToString(r[:]))
	if s.blob.Put(ctx, key, []byte(sl)) == nil {
		s.logMu.Lock()
		s.logSeen[key] = true // this replica already has the change
		s.logMu.Unlock()
	}
}

// Refresh re-reads every repository's refs from the backend, sixty-four at a
// time. Unchanged refs cost a conditional read; cached bundles no ref
// points at any more are dropped.
func (s *Store) Refresh(ctx context.Context) error {
	keys, err := s.blob.List(ctx, "")
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var slugs []string
	for _, k := range keys {
		if !strings.HasSuffix(k, "/refs.json") || strings.Count(k, "/") != 1 {
			continue
		}
		sl := strings.TrimSuffix(k, "/refs.json")
		seen[sl] = true
		slugs = append(slugs, sl)
	}
	if err := s.reread(ctx, slugs); err != nil {
		return err
	}
	// One that was not listed is gone, or was uploaded since the listing.
	var unlisted []string
	s.mu.RLock()
	for sl := range s.repos {
		if !seen[sl] {
			unlisted = append(unlisted, sl)
		}
	}
	s.mu.RUnlock()
	s.badRefs.Range(func(sl, _ any) bool {
		if !seen[sl.(string)] {
			unlisted = append(unlisted, sl.(string))
		}
		return true
	})
	if err := s.reread(ctx, unlisted); err != nil {
		return err
	}
	s.logMu.Lock()
	s.lastFull = time.Now()
	s.logMu.Unlock()
	return nil
}

// reread reads the refs of the named repositories and updates the catalog.
// A repository whose refs are gone is removed from it. Each is read and
// replaced under lockRefs: an upload of this process between the two would
// be undone, for as long as nothing else changes the repository.
func (s *Store) reread(ctx context.Context, slugs []string) error {
	sem := make(chan struct{}, 64)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	for _, sl := range slugs {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(sl string) {
			defer func() { <-sem; wg.Done() }()
			if err := s.rereadOne(ctx, sl); err != nil {
				mu.Lock()
				if first == nil {
					first = err
				}
				mu.Unlock()
			}
		}(sl)
	}
	wg.Wait()
	if first == nil {
		first = ctx.Err()
	}
	return first
}

func (s *Store) rereadOne(ctx context.Context, sl string) error {
	defer s.lockRefs(sl)()
	tag := ""
	old := s.entry(sl)
	if old != nil {
		tag = old.etag
	}
	data, etag, err := s.blob.Get(ctx, refsKey(sl), tag)
	switch {
	case errors.Is(err, ErrNotModified):
		return nil
	case errors.Is(err, ErrNotFound):
		s.badRefs.Delete(sl)
		if old == nil {
			return nil
		}
		if err := s.present(ctx); err != nil {
			return err // not the repository is gone, but the storage
		}
		s.mu.Lock()
		s.dropEntryLocked(sl)
		s.mu.Unlock()
		return nil
	case err != nil:
		return err
	}
	r, ok := parseRefs(data)
	if ok {
		s.badRefs.Delete(sl)
		s.catalogue(sl, r, etag)
		return nil
	}
	s.noteDamaged(refsKey(sl))
	if old == nil {
		s.badRefs.Store(sl, true) // else it is answered from as it was
	}
	return nil
}

// RefreshChanges re-reads the repositories named by change markers this
// replica has not seen, and deletes markers older than logKeep.
func (s *Store) RefreshChanges(ctx context.Context) error {
	keys, err := s.blob.List(ctx, logPrefix)
	if err != nil {
		return err
	}
	s.logMu.Lock()
	var fresh []string
	listed := map[string]bool{}
	for _, k := range keys {
		listed[k] = true
		if !s.logSeen[k] {
			fresh = append(fresh, k)
		}
	}
	for k := range s.logSeen {
		if !listed[k] {
			delete(s.logSeen, k) // trimmed
		}
	}
	s.logMu.Unlock()

	changed := map[string]bool{}
	var read []string
	for _, k := range fresh {
		data, _, err := s.blob.Get(ctx, k, "")
		if errors.Is(err, ErrNotFound) {
			continue // trimmed by another replica between the list and the read
		}
		if err != nil {
			return err
		}
		if sl := strings.TrimSpace(string(data)); sl != "" && !strings.ContainsAny(sl, "/\\") {
			changed[sl] = true
		}
		read = append(read, k)
	}
	slugs := make([]string, 0, len(changed))
	for sl := range changed {
		slugs = append(slugs, sl)
	}
	if err := s.reread(ctx, slugs); err != nil {
		return err
	}
	// Seen only once the repositories were re-read, so a failed read is
	// tried again at the next refresh.
	s.logMu.Lock()
	for _, k := range read {
		s.logSeen[k] = true
	}
	s.logMu.Unlock()

	cutoff := time.Now().Add(-logKeep).UnixMilli()
	for _, k := range keys {
		stamp, _, _ := strings.Cut(strings.TrimPrefix(k, logPrefix), "-")
		if ms, err := strconv.ParseInt(stamp, 10, 64); err == nil && ms < cutoff {
			_ = s.blob.Delete(ctx, k)
		}
	}
	return nil
}

// Run warms the index, then every interval reads the changes other
// replicas made (and warms what changed) until ctx ends; every
// Options.FullRefresh, and after a failed read of the changes, it re-reads
// every repository instead. Errors are passed to onErr (a log) and the next
// tick retries.
func (s *Store) Run(ctx context.Context, every time.Duration, onErr func(error)) {
	if every <= 0 {
		s.Warm(ctx)
		return
	}
	// Keep refreshing other replicas' refs while a large old store heals.
	wake := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
				s.repairPending(ctx)
			}
		}
	}()
	defer func() { <-done }()
	warm := func() {
		s.warmSummaries(ctx)
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	warm()
	full := s.fullEvery
	if full <= 0 {
		full = defaultFullRefresh
	}
	t := time.NewTicker(every)
	defer t.Stop()
	needFull := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.logMu.Lock()
			due := needFull || time.Since(s.lastFull) >= full
			s.logMu.Unlock()
			var err error
			if due {
				err = s.Refresh(ctx)
				needFull = err != nil
			} else if err = s.RefreshChanges(ctx); err != nil {
				needFull = true
			}
			if err != nil && onErr != nil && ctx.Err() == nil {
				onErr(err)
			}
			warm()
		}
	}
}
