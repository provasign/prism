package linkserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// copyTries is how often a repository is read again because it changed
// while it was copied.
const copyTries = 10

// copyLooks is how often one without refs is looked at before what is there
// is copied as it is.
const copyLooks = 5

// Copy copies a store from src to dst: backup, restore, and moving it
// between backends. It returns the number of objects copied.
//
// The source may be in use. Each repository is copied as its refs were at
// one moment: they are read first and written last, and everything they name
// is copied in between. If retention or a delete took some of that
// meanwhile, the refs are read again. What the source itself does not have,
// or has damaged, is reported at the end, with the rest copied.
func Copy(ctx context.Context, src, dst Blob) (int, error) {
	keys, err := src.List(ctx, "")
	if err != nil {
		return 0, err
	}
	n := 0
	var order []string
	names := map[string][]string{}
	for _, k := range keys {
		// Change markers describe the source's recent uploads, not its content.
		if strings.HasPrefix(k, logPrefix) || strings.HasPrefix(k, probePrefix) {
			continue
		}
		sl, name, inside := strings.Cut(k, "/")
		if !inside { // not of a store, and copied all the same
			data, _, err := src.Get(ctx, k, "")
			if err == nil {
				err = dst.Put(ctx, k, data)
			}
			if err != nil && !errors.Is(err, ErrNotFound) {
				return n, fmt.Errorf("%s: %w", k, err)
			}
			n++
			continue
		}
		if names[sl] == nil {
			order = append(order, sl)
		}
		names[sl] = append(names[sl], name)
	}
	var damaged []string
	for _, sl := range order {
		c, missing, err := copyRepo(ctx, src, dst, sl, names[sl])
		n += c
		if err != nil {
			return n, err
		}
		damaged = append(damaged, missing...)
	}
	if len(damaged) > 0 {
		sort.Strings(damaged)
		more := ""
		if len(damaged) > 10 {
			damaged, more = damaged[:10], fmt.Sprintf(" and %d more", len(damaged)-10)
		}
		return n, fmt.Errorf("copied %d objects; repositories with missing or damaged refs or bundles: %s%s", n, strings.Join(damaged, ", "), more)
	}
	return n, nil
}

var errDigestMismatch = errors.New("bundle digest mismatch")

func copyRepo(ctx context.Context, src, dst Blob, sl string, listed []string) (n int, missing []string, err error) {
	done := map[string]bool{}
	discard := func() error {
		for name, created := range done {
			if created {
				if err := dst.Delete(ctx, sl+"/"+name); err != nil {
					return err
				}
			}
			delete(done, name)
		}
		n = 0
		return nil
	}
	take := func(name, digest string) (bool, error) {
		if _, ok := done[name]; ok {
			return true, nil
		}
		key := sl + "/" + name
		data, _, err := src.Get(ctx, key, "")
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		if err == nil {
			if !matchesDigest(data, digest) {
				return false, errDigestMismatch
			}
			if _, beside := besideCommit(name); beside {
				// The destination may already have a locally rebuilt index,
				// or the fingerprints of another reader of the same content.
				_, err = dst.PutIf(ctx, key, data, "")
				done[name] = err == nil
				if errors.Is(err, ErrConflict) {
					err = nil
				}
			} else {
				done[name], err = createObject(ctx, dst, key, data)
			}
		}
		if err != nil {
			return false, fmt.Errorf("%s: %w", key, err)
		}
		n++
		return true, nil
	}
	// failed ends the repository, not the copy, where dst has something else
	// under the name of an object: one of the two is damaged.
	failed := func(err error) (int, []string, error) {
		if !errors.Is(err, errDifferent) {
			return n, nil, err
		}
		said := []string{err.Error()}
		err = discard()
		return n, said, err
	}
	copied := false // what was listed
	for try := 0; ; try++ {
		raw, _, err := src.Get(ctx, refsKey(sl), "")
		known := err == nil
		if err != nil && !errors.Is(err, ErrNotFound) {
			return n, nil, fmt.Errorf("%s: %w", refsKey(sl), err)
		}
		r, readable := parseRefs(raw)
		if !known && has(listed, "refs.json") || readable && r.leaving() {
			err = discard()
			return n, nil, err
		}
		if !known && try < copyLooks {
			// Objects without refs: left by an upload that was cut short, or
			// of one that is putting back what a deletion took. That one is
			// soon done.
			if err := pause(ctx, 200*time.Millisecond); err != nil {
				return n, nil, err
			}
			continue
		}
		if known && !readable {
			return copyUnreadable(ctx, src, dst, sl, listed, raw)
		}
		if !copied {
			copied = true
			for _, name := range listed {
				// The listing can include an incomplete upload or an older
				// generation. Preserve only pre-history legacy extras.
				commit, object := objectCommit(name)
				if readable && object && (len(r.History) > 0 || r.names(commit) || strings.Contains(name, "=") || strings.HasSuffix(name, ".keys") || strings.HasSuffix(name, partsSuffix)) {
					continue
				}
				if _, marked := r.Removing[commit]; name != "refs.json" && !marked {
					if _, err := take(name, ""); err != nil {
						return failed(err)
					}
				}
			}
		}
		if !known { // left by an upload that was cut short
			return n, nil, nil
		}
		missing = missing[:0]
		for _, name := range r.objects() {
			var digest string
			if strings.HasSuffix(name, ".json") {
				sha, _ := objectCommit(name)
				digest = r.Digests[sha]
			}
			ok, err := take(name, digest)
			if errors.Is(err, errDigestMismatch) {
				missing = append(missing, fmt.Sprintf("%s (%s/%s): %v", r.Repo, sl, name, err))
				break
			}
			if err != nil {
				return failed(err)
			}
			if !ok && strings.HasSuffix(name, ".json") { // a keyed object is made again when it is not there
				missing = append(missing, sl+"/"+name)
			}
		}
		if len(missing) > 0 && try < copyTries {
			if again, _, err := src.Get(ctx, refsKey(sl), ""); err != nil || string(again) != string(raw) {
				if err := discard(); err != nil {
					return n, nil, err
				}
				copied = false
				continue
			}
		}
		if len(missing) > 0 {
			err = discard()
			return n, missing, err
		}
		r.Reclaim = nil
		r.Uploads = nil
		r.Removing = nil // what is marked was not copied
		out, err := json.MarshalIndent(r, "", "  ")
		if err == nil {
			err = dst.Put(ctx, refsKey(sl), out)
		}
		if err != nil {
			return n, nil, fmt.Errorf("%s: %w", refsKey(sl), err)
		}
		return n + 1, missing, nil
	}
}

// copyUnreadable copies a repository whose refs, raw, cannot be read, and
// reports it. Where dst has good refs it is left as it is. Elsewhere everything
// is put beside what is there, for someone to repair and for check to report.
func copyUnreadable(ctx context.Context, src, dst Blob, sl string, listed []string, raw []byte) (n int, damaged []string, err error) {
	refs := refsKey(sl)
	have, _, err := dst.Get(ctx, refs, "")
	if err != nil && !errors.Is(err, ErrNotFound) {
		return 0, nil, fmt.Errorf("%s: %w", refs, err)
	}
	if _, good := parseRefs(have); err == nil && good {
		return 0, []string{refs + " (cannot be read; the earlier copy was kept)"}, nil
	}
	for _, name := range listed {
		if name == "refs.json" {
			continue
		}
		key := sl + "/" + name
		data, _, err := src.Get(ctx, key, "")
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err == nil {
			_, err = dst.PutIf(ctx, key, data, "")
		}
		if errors.Is(err, ErrConflict) { // what is there stays
			err = nil
		}
		if err != nil {
			return n, nil, fmt.Errorf("%s: %w", key, err)
		}
		n++
	}
	if err := dst.Put(ctx, refs, raw); err != nil {
		return n, nil, fmt.Errorf("%s: %w", refs, err)
	}
	return n + 1, []string{refs + " (cannot be read; copied as it is)"}, nil
}

// objects lists what refs name, by its name in the repository.
func (r *refsFile) objects() []string {
	var out []string
	seen := map[string]bool{"": true}
	add := func(sha string) {
		if seen[sha] {
			return
		}
		seen[sha] = true
		out = append(out, strings.TrimPrefix(r.bundle("", sha), "/"))
		if d := r.Digests[sha]; d != "" {
			out = append(out, strings.TrimPrefix(keysKey("", sha, d), "/"))
			out = append(out, strings.TrimPrefix(partsKey("", sha, d), "/"))
		}
	}
	for _, sha := range r.History {
		add(sha)
	}
	for _, sha := range r.Refs {
		add(sha)
	}
	add(r.Latest)
	return out
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
