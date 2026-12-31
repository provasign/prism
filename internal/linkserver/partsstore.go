package linkserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/provasign/prism/v2/internal/boundary"
)

const partsSuffix = ".parts"

// partsKey names the fingerprints of a commit's parts. Like the keyed
// object it carries the digest of the bundle it belongs to: a whole upload
// of the commit with other content leaves it behind, unread.
func partsKey(sl, sha, digest string) string {
	k := keysKey(sl, sha, digest)
	return k[:len(k)-len(".keys")] + partsSuffix
}

// errPartsTooLarge refuses parts that make a bundle beyond the upload limit.
var errPartsTooLarge = errors.New("the parts make a bundle larger than the server's upload limit")

// take gives an upload what one in parts adds, and refuses a bundle larger
// than a whole upload may be.
func (u *incoming) take(with *incoming) error {
	if with == nil {
		return nil
	}
	if with.limit > 0 && int64(len(u.data)) > with.limit {
		return errPartsTooLarge
	}
	if with.manifest != nil {
		m := *with.manifest
		m.Bundle = u.digest
		m.Sum = m.sum()
		obj, err := json.Marshal(&m)
		if err != nil {
			return err
		}
		u.manifest, u.partsObj = &m, obj
	}
	return nil
}

// manifest reads the fingerprints of a commit's parts; nil when the commit
// is not stored from parts, was stored again as a whole since, or when the
// list is not the one written with the bundle that is stored.
func (s *Store) manifest(ctx context.Context, sl string, refs refsFile, sha string) (*PartsManifest, error) {
	d := refs.Digests[sha]
	if sha == "" || d == "" || refs.removing(slug(sha)) {
		return nil, nil
	}
	data, _, err := s.blob.Get(ctx, partsKey(sl, sha, d), "")
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m PartsManifest
	if json.Unmarshal(data, &m) != nil || m.Format != PartsFormat || m.Files == nil || m.Bundle != d || m.Sum != m.sum() {
		return nil, nil
	}
	return &m, nil
}

// AskParts says what the store holds for a branch, and which parts of a
// reading it lacks.
func (s *Store) AskParts(ctx context.Context, q PartsQuery) (PartsAnswer, error) {
	a := PartsAnswer{Format: PartsFormat}
	// The stored refs, never a replica's catalogue, which can be behind.
	sl, refs, err := s.place(ctx, q.Repo)
	if q.Ref != "" {
		a.Branch = &branchState{Repo: q.Repo, Ref: q.Ref, Generation: absentRepo}
	}
	if errors.Is(err, ErrNotFound) {
		return a.all(q), nil
	}
	if err != nil {
		return a, err
	}
	if refs.leaving() {
		return a, fmt.Errorf("%s is %w", q.Repo, errBusy)
	}
	if a.Branch != nil {
		a.Branch.Head, a.Branch.Generation = refs.Refs[q.Ref], refs.Generation
	}
	var base *PartsManifest
	tried := map[string]bool{"": true}
	for _, sha := range []string{q.Base, refs.Refs[q.Ref], refs.Refs["main"], refs.Refs["master"], refs.Latest} {
		if tried[sha] {
			continue
		}
		tried[sha] = true
		m, err := s.manifest(ctx, sl, refs, sha)
		if err != nil {
			return a, err
		}
		if m == nil {
			continue
		}
		same := q.Tree != "" && m.Tree == q.Tree && m.Reader == q.Reader
		if base == nil || same {
			base, a.Base, a.SameTree = m, sha, same
		}
		if same {
			break
		}
	}
	if base == nil {
		return a.all(q), nil
	}
	if q.Files != nil {
		a.Lacks, a.LacksCommon = base.lacks(q.Common, q.Files)
	}
	return a, nil
}

// all answers that everything is lacking.
func (a PartsAnswer) all(q PartsQuery) PartsAnswer {
	if q.Files != nil {
		a.Lacks, a.LacksCommon = (*PartsManifest)(nil).lacks(q.Common, q.Files)
	}
	return a
}

// PutParts stores a commit from the parts sent and those of the commit it
// names as its base. keepMap says whether the repository's service map is
// taken, and limit is the size a bundle may have (0: any). A result without
// Stored says what the client is to send.
func (s *Store) PutParts(ctx context.Context, u PartsUpload, keepMap bool, limit int64) (PartsResult, error) {
	if err := u.check(); err != nil {
		return PartsResult{}, err
	}
	sent := map[string]bool{}
	for i := range u.Parts {
		sent[u.Parts[i].File] = true
	}
	parts, common := u.Parts, u.Common
	man := PartsManifest{Format: PartsFormat, Reader: u.Reader, Tree: u.Tree, Common: u.CommonHash, Files: u.Files}
	kept := 0
	if u.SameAs || common == nil || len(sent) < len(u.Files) {
		res, base, m, err := s.baseOf(ctx, &u, sent)
		if err != nil || base == nil {
			return res, err
		}
		if u.SameAs {
			man.Common, man.Files = m.Common, m.Files
		}
		bc, bp := splitBundle(base, false)
		if u.SameAs && !m.describes(&bc, bp) {
			res.Why = fmt.Sprintf("the parts of commit %s are not those it was stored with", u.Base)
			return res, nil
		}
		if common == nil && bc.Hash() != man.Common {
			res.LacksCommon = true
		}
		if common == nil {
			common = &bc
		}
		if u.SameAs && bc.Index != nil {
			// No index was read: it is the base's, of this commit.
			ix := *bc.Index
			if ix.Head == u.Base {
				ix.Head = u.SHA
			}
			u.Index = &ix
		}
		at := make(map[string]int, len(bp))
		for i := range bp {
			at[bp[i].File] = i
		}
		for f := range man.Files {
			if sent[f] {
				continue
			}
			i, ok := at[f]
			// The list says that the bundle holds the part. What counts is
			// the part itself.
			if !ok || !u.SameAs && bp[i].hash() != man.Files[f] {
				res.Lacks = append(res.Lacks, f)
				continue
			}
			parts = append(parts, bp[i])
			kept++
		}
		if len(res.Lacks) > 0 || res.LacksCommon {
			sort.Strings(res.Lacks)
			return res, nil
		}
	}
	b := JoinParts(*common, parts)
	b.Repo, b.SHA, b.Ref, b.Created, b.Index = u.Repo, u.SHA, u.Ref, u.Created, u.Index
	ignored := 0
	if !keepMap {
		// What is dropped here is not in the stored parts: the files it
		// came from are asked for again, should the map be taken one day.
		var from []string
		for i := range b.Defs {
			if d := &b.Defs[i]; boundary.IsMapKey(d.Key) || d.Via == boundary.ServiceMapVia {
				from = append(from, d.File)
			}
		}
		if ignored = b.DropMap(); ignored > 0 {
			files := make(map[string]string, len(man.Files))
			for f, h := range man.Files {
				files[f] = h
			}
			for _, f := range from {
				delete(files, f)
			}
			man.Files = files
		}
	}
	refs, defs := b.RefCount(), len(b.Defs)
	pub, err := s.put(ctx, b, u.Expected, &incoming{manifest: &man, limit: limit})
	if pub == nil {
		return PartsResult{}, err
	}
	res := PartsResult{Stored: u.Repo + "@" + u.SHA, Refs: refs, Defs: defs, Sent: len(sent), Kept: kept,
		MapIgnored: ignored}
	return res, err
}

// describes reports whether the fingerprints are those of a bundle: of what
// is common, and of each file with records, with none left out.
func (m *PartsManifest) describes(c *Common, parts []Part) bool {
	if len(parts) != len(m.Files) || c.Hash() != m.Common {
		return false
	}
	for i := range parts {
		if h, ok := m.Files[parts[i].File]; !ok || h != parts[i].hash() {
			return false
		}
	}
	return true
}

// baseOf reads the bundle of the upload's base once its fingerprints say
// that every part the upload does not send is there. Without a bundle the
// result says what the client is to send.
func (s *Store) baseOf(ctx context.Context, u *PartsUpload, sent map[string]bool) (PartsResult, *Bundle, *PartsManifest, error) {
	everything := func(why string) (PartsResult, *Bundle, *PartsManifest, error) {
		res := PartsResult{Why: why, LacksCommon: u.Common == nil}
		for f := range u.Files {
			if !sent[f] {
				res.Lacks = append(res.Lacks, f)
			}
		}
		sort.Strings(res.Lacks)
		return res, nil, nil, nil
	}
	if u.Base == "" {
		return everything("the upload names no commit to keep parts of")
	}
	sl, refs, err := s.place(ctx, u.Repo)
	if errors.Is(err, ErrNotFound) || err == nil && refs.leaving() {
		return everything("the server does not hold the repository")
	}
	if err != nil {
		return PartsResult{}, nil, nil, err
	}
	m, err := s.manifest(ctx, sl, refs, u.Base)
	if err != nil {
		return PartsResult{}, nil, nil, err
	}
	if m == nil {
		return everything(fmt.Sprintf("the server does not hold parts of commit %s", u.Base))
	}
	if u.SameAs {
		if m.Tree == "" || m.Tree != u.Tree || m.Reader != u.Reader {
			return everything(fmt.Sprintf("commit %s was not read from the same tree by the same reader", u.Base))
		}
	} else {
		var res PartsResult
		for f, h := range u.Files {
			if !sent[f] && m.Files[f] != h {
				res.Lacks = append(res.Lacks, f)
			}
		}
		res.LacksCommon = u.Common == nil && m.Common != u.CommonHash
		if len(res.Lacks) > 0 || res.LacksCommon {
			sort.Strings(res.Lacks)
			return res, nil, nil, nil
		}
	}
	data, leave, err := s.readBundle(ctx, refs.bundle(sl, u.Base))
	if errors.Is(err, ErrNotFound) {
		return everything(fmt.Sprintf("the server does not hold commit %s any more", u.Base))
	}
	if err != nil {
		return PartsResult{}, nil, nil, err
	}
	var b Bundle
	sound := matchesDigest(data, refs.Digests[u.Base])
	err = json.Unmarshal(data, &b)
	leave()
	if !sound || err != nil || b.Repo != u.Repo {
		return everything(fmt.Sprintf("the stored commit %s cannot be read", u.Base))
	}
	return PartsResult{}, &b, m, nil
}
