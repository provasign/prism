package parts

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"
)

type textFile struct {
	Path string
	Data []byte
}

// A set bit means "possibly present". Check every candidate against the
// original bytes. A one- or two-byte query has to visit all text packs.
func gramIndex(b []byte, n int) (int, byte) {
	k := uint32(b[0])<<16 | uint32(b[1])<<8 | uint32(b[2])
	k = (k * 0x9e3779b1) >> 16
	return int(k>>3) % n, 1 << (k & 7)
}

func textGrams(files []textFile) []byte {
	size := 0
	for _, f := range files {
		size += len(f.Data)
	}
	n := 64
	for n < 8192 && n < size/8 {
		n *= 2
	}
	bits := make([]byte, n)
	for _, f := range files {
		for b := f.Data; len(b) >= 3; b = b[1:] {
			i, mask := gramIndex(b, n)
			bits[i] |= mask
		}
	}
	return bits
}

func mayContain(bits, needle []byte) bool {
	for ; len(needle) >= 3; needle = needle[1:] {
		i, mask := gramIndex(needle, len(bits))
		if bits[i]&mask == 0 {
			return false
		}
	}
	return true
}

func (s *Store) writeText(ctx context.Context, root *os.Root, records []record) (string, string, error) {
	files := make([]textFile, len(records))
	for i, r := range records {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		data, err := content(root, r.Source.Path)
		if err != nil {
			return "", "", err
		}
		if digest(data) != r.Source.Hash || unsafeContent(r.Source.Path, data) {
			return "", "", errors.New("input changed or failed screening during text indexing")
		}
		files[i] = textFile{r.Source.Path, data}
	}
	key, err := s.pack(files)
	if err != nil {
		return "", "", err
	}
	route, err := s.put(textGrams(files))
	return key, route, err
}

func (s *Store) verifyText(ctx context.Context, m Manifest, st state, jobs int) error {
	return parallel(ctx, len(m.Parts), jobs, func(i int) error {
		p := m.Parts[i]
		// A receiver may reuse an exact previously verified tuple, under
		// the same policy. Still check the stored bytes for corruption.
		if s.view != nil && s.view.checking {
			old := s.view.priorText[p.Name]
			if old.Text == p.Text && old.Facts == p.Facts && old.Grams == p.Grams {
				if _, err := s.read(p.Text); err != nil {
					return err
				}
				_, err := s.read(p.Grams)
				return err
			}
		}
		var files []textFile
		if err := s.unpack(p.Text, &files); err != nil {
			return err
		}
		bits, err := s.read(p.Grams)
		if err != nil {
			return err
		}
		facts := st[p.Name].Files
		if len(files) != len(facts) || !bytes.Equal(bits, textGrams(files)) {
			return errors.New("inconsistent text index")
		}
		for j, f := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			if f.Path != facts[j].Source.Path || digest(f.Data) != facts[j].Source.Hash || unsafeContent(f.Path, f.Data) {
				return errors.New("text failed ownership, digest or screening check")
			}
		}
		return nil
	})
}

type TextHit struct {
	File         string
	Line, Column int
	Excerpt      string
}
type TextResult struct {
	Snapshot  string
	Matches   []TextHit
	PacksRead int
	Truncated bool
}

// A part's root is an ancestor of every file in the pack. Only rely on
// the prefix before a possible bucket suffix or escaped literal '#'.
func intersectsScope(part, scope string) bool {
	if scope == "" {
		return true
	}
	root, _, _ := strings.Cut(part, "#")
	return root == "." || strings.HasPrefix(root, scope) || strings.HasPrefix(scope, root)
}

// Search returns one hit per matching line, in partition, file and line
// order. Both line and byte column are one-based. A path matches a file
// or a directory subtree. The source tree is never opened by a reader.
func (s *Store) Search(ctx context.Context, key, term, scope string, limit int) (TextResult, error) {
	var out TextResult
	if strings.HasPrefix(scope, "/") {
		return out, errors.New("search path must be repository relative")
	}
	scope = strings.TrimSuffix(scope, "/")
	if scope == "." {
		scope = ""
	}
	if limit < 1 || limit > 1000 || len(term) == 0 || len(term) > 4096 || !utf8.ValidString(term) || strings.ContainsAny(term, "\r\n\x00") || scope != "" && !fs.ValidPath(scope) {
		return out, errors.New("search requires a single line of 1..4096 bytes, a relative path and a limit of 1..1000")
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	id, m, err := s.Snapshot(key)
	if err != nil {
		return out, err
	}
	out.Snapshot = id
	needle := []byte(term)
	for _, p := range m.Parts {
		if err := ctx.Err(); err != nil {
			return TextResult{}, err
		}
		if !intersectsScope(p.Name, scope) {
			continue
		}
		bits, err := s.read(p.Grams)
		if err != nil {
			return TextResult{}, err
		}
		if len(bits) < 64 || len(bits) > 8192 || len(bits)&(len(bits)-1) != 0 {
			return TextResult{}, errors.New("malformed text routing filter")
		}
		if !mayContain(bits, needle) {
			continue
		}
		var files []textFile
		if err := s.unpack(p.Text, &files); err != nil {
			return TextResult{}, err
		}
		out.PacksRead++
		for _, f := range files {
			if err := ctx.Err(); err != nil {
				return TextResult{}, err
			}
			if scope != "" && f.Path != scope && !strings.HasPrefix(f.Path, scope+"/") {
				continue
			}
			if !bytes.Contains(f.Data, needle) {
				continue
			}
			n := 0
			for line := range bytes.SplitSeq(f.Data, []byte{'\n'}) {
				n++
				at := bytes.Index(line, needle)
				if at < 0 {
					continue
				}
				if len(out.Matches) == limit {
					out.Truncated = true
					return out, nil
				}
				lo, hi := max(0, at-80), min(len(line), at+len(needle)+120)
				for lo > 0 && !utf8.RuneStart(line[lo]) {
					lo--
				}
				for hi < len(line) && !utf8.RuneStart(line[hi]) {
					hi++
				}
				excerpt := strings.TrimSuffix(string(line[lo:hi]), "\r")
				out.Matches = append(out.Matches, TextHit{f.Path, n, at + 1, excerpt})
			}
		}
	}
	return out, nil
}
