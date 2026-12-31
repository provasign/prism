package boundary

import (
	"path"
	"regexp"
	"strings"
)

// A label on one line and what it is for below it:
//
//	Password:
//
//	    five golden digits
//
// The lines below say nothing by themselves, so whoever shows only them has
// to know what stands above.

const (
	labelUp    = 60 // lines between a label and the end of what is below it
	labelGap   = 5  // lines without words directly under a label
	valueLines = 40
)

var (
	// labelEnds: a line that ends with a label. Its groups are the
	// rest of the name and the bracket of a call.
	labelEnds = regexp.MustCompile("(?i)(?:^|[^\\w])[\\w.-]*(?:" + secretNames + ")([\\w.-]*)[\"'`*_\\])]*\\s*(?:(?::=|=>|[:=])[*_]*\\s*(?:[|>][+-]?\\d?|[\\[({]|\"\"\"|'''|[\"'`]|<<-?\\s*[\"']?\\w+[\"']?)?\\s*\\\\?|(\\())\\s*(?:\\s(?:#|//).*)?$")
	headLabel = regexp.MustCompile("(?i)^\\s*(?:#{1,6}|={1,6})\\s+(?:[\\w./*_`-]+\\s+){0,4}?[*_`\"]*(?:" + secretNames + ")s?[*_`\":]*\\s*[#=]*\\s*$")
	underHead = regexp.MustCompile("(?i)^\\s*(?:[\\w./*_`-]+\\s+){0,4}?[*_`\"]*(?:" + secretNames + ")s?[*_`\":]*\\s*$")
	tagLabel  = regexp.MustCompile(`(?i)<[\w:.-]*(?:` + secretNames + `)[\w:.-]*(?:\s[^<>]*)?>\s*(?:<!\[CDATA\[)?\s*$`)
	noWords   = regexp.MustCompile(`^[^\p{L}\p{N}]*$`)
	fenceLine = regexp.MustCompile("^\\s*(?:```|~~~)")
	markers   = regexp.MustCompile(`^(?:(?:[>|*+#;:•-]|//|/\*|--|\d{1,3}[.)])\s+)+`)
	remark    = regexp.MustCompile(`^\s*(?://|#|--|\*)`)
	// keyed: "type: string" below an empty "token:". valueKey: "value: x"
	keyed    = regexp.MustCompile("^[\"'`]?([\\w.$/@-]+(?:\\[\\d*\\])?)[\"'`]?\\s*[:=](?:\\s+|$)(.*)$")
	valueKey = regexp.MustCompile(`(?i)^(?:values?|default|examples?|text|plain|plaintext|content|data|is|current|initial)$`)
	onlyWord = regexp.MustCompile(`^[\p{L}\p{N}'’_-]+(?:\s+[\p{L}\p{N}'’_-]+)+[.!]?$`)
)

// codeFile: in these files what stands without quotes is code.
var codeFile = wordSet(`.go .java .kt .kts .scala .groovy .gradle .ts .tsx .js .jsx .mjs .cjs .mts .cts .vue .svelte .cs .fs .vb .py .rs .rb .php .c .h .cc .cpp .cxx .hpp .m .mm .swift .dart
	.lua .pl .pm .r .jl .ex .exs .erl .clj .hs .ml .sql .sh .bash .zsh .ps1 .css .scss .less .html .htm .jsp .proto .graphql .gql .tf .hcl .zig .nim`)

// IsCode reports whether a file is one of a programming language.
func IsCode(name string) bool { return codeFile[strings.ToLower(path.Ext(name))] }

// belowLabels marks the lines that give what a label above them is for.
func belowLabels(name string, file []string, from, to int, hide map[int]string) {
	code := IsCode(name)
	for i := max(0, from-1-labelUp); i < to; i++ {
		if !secretHint.MatchString(file[i]) {
			continue
		}
		l, ok := labelOn(file, i)
		if !ok {
			continue
		}
		at, fenced := i+1, false
		for at < len(file) && at <= i+labelGap && (noWords.MatchString(file[at]) || fenceLine.MatchString(file[at])) {
			fenced = fenced || fenceLine.MatchString(file[at]) // ```text
			at++
		}
		end := at
		for end < len(file) && end < at+valueLines && !noWords.MatchString(file[end]) && (end == at || !ends(file[i], file[at], file[end])) {
			end++
		}
		if at >= end {
			continue
		}
		l.code = l.code || code
		for _, k := range l.values(file[at:end], fenced) {
			if k += at; k >= from-1 && k < to {
				hide[k] = "below the name of a credential"
			}
		}
	}
}

// ends reports whether a line no longer belongs to what is below a label:
// it is not further in than the label, or no remark any more.
func ends(above, first, line string) bool {
	return indent(first) > indent(above) && indent(line) <= indent(above) || strings.HasPrefix(strings.TrimSpace(line), "</") ||
		remark.MatchString(first) && !remark.MatchString(line)
}

// label is what stands above.
type label struct {
	code    bool // what is below it is code
	heading bool
	longer  bool // a name that goes on: tokenUrl
}

func labelOn(file []string, i int) (l label, ok bool) {
	line := strings.TrimRight(file[i], " \t\r")
	bare := strings.TrimLeft(line, " \t\"'`")
	if strings.HasPrefix(bare, "/") && !strings.HasPrefix(bare, "//") && !strings.HasPrefix(bare, "/*") || strings.HasPrefix(bare, "case ") {
		return l, false // the path of an API, a case of a switch
	}
	if m := labelEnds.FindStringSubmatchIndex(line); m != nil {
		l.longer = strings.Trim(strings.ToLower(line[m[2]:m[3]]), "s0123456789") != ""
		l.code = m[4] >= 0
		return l, true
	}
	l.heading = headLabel.MatchString(line) || i+1 < len(file) && underline(file[i+1]) && underHead.MatchString(line)
	return l, l.heading || tagLabel.MatchString(line) || underHead.MatchString(line) && defined(file, i)
}

// defined: what follows is ": five golden digits", which explains the line.
func defined(file []string, i int) bool {
	for i++; i < len(file); i++ {
		if !noWords.MatchString(file[i]) {
			return strings.HasPrefix(strings.TrimSpace(file[i]), ": ")
		}
	}
	return false
}

// belowALabel is the same question about a text that is shown whole.
func belowALabel(text string) bool {
	lines := strings.Split(text, "\n")
	hide := map[int]string{}
	if len(lines) > 1 {
		belowLabels("", lines, 1, len(lines), hide)
	}
	return len(hide) > 0
}

// values gives the places of the lines that may be the value: all of a text,
// or, below a name that has parts with names, what is called its value.
func (l label) values(lines []string, fenced bool) (at []int) {
	if l.heading { // of a section; what it says goes on in sentences
		if len(lines) > 3 || len(lines) > 1 && fenced || keyed.MatchString(strings.TrimSpace(lines[0])) || SecretUnder("password", markers.ReplaceAllString(strings.Join(lines, "\n"), "")) == "" {
			return nil
		}
		return upTo(len(lines))
	}
	if m := keyed.FindStringSubmatch(strings.TrimSpace(markers.ReplaceAllString(strings.TrimSpace(lines[0]), ""))); m != nil {
		if l.code && !strings.ContainsAny(lines[0], ":") {
			return nil
		}
		deep := indent(lines[0])
		inside := false
		for i, line := range lines {
			switch d := indent(line); {
			case d < deep:
				return at
			case d > deep:
				if inside {
					at = append(at, i)
				}
				continue
			}
			inside = false
			if m := keyed.FindStringSubmatch(strings.TrimSpace(line)); m != nil && valueKey.MatchString(m[1]) && l.may(m[2]) {
				at, inside = append(at, i), true
			}
		}
		return at
	}
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if i > 2 && !markers.MatchString(line) {
			break // the text goes on about something else
		}
		if keyed.MatchString(line) && !markers.MatchString(line) {
			break
		}
		if l.may(line) {
			return upTo(len(lines))
		}
	}
	return nil
}

func upTo(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

func indent(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }

func underline(line string) bool {
	line = strings.TrimSpace(line)
	return len(line) > 2 && (strings.Trim(line, "-") == "" || strings.Trim(line, "=") == "" || strings.Trim(line, "~") == "")
}

// may reports whether a line below the label may give the value.
func (l label) may(line string) bool {
	bare := markers.ReplaceAllString(line, "")
	if bare == "" {
		return false
	}
	if !l.code || bare != line && !strings.HasPrefix(line, "*") { // or a remark
		return SecretInDocument("password: "+bare) != ""
	}
	for _, m := range aLiteral.FindAllStringSubmatch(bare, -1) {
		if v := m[1] + m[2] + m[3]; v != "" && Secret(`password: "`+v+`"`) != "" || !l.longer && wordsOfASecret("", v) {
			return true
		}
	}
	return !l.longer && onlyWord.MatchString(bare) && !codeWord.MatchString(bare) && wordsOfASecret("", bare)
}

// secretInCode is Secret for a line of a program. What a remark says after a
// label counts too, and a text of several words given to a credential:
// expressions have several words more often.
func secretInCode(line string) string {
	if why := Secret(line); why != "" || !secretHint.MatchString(line) {
		return why
	}
	said := strings.TrimSpace(line)
	if !markers.MatchString(said) {
		if m := labelAt.FindStringSubmatchIndex(line); m != nil && strings.IndexByte("\"'`", line[m[2]]) >= 0 {
			if v := aLiteral.FindStringSubmatch(line[m[2]:m[3]]); v != nil && wordsOfASecret("", v[1]+v[2]+v[3]) {
				return "value of a credential"
			}
		}
		at := comment.FindStringIndex(line)
		if at == nil {
			return ""
		}
		said = strings.TrimSpace(line[at[0]:])
	}
	return SecretInDeclaration(markers.ReplaceAllString(said, ""))
}
