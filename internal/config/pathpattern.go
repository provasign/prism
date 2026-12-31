package config

import (
	"path"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

// A pattern somebody writes in sensitive_paths means what it means in a
// .gitignore: a name counts in any folder, with a slash at the beginning or
// inside it counts from the folder of the settings, and a folder is all
// that is in it. Where a text can be read in more than one way, every
// reading counts, because a reading that is passed over is a file that is
// shown: brackets are a set of characters and also stand for themselves
// (src/[id]/page.tsx), a backslash parts folders and also escapes. The case
// of letters does not matter, nor how an accent is composed.
type pattern struct {
	re  *regexp.Regexp // nil: any file
	bad string         // why the pattern may mean something that is not read
}

var patterns sync.Map // text -> *pattern

func compiled(text string) *pattern {
	if p, ok := patterns.Load(text); ok {
		return p.(*pattern)
	}
	p := compile(text)
	patterns.Store(text, p)
	return p
}

// CheckPathPattern says why it is not sure which files a pattern means, ""
// when it is.
func CheckPathPattern(text string) string { return compiled(text).bad }

// MatchPathPattern reports whether a pattern means the file, whose path is
// clean and parted by slashes.
func MatchPathPattern(text, file string) bool {
	p := compiled(text)
	return p.re == nil || p.re.MatchString(file)
}

func compile(text string) *pattern {
	p := &pattern{}
	var ways []string
	sure := false
	add := func(s string, escapes bool) {
		p.bad = ""
		if way := p.way(s, escapes); way != "" {
			ways = append(ways, way)
			sure = sure || p.bad == ""
		}
	}
	for _, s := range []string{text, strings.TrimSpace(text)} {
		if strings.Contains(s, `\`) {
			add(s, true)
		}
		add(strings.ReplaceAll(s, `\`, "/"), false)
	}
	if sure {
		p.bad = "" // one reading is sound, and the others count too
	}
	if len(ways) == 0 {
		ways = []string{`[^\x00-\x{10FFFF}]`} // nothing was named
	}
	re, err := regexp.Compile(`(?is)^(?:` + strings.Join(ways, "|") + `)$`)
	if err != nil {
		p.doubt("it is too long")
		return p
	}
	p.re = re
	return p
}

func (p *pattern) doubt(why string) {
	if p.bad == "" {
		p.bad = why
	}
}

// way is the expression for one reading of a pattern.
func (p *pattern) way(s string, escapes bool) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	if strings.HasPrefix(s, "~/") {
		p.doubt("~ is a folder outside the repository")
	}
	for _, part := range strings.Split(s, "/") {
		if part == ".." {
			p.doubt(".. leads out of the folder")
		}
	}
	name := strings.TrimPrefix(path.Clean("/"+s), "/")
	if name == "" || name == "**" {
		return ".*"
	}
	from := "(?:.*/)?"
	if strings.Contains(strings.TrimRight(s, "/"), "/") {
		from = ""
	}
	t := translation{p: p, escapes: escapes}
	t.text([]rune(name))
	return from + t.out.String() + "(?:/.*)?"
}

type translation struct {
	p       *pattern
	escapes bool
	depth   int // of braces
	out     strings.Builder
}

func (t *translation) text(r []rune) {
	for i := 0; i < len(r); i++ {
		switch c := r[i]; {
		case c == '\\' && t.escapes && i+1 < len(r):
			i++
			t.out.WriteString(regexp.QuoteMeta(string(r[i])))
		case c == '*':
			i = t.stars(r, i)
		case c == '?':
			t.out.WriteString("[^/]")
		case c == '[':
			i = t.set(r, i)
		case c == '{':
			i = t.braces(r, i)
		case c == '}':
			t.p.doubt("a } without its {; a comma inside of { } needs quotes around the name")
			t.out.WriteString(`\}`)
		default:
			i = t.letter(r, i)
		}
	}
}

// stars: ** as a whole folder is any number of folders.
func (t *translation) stars(r []rune, i int) int {
	end := i
	for end < len(r) && r[end] == '*' {
		end++
	}
	alone := end-i > 1 && (i == 0 || r[i-1] == '/') && (end == len(r) || r[end] == '/')
	switch {
	case alone && end < len(r) && t.depth == 0:
		t.out.WriteString("(?:[^/]+/)*")
		return end
	case alone:
		t.out.WriteString(".*")
	default:
		t.out.WriteString("[^/]*")
	}
	return end - 1
}

// set: [abc], [a-c] and [!a] are one character, or the text as it stands.
func (t *translation) set(r []rune, i int) int {
	at := i + 1
	not := at < len(r) && (r[at] == '!' || r[at] == '^')
	if not {
		at++
	}
	var items strings.Builder
	good := true
	first := at
	// next takes one character of the set.
	next := func() (rune, bool) {
		if at < len(r) && r[at] == '\\' && t.escapes {
			at++
		}
		if at >= len(r) || r[at] == '/' {
			return 0, false
		}
		at++
		return r[at-1], true
	}
	for at >= len(r) || r[at] != ']' || at == first {
		if at+1 < len(r) && r[at] == '[' && (r[at+1] == ':' || r[at+1] == '=') {
			good = false // [[:alpha:]]
		}
		lo, ok := next()
		if !ok {
			t.p.doubt("a [ that is not closed; write ? for a name that has one")
			t.out.WriteString(`\[`)
			return i
		}
		hi := lo
		if at+1 < len(r) && r[at] == '-' && r[at+1] != ']' {
			at++
			if hi, ok = next(); !ok {
				t.p.doubt("a [ that is not closed; write ? for a name that has one")
				t.out.WriteString(`\[`)
				return i
			}
		}
		good = good && lo <= hi
		items.WriteString(`\x{` + hex(lo) + `}-\x{` + hex(hi) + `}`)
	}
	literal := regexp.QuoteMeta(string(r[i : at+1]))
	switch {
	case !good:
		t.p.doubt(string(r[i:at+1]) + " is not a set of characters that Prism reads")
		t.out.WriteString(literal)
	case not:
		t.out.WriteString("(?:[^/" + items.String() + "]|" + literal + ")")
	default:
		t.out.WriteString("(?:[" + items.String() + "]|" + literal + ")")
	}
	return at
}

func hex(r rune) string {
	const digits = "0123456789abcdef"
	out := ""
	for ; r > 0 || out == ""; r >>= 4 {
		out = string(digits[r&15]) + out
	}
	return out
}

// braces: {a,b} is either of them, or the text as it stands.
func (t *translation) braces(r []rune, i int) int {
	depth, end := 0, -1
	cuts := []int{i}
	for j := i; j < len(r) && end < 0; j++ {
		switch {
		case r[j] == '\\' && t.escapes:
			j++
		case r[j] == '{':
			depth++
		case r[j] == '}':
			if depth--; depth == 0 {
				end = j
			}
		case r[j] == ',' && depth == 1:
			cuts = append(cuts, j)
		}
	}
	if end < 0 || t.depth > 3 {
		t.p.doubt("a { that is not closed; a comma inside of { } needs quotes around the name")
		t.out.WriteString(`\{`)
		return i
	}
	t.depth++
	defer func() { t.depth-- }()
	t.out.WriteString(`(?:\{`)
	t.text(r[i+1 : end])
	t.out.WriteString(`\}`)
	if len(cuts) > 1 {
		cuts = append(cuts, end)
		for k := range len(cuts) - 1 {
			t.out.WriteString("|")
			t.text(r[cuts[k]+1 : cuts[k+1]])
		}
	}
	t.out.WriteString(")")
	return end
}

// letter: é is one character or two, by who wrote the name of the file and
// who the pattern.
func (t *translation) letter(r []rune, i int) int {
	end := i + 1
	for end < len(r) && unicode.Is(unicode.M, r[end]) {
		end++
	}
	is := regexp.QuoteMeta(string(r[i:end]))
	switch {
	case r[i] == '/':
		t.out.WriteString("/")
		return i
	case end > i+1:
		is = "(?:" + is + `|[^\x00-\x7f])`
	case r[i] > unicode.MaxASCII:
		is = "(?:" + is + `|[^/]\p{M}+)`
	}
	t.out.WriteString(is)
	return end - 1
}
