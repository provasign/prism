package linkserver

import (
	"encoding/json"
	"fmt"
	"sort"
)

// A test framework's functions, a logger, the annotations of generated
// code: a few symbols can make up nine tenths of a large repository's
// references. Each with its own source line, they made an upload no server
// accepts. Above compactAbove
// uses, a symbol's sites are kept as one record per file with every line
// in it. No site is lost; what is dropped is the text and the enclosing
// symbol of all but the first of a file.

const (
	compactAbove = 2000
	// compactTarget is the size an upload is brought under when it can be:
	// the default limit of a server is 64 MB.
	compactTarget = 48 << 20
)

// Compact brings the bundle to a size a server takes.
func (b *Bundle) Compact() { b.compactTo(compactAbove, compactTarget) }

func (b *Bundle) compactTo(above, target int) {
	for ; ; above /= 4 {
		b.compactKeys(above)
		if above <= 1 || b.size() <= target {
			return
		}
	}
}

func (b *Bundle) size() int {
	data, err := json.Marshal(b)
	if err != nil {
		return 0
	}
	return len(data)
}

type siteGroup struct {
	key, file string
	dep       int
	own, test bool
}

func (b *Bundle) compactKeys(above int) {
	uses := map[string]int{}
	for i := range b.Refs {
		uses[b.Refs[i].Key] += 1 + len(b.Refs[i].Also)
	}
	at := map[siteGroup]int{}
	out := make([]Site, 0, len(b.Refs))
	for _, r := range b.Refs {
		// A call across a boundary says where it goes and what leads to
		// it, each its own; it is never folded.
		if uses[r.Key] <= above || IsBoundaryKey(r.Key) {
			out = append(out, r)
			continue
		}
		g := siteGroup{r.Key, r.File, r.Dep, r.Own, r.Test}
		i, met := at[g]
		if !met {
			at[g] = len(out)
			out = append(out, r)
			continue
		}
		out[i].Also = append(append(out[i].Also, r.Line), r.Also...)
	}
	for _, i := range at {
		first := &out[i]
		if len(first.Also) == 0 {
			continue
		}
		sort.Ints(first.Also)
		first.Col = 0 // of one line only
	}
	b.Refs = out
}

// expandSites undoes Compact: one site for each line.
func expandSites(in []Site) []Site {
	more := 0
	for i := range in {
		more += len(in[i].Also)
	}
	if more == 0 {
		return in
	}
	out := make([]Site, 0, len(in)+more)
	for _, s := range in {
		also := s.Also
		s.Also = nil
		out = append(out, s)
		s.Text, s.From, s.Col = "", "", 0
		for _, line := range also {
			s.Line = line
			out = append(out, s)
		}
	}
	return out
}

// uncompact writes folded sites out for a server that would drop their
// lines, except of a symbol with more than it accepts: that symbol keeps
// its files and loses the lines after the first, where the whole upload
// would be refused.
func (b *Bundle) uncompact() (lost int) {
	uses := map[string]int{}
	for i := range b.Refs {
		uses[b.Refs[i].Key] += 1 + len(b.Refs[i].Also)
	}
	var out []Site
	for _, r := range b.Refs {
		if uses[r.Key] > maxRefsPerKeyBefore7 {
			lost += len(r.Also)
			r.Also = nil
			out = append(out, r)
			continue
		}
		out = append(out, expandSites([]Site{r})...)
	}
	b.Refs = out
	return lost
}

// RefCount is how many references the bundle carries, folded ones counted
// each.
func (b *Bundle) RefCount() int {
	n := len(b.Refs)
	for i := range b.Refs {
		n += len(b.Refs[i].Also)
	}
	return n
}

func checkAlso(i int, r *Site) error {
	for _, line := range r.Also {
		if line < 0 {
			return fmt.Errorf("bundle field refs[%d] has a malformed line", i)
		}
	}
	return nil
}
