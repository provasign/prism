package core

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// Python tables of algorithms: a class-level or module-level dictionary
// that names a cipher, its mode and its key size per entry
// ({"class": algorithms.AES, "mode": modes.CTR, "key-size": 16}), or a
// class that names the modes its methods give a Cipher. The index records
// one read per distinct text in a scope and no read of a bare imported
// name (TripleDES, sha256 from "from hashlib import sha256"), so the CBOM
// reads such names from the source here, through the file's imports, and
// pairs a mode with the cipher its table entry or class names.

var (
	rePyImportAs  = regexp.MustCompile(`^\s*import\s+(.+)$`)
	rePyNameChain = regexp.MustCompile(`[\p{L}_][\p{L}\p{N}_]*(?:\.[\p{L}_][\p{L}\p{N}_]*)*`)
	rePyKeySize   = regexp.MustCompile(`["']key[-_]?size["']\s*:\s*([0-9]+)`)
)

// pyBindings is the names a Python file's imports bind: local name ->
// "module" (import a.b as m) or "module#name" (from a import name).
// plain: the dotted modules a plain "import a.b" binds through a.
func pyBindings(lines [][]rune) (binds map[string]string, plain map[string][]string) {
	binds, plain = map[string]string{}, map[string][]string{}
	for i := 0; i < len(lines); i++ {
		l := string(lines[i])
		if m := rePyFromImport.FindStringSubmatch(l); m != nil {
			names := m[2]
			if strings.Contains(names, "(") {
				for !strings.Contains(names, ")") && i+1 < len(lines) {
					i++
					names += " " + string(lines[i])
				}
			}
			if c := strings.IndexByte(names, '#'); c >= 0 && !strings.Contains(names, ")") {
				names = names[:c]
			}
			for _, part := range strings.Split(strings.NewReplacer("(", " ", ")", " ", "\\", " ").Replace(names), ",") {
				f := strings.Fields(strings.SplitN(part, "#", 2)[0])
				switch {
				case len(f) == 1:
					binds[f[0]] = m[1] + "#" + f[0]
				case len(f) >= 3 && f[1] == "as":
					binds[f[2]] = m[1] + "#" + f[0]
				}
			}
			continue
		}
		if m := rePyImportAs.FindStringSubmatch(l); m != nil {
			for _, part := range strings.Split(strings.SplitN(m[1], "#", 2)[0], ",") {
				f := strings.Fields(part)
				switch {
				case len(f) == 1:
					top, _, _ := strings.Cut(f[0], ".")
					binds[top] = top
					if f[0] != top {
						plain[top] = append(plain[top], f[0])
					}
				case len(f) >= 3 && f[1] == "as":
					binds[f[2]] = f[0]
				}
			}
		}
	}
	return binds, plain
}

// pyCodeLines is a file's lines with comments, string literals and
// docstrings blanked: names in them are not reads.
func pyCodeLines(lines [][]rune) []string {
	out := make([]string, len(lines))
	var triple rune
	for i, l := range lines {
		b := []rune(string(l))
		for j := 0; j < len(b); j++ {
			if triple != 0 {
				if j+2 < len(b) && b[j] == triple && b[j+1] == triple && b[j+2] == triple {
					b[j], b[j+1], b[j+2] = ' ', ' ', ' '
					j += 2
					triple = 0
					continue
				}
				b[j] = ' '
				continue
			}
			switch r := b[j]; {
			case r == '#':
				for ; j < len(b); j++ {
					b[j] = ' '
				}
			case (r == '"' || r == '\'') && j+2 < len(b) && b[j+1] == r && b[j+2] == r:
				triple = r
				b[j], b[j+1], b[j+2] = ' ', ' ', ' '
				j += 2
			case r == '"' || r == '\'':
				// Keep the quotes, blank the text: a string's position stays.
				for j++; j < len(b) && b[j] != r; j++ {
					if b[j] == '\\' && j+1 < len(b) {
						b[j] = ' '
						j++
					}
					b[j] = ' '
				}
			}
		}
		out[i] = string(b)
	}
	return out
}

// pyUnrecordedReads is the cryptography names a Python file reads that the
// index did not record on their line: a repeated read, a bare imported
// name. Each is a reference as the index would write it.
func (b *cbomBuild) pyUnrecordedReads(refs []grove.ExternalRef) []grove.ExternalRef {
	if b.flow == nil {
		b.flow = newCBOMFlow(b)
	}
	have := map[string]bool{} // file \x00 line \x00 rule key
	files := map[string]bool{}
	for _, r := range refs {
		if !strings.HasPrefix(r.Key, "py:") {
			continue
		}
		files[r.File] = true
		have[r.File+"\x00"+strconv.Itoa(r.Line)+"\x00"+cryptoRuleKey(r.Key)] = true
	}
	var names []string
	for f := range files {
		names = append(names, f)
	}
	sort.Strings(names)
	var out []grove.ExternalRef
	for _, file := range names {
		lines := b.flow.source(file)
		binds, plain := pyBindings(lines)
		code := pyCodeLines(lines)
		// cont: inside an import that goes on past its line, ')' for a
		// parenthesized one, '\\' for one continued with a backslash.
		var cont byte
		for i, l := range code {
			line := i + 1
			raw := string(lines[i])
			t := strings.TrimSpace(strings.SplitN(raw, "#", 2)[0])
			if cont != 0 {
				if (cont == ')' && strings.Contains(t, ")")) || (cont == '\\' && !strings.HasSuffix(t, "\\")) {
					cont = 0
				}
				continue
			}
			if rePyFromImport.MatchString(raw) || rePyImportAs.MatchString(raw) {
				switch {
				case strings.Contains(t, "(") && !strings.Contains(t, ")"):
					cont = ')'
				case strings.HasSuffix(t, "\\"):
					cont = '\\'
				}
				continue
			}
			for _, loc := range rePyNameChain.FindAllStringIndex(l, -1) {
				if loc[0] > 0 && (l[loc[0]-1] == '.' || identRune(rune(l[loc[0]-1]))) {
					continue
				}
				chain := l[loc[0]:loc[1]]
				if strings.HasPrefix(strings.TrimLeft(l[loc[1]:], " \t"), "(") {
					continue // a call: the index records it
				}
				head, rest, _ := strings.Cut(chain, ".")
				target, ok := binds[head]
				if !ok {
					continue
				}
				module, name, named := strings.Cut(target, "#")
				switch {
				case named && rest != "":
					name += "." + rest
				case named:
					// A bare imported name: not where the function binds it.
					if b.flow.pyImported(file, line, head) == "" {
						continue
					}
				case len(plain[head]) > 0:
					module = ""
					for _, m := range plain[head] {
						if strings.HasPrefix(chain, m+".") && len(m) > len(module) {
							module = m
						}
					}
					if module == "" {
						continue
					}
					name = strings.TrimPrefix(chain, module+".")
				case rest != "":
					name = rest
				default:
					continue
				}
				key := "py:" + module + "#" + name
				// A call is recorded with its column; a longer path is the
				// read of its own leading part.
				for _, known := classifyCrypto(key); !known && cryptoScope(key) && strings.Contains(name, "."); _, known = classifyCrypto(key) {
					name = name[:strings.LastIndexByte(name, '.')]
					key = "py:" + module + "#" + name
				}
				if !b.pyReadable(key) || have[file+"\x00"+strconv.Itoa(line)+"\x00"+cryptoRuleKey(key)] {
					continue
				}
				// Inside a function the index records the reads, and a name
				// passed to a call is read as that call's argument.
				from, kind := b.pyScopeAt(file, line)
				if kind != "class" && from != "<top-level>" {
					continue
				}
				have[file+"\x00"+strconv.Itoa(line)+"\x00"+cryptoRuleKey(key)] = true
				out = append(out, grove.ExternalRef{Key: key, File: file, Line: line, From: from})
			}
		}
	}
	return out
}

// pyReadable: a key a read of the name adds to the CBOM: an asset, or a
// mode a table pairs with its cipher.
func (b *cbomBuild) pyReadable(key string) bool {
	if !cryptoScope(key) {
		return false
	}
	r, ok := classifyCrypto(key)
	if !ok {
		return false
	}
	if _, mode := pyMode(key); mode && r.Kind == cryptoOperation {
		return true
	}
	// What a table holds: a cipher, a hash or a MAC. A key class
	// (EllipticCurvePublicKey) or a helper read outside a call is a type
	// named in an alias, an isinstance tuple or an annotation, not a use.
	if r.Kind != cryptoNamed || r.Asset.Unresolved || r.Asset.Type != "algorithm" {
		return false
	}
	switch r.Asset.Primitive {
	case "block-cipher", "stream-cipher", "hash", "mac", "ae":
		return true
	}
	return false
}

// pyScopeAt is the qualified name and kind of the innermost function or
// class holding a line, or <top-level>.
func (b *cbomBuild) pyScopeAt(file string, line int) (string, string) {
	best, kind, span := "<top-level>", "", -1
	for _, s := range b.flow.symbols(file) {
		if line < s.Span.Start || line > s.Span.End || s.Name == "<top-level>" {
			continue
		}
		if s.Kind != "function" && s.Kind != "method" && s.Kind != "class" {
			continue
		}
		if n := s.Span.End - s.Span.Start; span < 0 || n < span {
			best, kind, span = s.QualifiedName, string(s.Kind), n
		}
	}
	return best, kind
}

// pyGroups: for each line of a file, the innermost bracketed group
// ({...}, (...), [...]) that holds it and spans more than one line, as
// "open:close"; "" outside one.
func pyGroups(code []string) []string {
	out := make([]string, len(code))
	type open struct{ line int }
	var stack []open
	var spans [][2]int
	for i, l := range code {
		for _, r := range l {
			switch r {
			case '{', '(', '[':
				stack = append(stack, open{i})
			case '}', ')', ']':
				if n := len(stack); n > 0 {
					if o := stack[n-1]; o.line != i {
						spans = append(spans, [2]int{o.line, i})
					}
					stack = stack[:n-1]
				}
			}
		}
	}
	// Inner groups close first: a later span holds an earlier one, so the
	// first span seen for a line is its innermost.
	for _, sp := range spans {
		for ln := sp[0]; ln <= sp[1]; ln++ {
			if out[ln] == "" {
				out[ln] = strconv.Itoa(sp[0]) + ":" + strconv.Itoa(sp[1])
			}
		}
	}
	return out
}

// pyPairModes names a table's cipher with the mode its entry gives it, and
// a class's mode reads with the cipher its methods make a Cipher of.
func (b *cbomBuild) pyPairModes() {
	byFile := map[string][]int{}
	for i, w := range b.work {
		if strings.HasPrefix(w.site.Key, "py:") && w.site.Col == 0 {
			byFile[w.site.File] = append(byFile[w.site.File], i)
		}
	}
	for file, idx := range byFile {
		src := b.flow.source(file)
		code := pyCodeLines(src)
		groups := pyGroups(code)
		group := func(line int) string {
			if line < 1 || line > len(groups) {
				return ""
			}
			return groups[line-1]
		}
		for _, mi := range idx {
			m := b.work[mi]
			mode, ok := pyMode(m.site.Key)
			if !ok || m.rule.Kind != cryptoOperation {
				continue
			}
			g := group(m.site.Line)
			paired := false
			for _, ci := range idx {
				c := b.work[ci]
				if c.rule.Kind != cryptoNamed || !pyCipherNames.MatchString(c.rule.Asset.Name) {
					continue
				}
				switch {
				case c.site.Line == m.site.Line:
					c.mode, paired = mode, true
					c.bits = pyKeyBits(string(src[c.site.Line-1]))
				case g != "" && group(c.site.Line) == g:
					c.mode, paired = mode, true
					c.bits = pyGroupKeyBits(src, g)
				}
			}
			if !paired {
				b.pyClassMode(m, mode)
			}
		}
		// An entry without a mode row: an AEAD class's key size, and a
		// hash keyed as an HMAC.
		for _, ci := range idx {
			c := b.work[ci]
			if c.rule.Kind != cryptoNamed || c.mode != "" || c.bits != 0 {
				continue
			}
			line := string(src[c.site.Line-1])
			g := group(c.site.Line)
			switch c.rule.Asset.Primitive {
			case "ae", "block-cipher":
				if n := pyKeyBits(line); n > 0 {
					c.bits = n
				} else if g != "" {
					c.bits = pyGroupKeyBits(src, g)
				}
			case "hash":
				entry := line
				if open, _, ok := strings.Cut(g, ":"); ok && !rePyEntryKey.MatchString(line) {
					n, _ := strconv.Atoi(open)
					entry = string(src[n])
				}
				if k := rePyEntryKey.FindStringSubmatch(entry); k != nil && strings.HasPrefix(strings.ToLower(k[1]), "hmac") {
					c.mac, c.rule.Fn = true, "tag"
				}
			}
		}
	}
}

// rePyEntryKey: a dict entry's string key opening a dict, "hmac-sha1": {.
var rePyEntryKey = regexp.MustCompile(`^\s*["']([^"']+)["']\s*:\s*\{`)

// pyGroupKeyBits is the key size a table entry states once ("key-size":
// 16 bytes, or 128 bits); 0 when it states none or several.
func pyGroupKeyBits(src [][]rune, g string) int {
	from, to, _ := strings.Cut(g, ":")
	a, _ := strconv.Atoi(from)
	z, _ := strconv.Atoi(to)
	var text strings.Builder
	for ln := a; ln <= z && ln < len(src); ln++ {
		text.WriteString(string(src[ln]))
		text.WriteByte('\n')
	}
	return pyKeyBits(text.String())
}

func pyKeyBits(text string) int {
	m := rePyKeySize.FindAllStringSubmatch(text, -1)
	if len(m) != 1 {
		return 0
	}
	switch n, _ := strconv.Atoi(m[0][1]); n {
	case 16, 24, 32:
		return n * 8
	case 128, 192, 256:
		return n
	}
	return 0
}

// pyClassMode makes a class's read of a mode (MODES = {A256CBC: modes.CBC})
// an asset: the cipher a Cipher(...) call in the class's methods makes,
// in that mode, when every such call makes the same cipher and none fixes
// its mode itself.
func (b *cbomBuild) pyClassMode(m *cbomWork, mode string) {
	cls := m.site.From
	if cls == "" || cls == "<top-level>" {
		return
	}
	var cipher CryptoAsset
	found := false
	for j, w := range b.work {
		if w.site.File != m.site.File || !strings.HasPrefix(w.site.From, cls+".") ||
			cryptoRuleKey(w.site.Key) != "py:cryptography.hazmat.primitives.ciphers.Cipher" {
			continue
		}
		if kind, _, _, ok := grove.ParseArgOrigin(w.arg(2)); ok && kind == 's' {
			continue // the call names its mode
		}
		a, ok := b.one(j)
		if !ok {
			return
		}
		if found && a.Name != cipher.Name {
			return
		}
		cipher, found = a, true
	}
	if !found {
		return
	}
	if a, ok := withMode(cipher, mode); ok {
		m.rule = cryptoRule{Prefix: m.rule.Prefix, Kind: cryptoNamed, Asset: a}
	}
}

// Python byte sequences whose length the code fixes.
var (
	rePyRepeat    = regexp.MustCompile(`^(.+?)\s*\*\s*([0-9]+)$`)
	rePySlice     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*\[\s*([0-9]*)\s*:\s*([0-9]+)\s*\]$`)
	rePySizedCall = regexp.MustCompile(`^(?:os\.urandom|urandom|secrets\.token_bytes|token_bytes|get_random_bytes|Random\.get_random_bytes|bytes|bytearray)\(\s*([0-9]+)\s*\)$`)
	rePyName      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	rePyDef       = regexp.MustCompile(`^(\s*)(?:async\s+)?def\s`)
)

// pyByteLen is the length of the byte sequence a Python expression gives,
// 0 when the code does not fix one: a bytes literal, b"\x00" * 16,
// key_iv[:32], os.urandom(32), bytes(16), or a name given one of these
// once in the function (or at the top of the file) before line.
func (b *cbomBuild) pyByteLen(file string, line int, text string, depth int) int {
	text = strings.TrimSpace(text)
	if depth > 3 || text == "" {
		return 0
	}
	if v, ok := pyLiteral(text); ok {
		if n, ok := strings.CutPrefix(v, "\x01n:"); ok {
			k, _ := strconv.Atoi(n)
			return k
		}
		return 0
	}
	if m := rePySizedCall.FindStringSubmatch(text); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	if m := rePySlice.FindStringSubmatch(text); m != nil {
		lo, _ := strconv.Atoi(m[1])
		hi, _ := strconv.Atoi(m[2])
		if hi > lo {
			return hi - lo
		}
		return 0
	}
	if m := rePyRepeat.FindStringSubmatch(text); m != nil {
		times, _ := strconv.Atoi(m[2])
		unit := b.pyByteLen(file, line, m[1], depth+1)
		if unit == 0 && b.pyOneByte(file, line, strings.TrimSpace(m[1]), depth+1) {
			unit = 1
		}
		return unit * times
	}
	if rePyName.MatchString(text) {
		if v, ok := b.pyAssigned(file, line, text); ok {
			return b.pyByteLen(file, line, v, depth+1)
		}
	}
	return 0
}

// pyOneByte: a name that holds one byte (zero_byte = b"\x00", or a byte
// helper's result: byte_chr(0), bytes([0])).
func (b *cbomBuild) pyOneByte(file string, line int, name string, depth int) bool {
	if !rePyName.MatchString(name) {
		return false
	}
	if strings.HasSuffix(name, "_byte") {
		return true // paramiko's zero_byte, max_byte: one byte by name and use
	}
	v, ok := b.pyAssigned(file, line, name)
	return ok && b.pyByteLen(file, line, v, depth+1) == 1
}

// pyAssigned is the one value a name is given before line: in the
// function holding line, or at the top level of the file. Two
// assignments, or none: not known.
func (b *cbomBuild) pyAssigned(file string, line int, name string) (string, bool) {
	src := b.flow.source(file)
	if line < 1 || line > len(src) {
		return "", false
	}
	re := regexp.MustCompile(`^(\s*)` + regexp.QuoteMeta(name) + `\s*=\s*([^=].*)$`)
	find := func(from, to int, indent func(string) bool) (string, int) {
		value, n := "", 0
		for i := from; i < to; i++ {
			if m := re.FindStringSubmatch(string(src[i])); m != nil && indent(m[1]) {
				value, n = m[2], n+1
			}
		}
		return value, n
	}
	// The enclosing def: the nearest line above with less indentation.
	start := -1
	for i := line - 1; i >= 0; i-- {
		if m := rePyDef.FindStringSubmatch(string(src[i])); m != nil {
			start = i
			break
		}
	}
	if start >= 0 {
		if v, n := find(start+1, line-1, func(string) bool { return true }); n == 1 {
			return strings.TrimSpace(v), true
		} else if n > 1 {
			return "", false
		}
	}
	if v, n := find(0, len(src), func(ind string) bool { return ind == "" }); n == 1 {
		return strings.TrimSpace(v), true
	}
	return "", false
}

// pySelfValues is what an instance attribute holds when the class's
// __init__ sets it once from a parameter (self.hash_alg = hash_alg): the
// values the constructor's callers pass there.
func (b *cbomBuild) pySelfValues(w *cbomWork, attr string) ([]cbomValue, bool) {
	cls, _, ok := strings.Cut(w.site.From, ".")
	if !ok || b.flow == nil {
		return nil, false
	}
	var init grove.IndexSymbol
	found := false
	for _, s := range b.flow.symbols(w.site.File) {
		if s.Name == "__init__" && (s.QualifiedName == cls+".__init__" || strings.HasSuffix(s.QualifiedName, "."+cls+".__init__")) {
			init, found = s, true
		}
	}
	if !found {
		return nil, false
	}
	src := b.flow.source(w.site.File)
	re := regexp.MustCompile(`^\s*self\.` + regexp.QuoteMeta(attr) + `\s*(?::[^=]*)?=\s*([A-Za-z_][A-Za-z0-9_]*)\s*$`)
	param := ""
	for ln := init.Span.Start; ln <= init.Span.End && ln <= len(src); ln++ {
		if m := re.FindStringSubmatch(string(src[ln-1])); m != nil {
			if param != "" {
				return nil, false
			}
			param = m[1]
		}
	}
	// Set anywhere else in the class: not only the constructor's value.
	other := regexp.MustCompile(`\bself\.` + regexp.QuoteMeta(attr) + `\s*(?::[^=]*)?=[^=]`)
	for _, s := range b.flow.symbols(w.site.File) {
		inInit := s.Span.Start >= init.Span.Start && s.Span.End <= init.Span.End
		if inInit || !strings.HasPrefix(s.QualifiedName, cls+".") {
			continue
		}
		if other.MatchString(b.flow.declaration(s)) {
			return nil, false
		}
	}
	if param == "" {
		return nil, false
	}
	i, ok := b.flow.paramIndex(init, param)
	if !ok || i == 0 {
		return nil, false
	}
	// The callers do not pass self. The index keeps no position for a
	// Python call: the constructor's calls are read from the source.
	calls := b.pyConstructorCalls(cls)
	if len(calls) == 0 {
		return nil, false
	}
	curveAt := b.pyEnforcedCurve(w.site.File, cls, init)
	var out []cbomValue
	complete := true
	seen := map[string]bool{}
	for _, c := range calls {
		args, ok := b.flow.callArgs(c, cls)
		if !ok || i-1 >= len(args) || rePyKeyword.MatchString(args[i-1].text) || strings.HasPrefix(args[i-1].text, "*") {
			complete = false
			continue
		}
		values, ok := b.flow.eval(c, args[i-1], 0, seen)
		if curveAt > 0 && curveAt-1 < len(args) {
			t := strings.TrimSuffix(strings.TrimSpace(args[curveAt-1].text), "()")
			if cv, known := curveName(t[strings.LastIndex(t, ".")+1:]); known {
				for k := range values {
					values[k].curve = cv
				}
			}
		}
		out = append(out, values...)
		complete = complete && ok
	}
	return out, complete
}

// pyConstructorCalls is every call of the class cls written in the
// repository's Python files (cls(...), module.cls(...)), with the symbol
// holding it.
// rePyInitAssign: self.attr = param in a constructor.
var rePyInitAssign = regexp.MustCompile(`^\s*self\.([A-Za-z_][A-Za-z0-9_]*)\s*(?::[^=]*)?=\s*([A-Za-z_][A-Za-z0-9_]*)\s*$`)

// pyEnforcedCurve is the constructor parameter (its index, self is 0)
// whose value the class requires a key's curve to be: __init__ keeps it in
// self.attr and a method checks isinstance(key.curve, self.attr). 0 when
// there is none.
func (b *cbomBuild) pyEnforcedCurve(file, cls string, init grove.IndexSymbol) int {
	var class grove.IndexSymbol
	found := false
	for _, s := range b.flow.symbols(file) {
		if s.Name == cls && (s.QualifiedName == cls || strings.HasSuffix(s.QualifiedName, "."+cls)) {
			class, found = s, true
		}
	}
	if !found {
		return 0
	}
	src := b.flow.source(file)
	for ln := init.Span.Start; ln <= init.Span.End && ln <= len(src); ln++ {
		m := rePyInitAssign.FindStringSubmatch(string(src[ln-1]))
		if m == nil {
			continue
		}
		check := regexp.MustCompile(`\bisinstance\(\s*[A-Za-z_][A-Za-z0-9_.]*\.curve\s*,\s*self\.` + regexp.QuoteMeta(m[1]) + `\s*\)`)
		for l := class.Span.Start; l <= class.Span.End && l <= len(src); l++ {
			if check.MatchString(string(src[l-1])) {
				if i, ok := b.flow.paramIndex(init, m[2]); ok && i > 0 {
					return i
				}
			}
		}
	}
	return 0
}

func (b *cbomBuild) pyConstructorCalls(cls string) []grove.ResolvedCall {
	if b.pyFiles == nil {
		b.pyFiles = []string{}
		for _, f := range cbomRepoFiles(b.root) {
			if strings.HasSuffix(f, ".py") {
				b.pyFiles = append(b.pyFiles, f)
			}
		}
	}
	re := regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(cls) + `\s*\(`)
	var out []grove.ResolvedCall
	for _, file := range b.pyFiles {
		if b.noTests && isTestFilePath(file) {
			continue
		}
		src := b.flow.source(file)
		for ln, l := range src {
			text := string(l)
			t := strings.TrimSpace(text)
			if strings.HasPrefix(t, "class ") || strings.HasPrefix(t, "def ") || strings.HasPrefix(t, "#") {
				continue
			}
			for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
				at := m[0] + len(text[m[2]:m[3]])
				col := len([]rune(text[:at])) + 1
				from := ""
				var best grove.IndexSymbol
				for _, s := range b.flow.symbols(file) {
					if ln+1 >= s.Span.Start && ln+1 <= s.Span.End && (from == "" || s.Span.End-s.Span.Start < best.Span.End-best.Span.Start) {
						best, from = s, s.ID
					}
				}
				out = append(out, grove.ResolvedCall{File: file, Line: ln + 1, Col: col, From: from})
			}
		}
	}
	return out
}

// pyClassConstant is the asset of a class constant (HMACAlgorithm.SHA256,
// where the class body says SHA256 = hashlib.sha256).
func (b *cbomBuild) pyClassConstant(file, text string) (CryptoAsset, bool) {
	cls, attr, ok := strings.Cut(text, ".")
	if !ok || !rePyName.MatchString(cls) || !rePyName.MatchString(attr) || b.flow == nil {
		return CryptoAsset{}, false
	}
	src := b.flow.source(file)
	reClass := regexp.MustCompile(`^(\s*)class\s+` + regexp.QuoteMeta(cls) + `\b`)
	reAttr := regexp.MustCompile(`^\s+` + regexp.QuoteMeta(attr) + `\s*(?::[^=]*)?=[^=]`)
	for i := 0; i < len(src); i++ {
		m := reClass.FindStringSubmatch(string(src[i]))
		if m == nil {
			continue
		}
		indent := len(m[1])
		for j := i + 1; j < len(src); j++ {
			l := string(src[j])
			if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") && len(l)-len(strings.TrimLeft(l, " \t")) <= indent {
				break // the class body ended
			}
			if !reAttr.MatchString(l) {
				continue
			}
			for _, k := range b.byLine[cbomPos{file, j + 1, 0}] {
				if a, ok := b.one(k); ok {
					return a, true
				}
			}
			return CryptoAsset{}, false
		}
	}
	return CryptoAsset{}, false
}
