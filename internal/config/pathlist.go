package config

import (
	"fmt"
	"strings"
)

// pathList reads the value of sensitive_paths, which begins in lines[n]
// after the colon at: "a, b" as Prism always took it, a list in brackets,
// or a list on the lines below. What is in quotes is one name as it
// stands, with its blanks, commas and brackets. used is how many of the
// following lines belong to the value.
//
// The names say which files stay on this machine, so nothing is guessed in
// the direction of fewer: a name with a blank and no quotes counts as one
// name and as several, which notes says, and a value that may mean
// something that is not read here is unclear, with the reason.
func pathList(lines []string, n, at int) (paths []string, used int, notes []string, unclear string) {
	s := &pathScan{}
	indent := indentOf(lines[n])
	s.line(lines[n][at+1:], false)
	for i := n + 1; i < len(lines); i++ {
		s.flow = s.flow && s.unclear == "" // the rest belongs to it by its place
		t := strings.TrimSpace(lines[i])
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		item, isItem := strings.CutPrefix(t, "-")
		isItem = isItem && (item == "" || item[0] == ' ' || item[0] == '\t') && !s.flow && indentOf(lines[i]) >= indent
		switch {
		case isItem:
			s.first, s.closed = true, false
			s.line(item, true)
			if s.flow {
				s.fail("a list in brackets that goes over several lines of a list")
			}
		case s.flow, indentOf(lines[i]) > indent:
			s.line(lines[i], false)
		default:
			return s.paths, used, s.notes, s.unclear
		}
		used = i - n
	}
	if s.flow {
		s.fail("a list in brackets that is not closed")
	}
	return s.paths, used, s.notes, s.unclear
}

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }

type pathScan struct {
	paths   []string
	notes   []string
	unclear string
	first   bool // nothing of the value was read yet
	started bool
	flow    bool // in a list in brackets
	closed  bool // which has ended
}

func (s *pathScan) fail(why string) {
	if s.unclear == "" {
		s.unclear = why
	}
}

// line reads one line of the value; item: it is one entry of a list on
// lines of their own, where a comma is a part of the name.
func (s *pathScan) line(text string, item bool) {
	if !s.started {
		s.started, s.first = true, true
	}
	var seg strings.Builder
	flush := func() {
		word := strings.TrimSpace(seg.String())
		seg.Reset()
		if word == "" {
			return
		}
		if s.closed {
			s.fail("text after the list in brackets")
			return
		}
		s.first = false
		s.pieces(word, item)
	}
	quote, class := byte(0), 0
	for i := 0; i < len(text) && s.unclear == ""; i++ {
		c := text[i]
		blankBefore := i == 0 || text[i-1] == ' ' || text[i-1] == '\t'
		switch {
		case quote != 0:
			seg.WriteByte(c)
			switch {
			case c == '\\' && quote == '"' && i+1 < len(text):
				i++
				seg.WriteByte(text[i])
			case c == quote && quote == '\'' && i+1 < len(text) && text[i+1] == '\'':
				i++
				seg.WriteByte(text[i])
			case c == quote:
				quote = 0
			}
		case (c == '"' || c == '\'') && (blankBefore || strings.TrimSpace(seg.String()) == ""):
			quote = c
			seg.WriteByte(c)
		case c == '#' && blankBefore:
			i = len(text)
		case c == '[' && s.first && !s.flow && strings.TrimSpace(seg.String()) == "":
			s.flow, s.first = true, false
		case c == '[':
			class++
			seg.WriteByte(c)
		case c == ']' && class > 0:
			class--
			seg.WriteByte(c)
		case c == ']' && s.flow:
			flush()
			s.flow, s.closed = false, true
		case c == ',' && (!item || s.flow):
			flush()
		default:
			seg.WriteByte(c)
		}
	}
	if quote != 0 {
		s.fail("a quote that is not closed in its line")
		return
	}
	flush()
}

// pieces takes what stands between two commas.
func (s *pathScan) pieces(word string, item bool) {
	toks, ok := blankSplit(word)
	if !ok {
		s.fail(fmt.Sprintf("%s: text before or behind a quote", word))
		return
	}
	quoted := 0
	for _, t := range toks {
		if t[0] == '"' || t[0] == '\'' {
			quoted++
		}
	}
	if quoted == 0 && (len(toks) > 1 || item && strings.Contains(word, ",")) {
		// One name by YAML, several as Prism took it: both.
		parts := strings.FieldsFunc(word, func(r rune) bool { return r == ' ' || r == '\t' || r == ',' })
		s.notes = append(s.notes, fmt.Sprintf("%q is taken as one name and as %d names; put it in quotes to say which", word, len(parts)))
		s.bare(word)
		for _, p := range parts {
			s.bare(p)
		}
		return
	}
	for _, t := range toks {
		if t[0] != '"' && t[0] != '\'' {
			s.bare(t)
			continue
		}
		name, ok := unquote(t)
		if !ok {
			s.fail(fmt.Sprintf("%s: a \\ in double quotes that Prism does not read; write / or use single quotes", t))
			return
		}
		if name != "" {
			s.paths = append(s.paths, name)
		}
	}
}

// bare takes a name without quotes. YAML reads some beginnings as
// something other than a text; none of that is read here.
func (s *pathScan) bare(name string) {
	switch {
	case name == "~" || strings.EqualFold(name, "null"):
		return
	case strings.ContainsRune("&!|>{}%@`", rune(name[0])), name == "-", strings.HasPrefix(name, "- "), strings.HasPrefix(name, "? "):
		s.fail(fmt.Sprintf("%s: a beginning that means something else in YAML; put the name in quotes", name))
	case strings.Contains(name, ": ") || strings.HasSuffix(name, ":"):
		s.fail(fmt.Sprintf("%s: a key below sensitive_paths", name))
	default:
		s.paths = append(s.paths, name)
	}
}

// blankSplit splits at blanks outside quotes. A quote opens only where a
// part begins, and the part ends where it closes.
func blankSplit(word string) (toks []string, ok bool) {
	for i := 0; i < len(word); {
		if word[i] == ' ' || word[i] == '\t' {
			i++
			continue
		}
		j := i
		if q := word[i]; q == '"' || q == '\'' {
			for j++; j < len(word); j++ {
				if word[j] == '\\' && q == '"' {
					j++
				} else if word[j] == q {
					if q == '\'' && j+1 < len(word) && word[j+1] == '\'' {
						j++
						continue
					}
					break
				}
			}
			if j++; j > len(word) || j < len(word) && word[j] != ' ' && word[j] != '\t' {
				return nil, false
			}
		} else {
			for j < len(word) && word[j] != ' ' && word[j] != '\t' {
				j++
			}
		}
		toks = append(toks, word[i:j])
		i = j
	}
	return toks, true
}

// unquote gives what a text in quotes says.
func unquote(t string) (string, bool) {
	in := t[1 : len(t)-1]
	if t[0] == '\'' {
		return strings.ReplaceAll(in, "''", "'"), true
	}
	var out strings.Builder
	for i := 0; i < len(in); i++ {
		if in[i] == '\\' {
			if i++; i == len(in) || !strings.ContainsRune(`\"/ `, rune(in[i])) {
				return "", false
			}
		}
		out.WriteByte(in[i])
	}
	return out.String(), true
}
