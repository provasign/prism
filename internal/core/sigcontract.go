package core

import (
	"regexp"
	"strings"
)

// callerContract is a signature without what certainly makes no difference to
// who calls, overrides or implements it. The gates compare signatures by it,
// so all that is not certain stays, and a change of it counts.
//
// Outside C# that is white space and Java's synchronized, strictfp and native.
// Annotations stay: @JvmName, @Composable, @NonNull and others are what
// callers depend on. So does override: without it a member is final in
// Kotlin.
func callerContract(language, kind, sig string) string {
	switch language {
	case "csharp":
		return csContract(kind, sig)
	case "java":
		if head, params, tail := aroundParams(sig); params != "" && !strings.ContainsAny(head, "@\"'") {
			sig = dropWords(head, "synchronized", "strictfp", "native") + params + tail
		}
	}
	return squeeze(sig)
}

var spaces = regexp.MustCompile(`\s+`)

// sameCallerContract compares two signatures by callerContract. In C# a
// parameter that now takes null as well is the same to its callers: a "?"
// added to a type that is certainly a reference is a note for the compiler's
// null check. Taken away it counts, and so it does on what comes back: a
// result, and an out or ref parameter.
func sameCallerContract(language, kind, before, after string) bool {
	was, is := callerContract(language, kind, before), callerContract(language, kind, after)
	if was == is || language != "csharp" {
		return was == is
	}
	h1, p1, t1 := aroundParams(was)
	h2, p2, t2 := aroundParams(is)
	if h1 != h2 || t1 != t2 || p1 == "" || p2 == "" {
		return false
	}
	var old, now []string
	eachParam(p1, func(p string) string { old = append(old, p); return p })
	eachParam(p2, func(p string) string { now = append(now, p); return p })
	if len(old) != len(now) {
		return false
	}
	for i := range old {
		if old[i] == now[i] {
			continue
		}
		if strings.ContainsAny(now[i], "\"'") || dropWords(now[i], "out", "ref") != now[i] || strings.Contains(old[i], "?") || squeeze(csReference.ReplaceAllString(now[i], "$1 ")) != old[i] {
			return false
		}
	}
	return true
}

// squeeze takes out the white space that separates no words. A signature
// with a text in it stays as it is: a space there is part of the value.
func squeeze(s string) string {
	if strings.ContainsAny(s, "\"'`") {
		return s
	}
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' && (!wordByte(s[i-1]) || !wordByte(s[i+1])) {
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func wordByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// closing is the offset after the bracket that closes the one at i, skipping
// texts; len(s) when none does.
func closing(s string, i int) int {
	depth := 0
	for ; i < len(s); i++ {
		switch s[i] {
		case '"', '\'':
			q := s[i]
			for i++; i < len(s) && s[i] != q; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return len(s)
}

// modifier are the words after which a parenthesis opens a tuple type.
var modifier = map[string]bool{"public": true, "private": true, "protected": true, "internal": true, "static": true, "async": true, "virtual": true, "override": true,
	"sealed": true, "abstract": true, "readonly": true, "ref": true, "new": true, "unsafe": true, "extern": true, "partial": true, "final": true, "default": true}

func lastWord(s string) string {
	i := len(s)
	for i > 0 && wordByte(s[i-1]) {
		i--
	}
	return s[i:]
}

// aroundParams splits a signature around its parameters: the first
// parenthesis that follows a name, or a name's type parameters.
func aroundParams(sig string) (head, params, tail string) {
	for i := 0; i < len(sig); i++ {
		if sig[i] == '"' || sig[i] == '=' {
			break
		}
		if sig[i] == '(' {
			end := closing(sig, i)
			if t := strings.TrimRight(sig[:i], " \t\r\n"); t != "" && (wordByte(t[len(t)-1]) || t[len(t)-1] == '>') && !modifier[lastWord(t)] {
				return sig[:i], sig[i:end], sig[end:]
			}
			i = end - 1 // a tuple, or an annotation's own
		}
	}
	return sig, "", ""
}

// eachParam rewrites the parameters of a list in parentheses one by one.
func eachParam(params string, f func(string) string) string {
	if len(params) < 2 || params[len(params)-1] != ')' {
		return params
	}
	inner := params[1 : len(params)-1]
	var out []string
	from, angle := 0, 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '(', '[', '{':
			i = closing(inner, i) - 1
		case '"', '\'':
			q := inner[i]
			for i++; i < len(inner) && inner[i] != q; i++ {
				if inner[i] == '\\' {
					i++
				}
			}
		case '<':
			angle++
		case '>':
			if i == 0 || inner[i-1] != '-' && inner[i-1] != '=' {
				angle--
			}
		case ',':
			if angle <= 0 {
				out = append(out, f(inner[from:i]))
				from = i + 1
			}
		}
	}
	return "(" + strings.Join(append(out, f(inner[from:])), ",") + ")"
}

// dropWords takes whole words out.
func dropWords(s string, words ...string) string {
	for _, w := range words {
		for i := 0; ; {
			j := strings.Index(s[i:], w)
			if j < 0 {
				break
			}
			j += i
			end := j + len(w)
			if (j == 0 || !wordByte(s[j-1])) && (end == len(s) || !wordByte(s[end])) {
				s = s[:j] + " " + s[end:]
			}
			i = j + 1
		}
	}
	return s
}

var (
	csInit = regexp.MustCompile(`^\s*:\s*(?:this|base)\s*\(`)
	// csReference are types that are certainly references: a "?" on one is a
	// note for the compiler's null check, and no other type.
	csReference = regexp.MustCompile(`((?:^|[^\w.])(?:string|object|Exception|(?:IEnumerable|IAsyncEnumerable|ICollection|IList|ISet|IDictionary|IReadOnlyCollection|IReadOnlyList|IReadOnlySet|IReadOnlyDictionary|IEqualityComparer|IComparer)<[^()]*>|IFormatProvider|IServiceProvider|IDisposable)|\])\?`)
	// csNoContract are attributes that only inform analysers, trimming, the
	// debugger or the compiler's own checks.
	csNoContract = regexp.MustCompile(`^\[\s*(?:return\s*:\s*)?(?:[\w.]+\.)?(?:NotNull|MaybeNull|AllowNull|DisallowNull|NotNullWhen|MaybeNullWhen|NotNullIfNotNull|DoesNotReturn|DoesNotReturnIf|MemberNotNull|MemberNotNullWhen|DynamicallyAccessedMembers|MethodImpl|DebuggerStepThrough|DebuggerHidden|DebuggerNonUserCode|StackTraceHidden|ExcludeFromCodeCoverage|SuppressMessage|UnconditionalSuppressMessage|Pure|MustUseReturnValue|CanBeNull|ItemCanBeNull|ItemNotNull|MessageTemplateFormatMethod|StructuredMessageTemplate)(?:Attribute)?\s*(?:\([^()\[\]"]*\))?\s*\]$`)
)

func csContract(kind, sig string) string {
	if strings.Contains(sig, `@"`) || strings.Contains(sig, `"""`) || strings.Contains(sig, "//") || strings.Contains(sig, "/*") {
		return sig // texts and comments this does not read
	}
	sig = csDropAttributes(sig)
	if kind == "property" {
		head, access, ok := csAccessors(sig)
		if !ok {
			return squeeze(sig)
		}
		return squeeze(head) + " " + access
	}
	head, params, tail := aroundParams(sig)
	if params == "" {
		return squeeze(sig)
	}
	if kind == "constructor" {
		if loc := csInit.FindStringIndex(tail); loc != nil {
			tail = tail[closing(tail, loc[1]-1):]
		}
	}
	if i := strings.Index(tail, "=>"); i >= 0 {
		tail = tail[:i]
	}
	if i := strings.IndexByte(tail, '{'); i >= 0 {
		tail = tail[:i]
	}
	head = dropWords(head, "async", "partial", "extern", "unsafe")
	params = eachParam(params, squeeze)
	return squeeze(head) + params + squeeze(strings.TrimRight(strings.TrimSpace(tail), ";"))
}

// csDropAttributes takes out the attributes of csNoContract where one can
// stand: before a declaration and before a parameter.
func csDropAttributes(s string) string {
	var b strings.Builder
	last := byte(0) // the last byte kept that is no space
	for i := 0; i < len(s); i++ {
		if s[i] == '[' && (last == 0 || last == '(' || last == ',') {
			end := closing(s, i)
			if csNoContract.MatchString(s[i:end]) {
				b.WriteByte(' ')
			} else {
				b.WriteString(s[i:end]) // another may follow it
			}
			i = end - 1
			continue
		}
		if s[i] == '"' {
			end := i + 1
			for end < len(s) && s[end] != '"' {
				if s[end] == '\\' {
					end++
				}
				end++
			}
			end = min(end+1, len(s))
			b.WriteString(s[i:end])
			i, last = end-1, '"'
			continue
		}
		if s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
			last = s[i]
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

var csAccessor = regexp.MustCompile(`((?:(?:public|private|protected|internal)\s+)*)\b(get|set|init)\b`)

// csAccessors splits a property into its type and name, and its accessors
// with their own access. ok is false when the text ends before they are said.
func csAccessors(sig string) (head, access string, ok bool) {
	brace, arrow := strings.IndexByte(sig, '{'), strings.Index(sig, "=>")
	if arrow >= 0 && (brace < 0 || arrow < brace) {
		return sig[:arrow], "get", true
	}
	if brace < 0 {
		return sig, "", false
	}
	var list []string
	for i := brace + 1; i < len(sig) && sig[i] != '}'; {
		loc := csAccessor.FindStringSubmatchIndex(sig[i:])
		if loc == nil {
			break
		}
		list = append(list, squeeze(sig[i+loc[2]:i+loc[3]]+" "+sig[i+loc[4]:i+loc[5]]))
		i += loc[1]
		for i < len(sig) && (sig[i] == ' ' || sig[i] == '\n' || sig[i] == '\r' || sig[i] == '\t') {
			i++
		}
		switch {
		case i < len(sig) && sig[i] == '{':
			i = closing(sig, i)
		case strings.HasPrefix(sig[i:], "=>"):
			for i < len(sig) && sig[i] != ';' {
				if sig[i] == '(' || sig[i] == '{' || sig[i] == '"' {
					i = max(closing(sig, i), i+1)
				} else {
					i++
				}
			}
			i++
		case i < len(sig) && sig[i] == ';':
			i++
		default:
			return sig, "", false
		}
	}
	return sig[:brace], strings.Join(list, ","), len(list) > 0
}
