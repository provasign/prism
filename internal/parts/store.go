// Package parts implements a local, immutable, structural code index.
package parts

import (
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Older stores may contain unscreened history. Never mix it into a new replica.
const format = 4

// A snapshot's identity is the digest of its complete manifest, including
// its parent. Readers resolve CURRENT just once and pin that immutable ID.
type Manifest struct {
	Analyzers string `json:",omitempty"`
	// Incomplete names the analyzers that did not finish: their language has
	// parsed links only. Partial ones finished without some of the types.
	Incomplete, Partial                   []string `json:",omitempty"`
	Format                                int
	Engine, Repository, Parent, Inventory string
	Policy                                string
	Settings                              string `json:",omitempty"`
	Parts                                 []Part
	Java                                  *JavaSnapshot   `json:",omitempty"`
	Native                                *NativeSnapshot `json:",omitempty"`
}
type Part struct {
	Name, Facts, Links       string
	Text, Grams              string
	Files, Symbols, Edges    int
	Declarations, References filter
	Routing                  string `json:",omitempty"`
}
type Store struct {
	dir  string
	view *publicationView // nil on ordinary builder and local sync stores
}

func digest(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }
func valid(key string) bool {
	if len(key) != 64 || strings.ToLower(key) != key {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil
}

// Open resolves the path without creating a store.
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("an explicit store directory is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// Resolve existing symlinks even if the final directory is absent.
	cur := abs
	for {
		_, err = os.Lstat(cur)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) || cur == filepath.Dir(cur) {
			return nil, err
		}
		cur = filepath.Dir(cur)
	}
	base, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return nil, err
	}
	suffix, err := filepath.Rel(cur, abs)
	if err != nil {
		return nil, err
	}
	return &Store{dir: filepath.Join(base, suffix)}, nil
}
func (s *Store) lock() (func(), error) {
	if s.view != nil && s.view.pin != "" {
		return nil, errors.New("published snapshots are read-only")
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(filepath.Join(s.dir, "LOCK")); errors.Is(err, os.ErrNotExist) {
		entries, err := os.ReadDir(s.dir)
		if err != nil {
			return nil, err
		}
		if len(entries) > 0 {
			return nil, errors.New("refusing to initialize a nonempty directory")
		}
	}
	f, err := os.OpenFile(filepath.Join(s.dir, "LOCK"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := acquireWriter(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot acquire writer lock: %w", err)
	}
	return func() { releaseWriter(f) }, nil
}

func (s *Store) head() (string, error) {
	name := "CURRENT"
	if s.view != nil {
		state, err := s.acceptance(false)
		return state.Head, err
	}
	b, err := os.ReadFile(filepath.Join(s.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	k := strings.TrimSpace(string(b))
	if !valid(k) {
		return "", errors.New("invalid CURRENT")
	}
	return k, nil
}
func (s *Store) read(k string) ([]byte, error) {
	if !valid(k) {
		return nil, fmt.Errorf("invalid object id %q", k)
	}
	if v := s.view; v != nil && k == v.pin && v.guard != nil {
		if err := v.guard(); err != nil {
			return nil, err
		}
	}
	name := k
	if s.view != nil && s.view.base != nil && s.view.reuse[k] != "" {
		// Receive rejects redundant uploads. Go directly to the parent.
		return s.view.base.read(k)
	}
	if s.view != nil && !s.view.checking {
		return s.readPublic(k)
	}
	b, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return nil, err
	}
	if digest(b) != k {
		return nil, fmt.Errorf("corrupt object %s", k)
	}
	return b, nil
}

// ErrUnindexed means that the local store has no CURRENT pointer yet.
var ErrUnindexed = errors.New("store has no published snapshot")

func (s *Store) Snapshot(key string) (string, Manifest, error) {
	return s.snapshot(key, nil)
}

func (s *Store) snapshot(key string, required map[string]bool) (string, Manifest, error) {
	var m Manifest
	if v := s.view; v != nil {
		if key != "" && key != v.pin {
			return "", m, os.ErrPermission
		}
		key = v.pin
	}
	if key == "" {
		current, err := s.head()
		if err != nil {
			return "", m, err
		}
		if current == "" {
			return "", m, ErrUnindexed
		}
		key = current
	}
	b, err := s.read(key)
	if err != nil {
		return "", m, err
	}
	if m, err = s.readManifest(b, required); err != nil {
		return "", m, err
	}
	if err := m.validateNative(); err != nil {
		return "", m, err
	}
	if m.Format != format || !valid(m.Policy) || !valid(m.Inventory) || m.Repository == "" || (m.Parent != "" && !valid(m.Parent)) {
		return "", m, errors.New("incompatible or malformed snapshot, use a new store")
	}
	for i := range m.Parts {
		if err := s.readRouting(&m.Parts[i]); err != nil {
			return "", m, err
		}
	}
	if err := checkPartDirectory(m); err != nil {
		return "", m, err
	}
	return key, m, nil
}

func (s *Store) readRouting(p *Part) error {
	if p.Routing == "" {
		return nil
	}
	route, err := s.read(p.Routing)
	if err != nil {
		return err
	}
	split := max(32, p.Symbols*4)
	if len(route) != split+max(32, p.Edges*2) || split > len(route) {
		return errors.New("malformed routing object")
	}
	p.Declarations, p.References = route[:split], route[split:]
	return nil
}

func checkPartDirectory(m Manifest) error {
	seen := map[string]bool{}
	for _, p := range m.Parts {
		// An inventory can defer loading external filters until a probe.
		routed := len(p.Declarations) != 0 && len(p.References) != 0
		if p.Routing != "" {
			routed = valid(p.Routing)
		}
		if seen[p.Name] || p.Name == "" || !valid(p.Links) || !valid(p.Facts) || !valid(p.Text) || !valid(p.Grams) || !routed {
			return errors.New("malformed part")
		}
		seen[p.Name] = true
	}
	if m.Java != nil {
		for part := range m.Java.Structural {
			if !seen[part] {
				return fmt.Errorf("unknown structural part %q", part)
			}
		}
	}
	if m.Native != nil {
		for part := range m.Native.Structural {
			if !seen[part] {
				return fmt.Errorf("unknown native part %q", part)
			}
		}
	}
	return nil
}
func (s *Store) atomic(name string, data []byte) error {
	f, err := os.CreateTemp(s.dir, ".writing-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(s.dir, name))
}
func (s *Store) put(b []byte) (string, error) {
	k := digest(b)
	if _, err := os.Stat(filepath.Join(s.dir, k)); err == nil {
		_, err = s.read(k)
		return k, err
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return k, s.atomic(k, b)
}
func (s *Store) pack(value any) (string, error) {
	var b bytes.Buffer
	z, err := flate.NewWriter(&b, flate.BestSpeed)
	if err != nil {
		return "", err
	}
	// Plaintext symbols can contain arbitrary bytes. JSON strings silently
	// replace invalid UTF-8, which changes resolver inputs on reopen.
	if err = gob.NewEncoder(z).Encode(value); err != nil {
		return "", err
	}
	if err = z.Close(); err != nil {
		return "", err
	}
	return s.put(b.Bytes())
}
func (s *Store) unpack(k string, out any) error {
	b, err := s.read(k)
	if err != nil {
		return err
	}
	if s.view != nil {
		return s.view.decode(k, b, out)
	}
	z := flate.NewReader(bytes.NewReader(b))
	defer z.Close()
	dec := gob.NewDecoder(z)
	if err = dec.Decode(out); err != nil {
		return fmt.Errorf("read %s: %w", k, err)
	}
	if err = dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("trailing data in %s", k)
	}
	return nil
}
func (s *Store) publish(m Manifest, beforeCommit func(string) error) (string, error) {
	id, err := s.putManifest(m)
	if err != nil {
		return "", err
	}
	// Ensure referenced files and the manifest have durable directory entries
	// before the single visible pointer moves.
	if err = s.sync(); err != nil {
		return "", err
	}
	prev, err := s.head()
	if err != nil {
		return "", err
	}
	if prev != m.Parent {
		return "", errors.New("stale writer")
	}
	if beforeCommit != nil {
		if err = beforeCommit(id); err != nil {
			return "", err
		}
	}
	if err = s.atomic("CURRENT", []byte(id+"\n")); err != nil {
		return "", err
	}
	return id, s.sync()
}
