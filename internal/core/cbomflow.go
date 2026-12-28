package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/provasign/prism/v2/internal/grove"
)

// A call's algorithm is often not written at the call. The index records,
// for an argument that is no constant, where the calling function's own
// code takes it from (grove's argument origins): its parameter, an earlier
// cryptography call, a byte sequence of a fixed length. This file turns
// those into assets:
//
//   - a value an earlier call made names that call's asset:
//     cipher.NewGCM(block), block from aes.NewCipher, is AES-GCM;
//   - a key of a fixed length names the key size: AES-256;
//   - a method called on an object an earlier call made adds to that
//     object's asset: kg.init(256) makes KeyGenerator.getInstance("AES")
//     AES-256, cipher.init(Cipher.DECRYPT_MODE, key) adds "decrypt";
//   - a function's own parameter is read at the function's callers in the
//     repository: getDigest(MessageDigestAlgorithms.SHA_256) names SHA-256
//     for the MessageDigest.getInstance(algorithm) inside getDigest.

// cryptoExtra is what a call's surroundings add to its catalog rule.
type cryptoExtra struct {
	// KeyArg: the argument (1-based) holding a key whose byte length is
	// the algorithm's parameter set.
	KeyArg int
	// The rest read a method called on an object an earlier call made
	// (its receiver).
	// RecvBits: the argument (1-based) giving the receiver's key size in
	// bits.
	RecvBits int
	// RecvKey: the argument (1-based) holding the key the receiver is set
	// up with.
	RecvKey int
	// RecvMode: the argument (1-based) holding a javax.crypto.Cipher mode
	// constant, which names the function.
	RecvMode int
	// RecvFn: the function the call performs with the receiver's
	// algorithm.
	RecvFn string
	// HashOut: the call returns the receiver's digest, as many bytes as
	// its hash is long.
	HashOut bool
	// ModeArg: the argument (1-based) naming the cipher's mode of
	// operation (Cipher(algorithms.AES(key), modes.CBC(iv))).
	ModeArg int
}

var cryptoExtras = map[string]cryptoExtra{
	"go:crypto/aes#NewCipher":                           {KeyArg: 1},
	"jvm:javax.crypto.spec#SecretKeySpec.SecretKeySpec": {KeyArg: 1},
	"jvm:javax.crypto#KeyGenerator.init":                {RecvBits: 1},
	"jvm:java.security#KeyPairGenerator.initialize":     {RecvBits: 1},
	"jvm:javax.crypto#Cipher.init":                      {RecvMode: 1, RecvKey: 2},
	"jvm:java.security#Signature.initSign":              {RecvFn: "sign"},
	"jvm:java.security#Signature.initVerify":            {RecvFn: "verify"},
	"jvm:java.security#MessageDigest.digest":            {HashOut: true},
}

// jcaCipherModes: javax.crypto.Cipher's ENCRYPT_MODE, DECRYPT_MODE,
// WRAP_MODE and UNWRAP_MODE.
var jcaCipherModes = map[string]string{"1": "encrypt", "2": "decrypt", "3": "encrypt", "4": "decrypt"}

// sized names an algorithm's key size where the code fixes it: AES-256,
// AES-256-CBC-NoPadding, RSA-2048, EC-P-256.
func sized(a CryptoAsset, bits int) (CryptoAsset, bool) {
	if a.Type != "algorithm" || a.Params != "" || a.Curve != "" || a.Unresolved || bits <= 0 {
		return a, false
	}
	for _, base := range []string{"AES", "ARIA", "CAMELLIA"} {
		if a.Name != base && !strings.HasPrefix(a.Name, base+"-") {
			continue
		}
		if bits != 128 && bits != 192 && bits != 256 {
			return a, false
		}
		a.Params = strconv.Itoa(bits)
		a.Name = base + "-" + a.Params + a.Name[len(base):]
		return a, true
	}
	if a.Name == "EC" && (bits == 256 || bits == 384 || bits == 521) {
		// A key size alone picks the NIST prime curve of that size.
		a.Curve = "P-" + strconv.Itoa(bits)
		a.Name += "-" + a.Curve
		return a, true
	}
	for _, base := range []string{"RSA", "RSA-PSS", "DSA", "FFDH"} {
		if a.Name == base && bits >= 512 {
			a.Params = strconv.Itoa(bits)
			a.Name += "-" + a.Params
			return a, true
		}
	}
	return a, false
}

// hashBits is a hash's output length.
func hashBits(name string) (int, bool) {
	switch name {
	case "MD2", "MD4", "MD5":
		return 128, true
	case "SHA-1", "RIPEMD-160":
		return 160, true
	case "SM3":
		return 256, true
	}
	for _, p := range []string{"SHA-512/", "SHA3-", "SHA-", "BLAKE2b-", "BLAKE2s-"} {
		if rest, ok := strings.CutPrefix(name, p); ok {
			if n, err := strconv.Atoi(rest); err == nil {
				return n, true
			}
		}
	}
	return 0, false
}

type cbomPos struct {
	file      string
	line, col int
}

// cbomValue is one value an argument can have.
type cbomValue struct {
	text string
	// at: where the value is written, when that is a caller of the
	// function holding the call and not the call itself.
	at *cbomPos
	// from: the calling symbol at at.
	from string
	// derived: not a constant written at the call (an earlier call's
	// asset, a caller's argument).
	derived bool
	// next: the source text of the argument after the value's, at the
	// call that passes it (an options object: { namedCurve: 'P-256' }).
	next string
	// object: the object literal the value is the name of, as written
	// ({ name: 'RSA-PSS', hash: 'SHA-256' }).
	object string
	// curve: the key's curve, fixed by another argument of the call that
	// passes the value (ECAlgorithm(SHA256, SECP256R1)).
	curve string
}

// cbomOutcome is one asset a site names.
type cbomOutcome struct {
	asset CryptoAsset
	value cbomValue
}

type cbomWork struct {
	site  CBOMSite
	rule  cryptoRule
	known bool
	args  []string
	recv  cbomPos
	state int // 0 new, 1 being resolved, 2 resolved
	out   []cbomOutcome
	// forwarded: every asset of the site is named at a caller.
	forwarded bool
	// alias: the variable a JavaScript call's function is bound to when
	// the site passes the function rather than calling it
	// (const generate = promisify(crypto.generateKeyPair)): its calls are
	// the site's.
	alias *grove.IndexSymbol
	// mode, bits: the mode and key size a Python table entry gives the
	// cipher the site reads (cbompytables.go).
	mode string
	bits int
	// mac: the table entry is keyed as an HMAC ("hmac-sha1": {"class":
	// sha1}): the hash it reads is the HMAC's.
	mac bool
	// pySelf: per argument, the instance attribute (self.hash_alg) it
	// passes.
	pySelf map[int]string
}

type cbomBuild struct {
	scope   *bomScope
	ctx     context.Context
	root    string
	noTests bool
	work    []*cbomWork
	byPos   map[cbomPos][]int
	// byLine: the sites of a file's line, whatever their column.
	byLine map[cbomPos][]int
	// effects: a site -> the method calls on the object it made.
	effects map[int][]int
	flow    *cbomFlow
	// goSkip: per Go file, the positions where a member is named but not
	// used (goNonUse).
	goSkip map[string]map[[2]int]string
	// goFiles: parsed Go files, for keys made by a repository function.
	goFiles map[string]*cbomGoParsed
	// pyFiles: the repository's Python files, read for constructor calls.
	pyFiles []string
}

func newCBOMBuild(ctx context.Context, root string, noTests bool) *cbomBuild {
	return &cbomBuild{ctx: ctx, root: root, scope: newBOMScope(root), noTests: noTests, byPos: map[cbomPos][]int{}, byLine: map[cbomPos][]int{},
		effects: map[int][]int{}}
}

func (b *cbomBuild) add(r grove.ExternalRef, test bool) {
	w := &cbomWork{site: CBOMSite{Key: r.Key, File: r.File, Line: r.Line, Col: r.Col, From: r.From, Test: test}, args: r.Args}
	w.rule, w.known = classifyCrypto(r.Key)
	// A superclass constructor names no algorithm of its own, unless an
	// argument it is given does (super(key, "AES")).
	if w.known && w.rule.Kind == cryptoNamed && b.superCall(r) {
		w.rule = cryptoRule{Prefix: w.rule.Prefix, Kind: cryptoNotAsset, Why: whySuperCtor}
	}
	// A library type's own name is an asset only where it is constructed:
	// elsewhere it is a declaration's type or a static call's qualifier.
	if w.known && w.rule.Kind == cryptoNamed && strings.HasPrefix(r.Key, bcPrefix) && !strings.Contains(r.Key[strings.IndexByte(r.Key, '#')+1:], ".") {
		if b.flow == nil {
			b.flow = newCBOMFlow(b)
		}
		lines := b.flow.source(r.File)
		if r.Line < 1 || r.Line > len(lines) || !bcConstructed(lines[r.Line-1], r.Col) {
			w.rule = cryptoRule{Prefix: w.rule.Prefix, Kind: cryptoNotAsset, Why: whyTypeName}
		}
	}
	if w.known && (w.rule.Kind == cryptoNamed || w.rule.Kind == cryptoByArg) && strings.HasPrefix(r.Key, "jvm:") {
		if b.flow == nil {
			b.flow = newCBOMFlow(b)
		}
		if lines := b.flow.source(r.File); r.Line >= 1 && r.Line <= len(lines) {
			switch l := lines[r.Line-1]; {
			case jvmTypeConstructedOnly(r.Key) && !bcConstructed(l, r.Col):
				w.rule = cryptoRule{Prefix: w.rule.Prefix, Kind: cryptoNotAsset, Why: whyTypeName}
			case w.rule.Kind == cryptoNamed && jvmConstantCompared(l, r.Col, r.Key):
				w.rule = cryptoRule{Prefix: w.rule.Prefix, Kind: cryptoNotAsset, Why: whyGoCompared}
			}
		}
	}
	// A Go member named, not used: a type in a signature, a constant in an
	// error message, a value compared.
	if w.known && w.rule.Kind != cryptoNotAsset && strings.HasPrefix(r.Key, "go:") && r.Col > 0 {
		if why := b.goNonUse(r.File)[[2]int{r.Line, r.Col}]; why != "" {
			w.rule = cryptoRule{Prefix: w.rule.Prefix, Kind: cryptoNotAsset, Why: why}
		}
	}
	// typeof crypto.generateKeyPairSync === 'function': a check that the
	// function exists, not a use of it.
	if w.known && w.rule.Kind != cryptoNotAsset && b.typeofCheck(r) {
		why := whyFeatureCheck
		if strings.HasPrefix(r.Key, "py:") {
			why = whyTypeCheck
		}
		w.rule = cryptoRule{Prefix: w.rule.Prefix, Kind: cryptoNotAsset, Why: why}
	}
	if r.RecvLine > 0 {
		w.recv = cbomPos{r.File, r.RecvLine, r.RecvCol}
	}
	pos := cbomPos{r.File, r.Line, r.Col}
	b.byPos[pos] = append(b.byPos[pos], len(b.work))
	b.byLine[cbomPos{r.File, r.Line, 0}] = append(b.byLine[cbomPos{r.File, r.Line, 0}], len(b.work))
	b.work = append(b.work, w)
}

// reTypeofHead: the text before a reference is a typeof over the member
// path that ends in it (typeof require('crypto').).
var reTypeofHead = regexp.MustCompile(`\btypeof(?:\s+|\s*\(\s*)(?:[\p{L}_$][\p{L}\p{N}_$]*(?:\([^()]*\))?\??\.)*$`)

// reIsinstanceHead: the text before a Python reference is the class
// argument of isinstance or issubclass (isinstance(k, ec.EllipticCurve...).
var reIsinstanceHead = regexp.MustCompile(`\b(?:isinstance|issubclass)\(\s*[^,()]+,\s*\(?\s*(?:[\p{L}_][\p{L}\p{N}_.]*\s*,\s*)*(?:[\p{L}_][\p{L}\p{N}_]*\.)*$`)

// typeofCheck reports a JavaScript reference read only by typeof, or a
// Python class read only by isinstance.
func (b *cbomBuild) typeofCheck(r grove.ExternalRef) bool {
	re := reTypeofHead
	switch {
	case strings.HasPrefix(r.Key, "py:"):
		re = reIsinstanceHead
	case !strings.HasPrefix(r.Key, "npm:"):
		return false
	}
	if b.flow == nil {
		b.flow = newCBOMFlow(b)
	}
	lines := b.flow.source(r.File)
	if r.Line < 1 || r.Line > len(lines) || r.Col-1 > len(lines[r.Line-1]) {
		return false
	}
	line := lines[r.Line-1]
	if r.Col >= 1 {
		return re.MatchString(string(line[:r.Col-1]))
	}
	if !strings.HasPrefix(r.Key, "py:") {
		return false
	}
	// A Python reference has no column: every place the line names it
	// must be a class argument of isinstance.
	name := r.Key[strings.LastIndexAny(r.Key, "#.")+1:]
	text := string(line)
	at := regexp.MustCompile(`(^|[^\p{L}\p{N}_])`+regexp.QuoteMeta(name)+`([^\p{L}\p{N}_]|$)`).FindAllStringSubmatchIndex(text, -1)
	if len(at) == 0 {
		return false
	}
	for _, m := range at {
		if !re.MatchString(text[:m[3]]) {
			return false
		}
	}
	return true
}

// superCall reports a Java constructor reference that is a subclass's
// constructor calling its superclass's (an explicit super(...), or the
// implicit one the index records at the constructor body's brace), not an
// object of the cryptography type being made.
func (b *cbomBuild) superCall(r grove.ExternalRef) bool {
	if !strings.HasPrefix(r.Key, "jvm:") || r.Col < 1 {
		return false
	}
	_, member, _ := strings.Cut(r.Key, "#")
	typ, ctor, ok := strings.Cut(member, ".")
	if !ok || typ != ctor {
		return false
	}
	if b.flow == nil {
		b.flow = newCBOMFlow(b)
	}
	lines := b.flow.source(r.File)
	if r.Line < 1 || r.Line > len(lines) || r.Col > len(lines[r.Line-1]) {
		return false
	}
	rest := strings.TrimSpace(string(lines[r.Line-1][r.Col-1:]))
	return strings.HasPrefix(rest, "{") || strings.HasPrefix(rest, "super") || strings.HasPrefix(rest, "this(")
}

// link records, for each method call with a known receiver, the site that
// made the receiver.
func (b *cbomBuild) link() {
	for _, w := range b.work {
		switch {
		case !strings.HasPrefix(w.site.Key, "py:") || !w.known:
		case w.site.Col > 0:
			b.readPythonArgs(w)
		case cryptoRuleKey(w.site.Key) == "py:ssl.TLSVersion":
			b.readPythonTLSVersion(w)
		}
	}
	for _, w := range b.work {
		if strings.HasPrefix(w.site.Key, "npm:") && w.known && w.rule.Kind == cryptoByArg && len(w.args) == 0 {
			b.jsAlias(w)
		}
	}
	for j, w := range b.work {
		if w.recv.line == 0 {
			continue
		}
		for _, i := range b.byPos[w.recv] {
			b.effects[i] = append(b.effects[i], j)
		}
	}
	for _, w := range b.work {
		if strings.HasPrefix(w.site.Key, "py:") {
			if b.flow == nil {
				b.flow = newCBOMFlow(b)
			}
			b.pyPairModes()
			break
		}
	}
}

// reJSPromisify: a variable bound to a promisified function, the text
// before the function's own name (const hkdf = util.promisify(crypto.hkdf)).
var reJSPromisify = regexp.MustCompile(`(?:\b(?:const|let|var)\s+|^\s*)([\p{L}_$][\p{L}\p{N}_$]*)\s*=\s*(?:[\p{L}_$][\p{L}\p{N}_$]*\.)?promisify\(\s*(?:[\p{L}_$][\p{L}\p{N}_$]*\.)?$`)

// jsAlias finds the variable a JavaScript site's function is bound to
// through promisify, when the site names the function without calling it.
func (b *cbomBuild) jsAlias(w *cbomWork) {
	if b.flow == nil {
		b.flow = newCBOMFlow(b)
	}
	lines := b.flow.source(w.site.File)
	if w.site.Line < 1 || w.site.Line > len(lines) || w.site.Col < 1 || w.site.Col > len(lines[w.site.Line-1]) {
		return
	}
	line := lines[w.site.Line-1]
	m := reJSPromisify.FindStringSubmatch(string(line[:w.site.Col-1]))
	if m == nil {
		return
	}
	if v, ok := b.flow.symbolAt(w.site.File, m[1], w.site.Line); ok {
		w.alias = &v
	}
}

// readPythonArgs reads a Python call's arguments from the source: the
// index records where the call is, not what it is given. A literal is its
// value; a name of a cryptography module the index recorded on the
// argument's line (hashlib.sha512, hashes.SHA256(), AES.MODE_GCM) is that
// reference; an argument passed by keyword is placed at its parameter's
// position (cryptoParams).
// rePyStringList: a list or tuple of one plain string literal.
var rePyStringList = regexp.MustCompile(`^[\[(]\s*[rbu]?(?:"[^"\\]*"|'[^'\\]*')\s*,?\s*[\])]$`)

func (b *cbomBuild) readPythonArgs(w *cbomWork) {
	ruleKey := cryptoRuleKey(w.site.Key)
	_, hasExtra := cryptoExtras[ruleKey]
	if w.rule.Kind != cryptoByArg && !hasExtra {
		return
	}
	if b.flow == nil {
		b.flow = newCBOMFlow(b)
	}
	name := ruleKey[strings.LastIndexByte(ruleKey, '.')+1:]
	args, ok := b.flow.callArgs(grove.ResolvedCall{File: w.site.File, Line: w.site.Line, Col: w.site.Col}, name)
	if !ok {
		return
	}
	params := cryptoParams[ruleKey]
	value := func(text string, line int) string {
		text = strings.TrimSpace(text)
		if v, ok := pyLiteral(text); ok {
			return v
		}
		if n := b.pyByteLen(w.site.File, line, text, 0); n > 0 {
			return "\x01n:" + strconv.Itoa(n)
		}
		m := rePyRef.FindStringSubmatch(text)
		if m == nil {
			return ""
		}
		last := m[1][strings.LastIndexByte(m[1], '.')+1:]
		for _, j := range b.byLine[cbomPos{w.site.File, line, 0}] {
			o := b.work[j]
			if o == w || !strings.HasSuffix(o.site.Key, last) || !strings.HasSuffix(cryptoRuleKey(o.site.Key), "."+m[1][strings.IndexByte(m[1], '.')+1:]) {
				continue
			}
			return "\x01s:" + strconv.Itoa(o.site.Line) + ":" + strconv.Itoa(o.site.Col)
		}
		if m[2] == "" && !strings.Contains(m[1], ".") {
			// A name the file imported, passed as it is (sha1 from
			// "from hashlib import sha1"): the index records calls and
			// attribute reads, not a bare name.
			if key := b.flow.pyImported(w.site.File, w.site.Line, m[1]); key != "" && cryptoScope(key) {
				if r, ok := classifyCrypto(key); ok && r.Kind == cryptoNamed && !r.Asset.Unresolved {
					return r.Asset.Name
				}
			}
		}
		return ""
	}
	// A list of one string given for a parameter that takes algorithm
	// names (algorithms=["RS256"]) is kept as written, for the rule to
	// read; a longer list fixes no one algorithm.
	list := func(i int, text, v string) string {
		if v == "" && i < len(params) && (params[i] == "algorithms" || params[i] == "algs" || params[i] == "schemes") {
			if t := strings.TrimSpace(text); rePyStringList.MatchString(t) {
				return t
			}
		}
		return v
	}
	var out []string
	set := func(i int, v string) {
		for len(out) <= i {
			out = append(out, "")
		}
		out[i] = v
	}
	keyword := false
	for i, a := range args {
		if strings.HasPrefix(a.text, "*") {
			break // *args, **kwargs: positions are not parameters
		}
		if m := rePyKeyword.FindStringSubmatch(a.text); m != nil {
			keyword = true
			for pi, pn := range params {
				if pn == m[1] {
					set(pi, list(pi, m[2], value(m[2], a.line)))
				}
			}
			continue
		}
		if !keyword {
			set(i, list(i, a.text, value(a.text, a.line)))
			if m := rePySelfAttr.FindStringSubmatch(strings.TrimSpace(a.text)); m != nil {
				if w.pySelf == nil {
					w.pySelf = map[int]string{}
				}
				w.pySelf[i] = m[1]
			}
		}
	}
	w.args = out
}

// rePySelfAttr: an instance attribute passed as it is, or called with no
// arguments (self.hash_alg, self.hash_alg()).
var rePySelfAttr = regexp.MustCompile(`^self\.([A-Za-z_][A-Za-z0-9_]*)(?:\(\s*\))?$`)

// readPythonTLSVersion reads which version a read of ssl.TLSVersion
// names: the index records the read, not the member taken from it.
func (b *cbomBuild) readPythonTLSVersion(w *cbomWork) {
	if b.flow == nil {
		b.flow = newCBOMFlow(b)
	}
	lines := b.flow.source(w.site.File)
	if w.site.Line < 1 || w.site.Line > len(lines) {
		return
	}
	found := ""
	for _, m := range rePyTLSVersion.FindAllStringSubmatch(string(lines[w.site.Line-1]), -1) {
		if found != "" && found != m[1] {
			return // two versions on the line: which one this read is, is not known
		}
		found = m[1]
	}
	if found != "" {
		w.args = []string{found}
	}
}

var (
	rePyTLSVersion = regexp.MustCompile(`\bTLSVersion\.([A-Za-z0-9_]+)`)
	rePyFromImport = regexp.MustCompile(`^\s*from\s+([A-Za-z_][A-Za-z0-9_.]*)\s+import\s+(.+)$`)
)

// pyImported returns the key ("py:hashlib#sha1") of the name a Python
// file's "from module import name" binds, as the function around line sees
// it: "" when the name is not imported so, or when the function (or the
// module, outside one) binds the name itself.
func (f *cbomFlow) pyImported(file string, line int, name string) string {
	lines := f.source(file)
	key := ""
	for i := 0; i < len(lines); i++ {
		m := rePyFromImport.FindStringSubmatch(string(lines[i]))
		if m == nil {
			continue
		}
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
		for _, part := range strings.Split(strings.NewReplacer("(", " ", ")", " ").Replace(names), ",") {
			fields := strings.Fields(part)
			switch {
			case len(fields) == 1 && fields[0] == name:
				key = "py:" + m[1] + "#" + name
			case len(fields) >= 3 && fields[1] == "as" && fields[2] == name:
				key = "py:" + m[1] + "#" + fields[0]
			}
		}
	}
	if key == "" {
		return ""
	}
	// The narrowest declaration around the line: its parameters and its
	// own bindings of the name hide the import.
	start, end := 1, len(lines)
	for _, s := range f.symbols(file) {
		if line >= s.Span.Start && line <= s.Span.End && s.Span.End-s.Span.Start < end-start &&
			(s.Kind == "function" || s.Kind == "method") && s.Name != "<top-level>" {
			start, end = s.Span.Start, s.Span.End
		}
	}
	q := regexp.QuoteMeta(name)
	binds := regexp.MustCompile(`(^|[\s,(])` + q + `\s*(:[^=]+)?=[^=]|\b(for|as|global|nonlocal)\s+[^:]*\b` + q + `\b|\bdef\s+\w+\s*\([^)]*\b` + q + `\b|\blambda\b[^:]*\b` + q + `\b`)
	for i := start; i <= end && i <= len(lines); i++ {
		if l := string(lines[i-1]); binds.MatchString(l) && !rePyFromImport.MatchString(l) {
			return ""
		}
	}
	return key
}

func (b *cbomBuild) close() {
	if b.flow != nil {
		b.flow.close()
	}
}

func (w *cbomWork) arg(n int) string {
	if n < 1 || n > len(w.args) {
		return ""
	}
	return w.args[n-1]
}

// outcomes is the assets a site names: the rule's own, the argument's, and
// what the site's surroundings add.
func (b *cbomBuild) outcomes(i int) []cbomOutcome {
	w := b.work[i]
	if w.state != 0 {
		return w.out
	}
	w.state = 1
	defer func() { w.state = 2 }()
	if !w.known || (w.rule.Kind != cryptoNamed && w.rule.Kind != cryptoByArg) {
		return nil
	}
	if w.rule.Kind == cryptoByArg && w.rule.Arg == lastArg {
		n := b.argCount(i)
		if n < 1 {
			n = max(len(w.args), 2)
		}
		w.rule.Arg = n - 1
	}
	var outs []cbomOutcome
	if w.rule.Kind == cryptoNamed {
		outs = []cbomOutcome{{asset: b.fromReceiver(i, w.rule.Asset)}}
	} else {
		values, complete := b.argValues(i, w.rule.Arg+1)
		if d, ok := cryptoArgDefault[w.site.Key]; ok && len(values) == 0 && b.argCount(i) == w.rule.Arg {
			values, complete = []cbomValue{{text: d}}, true
		}
		for _, v := range values {
			a, ok := w.rule.Parse(v.text)
			if ok && v.curve != "" && a.Curve == "" && strings.HasPrefix(a.Name, "ECDSA-") {
				a.Name, a.Curve = "ECDSA-"+v.curve+strings.TrimPrefix(a.Name, "ECDSA"), v.curve
			}
			switch {
			case ok:
			case v.derived || strings.HasPrefix(w.site.Key, "py:hashlib#"):
				complete = false
				continue
			default:
				// A constant the catalog does not know: named as
				// written, of the family's primitive.
				a = w.rule.Asset
				a.Name, a.Unresolved = v.text, false
			}
			if strings.HasPrefix(w.site.Key, webCryptoPrefix) {
				obj := v.object
				if obj == "" && v.at == nil {
					obj = b.siteArg(i, w.rule.Arg)
				}
				a = webCryptoObject(a, obj)
			}
			if k := cryptoRuleKey(w.site.Key); (k == "npm:node:crypto#sign" || k == "npm:node:crypto#verify") && v.at == nil {
				a = nodeSignPadding(a, b.siteArg(i, 2))
			}
			if nodeKeygen[cryptoRuleKey(w.site.Key)] {
				opts := v.next
				if v.at == nil {
					opts = b.siteArg(i, w.rule.Arg+1)
				}
				a = nodeKeyOptions(a, opts)
			}
			outs = append(outs, cbomOutcome{asset: a, value: v})
		}
		// The call is listed at its callers alone only when they stand
		// for it: a call in shipped code whose every caller is a test
		// still has its own occurrence.
		away, shipped := len(outs) > 0, w.site.Test
		for _, o := range outs {
			away = away && o.value.at != nil
			shipped = shipped || (o.value.at != nil && !cbomTestPath(o.value.at.file))
		}
		complete = complete && (!away || shipped)
		if !complete || len(outs) == 0 {
			outs = append(outs, cbomOutcome{asset: w.rule.Asset})
		} else {
			w.forwarded = away
		}
	}
	seen := map[string]bool{}
	kept := outs[:0]
	for _, o := range outs {
		o.asset = b.refine(i, o.asset)
		key, _ := json.Marshal(o.asset)
		if at := o.value.at; at != nil {
			key = append(key, (at.file + ":" + strconv.Itoa(at.line) + ":" + strconv.Itoa(at.col))...)
		}
		if !seen[string(key)] {
			seen[string(key)] = true
			kept = append(kept, o)
		}
	}
	w.out = kept
	return kept
}

// nodeKeygen: Node's key generators, whose options object fixes the
// curve or the key size.
var nodeKeygen = map[string]bool{"npm:node:crypto#generateKeyPair": true, "npm:node:crypto#generateKeyPairSync": true,
	"npm:node:crypto#generateKey": true, "npm:node:crypto#generateKeySync": true}

var (
	reNodeCurve  = regexp.MustCompile(`\bnamedCurve\s*:\s*(['"])([^'"]+)['"]`)
	reNodeLength = regexp.MustCompile(`\b(?:modulusLength|length)\s*:\s*([0-9][0-9_]*)\b`)
)

// nodeKeyOptions adds what a key generator's options object, as written,
// fixes: the curve of an EC key, an RSA modulus or AES key length.
func nodeKeyOptions(a CryptoAsset, opts string) CryptoAsset {
	if opts == "" || a.Unresolved {
		return a
	}
	if m := reNodeCurve.FindStringSubmatch(opts); m != nil && a.Name == "EC" {
		if c, ok := parseCurve(m[2]); ok {
			return c
		}
	}
	if m := reNodeLength.FindStringSubmatch(opts); m != nil {
		if n, err := strconv.Atoi(strings.ReplaceAll(m[1], "_", "")); err == nil {
			a, _ = sized(a, n)
		}
	}
	return a
}

// A padding constant inside the key argument of a classified signature
// contributes to that signature. A standalone choice remains evidence.
func (b *cbomBuild) signatureOption(s CBOMSite) bool {
	if !strings.HasSuffix(s.Key, "RSA_PKCS1_PSS_PADDING") && !strings.HasSuffix(s.Key, "RSA_PKCS1_PADDING") {
		return false
	}
	for l := s.Line; l > 0 && l > s.Line-80; l-- {
		for _, i := range b.byLine[cbomPos{s.File, l, 0}] {
			call := b.work[i].site
			key := cryptoRuleKey(call.Key)
			if key != "npm:node:crypto#sign" && key != "npm:node:crypto#verify" {
				continue
			}
			for _, o := range b.outcomes(i) {
				if o.asset.Padding != "pss" && o.asset.Padding != "pkcs1v15" {
					continue
				}
				args, ok := b.flow.callArgs(grove.ResolvedCall{File: s.File, Line: l, Col: call.Col}, strings.TrimPrefix(key, "npm:node:crypto#"))
				if !ok || len(args) < 3 {
					continue
				}
				a := args[2]
				lines := strings.Split(a.text, "\n")
				index := s.Line - a.line
				if index < 0 || index >= len(lines) {
					continue
				}
				first := 1
				if index == 0 {
					first = a.col
				}
				if s.Col >= first && s.Col < first+len([]rune(lines[index])) {
					return true
				}
			}
		}
	}
	return false
}

// nodeSignPadding names crypto.sign's scheme from the RSA padding its key
// object asks for: crypto.sign('sha256', data, { key, padding:
// crypto.constants.RSA_PKCS1_PSS_PADDING }) is RSA-PSS-SHA-256.
func nodeSignPadding(a CryptoAsset, key string) CryptoAsset {
	h, ok := strings.CutPrefix(a.Name, "signature with ")
	if !ok {
		return a
	}
	switch {
	case strings.Contains(key, "RSA_PKCS1_PSS_PADDING"):
		return CryptoAsset{Type: "algorithm", Name: "RSA-PSS-" + h, Primitive: "signature", Padding: "pss"}
	case strings.Contains(key, "RSA_PKCS1_PADDING"):
		return CryptoAsset{Type: "algorithm", Name: "RSA-PKCS1-1.5-" + h, Primitive: "signature", Padding: "pkcs1v15"}
	}
	return a
}

const webCryptoPrefix = "npm:node:crypto#SubtleCrypto."

var (
	reJSObjName  = regexp.MustCompile(`\bname\s*:\s*(['"])([^'"]+)['"]`)
	reJSObjHash  = regexp.MustCompile(`\bhash\s*:\s*(?:(['"])([^'"]+)['"]|\{\s*name\s*:\s*(['"])([^'"]+)['"])`)
	reJSCastHead = regexp.MustCompile(`^(?:<[^<>]+>\s*)?([\p{L}_$][\p{L}\p{N}_$]*)(?:\s+as\s+[\p{L}_$][\p{L}\p{N}_$.<>\[\]| ]*)?$`)
)

// webCryptoObject adds what a WebCrypto algorithm object, as written,
// fixes besides its name: the hash of an HMAC, RSA-PSS, RSASSA-PKCS1-v1_5,
// RSA-OAEP or ECDSA, and the curve of an ECDSA or ECDH key.
func webCryptoObject(a CryptoAsset, obj string) CryptoAsset {
	if obj == "" || a.Unresolved {
		return a
	}
	if m := reNodeCurve.FindStringSubmatch(obj); m != nil && (a.Name == "ECDSA" || a.Name == "ECDH") {
		if c, ok := curveName(m[2]); ok {
			a.Curve = c
			a.Name += "-" + c
		}
	}
	if m := reJSObjHash.FindStringSubmatch(obj); m != nil {
		h := m[2] + m[4]
		if n, ok := hashName(h); ok {
			switch {
			case a.Name == "HMAC", a.Name == "RSA-PSS", a.Name == "RSA-PKCS1-1.5", a.Name == "RSA-OAEP", strings.HasPrefix(a.Name, "ECDSA"):
				a.Name += "-" + n
			}
		}
	}
	return a
}

// jsLocalValues is the values argument n (0-based) of a JavaScript site
// i has when the call passes a local variable: each assignment to it in
// the enclosing function, a string or an algorithm object written there
// (algorithm = { name: 'AES-GCM', length } in a switch), named where it is
// written. complete is false when one assignment is anything else.
func (b *cbomBuild) jsLocalValues(i, n int) ([]cbomValue, bool) {
	w := b.work[i]
	m := reJSCastHead.FindStringSubmatch(strings.TrimSpace(b.siteArg(i, n)))
	if m == nil {
		return nil, false
	}
	name := m[1]
	fn, ok := b.flow.symbolAt(w.site.File, w.site.From, w.site.Line)
	if !ok {
		return nil, false
	}
	if _, isParam := b.flow.paramIndex(fn, name); isParam {
		return nil, false
	}
	lines := b.flow.source(w.site.File)
	assign := regexp.MustCompile(`(?:^|[^\p{L}\p{N}_$.])` + regexp.QuoteMeta(name) + `\s*(?::\s*[^=]+)?=\s*([^=>].*)$`)
	var out []cbomValue
	complete, any := true, false
	for ln := fn.Span.Start; ln <= fn.Span.End && ln <= len(lines) && ln < w.site.Line; ln++ {
		l := string(lines[ln-1])
		am := assign.FindStringSubmatchIndex(l)
		if am == nil {
			continue
		}
		any = true
		rhs := strings.TrimSpace(l[am[2]:])
		if strings.HasPrefix(rhs, "{") && !strings.Contains(rhs, "}") {
			// The object continues on the next lines.
			for k := ln; k < len(lines) && k < ln+12 && !strings.Contains(rhs, "}"); k++ {
				rhs += " " + strings.TrimSpace(string(lines[k]))
			}
		}
		at := &cbomPos{w.site.File, ln, len([]rune(l[:am[2]])) + 1}
		from := fn.Name
		switch {
		case strings.HasPrefix(rhs, "{"):
			if nm := reJSObjName.FindStringSubmatch(rhs); nm != nil {
				out = append(out, cbomValue{text: nm[2], at: at, from: from, derived: true, object: rhs})
				continue
			}
		default:
			if v, ok := cbomLiteral(strings.TrimRight(rhs, " ;"), "js"); ok {
				out = append(out, cbomValue{text: v, at: at, from: from, derived: true})
				continue
			}
		}
		complete = false
	}
	return out, complete && any
}

// siteArg is the source text of argument n (0-based) of site i's own call.
// argCount is the number of arguments the call at site i passes, -1
// when the call is not read.
func (b *cbomBuild) argCount(i int) int {
	w := b.work[i]
	if b.flow == nil {
		b.flow = newCBOMFlow(b)
	}
	name := w.site.Key[strings.LastIndexAny(w.site.Key, "#.")+1:]
	args, ok := b.flow.callArgs(grove.ResolvedCall{File: w.site.File, Line: w.site.Line, Col: w.site.Col}, name)
	if !ok {
		return -1
	}
	return len(args)
}

func (b *cbomBuild) siteArg(i, n int) string {
	w := b.work[i]
	if b.flow == nil {
		b.flow = newCBOMFlow(b)
	}
	name := w.site.Key[strings.LastIndexAny(w.site.Key, "#.")+1:]
	args, ok := b.flow.callArgs(grove.ResolvedCall{File: w.site.File, Line: w.site.Line, Col: w.site.Col}, name)
	if !ok || n >= len(args) {
		return ""
	}
	return args[n].text
}

// refine adds the key size the site's key argument or the methods called
// on its object fix.
func (b *cbomBuild) refine(i int, a CryptoAsset) CryptoAsset {
	w := b.work[i]
	bits, conflict := 0, false
	note := func(n int, ok bool) {
		if !ok || n <= 0 {
			return
		}
		if bits != 0 && bits != n {
			conflict = true
		}
		bits = n
	}
	if x := cryptoExtras[cryptoRuleKey(w.site.Key)]; x.KeyArg > 0 {
		note(b.keyBits(w.site.File, w.arg(x.KeyArg)))
	}
	note(w.bits, true)
	for _, j := range b.effects[i] {
		m := b.work[j]
		x := cryptoExtras[cryptoRuleKey(m.site.Key)]
		if x.RecvBits > 0 {
			if n, err := strconv.Atoi(m.arg(x.RecvBits)); err == nil {
				note(n, true)
			}
		}
		if x.RecvKey > 0 {
			note(b.keyBits(m.site.File, m.arg(x.RecvKey)))
		}
	}
	if !conflict {
		a, _ = sized(a, bits)
	}
	if w.mode != "" {
		a, _ = withMode(a, w.mode)
	}
	if w.mac && a.Primitive == "hash" {
		if m, ok := hmacOf(a.Name); ok {
			a = m
		}
	}
	if x := cryptoExtras[cryptoRuleKey(w.site.Key)]; x.ModeArg > 0 {
		// The mode is the reference the argument names.
		if kind, line, col, ok := grove.ParseArgOrigin(w.arg(x.ModeArg)); ok && kind == 's' {
			for _, j := range b.byPos[cbomPos{w.site.File, line, col}] {
				if mode, ok := pyMode(b.work[j].site.Key); ok {
					a, _ = withMode(a, mode)
					break
				}
			}
		}
	}
	return a
}

// enclosingMode is the mode named by the call (a Python Cipher) that takes
// site i as its first argument, a few lines above or on the site's line.
func (b *cbomBuild) enclosingMode(i int) (string, bool) {
	w := b.work[i]
	for line := w.site.Line; line >= w.site.Line-5 && line > 0; line-- {
		for _, j := range b.byLine[cbomPos{w.site.File, line, 0}] {
			m := b.work[j]
			x := cryptoExtras[cryptoRuleKey(m.site.Key)]
			if j == i || x.ModeArg == 0 {
				continue
			}
			kind, l, c, ok := grove.ParseArgOrigin(m.arg(1))
			if !ok || kind != 's' || l != w.site.Line || c != w.site.Col {
				continue
			}
			kind, l, c, ok = grove.ParseArgOrigin(m.arg(x.ModeArg))
			if !ok || kind != 's' {
				return "", false
			}
			for _, k := range b.byPos[cbomPos{m.site.File, l, c}] {
				if mode, ok := pyMode(b.work[k].site.Key); ok {
					return mode, true
				}
			}
			return "", false
		}
	}
	return "", false
}

// functions is the cryptoFunctions the methods called on a site's object
// name.
func (b *cbomBuild) functions(i int) []string {
	var out []string
	for _, j := range b.effects[i] {
		m := b.work[j]
		x := cryptoExtras[cryptoRuleKey(m.site.Key)]
		if x.RecvFn != "" {
			out = append(out, x.RecvFn)
		}
		if fn := jcaCipherModes[m.arg(x.RecvMode)]; x.RecvMode > 0 && fn != "" {
			out = append(out, fn)
		}
	}
	return out
}

// keyBits is the length in bits of the key a recorded argument holds, when
// every value it can have fixes the same one.
func (b *cbomBuild) keyBits(file, raw string) (int, bool) {
	if raw == "" {
		return 0, false
	}
	bits := 0
	for _, alt := range strings.Split(raw, grove.ArgAlternatives) {
		kind, x, y, ok := grove.ParseArgOrigin(alt)
		n := 0
		switch {
		case !ok:
		case kind == 'n':
			n = x * 8
		case kind == 's':
			n = b.bitsAt(cbomPos{file, x, y})
		}
		if n == 0 || (bits != 0 && bits != n) {
			return 0, false
		}
		bits = n
	}
	return bits, bits > 0
}

// bitsAt is the length in bits of the value the reference at pos gives: a
// sized key (a SecretKeySpec over 32 bytes, a key a 256-bit KeyGenerator
// generates) or a digest.
func (b *cbomBuild) bitsAt(pos cbomPos) int {
	for _, j := range b.byPos[pos] {
		w := b.work[j]
		if a, ok := b.one(j); ok {
			if n, err := strconv.Atoi(a.Params); err == nil && (a.Primitive == "block-cipher" || a.Primitive == "ae") {
				return n
			}
			continue
		}
		if w.recv.line == 0 {
			continue
		}
		a, ok := b.assetAt(w.recv)
		if !ok {
			continue
		}
		if cryptoExtras[cryptoRuleKey(w.site.Key)].HashOut {
			if n, ok := hashBits(a.Name); ok {
				return n
			}
			continue
		}
		if n, err := strconv.Atoi(a.Params); err == nil && (a.Primitive == "block-cipher" || a.Primitive == "ae") {
			return n
		}
	}
	return 0
}

// fromReceiver is a method's asset as the value it is called on was made:
// key.Public() names ECDSA-P-256 when key came from
// ecdsa.GenerateKey(elliptic.P256(), ...). Only a more specific name of
// the same algorithm is taken (ECDSA → ECDSA-P-256, RSA → RSA-2048).
func (b *cbomBuild) fromReceiver(i int, a CryptoAsset) CryptoAsset {
	w := b.work[i]
	if a.Type != "algorithm" {
		return a
	}
	if w.recv.line == 0 {
		// A key a repository function made, in another function.
		if strings.HasPrefix(w.site.Key, "go:") && w.site.Col > 0 {
			if m, ok := b.goHelperKey(i, a); ok {
				return m
			}
		}
		return a
	}
	m, ok := b.assetAt(w.recv)
	if !ok || m.Type != "algorithm" {
		return a
	}
	// ECDSA → ECDSA-P-256; ECDH → x25519 (an ECDH curve's own name).
	if receiverRefines(a, m) {
		return m
	}
	return a
}

// one is a site's asset when it names exactly one, itself.
func (b *cbomBuild) one(i int) (CryptoAsset, bool) {
	outs := b.outcomes(i)
	if len(outs) != 1 || outs[0].value.at != nil || outs[0].asset.Unresolved {
		return CryptoAsset{}, false
	}
	return outs[0].asset, true
}

func (b *cbomBuild) assetAt(pos cbomPos) (CryptoAsset, bool) {
	for _, j := range b.byPos[pos] {
		if a, ok := b.one(j); ok {
			return a, true
		}
	}
	return CryptoAsset{}, false
}

// argValues is the values argument n (1-based) of site i can have.
// complete is false when one of them is not known.
func (b *cbomBuild) argValues(i, n int) ([]cbomValue, bool) {
	w := b.work[i]
	raw := w.arg(n)
	if raw == "" && w.alias != nil {
		return b.flow.paramValues(*w.alias, n-1, 0, map[string]bool{})
	}
	if raw == "" && strings.HasPrefix(w.site.Key, webCryptoPrefix) {
		return b.jsLocalValues(i, n-1)
	}
	if raw == "" && strings.HasPrefix(w.site.Key, "jvm:") {
		return b.javaSiteValues(i, n-1)
	}
	if attr := w.pySelf[n-1]; raw == "" && attr != "" {
		return b.pySelfValues(w, attr)
	}
	if raw == "" {
		return nil, false
	}
	var out []cbomValue
	complete := true
	for _, alt := range strings.Split(raw, grove.ArgAlternatives) {
		kind, x, y, isOrigin := grove.ParseArgOrigin(alt)
		switch {
		case !isOrigin:
			out = append(out, cbomValue{text: alt})
		case kind == 's':
			if a, ok := b.assetAt(cbomPos{w.site.File, x, y}); ok {
				out = append(out, cbomValue{text: a.Name, derived: true})
			} else {
				complete = false
			}
		case kind == 'p':
			values, ok := b.callerValues(w.site, x)
			out = append(out, values...)
			complete = complete && ok
		default:
			complete = false
		}
	}
	return out, complete
}

// callerValues is what the callers of the function holding site pass as
// its parameter param.
func (b *cbomBuild) callerValues(site CBOMSite, param int) ([]cbomValue, bool) {
	if b.flow == nil {
		b.flow = newCBOMFlow(b)
	}
	fn, ok := b.flow.symbolAt(site.File, site.From, site.Line)
	if !ok {
		return nil, false
	}
	return b.flow.paramValues(fn, param, 0, map[string]bool{})
}

// cbomFlow reads the callers of a function from the index and the
// arguments they pass from the source.
type cbomFlow struct {
	b     *cbomBuild
	r     *grove.IndexReader
	files map[string][]grove.IndexSymbol
	src   map[string][][]rune
	calls map[string][]grove.ResolvedCall
}

func newCBOMFlow(b *cbomBuild) *cbomFlow {
	f := &cbomFlow{b: b, files: map[string][]grove.IndexSymbol{}, src: map[string][][]rune{}, calls: map[string][]grove.ResolvedCall{}}
	f.r, _ = grove.OpenIndexReader(b.root)
	return f
}

func (f *cbomFlow) close() {
	if f.r != nil {
		f.r.Close()
	}
}

func (f *cbomFlow) symbols(file string) []grove.IndexSymbol {
	if syms, ok := f.files[file]; ok {
		return syms
	}
	var syms []grove.IndexSymbol
	if f.r != nil {
		syms, _ = f.r.FileSymbols(f.b.ctx, []string{file})
	}
	f.files[file] = syms
	return syms
}

// symbolAt is the innermost symbol of file named from whose span holds
// line.
func (f *cbomFlow) symbolAt(file, from string, line int) (grove.IndexSymbol, bool) {
	var best grove.IndexSymbol
	found := false
	for _, s := range f.symbols(file) {
		if (s.QualifiedName != from && s.Name != from) || line < s.Span.Start || line > s.Span.End {
			continue
		}
		if !found || s.Span.End-s.Span.Start < best.Span.End-best.Span.Start {
			best, found = s, true
		}
	}
	return best, found
}

func (f *cbomFlow) symbolByID(id string) (grove.IndexSymbol, bool) {
	file, _, _ := strings.Cut(id, "::")
	for _, s := range f.symbols(file) {
		if s.ID == id {
			return s, true
		}
	}
	return grove.IndexSymbol{}, false
}

func (f *cbomFlow) source(file string) [][]rune {
	if lines, ok := f.src[file]; ok {
		return lines
	}
	var lines [][]rune
	if f.b.scope != nil && f.b.scope.leftOut(file) != "" || f.b.noTests && cbomTestPath(file) {
		return nil
	}
	dir, err := os.OpenRoot(f.b.root)
	if err != nil {
		return nil
	}
	defer dir.Close()
	rel := filepath.FromSlash(file)
	if info, err := dir.Lstat(rel); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	if data, err := dir.ReadFile(rel); err == nil {
		for _, l := range strings.Split(string(data), "\n") {
			lines = append(lines, []rune(strings.TrimSuffix(l, "\r")))
		}
	}
	f.src[file] = lines
	return lines
}

func (f *cbomFlow) callsInto(id string) []grove.ResolvedCall {
	if calls, ok := f.calls[id]; ok {
		return calls
	}
	var calls []grove.ResolvedCall
	if f.r != nil {
		calls, _ = f.r.CallSitesInto(f.b.ctx, []string{id})
	}
	f.calls[id] = calls
	return calls
}

// cbomFlowDepth bounds how many functions an argument is followed up
// through.
const cbomFlowDepth = 5

// paramValues is the values the repository's callers of fn pass as its
// parameter param. complete is false when fn has no caller, or one passes
// a value that is not known.
func (f *cbomFlow) paramValues(fn grove.IndexSymbol, param, depth int, seen map[string]bool) ([]cbomValue, bool) {
	key := fn.ID + "\x00" + strconv.Itoa(param)
	if depth >= cbomFlowDepth || seen[key] {
		return nil, false
	}
	seen[key] = true
	var out []cbomValue
	complete, any := true, false
	calls := f.callsInto(fn.ID)
	if len(calls) == 0 && langOfPath(fn.FilePath) == "java" {
		calls = f.javaSelfCalls(fn)
	}
	for _, c := range calls {
		if f.b.noTests && cbomTestPath(c.File) {
			continue
		}
		any = true
		args, ok := f.callArgs(c, fn.Name)
		if !ok || param >= len(args) {
			complete = false
			continue
		}
		values, ok := f.eval(c, args[param], depth, seen)
		if param+1 < len(args) {
			for k := range values {
				if values[k].next == "" {
					values[k].next = args[param+1].text
				}
			}
		}
		out = append(out, values...)
		complete = complete && ok
	}
	return out, complete && any
}

// cbomArg is one argument of a call as the source writes it.
type cbomArg struct {
	text      string
	line, col int // of its first character, 1-based
}

func identRune(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// callArgs reads the arguments of the call c from the source: the called
// name starts at c's position. ok is false when the source at that
// position is not a call of name (the file changed since it was indexed),
// or its arguments are not the number the index recorded.
func (f *cbomFlow) callArgs(c grove.ResolvedCall, name string) ([]cbomArg, bool) {
	lines := f.source(c.File)
	if c.Line < 1 || c.Line > len(lines) || c.Col < 1 || c.Col > len(lines[c.Line-1]) {
		return nil, false
	}
	const window = 80
	var buf []rune
	for i := c.Line - 1; i < len(lines) && i < c.Line-1+window; i++ {
		buf = append(buf, lines[i]...)
		buf = append(buf, '\n')
	}
	lang := langOfPath(c.File)
	p := c.Col - 1
	word := func() string {
		start := p
		for p < len(buf) && identRune(buf[p]) {
			p++
		}
		return string(buf[start:p])
	}
	space := func() {
		for p < len(buf) && unicode.IsSpace(buf[p]) {
			p++
		}
	}
	switch w := word(); {
	case w == "new":
		// new pkg.Type<...>(...)
		space()
		for p < len(buf) && (identRune(buf[p]) || buf[p] == '.') {
			p++
		}
	case w == name || w == "this" || w == "super":
	default:
		return nil, false
	}
	space()
	if p < len(buf) && (buf[p] == '<' || (buf[p] == '[' && lang == "go")) {
		open, shut := buf[p], '>'
		if open == '[' {
			shut = ']'
		}
		for depth := 0; p < len(buf); p++ {
			if buf[p] == open {
				depth++
			} else if buf[p] == shut {
				if depth--; depth == 0 {
					p++
					break
				}
			}
		}
		space()
	}
	if p+1 < len(buf) && buf[p] == '?' && buf[p+1] == '.' {
		p += 2
	}
	if p >= len(buf) || buf[p] != '(' {
		return nil, false
	}
	p++
	var args []cbomArg
	start, depth, closed := p, 1, false
	flush := func(end int) {
		text := string(buf[start:end])
		lead := len([]rune(text)) - len([]rune(strings.TrimLeftFunc(text, unicode.IsSpace)))
		at := start + lead
		line, col := c.Line, at+1
		for i := 0; i < at && i < len(buf); i++ {
			if buf[i] == '\n' {
				line++
				col = at - i
			}
		}
		args = append(args, cbomArg{text: strings.TrimSpace(text), line: line, col: col})
		start = end + 1
	}
scan:
	for ; p < len(buf); p++ {
		switch r := buf[p]; {
		case r == '#' && lang == "python":
			for p < len(buf) && buf[p] != '\n' {
				buf[p] = ' '
				p++
			}
		case (r == '"' || r == '\'') && lang == "python" && p+2 < len(buf) && buf[p+1] == r && buf[p+2] == r:
			for p += 3; p+2 < len(buf) && !(buf[p] == r && buf[p+1] == r && buf[p+2] == r); p++ {
			}
			p += 2
		case r == '/' && lang == "python":
		case r == '/' && p+1 < len(buf) && buf[p+1] == '/':
			for p < len(buf) && buf[p] != '\n' {
				buf[p] = ' '
				p++
			}
		case r == '/' && p+1 < len(buf) && buf[p+1] == '*':
			for ; p+1 < len(buf) && !(buf[p] == '*' && buf[p+1] == '/'); p++ {
				buf[p] = ' '
			}
			if p+1 < len(buf) {
				buf[p], buf[p+1] = ' ', ' '
				p++
			}
		case r == '"' && lang == "java" && p+2 < len(buf) && buf[p+1] == '"' && buf[p+2] == '"':
			for p += 3; p+2 < len(buf) && !(buf[p] == '"' && buf[p+1] == '"' && buf[p+2] == '"'); p++ {
			}
			p += 2
		case r == '"' || r == '\'' || r == '`':
			raw := r == '`' && lang == "go"
			for p++; p < len(buf) && buf[p] != r; p++ {
				if buf[p] == '\\' && !raw {
					p++
				}
			}
		case r == '(' || r == '[' || r == '{':
			depth++
		case r == ')' || r == ']' || r == '}':
			if depth--; depth == 0 {
				closed = true
				break scan
			}
		case r == ',' && depth == 1:
			flush(p)
		}
	}
	if !closed {
		return nil, false
	}
	if strings.TrimSpace(string(buf[start:p])) != "" {
		flush(p)
	}
	// The parser counted the call's arguments when it indexed the file:
	// a different count here is a split this reader got wrong (a comma
	// inside type arguments).
	if caller, ok := f.symbolByID(c.From); ok {
		for _, cs := range caller.CallSites {
			if cs.Line == c.Line && cs.Col == c.Col && cs.Argc != len(args) {
				return nil, false
			}
		}
	}
	for _, a := range args {
		if strings.HasPrefix(a.text, "...") || (lang == "go" && strings.HasSuffix(a.text, "...")) {
			return nil, false // a spread: positions are not parameters
		}
	}
	return args, true
}

func langOfPath(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		return "go"
	case ".java":
		return "java"
	case ".py", ".pyi":
		return "python"
	}
	return "js"
}

var (
	reIdent  = regexp.MustCompile(`^[\p{L}_$][\p{L}\p{N}_$]*$`)
	reDotted = regexp.MustCompile(`^[\p{L}_$][\p{L}\p{N}_$]*(\.[\p{L}_$][\p{L}\p{N}_$]*)+$`)
	reHead   = regexp.MustCompile(`^(new\s+)?([\p{L}_$][\p{L}\p{N}_$.]*)\s*(\([\s\S]*\))?$`)
	reInt    = regexp.MustCompile(`^[0-9][0-9_]*[lL]?$`)
)

// literal reads a string or integer literal.
func cbomLiteral(text, lang string) (string, bool) {
	if reInt.MatchString(text) {
		return strings.TrimRight(strings.ReplaceAll(text, "_", ""), "lL"), true
	}
	if len(text) < 2 {
		return "", false
	}
	q := text[0]
	if text[len(text)-1] != q || (q != '"' && q != '\'' && q != '`') {
		return "", false
	}
	if q == '\'' && lang != "js" && lang != "python" {
		return "", false // a character
	}
	if q == '`' && lang == "java" {
		return "", false
	}
	inner := text[1 : len(text)-1]
	if strings.HasPrefix(inner, string(q)) {
		return "", false // a text block or an empty string followed by more
	}
	var b strings.Builder
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		switch {
		case c == q:
			return "", false // two literals with something between them
		case c == '$' && q == '`' && i+1 < len(inner) && inner[i+1] == '{':
			return "", false // a template with a substitution
		case c == '\\' && !(q == '`' && lang == "go"):
			if i++; i >= len(inner) {
				return "", false
			}
			switch inner[i] {
			case '\\', '"', '\'', '`', '/':
				b.WriteByte(inner[i])
			default:
				return "", false
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), true
}

// eval is the values an argument written at the call c has.
func (f *cbomFlow) eval(c grove.ResolvedCall, arg cbomArg, depth int, seen map[string]bool) ([]cbomValue, bool) {
	lang := langOfPath(c.File)
	at := &cbomPos{c.File, c.Line, c.Col}
	_, from, _ := strings.Cut(c.From, "::")
	if i := strings.LastIndexByte(from, '@'); i >= 0 {
		from = from[:i]
	}
	here := func(text string) ([]cbomValue, bool) {
		return []cbomValue{{text: text, at: at, from: from, derived: true}}, true
	}
	if v, ok := cbomLiteral(arg.text, lang); ok {
		return here(v)
	}
	// A cryptography reference the index recorded inside the argument
	// (sha256.New, elliptic.P256(), new SecureRandom()): its asset.
	if m := reHead.FindStringSubmatch(arg.text); m != nil && !strings.Contains(m[2], "\n") {
		col := arg.col
		if m[1] == "" {
			col += len([]rune(m[2][:strings.LastIndexByte(m[2], '.')+1]))
		}
		if a, ok := f.b.assetAt(cbomPos{c.File, arg.line, col}); ok {
			return here(a.Name)
		}
	}
	caller, haveCaller := f.symbolByID(c.From)
	if reIdent.MatchString(arg.text) && haveCaller {
		if i, ok := f.paramIndex(caller, arg.text); ok {
			// The caller's own parameter: its callers' arguments.
			return f.paramValues(caller, i, depth+1, seen)
		}
	}
	if reIdent.MatchString(arg.text) || reDotted.MatchString(arg.text) {
		if v, ok := f.constant(arg.text, c.File, lang); ok {
			return here(v)
		}
	}
	if lang == "python" {
		if a, ok := f.b.pyClassConstant(c.File, strings.TrimSpace(arg.text)); ok {
			return here(a.Name)
		}
	}
	if reIdent.MatchString(arg.text) && haveCaller && depth < cbomFlowDepth {
		// The caller's own local, given one value before the call
		// (block, err := aes.NewCipher(key)): that value.
		if local, ok := f.localValue(caller, arg.text, c.Line); ok {
			return f.eval(c, local, depth+1, seen)
		}
	}
	if lang == "java" && haveCaller {
		// A field, a getter of one, or a getter of the caller's parameter.
		if vals, ok, tried := f.javaField(caller, strings.TrimSpace(arg.text), depth, seen); tried {
			return vals, ok
		}
	}
	return nil, false
}

// localValue is the one expression fn gives its local name before line:
// name := v, name, err := v, var name = v, const name = v. Two
// assignments, or one in a loop header, or none: not known.
func (f *cbomFlow) localValue(fn grove.IndexSymbol, name string, line int) (cbomArg, bool) {
	lines := f.source(fn.FilePath)
	re := regexp.MustCompile(`^(\s*(?:(?:const|let|var|final)\s+)?(?:[\p{L}_$][\p{L}\p{N}_$<>\[\]]*\s+)?)` + regexp.QuoteMeta(name) +
		`((?:\s*,\s*[\p{L}_$][\p{L}\p{N}_$]*)*\s*:?=\s*)([^=].*?)\s*;?\s*$`)
	any := regexp.MustCompile(`(^|[^\p{L}\p{N}_$.])` + regexp.QuoteMeta(name) + `(\s*,\s*[\p{L}_$][\p{L}\p{N}_$]*)*\s*(:?=[^=]|[-+*/%&|^]=)`)
	var found cbomArg
	n := 0
	for ln := max(fn.Span.Start, 1); ln < line && ln <= len(lines); ln++ {
		text := string(lines[ln-1])
		if !any.MatchString(text) {
			continue
		}
		m := re.FindStringSubmatchIndex(text)
		if m == nil || strings.HasPrefix(strings.TrimSpace(text), "for ") {
			return cbomArg{}, false
		}
		rhs := text[m[6]:m[7]]
		found = cbomArg{text: strings.TrimSpace(rhs), line: ln, col: len([]rune(text[:m[6]])) + 1}
		n++
	}
	return found, n == 1
}

// declaration is a symbol's source from the line it starts on.
func (f *cbomFlow) declaration(s grove.IndexSymbol) string {
	lines := f.source(s.FilePath)
	if s.Span.Start < 1 || s.Span.Start > len(lines) {
		return ""
	}
	end := min(s.Span.End, len(lines))
	var b strings.Builder
	for _, l := range lines[s.Span.Start-1 : end] {
		b.WriteString(string(l))
		b.WriteByte('\n')
	}
	return b.String()
}

// paramIndex is the position of the parameter name among fn's, when fn
// declares it and its body never assigns it.
func (f *cbomFlow) paramIndex(fn grove.IndexSymbol, name string) (int, bool) {
	decl := f.declaration(fn)
	params, rest, ok := cbomParams(decl, fn.Name, langOfPath(fn.FilePath))
	if !ok {
		return 0, false
	}
	idx := -1
	for i, p := range params {
		if p == name {
			idx = i
		}
	}
	if idx < 0 {
		return 0, false
	}
	n := regexp.QuoteMeta(name)
	assigned := regexp.MustCompile(`(^|[^\p{L}\p{N}_$.])` + n + `\s*(=[^=>]|[-+*/%&|^]=|<<=|>>=|:=|\+\+|--|,[^=\n;(){}]*[^=!<>:+\-*/%&|^]=[^=])|(\+\+|--|&)\s*` + n + `([^\p{L}\p{N}_$]|$)`)
	if assigned.MatchString(rest) {
		return 0, false
	}
	return idx, true
}

// cbomParams reads the parameter names of the function name from its
// declaration decl, and returns the source after the parameter list. A
// parameter that is not a plain name (a destructuring pattern) is "".
func cbomParams(decl, name, lang string) (params []string, rest string, ok bool) {
	rs := []rune(decl)
	nm := []rune(name)
	p := -1
	for i := 0; i+len(nm) <= len(rs); i++ {
		if string(rs[i:i+len(nm)]) != name || (i > 0 && identRune(rs[i-1])) || (i+len(nm) < len(rs) && identRune(rs[i+len(nm)])) {
			continue
		}
		p = i + len(nm)
		break
	}
	if p < 0 {
		return nil, "", false
	}
	skipSpace := func() {
		for p < len(rs) && unicode.IsSpace(rs[p]) {
			p++
		}
	}
	balanced := func(open, shut rune) {
		for depth := 0; p < len(rs); p++ {
			if rs[p] == open {
				depth++
			} else if rs[p] == shut && !(shut == '>' && p > 0 && rs[p-1] == '=') {
				if depth--; depth == 0 {
					p++
					return
				}
			}
		}
	}
	skipSpace()
	if lang == "js" && p < len(rs) && (rs[p] == ':' || rs[p] == '=' || rs[p] == '?') {
		// const name: Type = async (a, b) => ..., name = function (a) ...
		for p < len(rs) && rs[p] != '=' {
			if rs[p] == '\n' && rs[p-1] != ':' {
				break
			}
			p++
		}
		if p >= len(rs) || rs[p] != '=' {
			return nil, "", false
		}
		p++
		skipSpace()
		for _, kw := range []string{"async", "function"} {
			if strings.HasPrefix(string(rs[p:min(p+len(kw), len(rs))]), kw) && p+len(kw) < len(rs) && !identRune(rs[p+len(kw)]) {
				p += len(kw)
				skipSpace()
				if p < len(rs) && rs[p] == '*' {
					p++
				}
				skipSpace()
			}
		}
		if p < len(rs) && identRune(rs[p]) {
			// x => ...
			start := p
			for p < len(rs) && identRune(rs[p]) {
				p++
			}
			one := string(rs[start:p])
			skipSpace()
			if strings.HasPrefix(string(rs[p:min(p+2, len(rs))]), "=>") {
				return []string{one}, string(rs[p:]), true
			}
			return nil, "", false
		}
	}
	if p < len(rs) && (rs[p] == '<' || (rs[p] == '[' && lang == "go")) {
		if rs[p] == '<' {
			balanced('<', '>')
		} else {
			balanced('[', ']')
		}
		skipSpace()
	}
	if p >= len(rs) || rs[p] != '(' {
		return nil, "", false
	}
	p++
	start, depth := p, 1
	var pieces []string
	for ; p < len(rs) && depth > 0; p++ {
		switch r := rs[p]; {
		case r == '(' || r == '[' || r == '{' || r == '<':
			depth++
		case r == '>' && p > 0 && rs[p-1] == '=':
		case r == ')' || r == ']' || r == '}' || r == '>':
			depth--
			if depth == 0 {
				if s := strings.TrimSpace(string(rs[start:p])); s != "" {
					pieces = append(pieces, s)
				}
			}
		case r == ',' && depth == 1:
			pieces = append(pieces, strings.TrimSpace(string(rs[start:p])))
			start = p + 1
		case r == '"' || r == '\'' || r == '`':
			for p++; p < len(rs) && rs[p] != r; p++ {
				if rs[p] == '\\' {
					p++
				}
			}
		}
	}
	if depth != 0 {
		return nil, "", false
	}
	words := regexp.MustCompile(`[\p{L}_$][\p{L}\p{N}_$]*`)
	for _, piece := range pieces {
		name := ""
		switch lang {
		case "go":
			name = words.FindString(piece)
		case "java":
			// Annotations, modifiers and the type come first; the name is last.
			piece = regexp.MustCompile(`(\[\s*\]\s*)+$`).ReplaceAllString(piece, "")
			if all := words.FindAllString(piece, -1); len(all) > 0 && reIdent.MatchString(all[len(all)-1]) && strings.HasSuffix(piece, all[len(all)-1]) {
				name = all[len(all)-1]
			}
		default:
			piece = strings.TrimPrefix(piece, "...")
			for {
				w := words.FindString(piece)
				trimmed := strings.TrimSpace(strings.TrimPrefix(piece, w))
				if w == "" || !strings.HasPrefix(piece, w) {
					break
				}
				switch w {
				case "public", "private", "protected", "readonly", "override":
					if trimmed != "" && (identRune([]rune(trimmed)[0])) {
						piece = trimmed
						continue
					}
				}
				name = w
				break
			}
		}
		params = append(params, name)
	}
	return params, string(rs[p:]), true
}

var reConstValue = regexp.MustCompile("=\\s*(\"(?:[^\"\\\\]|\\\\.)*\"|'(?:[^'\\\\]|\\\\.)*'|`[^`$]*`|[0-9][0-9_]*[lL]?)(?:\\s+as\\s+const)?\\s*[;,]?\\s*$")

// constant is the value of the named constant text ("SHA_256",
// "MessageDigestAlgorithms.SHA_256", "consts.Algorithm") as the index
// declares it: a Java static final field, a Go const, a JavaScript or
// TypeScript const or readonly member, initialized with a literal. Several
// declarations fit a name only when they agree on the value.
func (f *cbomFlow) constant(text, file, lang string) (string, bool) {
	if f.r == nil {
		return "", false
	}
	qualifier, name := "", text
	if i := strings.LastIndexByte(text, '.'); i >= 0 {
		qualifier, name = text[:i], text[i+1:]
		if j := strings.LastIndexByte(qualifier, '.'); j >= 0 {
			qualifier = qualifier[j+1:]
		}
	}
	syms, err := f.r.SymbolsNamed(f.b.ctx, []string{name})
	if err != nil {
		return "", false
	}
	has := func(mods []string, m string) bool {
		for _, x := range mods {
			if x == m {
				return true
			}
		}
		return false
	}
	value, found := "", false
	for _, s := range syms {
		if s.Name != name || langOfPath(s.FilePath) != lang {
			continue
		}
		sig := strings.TrimSpace(s.Signature)
		switch lang {
		case "java":
			if s.Kind != "field" || !has(s.Modifiers, "static") || !has(s.Modifiers, "final") {
				continue
			}
		case "go":
			if s.Kind != "const" && s.Kind != "constant" {
				continue
			}
		default:
			// The index's signature of a variable leaves its keyword
			// out: the declaring line says const or readonly.
			if lines := f.source(s.FilePath); s.Span.Start >= 1 && s.Span.Start <= len(lines) {
				sig = strings.TrimSpace(string(lines[s.Span.Start-1]))
			}
			if !regexp.MustCompile(`(^|\s)(const|readonly)\s+` + regexp.QuoteMeta(name) + `([^\p{L}\p{N}_$]|$)`).MatchString(sig) {
				continue
			}
		}
		owner := strings.TrimSuffix(s.QualifiedName, "."+name)
		if owner == s.QualifiedName {
			owner = ""
		}
		if j := strings.LastIndexByte(owner, '.'); j >= 0 {
			owner = owner[j+1:]
		}
		switch {
		case qualifier != "" && lang == "go":
			// pkg.Name: a constant of the package directory pkg.
			if owner != "" || filepath.Base(filepath.Dir(s.FilePath)) != qualifier {
				continue
			}
		case qualifier != "":
			// Type.NAME, or module.NAME of an import * as module.
			if owner != qualifier && !(owner == "" && lang == "js") {
				continue
			}
		case lang == "go":
			if owner != "" || filepath.Dir(s.FilePath) != filepath.Dir(file) {
				continue
			}
		case lang == "java":
			// NAME alone: declared in the caller's file, or a static
			// import's.
			if s.FilePath != file && !f.imports(file, name) {
				continue
			}
		default:
			if owner != "" || (s.FilePath != file && !f.imports(file, name)) {
				continue
			}
		}
		m := reConstValue.FindStringSubmatch(sig)
		if m == nil {
			return "", false
		}
		v, ok := cbomLiteral(m[1], lang)
		if !ok || (found && v != value) {
			return "", false
		}
		value, found = v, true
	}
	return value, found
}

// imports reports whether file has an import line that names name.
func (f *cbomFlow) imports(file, name string) bool {
	word := regexp.MustCompile(`(^|[^\p{L}\p{N}_$])` + regexp.QuoteMeta(name) + `([^\p{L}\p{N}_$]|$)`)
	open := false
	for _, l := range f.source(file) {
		line := strings.TrimSpace(string(l))
		if strings.HasPrefix(line, "import ") || strings.HasPrefix(line, "import{") {
			open = !strings.Contains(line, " from ") && !strings.HasSuffix(line, ";") && strings.Contains(line, "{")
			if word.MatchString(line) {
				return true
			}
			continue
		}
		if open {
			if word.MatchString(line) {
				return true
			}
			if strings.Contains(line, "}") {
				open = false
			}
		}
	}
	return false
}
