package core

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// Python methods on a cryptographic object held in a local name: the index
// records the constructor (hmac.HMAC(key, SHA256), Cipher(AES(k), GCM(iv)))
// but not h.finalize() or cipher.encryptor(), whose receiver's type it does
// not know. They are read here from the function's source: a name bound to
// the constructor's result, then a method called on that name in the same
// function. A helper that returns the object (return h) carries it to the
// names its callers in the file bind to its result.

var (
	rePyAssignTarget = regexp.MustCompile(`^\s*([\p{L}_][\p{L}\p{N}_]*)\s*(?::[^=]+)?=\s*`)
	rePyReturnName   = regexp.MustCompile(`^\s*return\s+([\p{L}_][\p{L}\p{N}_]*)\s*$`)
)

// pyValueMade is a constructor site whose object a name holds.
type pyValueMade struct {
	ref  grove.ExternalRef
	name string
}

func (b *cbomBuild) pyValueCalls(refs []grove.ExternalRef) []grove.ExternalRef {
	if b.flow == nil {
		b.flow = newCBOMFlow(b)
	}
	have := map[string]bool{}
	for _, r := range refs {
		if strings.HasPrefix(r.Key, "py:") {
			have[r.File+"\x00"+strconv.Itoa(r.Line)+"\x00"+cryptoRuleKey(r.Key)] = true
		}
	}
	var out []grove.ExternalRef
	emit := func(made grove.ExternalRef, file, from, name string, start int) {
		lines := b.flow.source(file)
		re := regexp.MustCompile(`(^|[^\p{L}\p{N}_.])` + regexp.QuoteMeta(name) + `\.([\p{L}_][\p{L}\p{N}_]*)\s*\(`)
		reBind := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(name) + `\s*(?::[^=]+)?=[^=]`)
		for line := start; line <= len(lines); line++ {
			if f, _ := b.pyScopeAt(file, line); f != from {
				if line > start {
					break
				}
				continue
			}
			text := strings.SplitN(string(lines[line-1]), "#", 2)[0]
			if line > start && reBind.MatchString(text) {
				break // the name holds another value from here
			}
			for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
				key := made.Key + "." + text[m[4]:m[5]]
				r, ok := classifyCrypto(key)
				if !ok || r.Kind != cryptoOperation {
					continue
				}
				k := file + "\x00" + strconv.Itoa(line) + "\x00" + cryptoRuleKey(key)
				if have[k] {
					continue
				}
				have[k] = true
				out = append(out, grove.ExternalRef{Key: key, File: file, Line: line, Col: m[4] + 1, From: from,
					RecvLine: made.Line, RecvCol: made.Col})
			}
		}
	}
	for _, made := range b.pyMadeValues(refs) {
		r := made.ref
		emit(r, r.File, r.From, made.name, r.Line)
		// return h: the helper's callers in the file that bind its result.
		helper := b.pyReturnedBy(r, made.name)
		if helper == "" {
			continue
		}
		reCall := regexp.MustCompile(`^\s*([\p{L}_][\p{L}\p{N}_]*)\s*=\s*(?:self\.|cls\.)?` + regexp.QuoteMeta(helper) + `\s*\(`)
		for i, l := range b.flow.source(r.File) {
			m := reCall.FindStringSubmatch(string(l))
			if m == nil {
				continue
			}
			from, _ := b.pyScopeAt(r.File, i+1)
			emit(r, r.File, from, m[1], i+1)
		}
	}
	return out
}

// pyMadeValues are the constructor calls whose methods are operations,
// each with the local name its result is bound to.
func (b *cbomBuild) pyMadeValues(refs []grove.ExternalRef) []pyValueMade {
	var out []pyValueMade
	for _, r := range refs {
		if !strings.HasPrefix(r.Key, "py:") || r.Col < 1 || r.From == "" || r.From == "<top-level>" {
			continue
		}
		if c, ok := classifyCrypto(r.Key); !ok || c.Kind == cryptoOperation || c.Kind == cryptoNotAsset {
			continue
		}
		if m, ok := classifyCrypto(r.Key + ".update"); !ok || m.Kind != cryptoOperation {
			continue
		}
		lines := b.flow.source(r.File)
		if r.Line > len(lines) {
			continue
		}
		text := string(lines[r.Line-1])
		m := rePyAssignTarget.FindStringSubmatchIndex(text)
		if m == nil || m[1] > r.Col-1 {
			continue
		}
		// The constructor is the value bound, not one of its arguments:
		// the call starts right after the '=' (a module path before it).
		head := strings.TrimSpace(text[m[1] : r.Col-1])
		if head != "" && !regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_.]*\.$`).MatchString(head) {
			continue
		}
		// The name holds the object: nothing but update(...) follows the
		// constructor call (not h = hashlib.sha256(d).hexdigest()).
		if !pyObjectIsValue(text, r.Col-1) {
			continue
		}
		out = append(out, pyValueMade{ref: r, name: text[m[2]:m[3]]})
	}
	return out
}

// pyReturnedBy is the name of the function that returns the name bound at
// r (return h, in the function r is in), or "".
func (b *cbomBuild) pyReturnedBy(r grove.ExternalRef, name string) string {
	lines := b.flow.source(r.File)
	for line := r.Line + 1; line <= len(lines); line++ {
		if f, _ := b.pyScopeAt(r.File, line); f != r.From {
			break
		}
		if m := rePyReturnName.FindStringSubmatch(string(lines[line-1])); m != nil && m[1] == name {
			fn := r.From[strings.LastIndexByte(r.From, '.')+1:]
			return fn
		}
	}
	return ""
}

var rePyAfterObject = regexp.MustCompile(`^(?:\s*\.\s*update\s*\([^()]*\))*\s*(?:#.*)?$`)

// pyObjectIsValue reports whether the constructor call starting at col is
// the whole value bound on its line.
func pyObjectIsValue(line string, col int) bool {
	open := strings.IndexByte(line[col:], '(')
	if open < 0 {
		return false
	}
	depth := 0
	for i := col + open; i < len(line); i++ {
		switch line[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return rePyAfterObject.MatchString(line[i+1:])
			}
		}
	}
	return true // the call's arguments go on to the next lines
}
