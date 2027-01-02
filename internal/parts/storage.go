package parts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/provasign/prism/v2/internal/parts/budget"
)

// StorageStats counts installed object reads, including repeated reads by
// graph validation. Seal hits count only the digest-only sweep.
type StorageStats struct {
	Sealed                                     bool
	Reads, HashedBytes, SealHits, SkippedBytes int64
}

const sealFile = "verified-v1"
const sealLifetime = 24 * time.Hour

type seal struct {
	Stamp   stamp
	Checked int64 // Unix seconds of last byte verification
}

type sealIndex struct {
	Repository, Policy, Snapshot string
	Objects                      map[string]seal
}

type objectChecks struct {
	repository, policy string
	sealed, scrub      bool
	before             map[string]seal
	mu                 sync.Mutex
	after              map[string]seal
	// Only active during the graph pass under the receiver lock. A real
	// digest read can also satisfy this transaction's integrity sweep.
	graphReads map[string]bool
	stats      StorageStats
}

func (db *Store) startChecks(head string, scrub bool) {
	c := db.view.storage
	c.scrub = scrub
	c.stats.Sealed = c.sealed
	if !c.sealed {
		return
	}
	c.after = make(map[string]seal)
	if scrub || head == "" {
		return
	}
	path := filepath.Join(db.dir, sealFile)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxObject+64 {
		return
	}
	b, err := os.ReadFile(path)
	var v sealIndex
	if err == nil && len(b) >= 64 && digest(b[64:]) == string(b[:64]) && json.Unmarshal(b[64:], &v) == nil &&
		v.Repository == c.repository && v.Policy == c.policy && v.Snapshot == head {
		c.before = v.Objects
	}
}

// Publish only checks made in this transaction for objects in the new head.
// No timestamp is refreshed by a hit. This cache cannot establish ownership.
func (db *Store) saveChecks(head string, refs map[string]string) error {
	c := db.view.storage
	if !c.sealed {
		return nil
	}
	for id := range c.after {
		if refs[id] == "" {
			delete(c.after, id)
		}
	}
	b, err := json.Marshal(sealIndex{c.repository, c.policy, head, c.after})
	if err != nil {
		return err
	}
	if len(b) > maxObject {
		return errors.New("verified index too large")
	}
	return db.atomic(sealFile, append([]byte(digest(b)), b...))
}

func sealedStamp(info os.FileInfo) (stamp, bool) {
	if !singleFile(info) || info.Mode().Perm()&0222 != 0 {
		return stamp{}, false
	}
	s := fileStamp(info)
	return s, s.Dev != 0 && s.Ino != 0 && s.Ctime != 0 && s.Size >= 0 && s.Size <= maxObject
}

// Only operator-provisioned immutable storage may use this shortcut.
// Ordinary stat metadata alone cannot detect silent media corruption.
func (db *Store) checkStored(id string) error {
	c := db.view.storage
	if c != nil && c.sealed && !c.scrub {
		proof, ok := c.before[id]
		now := time.Now().Unix()
		if ok && proof.Checked <= now && proof.Checked > now-int64(sealLifetime/time.Second) {
			info, err := os.Lstat(filepath.Join(db.dir, "public-"+id))
			if err == nil {
				if st, ok := sealedStamp(info); ok && st == proof.Stamp {
					c.mu.Lock()
					if _, read := c.after[id]; !read {
						c.after[id] = proof
					}
					c.stats.SealHits++
					c.stats.SkippedBytes += st.Size
					c.mu.Unlock()
					return nil
				}
			}
		}
	}
	_, err := db.read(id)
	return err
}

// All actual consumers, including offline verification, check the digest.
// Capture the file version from the descriptor that furnished those bytes.
func (db *Store) readPublic(id string) ([]byte, error) {
	path := filepath.Join(db.dir, "public-"+id)
	f, err := openPublic(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > maxObject {
		return nil, fmt.Errorf("invalid stored object %s", id)
	}
	c := db.view.storage
	if c != nil && c.sealed && c.scrub {
		if !singleFile(info) {
			return nil, fmt.Errorf("shared stored object %s", id)
		}
		if info.Mode().Perm()&0222 != 0 {
			if err := f.Chmod(info.Mode().Perm() &^ 0222); err != nil {
				return nil, err
			}
			info, err = f.Stat()
			if err != nil {
				return nil, err
			}
		}
	}
	b := make([]byte, info.Size())
	if _, err = io.ReadFull(f, b); err != nil || digest(b) != id {
		return nil, fmt.Errorf("corrupt object %s", id)
	}
	end, err := f.Stat()
	if err != nil || end.Size() != info.Size() || fileStamp(end) != fileStamp(info) {
		return nil, fmt.Errorf("stored object changed %s", id)
	}
	if c != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.stats.Reads++
		c.stats.HashedBytes += info.Size()
		if c.graphReads != nil {
			c.graphReads[id] = true
		}
		if c.after != nil {
			if version, ok := sealedStamp(end); ok {
				c.after[id] = seal{version, time.Now().Unix()}
			} else {
				delete(c.after, id)
			}
		}
	}
	return b, nil
}

// The source is a private, synced copy owned by this receiver. Link is
// create-if-absent. Never overwrite a prior pin, even after a crash or undo.
func (db *Store) installPublic(work, id string) error {
	src := filepath.Join(work, id)
	if err := os.Chmod(src, 0400); err != nil {
		return err
	}
	if err := os.Link(src, filepath.Join(db.dir, "public-"+id)); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
	} else {
		if err := os.Remove(src); err != nil {
			return err
		}
		if !db.view.storage.sealed {
			return nil
		}
	}
	_, err := db.read(id)
	return err
}

// ScrubReport covers the accepted head and optionally all its ancestors.
type ScrubReport struct {
	Snapshot           string
	Revisions, Objects int
	StorageStats
}

// Scrub rehashes accepted objects under the receiver lock. It never loads
// the seal index or changes the accepted pointer. Use Verify for semantics.
func (s *Store) Scrub(ctx context.Context, repository string, jobs int, history bool) (ScrubReport, error) {
	var report ScrubReport
	if jobs < 0 || jobs > 128 {
		return report, errors.New("jobs must be 0..128")
	}
	db, rules, err := s.authorize(repository, true)
	if err != nil {
		return report, err
	}
	unlock, err := db.lock()
	if err != nil {
		return report, err
	}
	defer unlock()
	head, err := db.head()
	if err != nil {
		return report, err
	}
	if head == "" {
		return report, ErrUnindexed
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	// A failed audit must never leave a valid shortcut behind.
	if err := db.atomic(sealFile, nil); err != nil {
		return report, err
	}
	if err := db.sync(); err != nil {
		return report, err
	}
	db.startChecks(head, true)
	report.Snapshot = head
	seen := map[string]bool{}
	var current map[string]string
	for key := head; key != ""; {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		m, refs, err := db.inventory(key, repository, rules.id)
		if err != nil {
			return report, err
		}
		if key == head {
			current = refs
		}
		var ids []string
		for id, kind := range refs {
			if !seen[id] && kind != "page" && kind != "manifest" {
				ids = append(ids, id)
			}
			seen[id] = true
		}
		if err := parallel(ctx, len(ids), jobs, func(i int) error { _, err := db.read(ids[i]); return err }); err != nil {
			return report, err
		}
		report.Revisions++
		if !history {
			break
		}
		key = m.Parent
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if err := budget.Commit(ctx); err != nil {
		return report, err
	}
	if err := db.saveChecks(head, current); err != nil {
		return report, err
	}
	report.Objects = len(seen)
	report.StorageStats = db.view.storage.stats
	return report, nil
}
