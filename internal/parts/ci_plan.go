package parts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// CIPlan either selects a checkpoint for the builder or names the exact
// remaining payloads for one offered manifest. It never grants publication.
type CIPlan struct {
	Repository, Policy, Action, Base string
	CacheKey                         string `json:",omitempty"`
	Snapshot                         string `json:",omitempty"`
	Need                             []string
}

// CIPlan requires a publisher grant. An empty offer obtains the current
// base. A nonempty one must contain only the files named by CIResult.Offer.
func (s *Store) CIPlan(ctx context.Context, repository, offer string) (CIPlan, error) {
	var p CIPlan
	if offer != "" {
		_, err := s.receive(ctx, offer, repository, 4, nil, &p, "")
		return p, err
	}
	db, rules, err := s.authorize(repository, true)
	if err != nil {
		return p, err
	}
	if err := ctx.Err(); err != nil {
		return p, err
	}
	unlock, err := db.lock()
	if err != nil {
		return p, err
	}
	defer unlock()
	head, err := db.head()
	if err != nil {
		return p, err
	}
	p = CIPlan{Repository: repository, Policy: rules.id, Action: "checkpoint"}
	if head != "" {
		raw, err := db.read(head)
		if err != nil {
			return CIPlan{}, err
		}
		m, err := db.readManifest(raw, nil)
		if err != nil {
			return CIPlan{}, err
		}
		if m.Repository != repository || m.Policy != rules.id {
			return CIPlan{}, errors.New("accepted head does not match receiver configuration")
		}
		p.Action = "delta"
		p.Base = head
		p.CacheKey = filepath.Join(ciVersion, repository, head)
	}
	return p, ctx.Err()
}

// A staging directory omits pages already available through the parent.
func ciOffer(dir, id string) ([]string, error) {
	b, err := (&Store{dir: dir}).read(id)
	if err != nil {
		return nil, err
	}
	var root manifestRoot
	if err = json.Unmarshal(b, &root); err != nil {
		return nil, err
	}
	names := []string{"PUBLICATION", id}
	seen := map[string]bool{id: true}
	for _, page := range root.Pages {
		if seen[page] {
			continue
		}
		seen[page] = true
		if _, err := os.Lstat(filepath.Join(dir, page)); err == nil {
			names = append(names, page)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return names, nil
}
