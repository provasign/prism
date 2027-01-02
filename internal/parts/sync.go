package parts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// v1 Java target objects could carry bytecode. They remain readable locally
// for upgrades, but cannot seed, extend or serve as the base of a replica.
func checkPublication(m Manifest) error {
	name := strings.TrimSuffix(m.Engine, typedEngine)
	if m.Java != nil && name != javaEngine && name != previousEngine753+";javac-calls/v2" && name != previousEngine757+";javac-calls/v2" {
		return errors.New("legacy Java snapshot may contain bytecode, reindex and seed a fresh replica with -checkpoint")
	}
	return nil
}

// Gob ordinarily ignores fields unknown to the destination type. Inspect
// the legacy Classes field explicitly before copying even the first object.
func (s *Store) checkJavaPublication(t JavaTarget) error {
	var probe struct {
		Task, Input, Surface string
		Classes              []struct {
			Name  string
			Bytes []byte
		}
	}
	if err := s.unpack(t.Object, &probe); err != nil {
		return err
	}
	if len(probe.Classes) != 0 || probe.Task != t.Task || probe.Input != t.Input || probe.Surface != t.Surface {
		return errors.New("refusing to publish bytecode or inconsistent Java evidence")
	}
	return nil
}

// The other compiler adapters emit exactly the JSON encoding of nativeEvidence.
// Reject extra fields, duplicate keys and trailing bytes before transferring it.
func (s *Store) checkNativePublication(t NativeTarget) error {
	raw, err := s.read(t.Object)
	if err != nil {
		return err
	}
	var evidence nativeEvidence
	if err := json.Unmarshal(raw, &evidence); err != nil || evidence.Input != t.Input {
		return errors.New("invalid native compiler evidence")
	}
	expected, err := json.Marshal(evidence)
	if err != nil || !bytes.Equal(raw, expected) {
		return errors.New("unexpected data in native compiler evidence")
	}
	return nil
}

type Transfer struct {
	Snapshot           string
	Revisions, Objects int
	Bytes              int64
	// Pages reconstructed entirely from the replica's previous flat manifest.
	LocalPages int `json:",omitempty"`
}

// Sync copies only missing immutable objects, from the receiver's last
// revision through the selected head. A receiver can never be rolled back
// or silently switched to a divergent history. No network service is used.
func (s *Store) Sync(ctx context.Context, dest *Store, key string) (Transfer, error) {
	return s.replicate(ctx, dest, key, false)
}

// Checkpoint seeds an empty replica with the objects of one revision.
// The snapshot keeps its original identity, including its parent digest.
// Use Sync for later fast-forwards. A retry at the same head is a no-op.
func (s *Store) Checkpoint(ctx context.Context, dest *Store, key string) (Transfer, error) {
	return s.replicate(ctx, dest, key, true)
}

func (s *Store) replicate(ctx context.Context, dest *Store, key string, checkpoint bool) (Transfer, error) {
	var result Transfer
	if s.view != nil {
		return result, errors.New("sync requires a local source store")
	}
	key, m, err := s.Snapshot(key)
	if err != nil {
		return result, err
	}
	if err := checkPublication(m); err != nil {
		return result, err
	}
	if within(s.dir, dest.dir) || within(dest.dir, s.dir) || within(m.Repository, dest.dir) || within(dest.dir, m.Repository) {
		return result, errors.New("replica must be separate from the source tree and primary store")
	}
	unlock, err := dest.lock()
	if err != nil {
		return result, err
	}
	defer unlock()
	base, err := dest.head()
	if err != nil {
		return result, err
	}
	if base != "" {
		_, prior, err := dest.Snapshot(base)
		if err != nil {
			return result, err
		}
		if err := checkPublication(prior); err != nil {
			return result, err
		}
		if prior.Policy != m.Policy {
			return result, errors.New("replica screening policy changed, seed a fresh replica with -checkpoint")
		}
	}
	result.Snapshot = key
	if key == base {
		return result, nil
	}
	if checkpoint && base != "" {
		return result, errors.New("checkpoint requires an empty replica, use sync to fast-forward")
	}
	required := map[string]bool{}
	checkedJava := map[JavaTarget]bool{}
	checkedNative := map[string]string{}
	for id := key; id != base; {
		if id == "" {
			return result, errors.New("replica has divergent history or is newer than the requested snapshot")
		}
		if err = ctx.Err(); err != nil {
			return result, err
		}
		_, snapshot, err := s.snapshot(id, required)
		if err != nil {
			return result, err
		}
		if err := checkPublication(snapshot); err != nil {
			return result, err
		}
		if snapshot.Policy != m.Policy {
			return result, errors.New("exclusions changed across history, seed a fresh replica with -checkpoint")
		}
		result.Revisions++
		required[id] = true
		if n := snapshot.Native; n != nil {
			if n.LocalObject != "" {
				required[n.LocalObject] = true
			}
			for _, t := range n.Targets {
				if checkedNative[t.Object] != t.Input {
					if err := s.checkNativePublication(t); err != nil {
						return result, err
					}
					checkedNative[t.Object] = t.Input
				}
				required[t.Object] = true
			}
			for _, k := range n.Structural {
				required[k] = true
			}
		}
		if j := snapshot.Java; j != nil {
			for _, t := range j.Targets {
				if !checkedJava[t] {
					if err := s.checkJavaPublication(t); err != nil {
						return result, err
					}
					checkedJava[t] = true
				}
				required[t.Object] = true
			}
			for _, k := range j.Structural {
				required[k] = true
			}
		}
		for _, p := range snapshot.Parts {
			required[p.Text] = true
			required[p.Grams] = true
			required[p.Links] = true
			required[p.Facts] = true
			if p.Routing != "" {
				required[p.Routing] = true
			}
		}
		if checkpoint {
			break
		}
		id = snapshot.Parent
	}
	return s.copyReplicaObjects(ctx, dest, key, base, required, result)
}

func (s *Store) copyReplicaObjects(ctx context.Context, dest *Store, key, base string, required map[string]bool, result Transfer) (Transfer, error) {
	var err error
	// On the first upgrade the receiver already has a complete flat
	// manifest. Derive only pages referenced by the incoming revision.
	if base != "" {
		raw, e := dest.read(base)
		if e != nil {
			return result, e
		}
		if len(raw) > inlineLimit {
			for _, page := range manifestPages(raw) {
				if err = ctx.Err(); err != nil {
					return result, err
				}
				id := digest(page)
				if !required[id] {
					continue
				}
				if _, e = dest.put(page); e != nil {
					return result, e
				}
				delete(required, id)
				result.LocalPages++
			}
		}
	}
	for id := range required {
		if err = ctx.Err(); err != nil {
			return result, err
		}
		if _, err = os.Stat(filepath.Join(dest.dir, id)); err == nil {
			if _, err = dest.read(id); err != nil {
				return result, err
			}
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return result, err
		}
		bytes, err := s.read(id)
		if err != nil {
			return result, err
		}
		if _, err = dest.put(bytes); err != nil {
			return result, err
		}
		result.Objects++
		result.Bytes += int64(len(bytes))
	}
	if err = dest.sync(); err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	if err = dest.atomic("CURRENT", []byte(key+"\n")); err != nil {
		return result, err
	}
	return result, dest.sync()
}
