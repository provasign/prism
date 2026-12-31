package linkserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// The existing bundle endpoint handles both steps. Keep the top-level
// SHA empty in BOTH messages: a server unaware of Order rejects them
// before storage, even if a load balancer switches versions mid-push.
type uploadBody struct {
	Bundle
	Order *branchOrder `json:"order,omitempty"`
}

func (b *uploadBody) branchCheck() bool {
	return b.Order != nil && b.Order.Expected == nil && b.Order.Target == "" && b.SHA == ""
}

type branchOrder struct {
	Expected *branchState `json:"expected,omitempty"`
	Target   string       `json:"target,omitempty"`
}

type branchState struct {
	Repo       string `json:"repo"`
	Ref        string `json:"ref"`
	Head       string `json:"head"`
	Generation int64  `json:"generation,string"`
}

const absentRepo = -1

var (
	errBranchChanged = errors.New("the branch changed during upload")
	errOrderRequired = errors.New("this branch requires a conditional upload, upgrade the Prism client")
	// ErrSuperseded means history or the advertised origin tip ruled out publication.
	ErrSuperseded = errors.New("skipped branch upload")
)

// The caller has already checked upload permission for this exact repo.
// Read durable refs here, never a replica's potentially stale catalog.
func (srv *Server) branchHead(w http.ResponseWriter, r *http.Request, c *call, b *Bundle) {
	head := branchState{Repo: b.Repo, Ref: b.Ref, Generation: absentRepo}
	_, refs, err := srv.store.place(r.Context(), b.Repo)
	switch {
	case errors.Is(err, ErrNotFound):
	case err != nil:
		srv.storageFailed(w, c, "read branch", err)
		return
	case refs.leaving():
		reply(w, http.StatusConflict, map[string]string{"error": "repository being removed"})
		return
	default:
		head.Head, head.Generation = refs.Refs[b.Ref], refs.Generation
	}
	reply(w, http.StatusOK, map[string]any{"branch": head})
}

// Check again on EVERY publication CAS, including a retry after a lost
// race. A changed generation can indicate deletion and recreation.
func (u *incoming) checkBranch(r *refsFile) error {
	if u.expected == nil {
		if r.Ordered[u.ref] && r.Refs[u.ref] != u.sha {
			return errOrderRequired
		}
		return nil
	}
	if r.leaving() || u.expected.Generation != r.Generation || r.Refs[u.ref] != u.expected.Head {
		return errBranchChanged
	}
	return nil
}

// order says whether target may be published on the branch in the state the
// server gave: nil for yes, ErrSuperseded for a commit that is behind. last
// is the state before a lost race.
func (current *branchState) order(repo, ref, target string, last *branchState, advance func(string) (bool, error)) error {
	if current == nil || current.Repo != repo || current.Ref != ref || current.Generation < 0 && (current.Generation != absentRepo || current.Head != "") {
		return errors.New("invalid branch response, upgrade the link server")
	}
	if last != nil && current.Head == "" && (last.Head != "" || last.Generation != current.Generation) {
		return fmt.Errorf("branch %s disappeared or was removed during upload", ref)
	}
	if current.Head == "" || current.Head == target {
		return nil
	}
	if advance == nil {
		return errors.New("cannot establish branch order without Git history")
	}
	ok, err := advance(current.Head)
	if err != nil {
		return fmt.Errorf("cannot order %s against %s: %w", ref, current.Head, err)
	}
	if !ok {
		return fmt.Errorf("%w: the link server still holds %s at %s", ErrSuperseded, ref, current.Head)
	}
	return nil
}

// PushBranch calls advance with the currently published commit whenever
// a decision is needed. It never downgrades a conditional write to PushMap.
func PushBranch(ctx context.Context, server string, b Bundle, advance func(string) (bool, error), notify func(string)) (format, ignored int, err error) {
	if b.Ref == "" {
		return PushMap(ctx, server, b, notify)
	}
	if b.Repo == "" || b.SHA == "" {
		return 0, 0, errors.New("bundle needs repo and sha")
	}
	probe := uploadBody{Bundle: Bundle{Repo: b.Repo, Ref: b.Ref}, Order: &branchOrder{}}
	target := b.SHA
	b.SHA = ""
	plain := false
	var last *branchState
	for attempt := 0; ; attempt++ {
		var reply struct {
			Branch *branchState `json:"branch"`
		}
		if err := postUpload(ctx, server, probe, &reply, notify, &plain); err != nil {
			return 0, 0, fmt.Errorf("cannot check branch %s (all link servers must support conditional uploads): %w", b.Ref, err)
		}
		current := reply.Branch
		if err := current.order(b.Repo, b.Ref, target, last, advance); err != nil {
			return 0, 0, err
		}
		body := uploadBody{Bundle: b, Order: &branchOrder{Expected: current, Target: target}}
		var ack struct {
			Stored     string `json:"stored"`
			Ordered    bool   `json:"ordered"`
			MapIgnored int    `json:"mapIgnored"`
		}
		err = postUpload(ctx, server, body, &ack, notify, &plain)
		var st *statusError
		if errors.As(err, &st) && st.code == http.StatusConflict && attempt < 3 {
			last = current
			if notify != nil {
				notify("branch changed during upload, checking it again")
			}
			continue
		}
		if err != nil {
			return 0, 0, fmt.Errorf("conditional upload of %s (observed %q): %w", b.Ref, current.Head, err)
		}
		if !ack.Ordered || ack.Stored != b.Repo+"@"+target {
			return 0, 0, errors.New("link server did not confirm the conditional upload")
		}
		return b.Format, ack.MapIgnored, nil
	}
}
