package linkserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
)

// Sending only what the server lacks.
//
// A bundle is split by source file: a Part holds the references and
// declarations of one file, and Common what belongs to no one file. Each has
// a fingerprint of its content. A client reads its checkout as it does for
// a whole upload, splits the bundle, and sends the fingerprints; the server
// says which parts it lacks, the client sends those, and the server puts the
// bundle together from them and from the parts of the commit it replaces.
// What it then stores is what a whole upload of the same reading stores.
//
// A change in one file can alter the records of files nobody touched (a
// route's prefix is set in another file, a name resolves through another
// file), so the fingerprints are of the records, not of the source files:
// a part is sent whenever its records differ, whatever changed them.

// PartsFormat is the version of the parts protocol.
const PartsFormat = 1

// Limits of one parts upload.
const (
	MaxPartFiles   = 2_000_000 // files with records
	maxPartFileLen = 1024
)

// Part is the records of one file. File is "" for records that name none.
type Part struct {
	File string `json:"file"`
	Hash string `json:"hash"`
	Refs []Site `json:"refs,omitempty"`
	Defs []Def  `json:"defs,omitempty"`
}

// Common is what a bundle holds apart from the records of its files.
type Common struct {
	Format       int              `json:"format"`
	Packages     []Package        `json:"packages"`
	Requires     []Require        `json:"requires"`
	Index        *IndexIdentity   `json:"index,omitempty"`
	Coverage     []Coverage       `json:"coverage,omitempty"`
	Dependencies []Dependency     `json:"dependencies,omitempty"`
	Boundaries   *BoundarySummary `json:"boundaries,omitempty"`
}

// PartsManifest is what the server keeps beside a bundle that was put
// together from parts: who read it, the tree it describes, and the
// fingerprint of every part.
type PartsManifest struct {
	Format int    `json:"format"`
	Reader string `json:"reader"`
	Tree   string `json:"tree,omitempty"`
	Common string `json:"common"`
	// Files maps each file with records to the fingerprint of its part.
	Files map[string]string `json:"files"`
	// Bundle is the digest of the stored bundle the fingerprints are of, and
	// Sum that of this list. The store sets both, and uses no list where one
	// of them does not hold.
	Bundle string `json:"bundle,omitempty"`
	Sum    string `json:"sum,omitempty"`
}

// sum is the fingerprint of all the rest of the list.
func (m PartsManifest) sum() string {
	m.Sum = ""
	return fingerprint(&m)
}

// PartsQuery asks what the server holds for a branch, and, with Files,
// which parts of a reading it lacks.
type PartsQuery struct {
	Repo   string `json:"repo"`
	Ref    string `json:"ref,omitempty"`
	Reader string `json:"reader"`
	// Tree is the git tree of the commit the client is at.
	Tree string `json:"tree,omitempty"`
	// Base names the commit to compare with first. The server then tries
	// the commit the branch points at, the main branch and the latest upload.
	Base   string            `json:"base,omitempty"`
	Common string            `json:"common,omitempty"`
	Files  map[string]string `json:"files,omitempty"`
}

// PartsAnswer is the server's answer to a PartsQuery.
type PartsAnswer struct {
	Format int `json:"format"`
	// Branch is the state of the branch, for the upload to name as the one
	// it was planned on. Absent when the query names no branch.
	Branch *branchState `json:"branch,omitempty"`
	// Base is the commit whose parts the server can keep, "" when it has
	// none stored from parts.
	Base string `json:"base"`
	// SameTree says that Base has the tree the client is at and was read
	// by the same reader: a new reading would give the same parts.
	SameTree bool `json:"sameTree"`
	// Lacks lists the files whose parts the server needs, and LacksCommon
	// says whether it needs Common. Set only when the query named Files.
	Lacks       []string `json:"lacks,omitempty"`
	LacksCommon bool     `json:"lacksCommon,omitempty"`
}

// PartsUpload is one commit, as its fingerprints and the parts the server
// lacks.
type PartsUpload struct {
	Format  int    `json:"format"`
	Repo    string `json:"repo"`
	SHA     string `json:"sha"`
	Ref     string `json:"ref,omitempty"`
	Created string `json:"created"`
	Reader  string `json:"reader"`
	Tree    string `json:"tree,omitempty"`
	// Base is the commit whose parts are kept where none is sent. "" for
	// an upload that sends everything.
	Base string `json:"base,omitempty"`
	// Expected is the state of the branch the client planned on. The commit
	// is stored only while the branch is in it. It goes with every upload
	// that names a branch.
	Expected *branchState `json:"expected,omitempty"`
	// SameAs says that the commit has the tree of Base: the server stores
	// Base's parts under this commit, and nothing else is sent.
	SameAs bool `json:"sameAs,omitempty"`

	// Index is the identity of the index that was read. It is sent with
	// every upload that is not SameAs, whether Common is or not.
	Index *IndexIdentity `json:"index,omitempty"`

	CommonHash string            `json:"commonHash,omitempty"`
	Common     *Common           `json:"common,omitempty"`
	Files      map[string]string `json:"files,omitempty"`
	Parts      []Part            `json:"parts,omitempty"`
}

// PartsResult is the answer to a parts upload. Stored is "" when nothing
// was stored for a reason the client can act on: the server lacks parts
// the upload did not send (Lacks, LacksCommon), or cannot keep those of Base
// at all (Why says so, and the client sends everything).
type PartsResult struct {
	Stored string `json:"stored,omitempty"`
	Refs   int    `json:"refs,omitempty"`
	Defs   int    `json:"defs,omitempty"`
	// Sent and Kept count the parts taken from the upload and from Base.
	Sent       int `json:"sent,omitempty"`
	Kept       int `json:"kept,omitempty"`
	MapIgnored int `json:"mapIgnored,omitempty"`

	Lacks       []string `json:"lacks,omitempty"`
	LacksCommon bool     `json:"lacksCommon,omitempty"`
	Why         string   `json:"why,omitempty"`
}

func fingerprint(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

// hash is the fingerprint of the part's records.
func (p *Part) hash() string {
	return fingerprint(struct {
		Refs []Site `json:"refs"`
		Defs []Def  `json:"defs"`
	}{p.Refs, p.Defs})
}

// Hash is the fingerprint of what the bundle holds apart from its files'
// records and from the identity of its index, which differs with every
// reading and travels with every upload.
func (c *Common) Hash() string {
	same := *c
	same.Index = nil
	return fingerprint(&same)
}

// SplitBundle splits a bundle into what is common and one part for each
// file with records, in the order of the file names. Records keep the order
// they have in the bundle.
func SplitBundle(b *Bundle) (Common, []Part) { return splitBundle(b, true) }

// splitBundle is SplitBundle; without hashed the parts get no fingerprints.
func splitBundle(b *Bundle, hashed bool) (Common, []Part) {
	c := Common{Format: b.Format, Packages: b.Packages, Requires: b.Requires, Index: b.Index,
		Coverage: b.Coverage, Dependencies: b.Dependencies, Boundaries: b.Boundaries}
	at := map[string]int{}
	var parts []Part
	of := func(file string) *Part {
		i, ok := at[file]
		if !ok {
			i = len(parts)
			at[file] = i
			parts = append(parts, Part{File: file})
		}
		return &parts[i]
	}
	for _, r := range b.Refs {
		p := of(r.File)
		p.Refs = append(p.Refs, r)
	}
	for _, d := range b.Defs {
		p := of(d.File)
		p.Defs = append(p.Defs, d)
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].File < parts[j].File })
	for i := range parts {
		if hashed {
			parts[i].Hash = parts[i].hash()
		}
	}
	return c, parts
}

// JoinParts puts a bundle together: the parts in the order of their file
// names, declarations then by key, as a whole reading has them.
func JoinParts(c Common, parts []Part) Bundle {
	sort.SliceStable(parts, func(i, j int) bool { return parts[i].File < parts[j].File })
	b := Bundle{Format: c.Format, Packages: c.Packages, Requires: c.Requires, Index: c.Index,
		Coverage: c.Coverage, Dependencies: c.Dependencies, Boundaries: c.Boundaries}
	refs, defs := 0, 0
	for i := range parts {
		refs += len(parts[i].Refs)
		defs += len(parts[i].Defs)
	}
	b.Refs, b.Defs = make([]Site, 0, refs), make([]Def, 0, defs)
	for i := range parts {
		b.Refs = append(b.Refs, parts[i].Refs...)
		b.Defs = append(b.Defs, parts[i].Defs...)
	}
	sort.SliceStable(b.Defs, func(i, j int) bool { return b.Defs[i].Key < b.Defs[j].Key })
	return b
}

// Manifest is the fingerprints of a split bundle.
func Manifest(reader, tree string, c Common, parts []Part) PartsManifest {
	m := PartsManifest{Format: PartsFormat, Reader: reader, Tree: tree, Common: c.Hash(), Files: make(map[string]string, len(parts))}
	for i := range parts {
		m.Files[parts[i].File] = parts[i].Hash
	}
	return m
}

// lacks lists what of want a holder of m is missing: the files whose
// fingerprints differ, sorted, and whether common differs. A nil m lacks
// everything. Who read the parts does not matter: a part is its records.
func (m *PartsManifest) lacks(common string, want map[string]string) (files []string, lacksCommon bool) {
	for f, h := range want {
		if m == nil || m.Files[f] != h {
			files = append(files, f)
		}
	}
	sort.Strings(files)
	return files, m == nil || m.Common != common
}

// check refuses an upload that is malformed before anything is read from
// the store.
func (u *PartsUpload) check() error {
	if u.Format > PartsFormat {
		return fmt.Errorf("parts format %d is newer than this server accepts (up to %d); upgrade the link server", u.Format, PartsFormat)
	}
	if u.Repo == "" || u.SHA == "" {
		return fmt.Errorf("parts upload needs repo and sha")
	}
	if e := u.Expected; (u.Ref != "") != (e != nil) || e != nil && (e.Repo != u.Repo || e.Ref != u.Ref || e.Generation < 0 && e.Head != "") {
		return fmt.Errorf("parts upload: missing or inconsistent branch condition")
	}
	if u.Reader == "" || len(u.Reader) > 256 || stripControls(u.Reader) != u.Reader {
		return fmt.Errorf("parts upload needs a reader of at most 256 characters")
	}
	for name, v := range map[string]string{"tree": u.Tree, "base": u.Base} {
		if len(v) > 128 || stripControls(v) != v {
			return fmt.Errorf("parts upload field %s is malformed", name)
		}
	}
	if u.SameAs {
		if u.Base == "" || len(u.Files) > 0 || len(u.Parts) > 0 || u.Common != nil {
			return fmt.Errorf("parts upload with sameAs needs a base and carries no parts")
		}
		return nil
	}
	if len(u.Files) > MaxPartFiles {
		return fmt.Errorf("parts upload names %d files (at most %d)", len(u.Files), MaxPartFiles)
	}
	for f := range u.Files {
		if len(f) > maxPartFileLen || stripControls(f) != f {
			return fmt.Errorf("parts upload names a malformed file")
		}
	}
	seen := map[string]bool{}
	for i := range u.Parts {
		p := &u.Parts[i]
		want, named := u.Files[p.File]
		if !named || seen[p.File] {
			return fmt.Errorf("parts upload sends a part for %q that its files do not name once", p.File)
		}
		seen[p.File] = true
		if got := p.hash(); got != want || p.Hash != want {
			return fmt.Errorf("parts upload: the part of %q does not have the fingerprint it is named with", p.File)
		}
		for j := range p.Refs {
			if p.Refs[j].File != p.File {
				return fmt.Errorf("parts upload: the part of %q holds a reference in %q", p.File, p.Refs[j].File)
			}
		}
		for j := range p.Defs {
			if p.Defs[j].File != p.File {
				return fmt.Errorf("parts upload: the part of %q holds a declaration in %q", p.File, p.Defs[j].File)
			}
		}
	}
	if u.CommonHash == "" {
		return fmt.Errorf("parts upload needs the fingerprint of what is common")
	}
	if u.Common != nil && u.Common.Hash() != u.CommonHash {
		return fmt.Errorf("parts upload: what is common does not have the fingerprint it is named with")
	}
	return nil
}
