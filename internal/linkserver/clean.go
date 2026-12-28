package linkserver

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/provasign/prism/v2/internal/boundary"
)

// MaxLineRunes caps a source line shown next to a site. Real code lines
// are shorter (the longest in prism, grove and mason is 216 characters;
// 0.05% of grafana's lines exceed 300); a minified file or a hostile upload
// is not, and one such line used to put 200 KB into an answer.
const MaxLineRunes = 300

// MaxRefsPerKey is how many records of references to one symbol a bundle
// may carry. A bundle with more is refused at upload rather than flooding
// every answer about that symbol. A symbol used in more than a few thousand
// places has one record per file (Bundle.Compact), so this is a number of
// files; a bundle in an older format has one per use, and had the lower
// limit.
const (
	MaxRefsPerKey        = 100000
	maxRefsPerKeyBefore7 = 20000
	// MaxLinesPerKey and MaxLines cap the lines of folded records
	// (Site.Also), for one symbol and in all.
	MaxLinesPerKey = 1_000_000
	MaxLines       = 5_000_000
)

// CleanLine makes text from another repository safe to print: control
// characters (terminal escape sequences among them) and bidirectional
// overrides are removed, tabs become spaces, and a line longer than
// MaxLineRunes is cut to a window around near (the referenced name) with
// "…" where it was cut. Credentials in a URL and strings given to something
// named as a secret are blanked.
func CleanLine(s, near string) string {
	s = boundary.MaskSecrets(boundary.MaskURLs(stripControls(s)))
	if utf8.RuneCountInString(s) <= MaxLineRunes {
		return s
	}
	r := []rune(s)
	at := 0
	if near != "" {
		if i := strings.Index(s, near); i >= 0 {
			at = utf8.RuneCountInString(s[:i])
		}
	}
	start := at - MaxLineRunes/3
	if start < 0 {
		start = 0
	}
	end := start + MaxLineRunes
	if end > len(r) {
		end = len(r)
		start = end - MaxLineRunes
	}
	out := string(r[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(r) {
		out += "…"
	}
	return out
}

// CleanSignature is CleanLine for a declaration. One with its body on the
// same line (def tag(d): return hmac.new(b"key", d)) is judged by what it
// calls.
func CleanSignature(s string) string { return CleanLine(boundary.MaskCryptoCall(s, s), "") }

func stripControls(s string) string {
	clean := true
	for _, c := range s {
		if dropRune(c) || c == '\t' {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	for _, c := range s {
		switch {
		case c == '\t':
			b.WriteByte(' ')
		case dropRune(c):
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// dropRune: C0 and C1 controls, DEL, and the bidirectional embedding,
// override and isolate characters that can make text display differently
// from what it says ("Trojan Source").
func dropRune(c rune) bool {
	if c == '\t' {
		return false
	}
	if unicode.IsControl(c) || c == utf8.RuneError {
		return true
	}
	switch {
	case c >= 0x202A && c <= 0x202E, c >= 0x2066 && c <= 0x2069, c == 0x200E, c == 0x200F:
		return true
	}
	return false
}

// CleanName cleans a short identifier-like field (a file path, an
// enclosing symbol) and caps it at max runes.
func CleanName(s string, max int) string {
	s = stripControls(s)
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max]) + "…"
	}
	return s
}

// validate refuses a bundle whose identifying fields are malformed or
// absurd, and cleans the text fields it keeps. Run on every upload.
func (b *Bundle) validate() error {
	for name, v := range map[string]struct {
		s   string
		max int
	}{"repo": {b.Repo, 256}, "sha": {b.SHA, 128}, "ref": {b.Ref, 256}} {
		if len(v.s) > v.max || stripControls(v.s) != v.s {
			return fmt.Errorf("bundle field %s is malformed (control characters or longer than %d)", name, v.max)
		}
	}
	perKey, linesOf, lines := map[string]int{}, map[string]int{}, 0
	for i := range b.Refs {
		r := &b.Refs[i]
		if len(r.Key) > 1024 || stripControls(r.Key) != r.Key || len(r.File) > 1024 || stripControls(r.File) != r.File {
			return fmt.Errorf("bundle field refs[%d] has a malformed key or file", i)
		}
		r.Key, r.Route = boundary.MaskKey(r.Target, r.Key), boundary.MaskKey(r.Target, r.Route)
		perKey[r.Key]++
		if perKey[r.Key] > MaxRefsPerKey {
			return fmt.Errorf("bundle field refs has more than %d records of references to %s", MaxRefsPerKey, r.Key)
		}
		if err := checkAlso(i, r); err != nil {
			return err
		}
		if n := len(r.Also); n > 0 {
			lines += n
			if linesOf[r.Key] += n; linesOf[r.Key] > MaxLinesPerKey || lines > MaxLines {
				return fmt.Errorf("bundle field refs has too many lines: %d references to %s (at most %d), %d in all (at most %d)",
					linesOf[r.Key], r.Key, MaxLinesPerKey, lines, MaxLines)
			}
		}
		r.Text = CleanLine(boundary.MaskCryptoCall(r.Key, r.Text), keyLeaf(r.Key))
		r.From = CleanName(r.From, 512)
		r.Setting, r.SetIn = CleanName(r.Setting, 256), CleanName(r.SetIn, 1024)
		r.Target, r.Via, r.Route = CleanName(r.Target, 256), CleanName(r.Via, 64), CleanName(r.Route, 1024)
		r.MoreReached = max(r.MoreReached, boundary.Uncounted)
		if n := len(r.Reached) - boundary.MaxReachedFrom; n > 0 {
			r.Reached = r.Reached[:boundary.MaxReachedFrom]
			if r.MoreReached != boundary.Uncounted {
				r.MoreReached += n
			}
		}
		for j := range r.Reached {
			r.Reached[j] = CleanName(r.Reached[j], 1024)
		}
	}
	for i := range b.Defs {
		d := &b.Defs[i]
		if len(d.Key) > 1024 || stripControls(d.Key) != d.Key || len(d.File) > 1024 || stripControls(d.File) != d.File {
			return fmt.Errorf("bundle field defs[%d] has a malformed key or file", i)
		}
		d.Name = CleanName(d.Name, 512)
		d.Kind = CleanName(d.Kind, 64)
		d.Signature = CleanSignature(d.Signature)
		d.Symbol, d.Via = CleanName(d.Symbol, 1024), CleanName(d.Via, 64)
		d.Request, d.Response = CleanName(d.Request, 256), CleanName(d.Response, 256)
		d.Service, d.Called = CleanName(d.Service, 256), CleanName(d.Called, 256)
		d.MoreReaches, d.MoreTables, d.MoreTypes = max(d.MoreReaches, 0), max(d.MoreTables, 0), max(d.MoreTypes, 0)
		if n := len(d.Reaches) - boundary.MaxReaches; n > 0 {
			d.Reaches = d.Reaches[:boundary.MaxReaches]
			d.MoreReaches += n
		}
		for j := range d.Reaches {
			o := &d.Reaches[j]
			o.Setting, o.SetIn = CleanName(o.Setting, 256), CleanName(o.SetIn, 1024)
			o.Path = CleanName(boundary.MaskPath(o.Target, o.Path), 1024)
			o.Key, o.Target, o.File = CleanName(boundary.MaskKey(o.Target, o.Key), 1024), CleanName(o.Target, 256), CleanName(o.File, 1024)
		}
		if v := d.Setting; v != nil {
			v.Host, v.Path, v.Workload = CleanName(v.Host, 256), CleanName(boundary.MaskPath(v.Host, v.Path), 512), CleanName(v.Workload, 256)
		}
		if f := d.Forward; f != nil {
			f.From, f.To, f.Target = CleanName(f.From, 1024), CleanName(f.To, 1024), CleanName(f.Target, 256)
			if len(f.Methods) > 16 {
				f.Methods = f.Methods[:16]
			}
			for j := range f.Methods {
				f.Methods[j] = CleanName(f.Methods[j], 16)
			}
			if len(f.Hosts) > boundary.MaxHosts {
				f.Hosts = nil // as Prism uploads it: for any host
			}
			for j := range f.Hosts {
				f.Hosts[j] = CleanName(f.Hosts[j], 256)
			}
		}
		if n := len(d.Types) - MaxDefTypes; n > 0 {
			d.Types = d.Types[:MaxDefTypes]
			d.MoreTypes += n
		}
		for j := range d.Types {
			t := &d.Types[j]
			t.Name = CleanName(t.Name, 256)
			t.More = max(t.More, 0)
			if n := len(t.Fields) - MaxTypeFields; n > 0 {
				t.Fields = t.Fields[:MaxTypeFields]
				t.More += n
			}
			for k := range t.Fields {
				t.Fields[k] = CleanName(t.Fields[k], 160)
			}
		}
	}
	if s := b.Boundaries; s != nil {
		if len(s.Services) > 1000 {
			s.Services = s.Services[:1000]
		}
		for i := range s.Services {
			s.Services[i] = CleanName(s.Services[i], 256)
		}
		if len(s.Gaps) > MaxBoundaryGaps {
			s.Gaps = s.Gaps[:MaxBoundaryGaps]
		}
		for i := range s.Gaps {
			s.Gaps[i].File, s.Gaps[i].Why = CleanName(s.Gaps[i].File, 1024), CleanName(s.Gaps[i].Why, 512)
		}
	}
	// Format 2: a site's instance must exist; free text is bounded.
	for i := range b.Refs {
		if d := b.Refs[i].Dep; d < 0 || d > len(b.Dependencies) {
			return fmt.Errorf("bundle field refs[%d] names dependency %d of %d", i, d, len(b.Dependencies))
		}
	}
	for i := range b.Dependencies {
		d := &b.Dependencies[i]
		for _, f := range []*string{&d.Scope, &d.Ecosystem, &d.Name, &d.Version, &d.Evidence, &d.Source, &d.Path} {
			*f = CleanName(*f, 512)
		}
		d.Note = CleanName(d.Note, 1024)
	}
	for i := range b.Coverage {
		c := &b.Coverage[i]
		c.Language, c.State, c.Detail = CleanName(c.Language, 64), CleanName(c.State, 64), CleanName(c.Detail, 1024)
	}
	if b.Index != nil {
		for _, f := range []*string{&b.Index.Head, &b.Index.Ref, &b.Index.Built, &b.Index.Resolver} {
			*f = CleanName(*f, 256)
		}
	}
	return nil
}

// KeyLeafPath is the symbol part of a key: jvm:com.acme#Type.method ->
// Type.method.
func KeyLeafPath(key string) string {
	if i := strings.IndexByte(key, '#'); i >= 0 {
		return key[i+1:]
	}
	return key
}

// KeyLeaf is the last name segment of a key: go:mod/pkg#Type.Method -> Method.
func KeyLeaf(key string) string { return keyLeaf(key) }

func keyLeaf(key string) string {
	name := key
	if i := strings.IndexByte(name, '#'); i >= 0 {
		name = name[i+1:]
	}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	return name
}
