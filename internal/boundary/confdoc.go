package boundary

import (
	"strconv"
	"strings"
)

// confNode is a value of a configuration document: a mapping, a list or a
// scalar, with the line it is written on.
type confNode struct {
	line int
	text string // a scalar
	keys []string
	kids map[string]*confNode
	list []*confNode
}

// confName is a key with its spelling aside: Spring binds "strip-prefix",
// "stripPrefix" and "strip_prefix" to one property.
func confName(k string) string {
	return strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(k))
}

func (n *confNode) set(key string, v *confNode) {
	if n.kids == nil {
		n.kids = map[string]*confNode{}
	}
	k := confName(key)
	if _, dup := n.kids[k]; !dup {
		n.keys = append(n.keys, key)
		n.kids[k] = v
	}
}

// get follows keys down; nil when one is missing. A dotted key is one the
// file may write in one piece ("spring.cloud.gateway:") or nested.
func (n *confNode) get(path ...string) *confNode {
	for _, p := range path {
		if n == nil {
			return nil
		}
		n = n.child(p)
	}
	return n
}

func (n *confNode) child(key string) *confNode {
	if v := n.kids[confName(key)]; v != nil {
		return v
	}
	for i := 0; i < len(key); i++ {
		if key[i] == '.' {
			if v := n.kids[confName(key[:i])]; v != nil {
				if got := v.child(key[i+1:]); got != nil {
					return got
				}
			}
		}
	}
	return nil
}

func (n *confNode) str(path ...string) string {
	if v := n.get(path...); v != nil {
		return v.text
	}
	return ""
}

// items are a list's values, or the values of a mapping with number keys
// (a properties file), or the one value itself.
func (n *confNode) items() []*confNode {
	switch {
	case n == nil:
		return nil
	case len(n.list) > 0:
		return n.list
	case len(n.keys) > 0:
		var out []*confNode
		for _, k := range n.keys {
			if _, err := strconv.Atoi(k); err != nil {
				return []*confNode{n}
			}
			out = append(out, n.kids[confName(k)])
		}
		return out
	case n.text != "":
		return []*confNode{n}
	}
	return nil
}

type confLine struct {
	indent int
	text   string
	line   int
}

// readYAML reads the documents of a YAML file: block mappings and lists,
// flow values, quoted and block scalars. It is forgiving, because much of
// what it reads is a Helm template: a line that is only a template action
// is skipped, and what it cannot read is left out.
func readYAML(lines []string) []*confNode {
	var docs []*confNode
	var cur []confLine
	flush := func() {
		if len(cur) > 0 {
			i := 0
			for i < len(cur) { // text at a lower indent than the first line starts over
				before := i
				n := yamlBlock(cur, &i, cur[i].indent)
				if len(n.kids) > 0 || len(n.list) > 0 {
					docs = append(docs, n)
				}
				if i == before {
					i++
				}
			}
			cur = nil
		}
	}
	for i, raw := range lines {
		line := strings.TrimRight(strings.ReplaceAll(raw, "\t", "  "), " \r")
		t := strings.TrimLeft(line, " ")
		if strings.HasPrefix(line, "---") {
			flush()
			continue
		}
		if t == "" || t[0] == '#' || (strings.HasPrefix(t, "{{") && strings.HasSuffix(t, "}}")) {
			continue
		}
		cur = append(cur, confLine{len(line) - len(t), t, i + 1})
	}
	flush()
	return docs
}

func yamlBlock(ls []confLine, i *int, indent int) *confNode {
	n := &confNode{line: ls[*i].line}
	dash := func(t string) bool { return t == "-" || strings.HasPrefix(t, "- ") }
	// A list may be indented as its key is: it ends where the next key is.
	isList := dash(ls[*i].text)
	for *i < len(ls) && ls[*i].indent == indent && dash(ls[*i].text) == isList {
		l := ls[*i]
		if isList {
			rest := strings.TrimLeft(l.text[1:], " ")
			if rest == "" || rest[0] == '#' {
				*i++
				if *i < len(ls) && ls[*i].indent > indent {
					n.list = append(n.list, yamlBlock(ls, i, ls[*i].indent))
				}
				continue
			}
			// The item starts on this line: read it as a line of its own.
			in := indent + len(l.text) - len(rest)
			if _, _, ok := yamlPair(rest); ok && rest[0] != '{' && rest[0] != '[' {
				ls[*i] = confLine{in, rest, l.line}
				n.list = append(n.list, yamlBlock(ls, i, in))
			} else {
				*i++
				n.list = append(n.list, yamlValue(ls, i, rest, l.line, indent))
			}
			continue
		}
		key, rest, ok := yamlPair(l.text)
		if !ok {
			*i++
			continue
		}
		*i++
		if rest == "" {
			if *i < len(ls) && (ls[*i].indent > indent || (ls[*i].indent == indent && dash(ls[*i].text))) {
				v := yamlBlock(ls, i, ls[*i].indent)
				v.line = l.line
				n.set(key, v)
			}
			continue
		}
		n.set(key, yamlValue(ls, i, rest, l.line, indent))
	}
	// What is indented deeper than this block and belongs to nothing in it.
	for *i < len(ls) && ls[*i].indent > indent {
		*i++
	}
	return n
}

// yamlValue reads a value that starts after its key or its dash.
func yamlValue(ls []confLine, i *int, rest string, line, indent int) *confNode {
	switch rest[0] {
	case '|', '>':
		var b strings.Builder
		for *i < len(ls) && ls[*i].indent > indent {
			b.WriteString(ls[*i].text + "\n")
			*i++
		}
		return &confNode{line: line, text: strings.TrimSpace(b.String())}
	case '[', '{':
		if strings.HasPrefix(rest, "{{") {
			break // a template action
		}
		text := rest
		for !flowClosed(text) && *i < len(ls) && ls[*i].indent > indent {
			text += "\n" + ls[*i].text
			*i++
		}
		p := &flowReader{s: text, line: line}
		if v := p.value(); v != nil {
			return v
		}
	}
	return &confNode{line: line, text: yamlScalar(rest)}
}

// yamlPair splits "key: value"; ok is false for a line that is no pair.
func yamlPair(t string) (key, rest string, ok bool) {
	i := 0
	if t[0] == '"' || t[0] == '\'' {
		j := strings.IndexByte(t[1:], t[0])
		if j < 0 {
			return "", "", false
		}
		i = j + 2
	}
	for ; i < len(t); i++ {
		if t[i] == ':' && (i+1 == len(t) || t[i+1] == ' ') {
			key = strings.Trim(strings.TrimSpace(t[:i]), `"'`)
			rest = strings.TrimSpace(t[i+1:])
			if strings.HasPrefix(rest, "#") {
				rest = ""
			}
			return key, rest, key != ""
		}
	}
	return "", "", false
}

func yamlScalar(v string) string {
	if v != "" && (v[0] == '"' || v[0] == '\'') {
		if j := strings.LastIndexByte(v, v[0]); j > 0 {
			q := v[0]
			v = v[1:j]
			if q == '"' {
				v = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\/`, `/`).Replace(v)
			}
			return v
		}
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

func flowClosed(s string) bool {
	depth := 0
	var q byte
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case q != 0:
			if c == '\\' {
				i++
			} else if c == q {
				q = 0
			}
		case c == '"' || c == '\'':
			q = c
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			depth--
		}
	}
	return depth <= 0
}

// readJSON reads a JSON document, with the comments and trailing commas
// .NET settings files may have. nil when it is not one.
func readJSON(lines []string) *confNode {
	p := &flowReader{s: strings.TrimPrefix(strings.Join(lines, "\n"), "\xef\xbb\xbf"), line: 1, json: true}
	return p.value()
}

// flowReader reads JSON, and YAML's flow style: "[GET, POST]", "{a: b}".
type flowReader struct {
	s     string
	i     int
	line  int
	json  bool
	depth int
}

func (p *flowReader) space() {
	for p.i < len(p.s) {
		c := p.s[p.i]
		switch {
		case c == '\n':
			p.line++
			p.i++
		case c == ' ' || c == '\t' || c == '\r':
			p.i++
		case p.json && strings.HasPrefix(p.s[p.i:], "//"):
			for p.i < len(p.s) && p.s[p.i] != '\n' {
				p.i++
			}
		case p.json && strings.HasPrefix(p.s[p.i:], "/*"):
			end := strings.Index(p.s[p.i:], "*/")
			if end < 0 {
				p.i = len(p.s)
				return
			}
			p.line += strings.Count(p.s[p.i:p.i+end], "\n")
			p.i += end + 2
		default:
			return
		}
	}
}

func (p *flowReader) value() *confNode {
	p.space()
	if p.i >= len(p.s) || p.depth > 100 {
		return nil
	}
	n := &confNode{line: p.line}
	switch c := p.s[p.i]; c {
	case '{', '[':
		p.depth++
		defer func() { p.depth-- }()
		p.i++
		for {
			p.space()
			if p.i >= len(p.s) {
				return n
			}
			switch p.s[p.i] {
			case ',':
				p.i++
				continue
			case '}', ']':
				p.i++
				return n
			}
			before := p.i
			if c == '[' {
				if v := p.value(); v != nil {
					n.list = append(n.list, v)
				}
			} else {
				at := p.line
				key := p.scalar(true)
				p.space()
				if p.i < len(p.s) && p.s[p.i] == ':' {
					p.i++
					if v := p.value(); v != nil {
						v.line = at
						n.set(key, v)
					}
				}
			}
			if p.i == before {
				p.i++ // nothing readable here: go on
			}
		}
	}
	n.text = p.scalar(false)
	return n
}

func (p *flowReader) scalar(key bool) string {
	if q := p.s[p.i]; q == '"' || q == '\'' {
		var b strings.Builder
		for p.i++; p.i < len(p.s); p.i++ {
			c := p.s[p.i]
			if c == '\\' && q == '"' && p.i+1 < len(p.s) {
				p.i++
				switch e := p.s[p.i]; e {
				case 'n':
					b.WriteByte('\n')
				case 't':
					b.WriteByte('\t')
				case 'u':
					if p.i+4 < len(p.s) {
						if r, err := strconv.ParseUint(p.s[p.i+1:p.i+5], 16, 32); err == nil {
							b.WriteRune(rune(r))
							p.i += 4
						}
					}
				default:
					b.WriteByte(e)
				}
				continue
			}
			if c == q {
				p.i++
				break
			}
			if c == '\n' {
				p.line++
			}
			b.WriteByte(c)
		}
		return b.String()
	}
	start := p.i
	for p.i < len(p.s) {
		c := p.s[p.i]
		if c == ',' || c == '}' || c == ']' || c == '\n' || (key && c == ':') {
			break
		}
		p.i++
	}
	return strings.TrimSpace(p.s[start:p.i])
}

// readProperties reads a Java properties file as the tree its dotted keys
// and [n] indexes describe.
func readProperties(lines []string) *confNode {
	root := &confNode{line: 1}
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		at := strings.IndexAny(line, "=:")
		if at <= 0 {
			continue
		}
		key := strings.NewReplacer("[", ".", "]", "").Replace(strings.TrimSpace(line[:at]))
		n := root
		parts := strings.Split(key, ".")
		for j, part := range parts {
			if j == len(parts)-1 {
				n.set(part, &confNode{line: i + 1, text: strings.TrimSpace(line[at+1:])})
				break
			}
			next := n.kids[confName(part)]
			if next == nil {
				next = &confNode{line: i + 1}
				n.set(part, next)
			}
			n = next
		}
	}
	return root
}
