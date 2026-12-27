package core

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/provasign/prism/v2/internal/grove"
)

// declNamePosition finds where a declaration writes its own name: line and
// column, counted from 1, or 0 when it is not found. A symbol's span starts
// at its annotations and doc comment, and those name things too
// (`@Operation(summary = "save the user")` above save), as does a Go
// receiver (`func (e Error) Error()`). So comments, strings and whole
// annotations are passed over, and a name that is called, being followed by
// its parameters, wins over one that is not.
func declNamePosition(src []string, d grove.SymbolRecord) (line, col int) {
	start := d.Span.Start
	if d.Name == "" || start <= 0 || start > len(src) {
		return 0, 0
	}
	end := len(src)
	if d.Span.End >= start && d.Span.End < end {
		end = d.Span.End
	}
	if end > start+declNameLines {
		end = start + declNameLines
	}
	text := strings.Join(src[start-1:end], "\n")
	first := -1
	callable := isCallableKind(d.Kind)
	scanDeclaration(text, d.Language, func(at int) bool {
		if !wordAt(text, at, d.Name) {
			return false
		}
		if first < 0 {
			first = at
		}
		if callable && !opensParameters(text[at+len(d.Name):]) {
			return false
		}
		first = at
		return true
	})
	if first < 0 {
		return 0, 0
	}
	line = start + strings.Count(text[:first], "\n")
	return line, first - strings.LastIndexByte(text[:first], '\n')
}

// declNameLines is how far below its start a declaration's name is looked
// for: a Spring or Swagger annotation runs over dozens of lines.
const declNameLines = 200

// wordAt reports whether name stands at text[at:] as a whole identifier.
func wordAt(text string, at int, name string) bool {
	if !strings.HasPrefix(text[at:], name) {
		return false
	}
	before, _ := utf8.DecodeLastRuneInString(text[:at])
	after, _ := utf8.DecodeRuneInString(text[at+len(name):])
	ident := func(r rune) bool { return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	return (at == 0 || !ident(before)) && (at+len(name) == len(text) || !ident(after))
}

// opensParameters: what follows a function's name is its parameters, or its
// type parameters.
func opensParameters(rest string) bool {
	rest = strings.TrimLeft(rest, " \t?!`")
	return rest != "" && strings.IndexByte("(<[", rest[0]) >= 0
}

// scanDeclaration calls at for each position of text that is code and not
// part of an annotation, until at returns true.
func scanDeclaration(text, lang string, at func(int) bool) {
	hash, js := false, false
	switch lang {
	case "python", "ruby", "php":
		hash = true
	case "typescript", "tsx", "javascript", "jsx":
		js = true
	}
	begun := false // some code of the declaration itself was seen
	lineStart := true
	for i := 0; i < len(text); {
		c, rest := text[i], text[i:]
		switch {
		case c == '\n':
			lineStart = true
			i++
			continue
		case c == ' ' || c == '\t' || c == '\r':
			i++
			continue
		case strings.HasPrefix(rest, "//") && lang != "python" && lang != "ruby", c == '#' && (hash || lineStart) && !js && !strings.HasPrefix(rest, "#["):
			i += lineLength(rest)
			continue
		case strings.HasPrefix(rest, "/*"):
			if n := strings.Index(rest[2:], "*/"); n >= 0 {
				i += n + 4
				continue
			}
			return
		case strings.HasPrefix(rest, "#["):
			i += 1 + bracketed(text[i+1:], false)
			continue
		case !begun && c == '[' && (lang == "csharp" || strings.HasPrefix(rest, "[[")):
			i += bracketed(rest, false)
			continue
		case c == '@' && !strings.HasPrefix(rest, "@interface"):
			i += annotationLength(rest, hash)
			continue
		case c == '"' || c == '\'' || c == '`':
			if n := quotedLength(rest); n > 0 {
				i += n
				begun = true
				continue
			}
		}
		lineStart = false
		if at(i) {
			return
		}
		begun = true
		_, size := utf8.DecodeRuneInString(rest)
		i += size
	}
}

func lineLength(s string) int {
	if n := strings.IndexByte(s, '\n'); n >= 0 {
		return n
	}
	return len(s)
}

// annotationLength is the length of `@a.b.Name(...)`: the name, and the
// arguments when they follow it on the same line.
func annotationLength(s string, hash bool) int {
	i := 1
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r != '_' && r != '.' && r != ':' && r != '$' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			break
		}
		i += size
	}
	j := i
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	if j < len(s) && s[j] == '(' {
		return j + bracketed(s[j:], hash)
	}
	return i
}

// bracketed is the length of the bracketed text s opens with, strings and
// comments inside it aside (hash: # begins one); all of s when nothing
// closes it.
func bracketed(s string, hash bool) int {
	depth := 0
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			if depth--; depth == 0 {
				return i + 1
			}
		case strings.HasPrefix(s[i:], "//") && !hash, c == '#' && hash:
			i += lineLength(s[i:])
			continue
		case strings.HasPrefix(s[i:], "/*"):
			if n := strings.Index(s[i+2:], "*/"); n >= 0 {
				i += n + 4
				continue
			}
			return len(s)
		case c == '"' || c == '\'' || c == '`':
			if n := quotedLength(s[i:]); n > 0 {
				i += n
				continue
			}
		}
		i++
	}
	return len(s)
}

// quotedLength is the length of the string s opens with, 0 when it is not
// one: an apostrophe can be a Rust lifetime, and Kotlin and Swift quote
// names in backticks.
func quotedLength(s string) int {
	q := s[:1]
	if strings.HasPrefix(s, q+q+q) && q != "`" {
		if n := strings.Index(s[3:], q+q+q); n >= 0 {
			return n + 6
		}
		return len(s)
	}
	for i := 1; i < len(s); i++ {
		switch {
		case s[i] == '\\':
			i++
		case s[i] == q[0]:
			if q == "`" && !strings.ContainsAny(s[1:i], " \n(") {
				return 0 // `name`
			}
			return i + 1
		case s[i] == '\n' && q != "`":
			return 0
		}
	}
	return 0
}
