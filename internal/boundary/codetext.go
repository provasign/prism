package boundary

import (
	"bytes"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// The extractors that search a file as text must not take what is only
// written about for code: a route in a comment, in a docstring or in a
// string is none. codeText is a file without its comments, that knows where
// its strings are.
type codeText struct {
	text   string
	starts []int    // starts[i] is the offset of line i+1
	strs   [][2]int // the insides of its strings, in order; the holes of a template are not in them
}

// readCode reads a file. Lines of limit bytes and more are left empty
// (generated code); 0 is no limit. A language it does not know has only its
// whole-line comments taken out.
func readCode(name, lang string, lines []string, limit int) codeText {
	r := codeReader{lang: lang, markup: lang == "js" && !strings.HasSuffix(name, ".ts")}
	starts := make([]int, len(lines))
	size := 0
	for i, l := range lines {
		starts[i] = size
		size += len(l) + 1
	}
	r.src = make([]byte, 0, size)
	for _, l := range lines {
		r.src = append(append(r.src, l...), '\n')
	}
	if len(r.src) > 2 && string(r.src[:3]) == "\xef\xbb\xbf" {
		copy(r.src, "   ")
	}
	if strings.HasSuffix(name, ".vue") {
		// Only the scripts are code; the template is markup, with its
		// apostrophes and its own handlers.
		for at := 0; ; {
			open := vueScript.FindIndex(r.src[at:])
			if open == nil {
				break
			}
			from, to := at+open[1], len(r.src)
			if end := bytes.Index(r.src[from:], []byte("</script")); end >= 0 {
				to = from + end
			}
			r.markup = vueMarkup.Match(r.src[at+open[0] : from])
			r.read(from, to, 0)
			at, r.noEnd, r.unclosed, r.endless = to, nil, 0, 0
		}
	} else {
		r.read(0, len(r.src), 0)
	}
	sort.Slice(r.strs, func(i, j int) bool { return r.strs[i][0] < r.strs[j][0] })
	return dropLong(codeText{starts: starts, strs: r.strs}, r.src, limit)
}

var (
	vueScript = regexp.MustCompile(`<script\b[^>]*>`)
	vueMarkup = regexp.MustCompile(`\blang\s*=\s*["']?[jt]sx\b`)
)

// dropLong leaves out the content of long lines and carriage returns.
func dropLong(t codeText, src []byte, limit int) codeText {
	was := t.starts
	now := make([]int, len(was))
	kept := make([]int, len(was))
	out := src[:0]
	for i, from := range was {
		to := len(src) - 1
		if i+1 < len(was) {
			to = was[i+1] - 1
		}
		if to > from && src[to-1] == '\r' {
			to--
		}
		if limit > 0 && to-from >= limit {
			to = from
		}
		now[i], kept[i] = len(out), to-from
		out = append(append(out, src[from:to]...), '\n')
	}
	moved := func(p int) int {
		i := sort.Search(len(was), func(i int) bool { return was[i] > p }) - 1
		return now[i] + min(p-was[i], kept[i])
	}
	for i, s := range t.strs {
		t.strs[i] = [2]int{moved(s[0]), moved(s[1])}
	}
	t.text, t.starts = string(out), now
	return t
}

// inString reports whether the byte at p is inside a string.
func (t *codeText) inString(p int) bool {
	i := sort.Search(len(t.strs), func(i int) bool { return t.strs[i][1] > p })
	return i < len(t.strs) && t.strs[i][0] <= p
}

// code is FindAllStringSubmatchIndex without what starts inside a string.
func (t *codeText) code(re *regexp.Regexp) [][]int {
	return t.outside(re.FindAllStringSubmatchIndex(t.text, -1))
}

func (t *codeText) outside(found [][]int) [][]int {
	out := make([][]int, 0, len(found))
	for _, loc := range found {
		// A pattern may start with what is before the word it looks for.
		p := loc[0]
		for p < loc[1]-1 && !isWordByte(t.text[p]) && strings.IndexByte("@#$.", t.text[p]) < 0 {
			p++
		}
		if !t.inString(p) {
			out = append(out, loc)
		}
	}
	return out
}

func isWordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

type codeReader struct {
	lang   string
	markup bool // elements may stand in the code: JSX
	src    []byte
	strs   [][2]int
	gone   []blanked
	// What keeps the work in proportion to the file: how many templates and
	// elements deep it is, how many of them did not end (what is in one is
	// then read again), and how many comments did not.
	deep     int
	endless  int
	unclosed int
	noEnd    map[string]bool // ends of strings that are not found any more
}

const (
	maxTemplates = 30
	maxEndless   = 10
	maxUnclosed  = 50
	maxPattern   = 500 // bytes of a regular expression
)

// codeLangs are the languages codeReader knows.
var codeLangs = map[string]bool{"go": true, "python": true, "rust": true, "js": true, "csharp": true, "java": true, "kotlin": true}

// blanked is a comment that was taken out.
type blanked struct {
	at   int
	text string
}

func (r *codeReader) blank(from, to int) {
	if r.deep > 0 {
		r.gone = append(r.gone, blanked{from, string(r.src[from:to])})
	}
	for i := from; i < to; i++ {
		if r.src[i] != '\n' && r.src[i] != '\r' {
			r.src[i] = ' '
		}
	}
}

// mark is what was found so far, for what turns out to be no string and no
// element: what was read as its inside is then read again as what it is.
type readMark struct{ strs, gone int }

func (r *codeReader) mark() readMark { return readMark{len(r.strs), len(r.gone)} }

func (r *codeReader) back(m readMark) int {
	r.strs = r.strs[:m.strs]
	for i := len(r.gone) - 1; i >= m.gone; i-- {
		copy(r.src[r.gone[i].at:], r.gone[i].text)
	}
	r.gone = r.gone[:m.gone]
	r.endless++
	return 0
}

func (r *codeReader) has(i, to int, s string) bool {
	return i+len(s) <= to && string(r.src[i:i+len(s)]) == s
}

// lineEnd is where the line of i ends.
func (r *codeReader) lineEnd(i, to int) int {
	for i < to && r.src[i] != '\n' {
		i++
	}
	return i
}

// read goes over src[from:to]. In a template's hole (depth > 0) it stops at
// the brace that ends it and returns where that is; else it returns to.
//
// What does not end (a quote in markup, a mark in a pattern) is taken for
// the one character it is.
func (r *codeReader) read(from, to, depth int) int {
	braces, brackets := 0, 0
	for i := from; i < to; {
		c := r.src[i]
		switch {
		case r.lang == "python" && c == '#', !codeLangs[r.lang] && c == '/' && r.has(i, to, "//") && r.startsLine(i),
			codeLangs[r.lang] && r.lang != "python" && r.has(i, to, "//") && (r.lang != "js" || i == 0 || r.src[i-1] != ':'):
			end := r.lineEnd(i, to)
			r.blank(i, end)
			i = end
			continue
		case c == '#' && r.lang == "csharp" && r.startsLine(i): // #region Don't
			end := r.lineEnd(i, to)
			r.blank(i, end)
			i = end
			continue
		case !codeLangs[r.lang]:
			i++
			continue
		case c == '/' && r.lang == "js" && r.regexAt(i):
			// Without an end it is a slash, and starts no comment either.
			i = max(i+1, r.regexEnd(i, to))
			continue
		case r.lang != "python" && r.has(i, to, "/*"):
			if end := r.blockEnd(i, to); end > 0 {
				r.blank(i, end)
				i = end
				continue
			}
		case c == '<' && r.markup && r.elementAt(i):
			if end := r.element(i, to); end > 0 {
				i = end
				continue
			}
		case c == '"' || c == '\'' || c == '`':
			open, end := r.str(i, to)
			if end == 0 {
				break
			}
			if r.lang == "python" && brackets == 0 && r.isDocstring(i, end, to) {
				r.blank(i, end)
			} else if open > 0 { // else it has marked its own
				r.strs = append(r.strs, [2]int{open, end - (open - i)})
			}
			i = end
			continue
		case c == ':' && depth > 0 && brackets == 0 && r.lang != "js" && !r.has(i+1, to, ":") && r.src[i-1] != ':':
			return r.formatEnd(i+1, to)
		case c == '{':
			braces++
			brackets++
		case c == '}':
			if depth > 0 && braces == 0 {
				return i
			}
			braces--
			brackets = max(0, brackets-1)
		case c == '(' || c == '[':
			brackets++
		case c == ')' || c == ']':
			brackets = max(0, brackets-1)
		}
		i++
	}
	return to
}

// formatEnd is where a hole ends whose format starts at i: {n:#x}, {d:dd//MM}.
// That is no code, but for the holes in it.
func (r *codeReader) formatEnd(i, to int) int {
	for ; i < to && r.src[i] != '\n'; i++ {
		switch r.src[i] {
		case '}':
			return i
		case '{':
			end := r.hole(i+1, to)
			if end == 0 {
				return to
			}
			i = end
		}
	}
	return to
}

func (r *codeReader) startsLine(i int) bool {
	for i--; i >= 0 && r.src[i] != '\n'; i-- {
		if r.src[i] != ' ' && r.src[i] != '\t' {
			return false
		}
	}
	return true
}

func (r *codeReader) blockEnd(i, to int) int {
	nests := r.lang == "rust" || r.lang == "kotlin"
	if r.unclosed >= maxUnclosed {
		return 0
	}
	depth := 1
	for j := i + 2; j+1 < to; j++ {
		switch {
		case r.src[j] == '*' && r.src[j+1] == '/':
			if depth--; depth == 0 {
				return j + 2
			}
			j++
		case nests && r.src[j] == '/' && r.src[j+1] == '*':
			depth++
			j++
		}
	}
	if r.unclosed++; !nests {
		r.unclosed = maxUnclosed // there is no end after this
	}
	return 0
}

// str is the string whose first quote is at i: where its inside starts and
// where it ends, with its quotes. end is 0 when it does not end. open is 0
// for one with code in it, whose text is marked already.
func (r *codeReader) str(i, to int) (open, end int) {
	quote := r.src[i]
	triple := string([]byte{quote, quote, quote})
	if f, ok := r.formatted(i, to); ok {
		if end := r.template(i, to, f); end > 0 {
			return 0, end
		}
	}
	switch {
	case quote == '`':
		if r.lang == "js" {
			return 0, 0
		}
		if r.lang != "go" {
			return 0, 0
		}
		return i + 1, r.closed(i+1, to, "`", false, true)
	case quote == '\'' && r.lang != "python" && r.lang != "js": // a character, or a lifetime of Rust
		if i+1 < to && r.src[i+1] == '\\' {
			if end := r.closed(i+1, min(to, i+13), "'", true, false); end > 0 {
				return i + 1, end
			}
			return 0, 0
		}
		// One character and no more: <'a, 'b> is none.
		_, n := utf8.DecodeRune(r.src[i+1 : to])
		if n > 0 && r.src[i+1] != '\'' && r.has(i+1+n, to, "'") {
			return i + 1, i + n + 2
		}
		return 0, 0
	case r.lang == "csharp" && i > 0 && (r.src[i-1] == '@' || r.src[i-1] == '$' && i > 1 && r.src[i-2] == '@'):
		for j := i + 1; j < to && !r.noEnd["@"]; j++ { // @"…", where "" is a quote
			if r.src[j] == '"' {
				if j+1 >= to || r.src[j+1] != '"' {
					return i + 1, j + 1
				}
				j++
			}
		}
		r.never("@")
		return 0, 0
	case r.has(i, to, triple) && (r.lang == "python" || quote == '"' && (r.lang == "java" || r.lang == "kotlin" || r.lang == "csharp")):
		n := 3
		for r.lang == "csharp" && n < 12 && i+n < to && r.src[i+n] == '"' {
			n++ // as many quotes as the text needs
		}
		return i + n, r.closed(i+n, to, strings.Repeat(string(quote), n), r.lang == "python" || r.lang == "java", true)
	case r.lang == "rust":
		j := i
		for j > 0 && r.src[j-1] == '#' {
			j--
		}
		if j > 0 && r.src[j-1] == 'r' && (j < 2 || !isWordByte(r.src[j-2]) || r.src[j-2] == 'b') {
			return i + 1, r.closed(i+1, to, `"`+strings.Repeat("#", i-j), false, true)
		}
		return i + 1, r.closed(i+1, to, `"`, true, true)
	}
	return i + 1, r.closed(i+1, to, string(quote), true, false)
}

// closed is the offset after the next end from i on, 0 when there is none.
func (r *codeReader) closed(i, to int, end string, escapes, lines bool) int {
	if lines && r.noEnd[end] {
		return 0
	}
	for ; i < to; i++ {
		switch {
		case r.src[i] == '\\' && escapes:
			i++
		case r.src[i] == end[0] && r.has(i, to, end):
			return i + len(end)
		case r.src[i] == '\n' && !lines:
			return 0
		}
	}
	if lines {
		r.never(end)
	}
	return 0
}

// never notes that a mark is not found from here on.
func (r *codeReader) never(end string) {
	if r.noEnd == nil {
		r.noEnd = map[string]bool{}
	}
	r.noEnd[end] = true
}

// holed is how a string with code in it is written.
type holed struct {
	open    int    // the length of its first mark
	end     string // its last one
	hole    string // what a hole starts with
	twice   bool   // the brace written twice is a brace
	escapes bool
	quotes  bool // "" is a quote
	lines   bool
}

// formatted is the form of the string whose first quote is at i, when that
// is one with holes: `${a}`, $"{a}", f"{a}".
func (r *codeReader) formatted(i, to int) (f holed, ok bool) {
	quote := r.src[i]
	three := strings.Repeat(string(quote), 3)
	switch {
	case r.lang == "js" && quote == '`':
		return holed{open: 1, end: "`", hole: "${", escapes: true, lines: true}, true
	case r.lang == "csharp" && quote == '"':
		n, at := 0, false
		for j := i - 1; j >= 0 && i-j < 12 && (r.src[j] == '$' || r.src[j] == '@'); j-- {
			if r.src[j] == '$' {
				n++
			} else {
				at = true
			}
		}
		if n == 0 {
			return f, false
		}
		if r.has(i, to, three) && !at {
			q := 3
			for q < 12 && i+q < to && r.src[i+q] == '"' {
				q++
			}
			return holed{open: q, end: strings.Repeat(`"`, q), hole: strings.Repeat("{", n), lines: true}, true
		}
		return holed{open: 1, end: `"`, hole: "{", twice: true, escapes: !at, quotes: at, lines: at}, true
	case r.lang == "python" && (quote == '"' || quote == '\''):
		raw := false
		for j := i - 1; j >= 0 && i-j < 3 && strings.IndexByte("fFrR", r.src[j]) >= 0; j-- {
			ok = ok || r.src[j] == 'f' || r.src[j] == 'F'
			raw = raw || r.src[j] == 'r' || r.src[j] == 'R'
			if j > 0 && isWordByte(r.src[j-1]) && strings.IndexByte("fFrR", r.src[j-1]) < 0 {
				return f, false // the end of a word
			}
		}
		if !ok {
			return f, false
		}
		f = holed{open: 1, end: string(quote), hole: "{", twice: true, escapes: true}
		if r.has(i, to, three) {
			f.open, f.end, f.lines = 3, three, true
		}
		return f, true
	}
	return f, false
}

// template reads a string with holes: its text is a string, what is in the
// holes is code. It returns the offset after it, 0 when it does not end.
func (r *codeReader) template(i, to int, f holed) int {
	if r.deep >= maxTemplates || r.endless >= maxEndless {
		return 0
	}
	r.deep++
	defer func() { r.deep-- }()
	mark := r.mark()
	at := i + f.open
	for j := at; j < to; j++ {
		switch {
		case f.escapes && r.src[j] == '\\':
			j++
		case r.src[j] == f.end[0] && r.has(j, to, f.end):
			if f.quotes && r.has(j+1, to, `"`) {
				j++
				continue
			}
			r.strs = append(r.strs, [2]int{at, j})
			return j + len(f.end)
		case r.src[j] == '\n' && !f.lines:
			return r.back(mark)
		case f.twice && r.has(j, to, "{{"):
			j++
		case r.has(j, to, f.hole):
			end := r.hole(j+len(f.hole), to)
			if end == 0 {
				return r.back(mark)
			}
			r.strs = append(r.strs, [2]int{at, j + len(f.hole)})
			at = end
			j = end + len(f.hole) - 2 // "}}" ends a hole of "{{"
			if f.hole == "${" {
				j = end
			}
		}
	}
	return r.back(mark)
}

// hole reads the code of a hole and returns where its brace is.
func (r *codeReader) hole(from, to int) int {
	if end := r.read(from, to, 1); end < to {
		return end
	}
	return 0
}

// before is the last byte before i that is no space, and where it is.
func (r *codeReader) before(i int) (byte, int) {
	for i--; i >= 0; i-- {
		if c := r.src[i]; c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			return c, i
		}
	}
	return 0, -1
}

// startsValue are the words after which a value starts.
func startsValue(word string) bool {
	switch word {
	case "return", "typeof", "case", "in", "of", "do", "else", "void", "delete", "await", "yield", "default":
		return true
	}
	return false
}

func (r *codeReader) wordEnding(j int) string {
	k := j
	for k >= 0 && j-k < 12 && isWordByte(r.src[k]) {
		k--
	}
	return string(r.src[k+1 : j+1])
}

// elementAt reports whether the "<" at i starts an element of JSX, and is
// no comparison and no type argument.
func (r *codeReader) elementAt(i int) bool {
	if i+1 >= len(r.src) || r.src[i+1] != '>' && (!isWordByte(r.src[i+1]) || r.src[i+1] <= '9') {
		return false
	}
	c, j := r.before(i)
	return j < 0 || strings.IndexByte("(,=:[!&|?{};>", c) >= 0 || isWordByte(c) && startsValue(r.wordEnding(j))
}

// element reads the JSX element at i, with all in it, and returns the offset
// after it; 0 when it is none. Its text is no code and no string: only what
// is in braces is read.
func (r *codeReader) element(i, to int) int {
	if r.deep >= maxTemplates || r.endless >= maxEndless {
		return 0
	}
	r.deep++
	defer func() { r.deep-- }()
	mark := r.mark()
	open := 0
	for j := i; j < to; {
		switch c := r.src[j]; {
		case c == '<' && r.has(j, to, "</"):
			n := bytes.IndexByte(r.src[j:to], '>')
			if n < 0 {
				j = to
				continue
			}
			j += n + 1
			if open--; open <= 0 {
				return j
			}
		case c == '<':
			end, closed := r.tag(j, to)
			if end == 0 {
				j = to
				continue
			}
			j = end
			if !closed {
				open++
			} else if open == 0 {
				return j
			}
		case c == '{':
			end := r.hole(j+1, to)
			if end == 0 {
				j = to
				continue
			}
			j = end + 1
		default:
			j++
		}
	}
	return r.back(mark)
}

// tag reads one opening tag: the offset after it, and whether it closes
// itself. 0 when it is no tag: <T,>(x: T) => x, <T extends U>(…).
func (r *codeReader) tag(i, to int) (end int, closed bool) {
	j := i + 1
	for j < to && (isWordByte(r.src[j]) || strings.IndexByte(".-:", r.src[j]) >= 0) {
		j++
	}
	for j < to {
		switch c := r.src[j]; {
		case c == '>':
			return j + 1, r.src[j-1] == '/'
		case c == '"' || c == '\'':
			n := bytes.IndexByte(r.src[j+1:to], c)
			if n < 0 {
				return 0, false
			}
			r.strs = append(r.strs, [2]int{j + 1, j + 1 + n})
			j += n + 2
		case c == '{':
			if j = r.hole(j+1, to); j == 0 {
				return 0, false
			}
			j++
		case c == '<': // <Table<Row> …>
			n := 0
			for ; j < to; j++ {
				if r.src[j] == '<' {
					n++
				} else if r.src[j] == '>' {
					if n--; n == 0 {
						break
					}
				}
			}
			j++
		case r.has(j, to, "/*"):
			end := r.blockEnd(j, to)
			if end == 0 {
				return 0, false
			}
			r.blank(j, end)
			j = end
		case r.has(j, to, "//"):
			end := r.lineEnd(j, to)
			r.blank(j, end)
			j = end
		case isWordByte(c) || strings.IndexByte(" \t\r\n=/-:.$", c) >= 0:
			if r.has(j, to, "extends ") && r.src[j-1] == ' ' {
				return 0, false
			}
			j++
		default:
			return 0, false
		}
	}
	return 0, false
}

// regexAt reports whether the slash at i starts a regular expression, by
// what is before it.
func (r *codeReader) regexAt(i int) bool {
	if i+1 >= len(r.src) || r.src[i+1] == '/' || r.src[i+1] == '*' {
		return false
	}
	c, j := r.before(i)
	switch {
	case (c == '+' || c == '-') && j > 0 && r.src[j-1] == c:
		return false // i++ / 2
	case j < 0 || strings.IndexByte("(,=:[!&|?{;+-*%~^", c) >= 0, c == '>' && j > 0 && r.src[j-1] == '=':
		return true
	case isWordByte(c):
		return startsValue(r.wordEnding(j))
	case c == ')' || c == '}':
		// if (s) /x/.test(s), and not (a + b) / 2.
		end := r.regexEnd(i, len(r.src))
		for end > 0 && end < len(r.src) && r.src[end] >= 'a' && r.src[end] <= 'z' {
			end++
		}
		return end > 0 && end+1 < len(r.src) && r.src[end] == '.' && isWordByte(r.src[end+1])
	}
	return false
}

func (r *codeReader) regexEnd(i, to int) int {
	class := false
	for j := i + 1; j < min(to, i+maxPattern) && r.src[j] != '\n'; j++ {
		switch r.src[j] {
		case '\\':
			j++
		case '[':
			class = true
		case ']':
			class = false
		case '/':
			if !class {
				return j + 1
			}
		}
	}
	return 0
}

// isDocstring reports whether the string at i, which ends at end, is a
// statement of its own: a docstring, or a comment written as one.
func (r *codeReader) isDocstring(i, end, to int) bool {
	for i > 0 && strings.IndexByte("fFrRbBuU", r.src[i-1]) >= 0 {
		i--
	}
	if !r.startsLine(i) {
		return false
	}
	if j := bytes.LastIndexByte(r.src[:i], '\n'); j > 0 && bytes.HasSuffix(bytes.TrimSuffix(r.src[max(0, j-2):j], []byte("\r")), []byte("\\")) {
		return false // the line before goes on
	}
	for j := end; j < to && r.src[j] != '\n'; j++ {
		if c := r.src[j]; c == '#' {
			return true
		} else if c != ' ' && c != '\t' && c != '\r' {
			return false
		}
	}
	return true
}
