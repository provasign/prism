package linkserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// ErrNoParts says that a server does not take uploads in parts: it is from
// before them, and takes the bundle whole.
var ErrNoParts = errors.New("the link server does not take uploads in parts")

// noParts turns the answer of a server without the parts endpoints into
// ErrNoParts.
func noParts(err error) error {
	var st *statusError
	if errors.As(err, &st) && (st.code == http.StatusNotFound || st.code == http.StatusMethodNotAllowed) {
		return fmt.Errorf("%w (%s)", ErrNoParts, st.text)
	}
	return err
}

// send posts v compressed, and again after a failure that may pass.
func sendParts(ctx context.Context, server, path string, v, out any, notify func(string)) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	r := request{server: server, path: path, body: compressed(body), gzip: true, timeout: uploadTime}
	limited, failed := 0, 0
	for {
		wait, err := r.send(ctx, out)
		switch {
		case err == nil:
			return nil
		case wait > 0 && limited < rateLimitWaits:
			limited++
		case mayPass(err) && failed < len(uploadRetries):
			wait = uploadRetries[failed]
			failed++
			if notify != nil {
				notify(fmt.Sprintf("%v; trying again in %s (%d of %d)", err, wait, failed, len(uploadRetries)))
			}
		default:
			return noParts(err)
		}
		if !sleep(ctx, wait) {
			return err
		}
	}
}

// AskParts asks a server what it holds for a branch and, when the query
// names files, which parts it lacks. The error is ErrNoParts for a server
// from before uploads in parts.
func AskParts(ctx context.Context, server string, q PartsQuery, notify func(string)) (PartsAnswer, error) {
	var a PartsAnswer
	err := sendParts(ctx, server, "/link/parts/query", q, &a, notify)
	return a, err
}

// PartsPush says how a commit is to be stored from parts.
type PartsPush struct {
	// Reader and Tree name who read the checkout, and its git tree.
	Reader, Tree string
	// Base is the commit whose parts the server is asked to keep; "" leaves
	// the choice to it.
	Base string
	// Advance says whether the commit may take the branch from the commit
	// the server holds, as for PushBranch.
	Advance func(held string) (bool, error)
	Notify  func(string)
}

// ordered asks what the server holds, checks the order of the branch, and
// uploads with the state it was told. An upload that lost a race starts
// again: the branch is then at another commit, to be ordered again.
func (how *PartsPush) ordered(ctx context.Context, server, sha string, q PartsQuery, upload func(PartsAnswer) (PartsResult, error)) (PartsResult, error) {
	q.Reader, q.Tree, q.Base = how.Reader, how.Tree, how.Base
	var last *branchState
	for attempt := 0; ; attempt++ {
		a, err := AskParts(ctx, server, q, how.Notify)
		if err != nil {
			return PartsResult{}, err
		}
		if q.Ref == "" {
			a.Branch = nil
		} else if err := a.Branch.order(q.Repo, q.Ref, sha, last, how.Advance); err != nil {
			return PartsResult{}, err
		}
		res, err := upload(a)
		var st *statusError
		if errors.As(err, &st) && st.code == http.StatusConflict && attempt < 3 {
			last = a.Branch
			if how.Notify != nil {
				how.Notify("branch changed during upload, checking it again")
			}
			continue
		}
		return res, err
	}
}

// PushParts uploads a bundle as the parts the server lacks. When the server
// cannot keep the parts of the base, everything is sent.
func PushParts(ctx context.Context, server string, b Bundle, how PartsPush) (PartsResult, error) {
	c, parts := SplitBundle(&b)
	c.Index = nil // it goes with the upload itself
	m := Manifest(how.Reader, how.Tree, c, parts)
	at := make(map[string]int, len(parts))
	for i := range parts {
		at[parts[i].File] = i
	}
	return how.ordered(ctx, server, b.SHA, PartsQuery{Repo: b.Repo, Ref: b.Ref, Common: m.Common, Files: m.Files}, func(a PartsAnswer) (PartsResult, error) {
		base, lacks, lacksCommon := a.Base, a.Lacks, a.LacksCommon
		for round := 0; ; round++ {
			if base == "" { // nothing to keep parts of
				lacks, lacksCommon = (*PartsManifest)(nil).lacks(m.Common, m.Files)
			}
			u := PartsUpload{Format: PartsFormat, Repo: b.Repo, SHA: b.SHA, Ref: b.Ref, Created: b.Created, Expected: a.Branch,
				Reader: how.Reader, Tree: how.Tree, Base: base, Index: b.Index, CommonHash: m.Common, Files: m.Files}
			if lacksCommon {
				u.Common = &c
			}
			u.Parts = make([]Part, 0, len(lacks))
			for _, f := range lacks {
				if i, ok := at[f]; ok {
					u.Parts = append(u.Parts, parts[i])
				}
			}
			var res PartsResult
			if err := sendParts(ctx, server, "/link/parts", u, &res, how.Notify); err != nil {
				return res, err
			}
			if res.Stored != "" {
				return res, nil
			}
			if round == 2 {
				return res, fmt.Errorf("the link server keeps asking for parts: %s", res.Why)
			}
			// The base changed since the server was asked: send what it
			// names, or everything when it can keep nothing.
			if res.Why != "" {
				base = ""
				continue
			}
			lacks, lacksCommon = append(lacks, res.Lacks...), lacksCommon || res.LacksCommon
		}
	})
}

// PushSameTree stores a commit whose tree the server holds already, read by
// the same reader, under the parts it has. Of b only the repository, the
// commit, the branch and the time are used. A result without Stored says
// that the server cannot: the client then reads and sends. That goes for
// the commit the server holds too, which is read again when it is pushed
// again. base is the commit whose parts were taken.
func PushSameTree(ctx context.Context, server string, b Bundle, how PartsPush) (res PartsResult, base string, err error) {
	res, err = how.ordered(ctx, server, b.SHA, PartsQuery{Repo: b.Repo, Ref: b.Ref}, func(a PartsAnswer) (PartsResult, error) {
		if base = a.Base; !a.SameTree || base == b.SHA {
			return PartsResult{}, nil
		}
		var res PartsResult
		err := sendParts(ctx, server, "/link/parts", PartsUpload{Format: PartsFormat, SameAs: true, Repo: b.Repo, SHA: b.SHA, Ref: b.Ref, Created: b.Created,
			Expected: a.Branch, Reader: how.Reader, Tree: how.Tree, Base: base}, &res, how.Notify)
		return res, err
	})
	return res, base, err
}
