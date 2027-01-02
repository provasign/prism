package parts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// One atomic record binds the current head, its parentless root and the
// receiver's own rules. Never unlink ACCEPTED to make a store look empty.
// Remember retired roots so even a later reset cannot reactivate an old ID.
type acceptedState struct {
	Head, Root, Rules string
	Suspended         bool     `json:",omitempty"`
	Retired           []string `json:",omitempty"`
}

func (x exclusions) receiverPolicy() string {
	return digest([]byte(x.id + "\n" + x.settings.String()))
}

// allowStale is restricted to a writer planning or executing a reset.
// No old inventory or object data is returned to the writer.
func (db *Store) acceptance(allowStale bool) (acceptedState, error) {
	var a acceptedState
	b, err := os.ReadFile(filepath.Join(db.dir, "ACCEPTED"))
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	if id := strings.TrimSpace(string(b)); valid(id) {
		// Plain pointers predate receiver policy binding. A screened checkpoint
		// must replace them before this receiver can serve data.
		if !allowStale {
			return a, os.ErrPermission
		}
		return acceptedState{Head: id}, nil
	}
	if canonicalJSON(b, &a) != nil || !valid(a.Head) || !valid(a.Root) || !valid(a.Rules) {
		return acceptedState{}, errors.New("invalid receiver acceptance record")
	}
	if !allowStale && (a.Suspended || a.Rules != db.view.rules.receiverPolicy()) {
		return acceptedState{}, os.ErrPermission
	}
	return a, nil
}

func (a *acceptedState) advance(pub publication, expected string, rules exclusions) error {
	if expected != "" {
		if !valid(expected) || a.Head != expected || pub.Parent != "" || pub.Snapshot == a.Head ||
			pub.Snapshot == a.Root || slices.Contains(a.Retired, pub.Snapshot) {
			return errors.New("reset requires the current head and a fresh parentless checkpoint")
		}
		a.Suspended = false
		if a.Root != "" {
			a.Retired = append(a.Retired, a.Root)
		}
	} else if a.Head != pub.Parent && a.Head != pub.Snapshot {
		return errors.New("stale public parent")
	}
	if pub.Parent == "" {
		a.Root = pub.Snapshot
	}
	a.Head, a.Rules = pub.Snapshot, rules.receiverPolicy()
	return nil
}

// Check again at the commit boundary. If the operator has tightened
// settings during validation, fail closed even on an otherwise valid upload.
func (db *Store) commitAcceptance(a acceptedState, repository string) error {
	control := &Store{dir: filepath.Dir(db.dir)}
	_, rules, err := control.authorize(repository, true)
	if err != nil {
		return err
	}
	if a.Rules != rules.receiverPolicy() {
		return os.ErrPermission
	}
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if err := db.atomic("ACCEPTED", b); err != nil {
		return err
	}
	return db.sync()
}

// Old pins may survive ordinary fast-forwards. Reauthorize the manifest
// read on every operation so a policy change or reset revokes open pins too.
func (s *Store) pinGuard(repository string, rules exclusions, root string) func() error {
	policy := rules.receiverPolicy()
	return func() error {
		db, current, err := s.authorize(repository, false)
		if err != nil {
			return err
		}
		state, err := db.acceptance(false)
		if err != nil {
			return err
		}
		if state.Root != root || current.receiverPolicy() != policy {
			return os.ErrPermission
		}
		return nil
	}
}

// ResetBase returns only a compare-and-swap token, even if the current
// policy forbids opening the old manifest.
func (s *Store) ResetBase(ctx context.Context, repository string) (string, error) {
	db, _, err := s.authorize(repository, true)
	if err != nil {
		return "", err
	}
	state, err := db.acceptance(true)
	if err != nil {
		return "", err
	}
	if state.Head == "" {
		return "", ErrUnindexed
	}
	return state.Head, ctx.Err()
}

// ResetPolicy installs a full checkpoint using the normal admission
// checks with no parent objects, validation shortcuts or inherited history.
func (s *Store) ResetPolicy(ctx context.Context, dir, repository, expected string, jobs int) (Transfer, error) {
	if !valid(expected) {
		return Transfer{}, errors.New("policy reset requires an expected public head")
	}
	return s.receive(ctx, dir, repository, jobs, nil, nil, expected)
}
