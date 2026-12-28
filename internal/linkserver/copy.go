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
// meanwhile, the refs are read again. What the source itself does not have is
// reported at the end, with the rest copied.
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
		return n, fmt.Errorf("copied %d objects, but the source lacks what its refs name: %s%s", n, strings.Join(damaged, ", "), more)
	}
	return n, nil
}

func copyRepo(ctx context.Context, src, dst Blob, sl string, listed []string) (n int, missing []string, err error) {
	done := map[string]bool{}
	take := func(name string) (bool, error) {
		if done[name] {
			return true, nil
		}
		key := sl + "/" + name
		data, _, err := src.Get(ctx, key, "")
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		if err == nil {
			err = dst.Put(ctx, key, data)
		}
		if err != nil {
			return false, fmt.Errorf("%s: %w", key, err)
		}
		done[name] = true
		n++
		return true, nil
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
			// Deleted since the listing, or being deleted. What was copied of
			// it goes too, unless an earlier backup's refs still need it.
			if _, _, err := dst.Get(ctx, refsKey(sl), ""); errors.Is(err, ErrNotFound) {
				for name := range done {
					if err := dst.Delete(ctx, sl+"/"+name); err != nil {
						return n, nil, err
					}
				}
				n = 0
			}
			return n, nil, nil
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
		if !copied {
			copied = true
			for _, name := range listed {
				commit, keyed := keysOfCommit(name)
				if !keyed {
					commit = strings.TrimSuffix(name, ".json")
				}
				if _, marked := r.Removing[commit]; name != "refs.json" && !marked {
					if _, err := take(name); err != nil {
						return n, nil, err
					}
				}
			}
		}
		if !readable {
			if !known { // left by an upload that was cut short
				return n, nil, nil
			}
			// As it is, for check to report.
			return n + 1, nil, dst.Put(ctx, refsKey(sl), raw)
		}
		missing = missing[:0]
		for _, name := range r.objects() {
			ok, err := take(name)
			if err != nil {
				return n, nil, err
			}
			if !ok && strings.HasSuffix(name, ".json") { // a keyed object is made again when it is not there
				missing = append(missing, sl+"/"+name)
			}
		}
		if len(missing) > 0 && try < copyTries {
			if again, _, err := src.Get(ctx, refsKey(sl), ""); err != nil || string(again) != string(raw) {
				continue
			}
		}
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

// objects lists what refs name, by its name in the repository.
func (r *refsFile) objects() []string {
	var out []string
	seen := map[string]bool{"": true}
	add := func(sha string) {
		if seen[sha] {
			return
		}
		seen[sha] = true
		out = append(out, slug(sha)+".json")
		if d := r.Digests[sha]; d != "" {
			out = append(out, strings.TrimPrefix(keysKey("", sha, d), "/"))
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
