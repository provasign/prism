package core

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// JavaScript and TypeScript cryptography calls the compiler pass did not
// record: Node's crypto module or WebCrypto reached through a value whose
// type the checker cannot follow (a getter, helpers.nodeCrypto.createHash),
// or a project the pass did not load (a Deno project, with no package.json
// or tsconfig.json). They are read by name, from the source.

// jsNodeCalls are Node crypto functions whose names are distinctive: read
// on a receiver named like the crypto module, or as a name imported from it.
var jsNodeCalls = map[string]bool{
	"createHash": true, "createHmac": true, "createCipheriv": true, "createDecipheriv": true,
	"createSign": true, "createVerify": true, "publicEncrypt": true, "privateDecrypt": true,
	"privateEncrypt": true, "publicDecrypt": true, "pbkdf2": true, "pbkdf2Sync": true, "hkdf": true,
	"hkdfSync": true, "scrypt": true, "scryptSync": true, "randomBytes": true, "randomFillSync": true,
	"randomFill": true, "randomInt": true, "generateKeyPair": true, "generateKeyPairSync": true,
	"createECDH": true, "createDiffieHellman": true, "getDiffieHellman": true, "createPrivateKey": true,
	"createPublicKey": true, "createSecretKey": true,
}

// jsSubtleCalls are the WebCrypto SubtleCrypto methods.
var jsSubtleCalls = map[string]bool{
	"digest": true, "encrypt": true, "decrypt": true, "sign": true, "verify": true, "generateKey": true,
	"deriveBits": true, "deriveKey": true, "importKey": true, "exportKey": true, "wrapKey": true, "unwrapKey": true,
}

var (
	// reJSMemberCall: a call on a member path, recv.path.name( .
	reJSMemberCall = regexp.MustCompile(`((?:[\p{L}_$][\p{L}\p{N}_$]*|require\(\s*['"](?:node:)?crypto['"]\s*\))(?:\s*\.\s*[\p{L}_$][\p{L}\p{N}_$]*)*)\s*\.\s*([\p{L}_$][\p{L}\p{N}_$]*)\s*\(`)
	// reJSConstant: a Node crypto padding or salt-length constant read.
	reJSConstant   = regexp.MustCompile(`([\p{L}_$][\p{L}\p{N}_$]*(?:\s*\.\s*[\p{L}_$][\p{L}\p{N}_$]*)*)\s*\.\s*(RSA_[A-Z0-9_]+)\b`)
	reJSCryptoName = regexp.MustCompile(`(?i)crypto`)
	// reJSImport: import { a, b as c } from "crypto" / const { a } = require("crypto").
	reJSImport  = regexp.MustCompile(`(?s)import\s*(?:type\s*)?\{([^}]*)\}\s*from\s*['"](?:node:)?crypto['"]`)
	reJSRequire = regexp.MustCompile(`(?s)(?:const|let|var)\s*\{([^}]*)\}\s*=\s*require\(\s*['"](?:node:)?crypto['"]\s*\)`)
	reJSFunc    = []*regexp.Regexp{
		regexp.MustCompile(`\bfunction\s*\*?\s*([\p{L}_$][\p{L}\p{N}_$]*)\s*\(`),
		regexp.MustCompile(`([\p{L}_$][\p{L}\p{N}_$]*)\s*[:=]\s*(?:async\s+)?function\b`),
		regexp.MustCompile(`([\p{L}_$][\p{L}\p{N}_$]*)\s*[:=]\s*(?:async\s*)?(?:\([^()]*\)|[\p{L}_$][\p{L}\p{N}_$]*)\s*(?::[^=]*)?=>`),
		regexp.MustCompile(`^\s*(?:(?:public|private|protected|static|async|override)\s+)*([\p{L}_$][\p{L}\p{N}_$]*)\s*\([^()]*\)\s*(?::[^{]*)?\{\s*$`),
	}
)

var jsNotFunc = map[string]bool{"if": true, "for": true, "while": true, "switch": true, "catch": true, "return": true, "function": true}

// cbomJSNameRefs reads every JavaScript and TypeScript file under root for
// the calls the index did not record (have holds the recorded ones).
//
// A call the compiler pass already recorded is not added again, but the
// compiler records no arguments: the arguments read here are returned
// for it, by jsRefPlace, so its rule can read them (generateKeyPair('RS256')).
func cbomJSNameRefs(root string, have []grove.ExternalRef) ([]grove.ExternalRef, map[string][]string) {
	seen := map[string]bool{}
	for _, r := range have {
		if strings.HasPrefix(r.Key, "npm:") {
			seen[jsRefPlace(r)] = true
		}
	}
	args := map[string][]string{}
	var files []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch n := d.Name(); {
			case p == root:
			case n == "node_modules", n == "vendor", n == "dist", n == "build", n == "coverage", n == "npm",
				strings.HasPrefix(n, "."), strings.HasPrefix(n, "_"):
				return filepath.SkipDir
			}
			return nil
		}
		n := d.Name()
		if !d.Type().IsRegular() || strings.HasSuffix(n, ".d.ts") || strings.HasSuffix(n, ".min.js") {
			return nil
		}
		switch filepath.Ext(n) {
		case ".js", ".mjs", ".cjs", ".jsx", ".ts", ".tsx", ".mts", ".cts":
			files = append(files, p)
		}
		return nil
	})
	sort.Strings(files)
	scope := newBOMScope(root)
	var out []grove.ExternalRef
	for _, p := range files {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if scope.leftOut(rel) != "" {
			continue
		}
		for _, r := range cbomJSFileRefs(p, rel) {
			k := jsRefPlace(r)
			if seen[k] {
				if len(r.Args) > 0 {
					if _, ok := args[k]; !ok {
						args[k] = r.Args
					}
				}
				continue
			}
			seen[k] = true
			out = append(out, r)
		}
	}
	return out, args
}

// jsRefPlace is a call's file, line and rule key: the compiler pass and
// the reading by name agree on these, not on the column.
func jsRefPlace(r grove.ExternalRef) string {
	return r.File + "\x00" + strconv.Itoa(r.Line) + "\x00" + cryptoRuleKey(r.Key)
}

func cbomJSFileRefs(abs, rel string) []grove.ExternalRef {
	src, err := os.ReadFile(abs)
	if err != nil || !jsMayUseCrypto(src) && !reJSLibImport.Match(src) && !reJSLibRequire.Match(src) {
		return nil
	}
	code := jsStripComments(string(src))
	// Names imported from the crypto module, by their local name.
	imported := map[string]string{}
	for _, re := range []*regexp.Regexp{reJSImport, reJSRequire} {
		for _, m := range re.FindAllStringSubmatch(code, -1) {
			for _, part := range strings.Split(m[1], ",") {
				part = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(part), "type "))
				name, local, ok := strings.Cut(part, " as ")
				if !ok {
					name, local, ok = strings.Cut(part, ":")
				}
				if !ok {
					local = name
				}
				name, local = strings.TrimSpace(name), strings.TrimSpace(local)
				if jsNodeCalls[name] {
					imported[local] = name
				}
			}
		}
	}
	// Calls are found in the code with string contents blanked (a message
	// that names crypto.getRandomValues() is not a call); arguments are
	// read from the code itself, at the same offsets.
	lines := strings.Split(jsMaskStrings(code), "\n")
	raw := strings.Split(code, "\n")
	offsets := make([]int, len(lines))
	o := 0
	for i, l := range lines {
		offsets[i] = o
		o += len(l) + 1
	}
	var out []grove.ExternalRef
	const n = "npm:node:crypto#"
	add := func(key string, line, col int, open int) {
		var args []string
		if open >= 0 {
			args = jsCallArgs(code, open)
		}
		out = append(out, grove.ExternalRef{Key: key, File: rel, Line: line + 1, Col: col + 1, Args: args, From: jsEnclosing(lines, line)})
	}
	for i, l := range lines {
		for _, m := range reJSMemberCall.FindAllStringSubmatchIndex(l, -1) {
			if m[0] > 0 && (identRune(rune(l[m[0]-1])) || l[m[0]-1] == '.') {
				continue // the path goes on before: its own match
			}
			recv, name := l[m[2]:m[3]], l[m[4]:m[5]]
			parts := strings.Split(strings.ReplaceAll(recv, " ", ""), ".")
			last := parts[len(parts)-1]
			open := offsets[i] + m[1] - 1
			switch {
			case jsSubtleCalls[name] && strings.Contains(strings.ToLower(last), "subtle"):
				add(n+"SubtleCrypto."+name, i, m[4], open)
			case name == "getRandomValues" && reJSCryptoName.MatchString(last):
				add(n+"Crypto.getRandomValues", i, m[4], -1)
			case jsNodeCalls[name] && reJSCryptoName.MatchString(recv):
				add(n+name, i, m[4], open)
			}
		}
		for _, m := range reJSConstant.FindAllStringSubmatchIndex(l, -1) {
			if reJSCryptoName.MatchString(l[m[2]:m[3]]) || strings.HasSuffix(strings.TrimSpace(l[m[2]:m[3]]), "constants") {
				add(n+l[m[4]:m[5]], i, m[4], -1)
			}
		}
		for local, name := range imported {
			re := regexp.MustCompile(`(^|[^\p{L}\p{N}_$.])` + regexp.QuoteMeta(local) + `\s*\(`)
			for _, m := range re.FindAllStringSubmatchIndex(l, -1) {
				if jsShadowed(raw, i, local) {
					break
				}
				at := m[0] + len(l[m[2]:m[3]])
				add(n+name, i, at, offsets[i]+m[1]-1)
			}
		}
	}
	out = append(out, jsValueCalls(lines, out)...)
	return append(out, cbomJSLibRefs(code, lines, offsets, rel)...)
}

// jsMayUseCrypto is a cheap test before a file is read closely.
func jsMayUseCrypto(src []byte) bool {
	s := string(src)
	return strings.Contains(s, "rypto") || strings.Contains(s, "subtle")
}

// jsStripComments blanks comments, keeping every line and column; string
// and template contents are kept.
func jsStripComments(s string) string {
	b := []byte(s)
	var quote byte
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for ; i < len(b) && b[i] != '\n'; i++ {
				b[i] = ' '
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			for ; i < len(b) && !(b[i] == '*' && i+1 < len(b) && b[i+1] == '/'); i++ {
				if b[i] != '\n' {
					b[i] = ' '
				}
			}
			if i+1 < len(b) {
				b[i], b[i+1] = ' ', ' '
				i++
			}
		}
	}
	return string(b)
}

// jsCallArgs is a call's arguments as the compiler pass records them: a
// string literal's value, an object literal's name: value, otherwise "".
// open is the offset of the call's '('. Nil when none is a constant.
func jsCallArgs(code string, open int) []string {
	var args []string
	depth, start := 0, open+1
	var quote byte
	any := false
	flush := func(end int) {
		v := jsArgValue(strings.TrimSpace(code[start:end]))
		any = any || v != ""
		args = append(args, v)
	}
	for i := open + 1; i < len(code) && i < open+4000; i++ {
		c := code[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			if depth == 0 {
				if strings.TrimSpace(code[start:i]) != "" {
					flush(i)
				}
				if !any {
					return nil
				}
				return args
			}
			depth--
		case c == ',' && depth == 0:
			flush(i)
			start = i + 1
		}
	}
	return nil
}

var reJSArgObjName = regexp.MustCompile(`(?:^|[{,\s])name\s*:\s*['"]([^'"]+)['"]`)

func jsArgValue(a string) string {
	if len(a) >= 2 && (a[0] == '"' || a[0] == '\'') && a[len(a)-1] == a[0] {
		if v, err := strconv.Unquote(`"` + strings.ReplaceAll(a[1:len(a)-1], `"`, `\"`) + `"`); err == nil {
			return v
		}
		return a[1 : len(a)-1]
	}
	if strings.HasPrefix(a, "{") {
		if m := reJSArgObjName.FindStringSubmatch(a); m != nil {
			return m[1]
		}
	}
	return ""
}

// jsEnclosing is the name of the function a line is in: the nearest
// declaration above whose body is still open at the line (or one on the
// line itself); "<top-level>" when none is found.
func jsEnclosing(lines []string, at int) string {
	for i := at; i >= 0 && i > at-400; i-- {
		for _, re := range reJSFunc {
			m := re.FindStringSubmatch(lines[i])
			if m == nil || jsNotFunc[m[1]] {
				continue
			}
			if i == at || jsOpenAfter(lines[i:at]) > 0 {
				return m[1]
			}
		}
	}
	return "<top-level>"
}

// jsOpenAfter is the brace depth at the end of lines, strings skipped.
func jsOpenAfter(lines []string) int {
	depth := 0
	for _, l := range lines {
		var quote byte
		for i := 0; i < len(l); i++ {
			c := l[i]
			switch {
			case quote != 0:
				if c == '\\' {
					i++
				} else if c == quote {
					quote = 0
				}
			case c == '"' || c == '\'' || c == '`':
				quote = c
			case c == '{':
				depth++
			case c == '}':
				depth--
			}
		}
	}
	return depth
}

// cbomJSUntyped adds the JavaScript and TypeScript calls read by name. A
// language the compiler pass did not load becomes partial, and says so.
func cbomJSUntyped(cov []DepsCoverage, root string, have []grove.ExternalRef) ([]grove.ExternalRef, map[string][]string) {
	js := false
	for _, c := range cov {
		if (c.Language == "javascript" || c.Language == "typescript") && c.Files > 0 {
			js = true
		}
	}
	if !js {
		return nil, nil
	}
	refs, args := cbomJSNameRefs(root, have)
	if len(refs) == 0 {
		return nil, args
	}
	for i, c := range cov {
		if (c.Language == "javascript" || c.Language == "typescript") && c.Files > 0 && c.State == "absent" {
			cov[i].State = "partial"
			// Say what reads them with the compiler, as an absent language does.
			cov[i].Detail = "Node crypto and WebCrypto calls read by name, not type-checked: the TypeScript compiler pass did not run (" +
				c.Detail + "); with typescript@5 installed (npm install -g typescript@5, or GROVE_TYPESCRIPT naming one), prism index --force reads them"
		}
	}
	return refs, args
}

// jsMaskStrings blanks the contents of string literals, keeping their
// quotes, line breaks and offsets. A template literal's ${...} stays code.
func jsMaskStrings(code string) string {
	b := []byte(code)
	var stack []int // brace depth at each open ${, innermost last
	depth := 0
	var quote byte
	for i := 0; i < len(b); i++ {
		c := b[i]
		if quote != 0 {
			switch {
			case c == '\\':
				b[i] = ' '
				if i+1 < len(b) && b[i+1] != '\n' {
					b[i+1] = ' '
				}
				i++
			case c == quote:
				quote = 0
			case quote == '`' && c == '$' && i+1 < len(b) && b[i+1] == '{':
				quote = 0
				stack = append(stack, depth)
				depth++
				i++
			case c != '\n':
				b[i] = ' '
			}
			continue
		}
		switch c {
		case '"', '\'', '`':
			quote = c
		case '{':
			depth++
		case '}':
			depth--
			if n := len(stack); n > 0 && stack[n-1] == depth {
				stack = stack[:n-1]
				quote = '`'
			}
		}
	}
	return string(b)
}

// jsShadowed reports whether a name imported from crypto is declared
// again in a block that encloses line at (const createHash =
// require("./hash"), a parameter named createHash): the call is not
// the module's.
func jsShadowed(lines []string, at int, name string) bool {
	q := regexp.QuoteMeta(name)
	decl := regexp.MustCompile(`\b(?:const|let|var)\s+(?:[{\[][^}\]=]*[\s,{\[])?` + q + `\b[^=]*=` +
		`|\bfunction\b[^(]*\([^)]*\b` + q + `\b|\(([^()]*[\s,])?` + q + `(\s*[,)])[^\n]*=>`)
	for i := at; i >= 0 && i > at-400; i-- {
		l := lines[i]
		if !strings.Contains(l, name) || !decl.MatchString(l) || reJSRequire.MatchString(l) || reJSImport.MatchString(l) ||
			reJSLibRequire.MatchString(l) || reJSLibImport.MatchString(l) {
			continue
		}
		// The declaration's block is still open at the call: the depth
		// never falls below the declaration's own.
		if i == at || jsMinDepth(lines[i:at]) >= 0 {
			return true
		}
	}
	return false
}

// jsMinDepth is the lowest brace depth reached across lines, strings
// skipped, counting from 0 at their start.
func jsMinDepth(lines []string) int {
	depth, low := 0, 0
	for _, l := range lines {
		var quote byte
		for i := 0; i < len(l); i++ {
			c := l[i]
			switch {
			case quote != 0:
				if c == '\\' {
					i++
				} else if c == quote {
					quote = 0
				}
			case c == '"' || c == '\'' || c == '`':
				quote = c
			case c == '{':
				depth++
			case c == '}':
				depth--
				low = min(low, depth)
			}
		}
	}
	return low
}

// jsObjectOf is the Node crypto class a create function's result is.
var jsObjectOf = map[string]string{"createHash": "Hash", "createHmac": "Hmac", "createSign": "Sign",
	"createVerify": "Verify", "createCipheriv": "Cipher", "createDecipheriv": "Decipher"}

var (
	reJSBind = regexp.MustCompile(`^\s*(?:(?:const|let|var)\s+)?([\p{L}_$][\p{L}\p{N}_$]*)\s*=\s*(Promise\.resolve\(\s*)?(?:await\s+)?(?:[\p{L}_$][\p{L}\p{N}_$.]*)?$`)
)

// jsValueCalls are the methods called on a Node crypto object the name
// pass found made: h = crypto.createHash(...) then h.update(...), in the
// same function; and a promise of one (Promise.resolve(crypto.createSign(
// ...))) whose then-callback's parameter takes it. Each is an operation on
// the object's asset, linked to where it was made.
func jsValueCalls(lines []string, made []grove.ExternalRef) []grove.ExternalRef {
	var out []grove.ExternalRef
	const n = "npm:node:crypto#"
	for _, r := range made {
		typ := jsObjectOf[strings.TrimPrefix(r.Key, n)]
		if typ == "" || r.Line > len(lines) {
			continue
		}
		at := r.Line - 1
		head := lines[at][:max(0, r.Col-1)]
		m := reJSBind.FindStringSubmatch(head)
		if m == nil {
			continue
		}
		// The name holds the object itself: nothing follows the call but
		// update(...) calls, which return it (h = createHash(a).update(b)),
		// not h = createHash(a).update(b).digest(), which holds bytes.
		if !jsObjectIsValue(lines[at], r.Col-1) {
			continue
		}
		names := map[string]bool{}
		if m[2] == "" {
			names[m[1]] = true
		}
		promise := m[1]
		reThen := regexp.MustCompile(`\b` + regexp.QuoteMeta(promise) + `\s*\.\s*then\s*\(\s*(?:function\s*\(\s*|\(\s*)?([\p{L}_$][\p{L}\p{N}_$]*)`)
		fn := jsEnclosing(lines, at)
		for i := at; i < len(lines) && i < at+200; i++ {
			if i > at && jsEnclosing(lines, i) != fn && !jsInside(lines, at, i) {
				break
			}
			l := lines[i]
			if m[2] != "" {
				if t := reThen.FindStringSubmatch(l); t != nil {
					names[t[1]] = true
				}
			}
			for name := range names {
				re := regexp.MustCompile(`(^|[^\p{L}\p{N}_$.])` + regexp.QuoteMeta(name) + `\s*\.\s*([\p{L}_$][\p{L}\p{N}_$]*)\s*\(`)
				for _, c := range re.FindAllStringSubmatchIndex(l, -1) {
					if i == at && c[0] < r.Col {
						continue
					}
					key := n + typ + "." + l[c[4]:c[5]]
					if rule, ok := classifyCrypto(key); !ok || rule.Kind != cryptoOperation {
						continue
					}
					out = append(out, grove.ExternalRef{Key: key, File: r.File, Line: i + 1, Col: c[4] + 1,
						From: jsEnclosing(lines, i), RecvLine: r.Line, RecvCol: r.Col})
				}
			}
		}
	}
	return out
}

// jsInside reports whether line i is still inside the block open at line
// at (a callback nested in the function).
func jsInside(lines []string, at, i int) bool {
	return jsMinDepth(lines[at:i]) >= 0
}

var reJSAfterObject = regexp.MustCompile(`^(?:\s*\.\s*update\s*\([^()]*\))*\s*\)?\s*[;,]?\s*$`)

// jsObjectIsValue reports whether the create call that starts at col in
// line is the whole value bound: what follows its closing parenthesis is
// at most update(...) calls and the end of the statement.
func jsObjectIsValue(line string, col int) bool {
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
				return reJSAfterObject.MatchString(line[i+1:])
			}
		}
	}
	return true // the call goes on to the next line: its arguments
}
