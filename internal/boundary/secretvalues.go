package boundary

import (
	"encoding/base64"
	"regexp"
	"strings"
)

// What is given as the value of a password, a token or a header, read
// strictly: a value in a document is taken for a real one unless it is
// plainly a stand-in, a reference to another place, or a word for the
// thing itself.

const secretNames = `password|passwd|pwd|passphrase|passcode|secret|token|credentials?|api[ _-]?key|private[ _-]?key|access[ _-]?key|client[ _-]?key|encryption[ _-]?key|signing[ _-]?key|master[ _-]?key|\bpass\b|_pass\b`

var (
	// ownWord: a word for the thing, not a value.
	ownWord = regexp.MustCompile(`(?i)^(?:plain[ -]?text|encrypted|hashed|base64|jwt|uuid|bearer|basic|oauth2?|hmac|header|query|body|cookie|env|environment|file|vault|admin|root|guest|user(?:name)?|default|empty|blank|unset|unknown|invalid|valid|expired|missing|new|old|same|this|that|see|use|used|when|what|which|where|with|from|for|and|only|must|should|can|may|will|has|have|is|are|not|if|sensitive|private|public|internal|external|generated|random|deprecated|description|name|value|data|type|format|date|time|enabled|disabled|on|off|https?)$`)

	// Authorization: Basic x, "Authorization": "x"
	authGiven = regexp.MustCompile("(?i)\\b(?:proxy-)?authorization[\"'`]?\\s*[:=,]\\s*[\"'`]?(?:(basic|bearer|token|digest|api-?key|negotiate)\\s+)?([^\\s\"'`,;<>|\\\\]+)")
	basicPair = regexp.MustCompile(`(?i)\bbasic\s+([A-Za-z0-9+/]{4,}={0,2})`)
	cookieAt  = regexp.MustCompile("(?i)(?:\\b(?:set-)?cookies?[\"'`]?\\s*[:=,]|\\s-b|--cookie[ =])\\s*[\"'`]?([\\w.-]+=[^\"'`\\n]+)")
	// ofSession: a cookie whose value lets somebody in.
	ofSession       = regexp.MustCompile(`(?i)sess|sid$|auth|token|jwt|[cx]srf|remember|login|ticket|secret|pass|key|credential`)
	cookieAttribute = regexp.MustCompile(`(?i)^(?:path|domain|expires|max-age|samesite|priority|version|comment)$`)
	curlUser        = regexp.MustCompile("(?:\\s-u|--user)[ =]?\\s*[\"'`]?([^\\s:\"'`]+):([^\\s\"'`]+)")
	sqlSecret       = regexp.MustCompile(`(?i)\b(?:identified\s+by|with\s+password|password)\s+'([^'\n]{4,})'`)
	xmlSecret       = regexp.MustCompile(`(?i)<[\w:.-]*(?:` + secretNames + `)[\w:.-]*(?:\s[^<>]*)?>\s*([^<\s]{4,})\s*</`)
	// password: x, as all that a line says
	bareValue = regexp.MustCompile("(?i)^[\\s>|*+-]*(?:\\d+[.)]\\s+)?(?:export\\s+|set\\s+|\\$env:)?[\\w ./*_`\"'-]{0,60}?(?:" + secretNames + ")[\\w*_`\"']*\\s*(?::=|[:=]|\\bis\\b)[\\s*_`\"']*([^\\s`\"'*|]+)[*_`\"']*[\\s|.,;\\\\]*(?:#.*)?$")
	// the password `x`
	quotedNear = regexp.MustCompile("(?i)\\b(?:" + secretNames + ")s?[*_`\"']*\\s*(?:is|of|as|to|:|=)?\\s*[`\"'“]([^\\s`\"'”]{4,})[`\"'”]")
	// | password | x |
	cellValue = regexp.MustCompile("(?i)\\|[\\s*`]*[\\w ./-]*?(?:" + secretNames + ")[\\s*`]*\\|[\\s*`]*([^\\s|`*]{4,})[\\s*`]*\\|")
	// password: then its value alone on the next line
	nextLine = regexp.MustCompile("(?i)(?:" + secretNames + ")[\\w.-]*[\"'`*]*\\s*[:=]\\s*(?:[|>][+-]?)?[ \\t\\\\]*\\r?\\n[ \\t>]*[`\"']?([^\\s\"'`:]{6,})[`\"']?[ \\t]*(?:\\r?\\n|$)")
	// inSentences: the password: x, wherever it stands in a line
	inSentences = regexp.MustCompile("(?i)(?:" + secretNames + ")s?[*_`\"']*\\s*(:=|=>|[:=]|\\b(?:is|was)\\b)\\s*([*_`\"'“]*)([^\\s`\"'”*|,;]+)[`\"'”*_]*([.,;:!?)]*)\\s*([^\\s]*)")
	allLetters  = regexp.MustCompile(`^[A-Za-z'’]+$`)
	// goesOn: words after a value; after a word of a sentence come others.
	goesOn   = regexp.MustCompile(`(?i)^(?:for|to|and|or|as|on|in|with|at|when|if|then|is|here|\(|#|//|->|\|)`)
	hasDigit = regexp.MustCompile(`[0-9]`)
	// tokenName: ProvisioningAdminToken
	tokenName = regexp.MustCompile(`^[A-Z][\w-]{11,}$`)
	// permission: users.password:write names a right.
	permission = regexp.MustCompile(`(?i)[\w.]*\w\.\w*(?:` + secretNames + `)s?:(?:read|write|update|list|create|delete|add|remove|revoke|reset|reader|writer|enable|disable)\b`)
	// handsOver: "pass `x`" says what to hand over.
	handsOver = regexp.MustCompile("(?i)^pass[*_]*\\s+(?:(?:is|of|as|to)\\s+)?[`\"'“]")
)

// A value filled in from elsewhere: ${NAME}, $(command), {{ name }}, {name},
// %NAME%, <name>. What is given for the case that nothing is filled in, and
// what stands around it, is a value like any other.
var (
	hole      = regexp.MustCompile(`\$\{[^{}]*\}?|\$\([^()]*\)?|\{\{[^{}]*(?:\}\})?|\{[\w.$ -]*\}|%\(\w+\)[a-z]?|<[\w .:/-]+>`)
	otherwise = regexp.MustCompile(`^\$\{(?:[^:{}]*?:[-=]?|[A-Z0-9_]+[-=])([^?+{}][^{}]*)\}?$`)
	// shellName: $NAME, $name. "$Mango42" may be a password.
	shellName = regexp.MustCompile(`^(?:\$(?:[A-Z_][A-Z0-9_]*|[A-Za-z_.]+|\d)|%[A-Za-z_]\w*%|%[-+#0-9.]*[a-zA-Z])$`)
)

// filled takes what is filled in from elsewhere out of a value. rest is what
// stays, "" when nothing does; instead are the values given for the case
// that there is none; open says that something is filled in.
func filled(v string) (rest string, instead []string, open bool) {
	if shellName.MatchString(v) || strings.HasPrefix(v, "$") && secretWord.MatchString(v) && !strings.ContainsAny(v, "{(:") {
		return "", nil, true
	}
	for range 4 { // one in the other: ${A:${B:x}}
		found := false
		v = hole.ReplaceAllStringFunc(v, func(h string) string {
			found = true
			if m := otherwise.FindStringSubmatch(h); m != nil {
				instead = append(instead, m[1])
			}
			return ""
		})
		if !found {
			break
		}
		open = true
	}
	if open {
		v = strings.Trim(v, "{}$()<>")
	}
	return v, instead, open
}

// Words a stand-in is made of: your-api-key, some_password, changeme.
var (
	standInWord  = regexp.MustCompile(`(?i)^(?:my|your|our|some|the|an?|this|that|super|very|secret|password|passwd|passphrase|passcode|pass|pwd|pw|token|key|keys|api|apikey|access|refresh|private|public|client|server|service|account|app|application|id|user|username|name|admin|root|login|auth|bearer|jwt|credentials?|value|here|goes|go|example|sample|dummy|placeholder|change|changeme|changeit|me|it|now|please|test|testing|fake|mock|default|insert|enter|put|replace|with|real|actual|new|old|current|strong|random|generated|encrypted|hashed|base|encoded|string|text|long|x+|foo|bar|baz|qux|redacted|hidden|removed|omitted|todo|tbd|fixme|db|database|github|gitlab|slack|aws|google|azure|org|company|project|personal)$`)
	standInFirst = regexp.MustCompile(`(?i)^(?:my|your|some|example|sample|dummy|placeholder|change|changeme|fake|mock)$`)
	wordParts    = regexp.MustCompile(`[A-Z]?[a-z]+|[A-Z]+|\d+`)
	joined       = regexp.MustCompile(`(?i)^(?:my|your|some|the|super|change)+(?:secret|password|passwd|token|key|api|access|user|name|me|value)+$`)
)

// isStandIn reports whether every word of v is one of a stand-in.
func isStandIn(v string) bool {
	if standIn.MatchString(v) || joined.MatchString(v) {
		return true
	}
	if strings.Trim(wordParts.ReplaceAllString(v, ""), "-_. ") != "" {
		return false
	}
	parts := wordParts.FindAllString(v, -1)
	for i, p := range parts {
		if standInWord.MatchString(p) || joined.MatchString(p) {
			continue
		}
		if p[0] >= '0' && p[0] <= '9' && len(p) <= 3 && i > 0 && standInFirst.MatchString(parts[0]) {
			continue // your-token-1
		}
		return false
	}
	return len(parts) > 0 && (len(parts) > 1 || !hasDigit.MatchString(v))
}

// given reports whether v, where only the value of a credential can stand,
// may be one.
func given(v string) bool {
	v = strings.TrimRight(v, ".:!?")
	rest, instead, open := filled(v)
	for _, d := range instead {
		if given(d) {
			return true
		}
	}
	if open {
		// "${ENV}-token" is a name, "Mango${N}Bridge" may be a password.
		return len(rest) >= 6 && !secretWord.MatchString(rest) && (hasDigit.MatchString(rest) || mixedCase.MatchString(rest)) && !strings.ContainsAny(rest, "./:")
	}
	switch {
	case len(v) < 4, isStandIn(v), ownWord.MatchString(v), strings.Contains(v, "://"), strings.ContainsAny(v, "()[]"), strings.HasPrefix(v, "<"), strings.HasPrefix(v, "{") && !hasDigit.MatchString(v):
		return false
	case v == strings.ToUpper(v) && strings.Contains(v, "_") && secretWord.MatchString(v):
		return false // YOUR_ACCESS_TOKEN2
	}
	return hasDigit.MatchString(v) || !secretWord.MatchString(v)
}

// authValues finds what an authorization header gives.
func authValues(text string) [][2]int {
	var out [][2]int
	for _, at := range authHeader.FindAllStringSubmatchIndex(text, -1) {
		if v := text[at[2]:at[3]]; strings.ContainsAny(v, "0123456789") || randomLooking(v, "") {
			out = append(out, [2]int{at[2], at[3]})
		}
	}
	for _, at := range authGiven.FindAllStringSubmatchIndex(text, -1) {
		v := text[at[4]:at[5]]
		trimmed := strings.TrimRight(v, ".:!?)}]")
		if at[2] < 0 && (len(trimmed) < 8 || !hasDigit.MatchString(trimmed) || codeLike.MatchString(trimmed)) {
			continue // no scheme: a value only when it looks like one
		}
		// Behind "Bearer" a name is a token too, unless it is a stand-in.
		if given(trimmed) || at[2] >= 0 && tokenName.MatchString(trimmed) && mixedCase.MatchString(trimmed) && !isStandIn(trimmed) {
			out = append(out, [2]int{at[4], at[4] + len(trimmed)})
		}
	}
	for _, at := range basicPair.FindAllStringSubmatchIndex(text, -1) {
		v := text[at[2]:at[3]]
		if pair, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(v, "=")); err == nil && userAndPassword(pair) {
			out = append(out, [2]int{at[2], at[3]})
		}
	}
	return out
}

func userAndPassword(b []byte) bool {
	colon := false
	for _, c := range b {
		if c < ' ' || c > '~' {
			return false
		}
		colon = colon || c == ':'
	}
	return colon
}

// secretGiven finds a value in the forms that only credentials take, in
// any text.
func secretGiven(line string) string {
	for _, m := range cookieAt.FindAllStringSubmatch(line, -1) {
		for _, pair := range strings.Split(m[1], ";") {
			name, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
			v, _, _ = strings.Cut(v, " ")
			v = strings.TrimRight(v, ",.)")
			if !ok || cookieAttribute.MatchString(name) || !given(v) {
				continue
			}
			if ofSession.MatchString(name) || hasDigit.MatchString(v) && len(v) >= 8 {
				return "value of a cookie"
			}
		}
	}
	for _, m := range curlUser.FindAllStringSubmatch(line, -1) {
		if m[1] != m[2] && given(m[2]) {
			return "user and password"
		}
	}
	for _, re := range []*regexp.Regexp{sqlSecret, xmlSecret} {
		for _, m := range re.FindAllStringSubmatch(line, -1) {
			if given(m[1]) && !codeLike.MatchString(m[1]) {
				return "value of a password"
			}
		}
	}
	return ""
}

// SecretInDocument is Secret for text people wrote for people. There a
// plain word after "password:" is a password, also in a sentence.
func SecretInDocument(text string) string { return inDocument(text, true) }

// SecretUnder is SecretInDocument for a heading and the text below it. A
// sentence under "Create a token" is a sentence; a few words that stand
// alone under "Password" may be one.
func SecretUnder(heading, text string) string {
	first, rest, _ := strings.Cut(strings.TrimSpace(text), "\n")
	first = strings.TrimSpace(first)
	alone := len(strings.Fields(first)) <= 8 && !strings.HasPrefix(first, "|") && (strings.TrimSpace(rest) == "" || !strings.ContainsAny(first[max(0, len(first)-1):], ".:!?"))
	if !alone && secretHint.MatchString(heading) {
		for _, v := range strings.Fields(first) {
			if looksLikeAKey(strings.Trim(v, "`\"'“”*_,.;:!?")) {
				return "value of a credential"
			}
		}
	}
	return inDocument(heading+": "+first, alone)
}

func inDocument(text string, wordsToo bool) string {
	if why := inDeclaration(text, wordsToo); why != "" {
		return why
	}
	if !secretHint.MatchString(text) {
		return ""
	}
	text = permission.ReplaceAllString(text, "")
	if wordsToo && (inWords(text, true) || belowALabel(text)) {
		return "value of a credential"
	}
	for _, line := range strings.Split(text, "\n") {
		for _, m := range inSentences.FindAllStringSubmatch(line, -1) {
			by, open, v, end, next := m[1], m[2], m[3], m[4], m[5]
			switch {
			case !given(v), next != "" && aroundCredentials[strings.ToLower(v)]:
			case hasDigit.MatchString(v), mixedCase.MatchString(v), strings.ContainsAny(open, "`\"'“"):
				return "value of a credential"
			case strings.ContainsAny(by, ":=") && (end != "" || next == "" || goesOn.MatchString(next)):
				return "value of a credential"
			}
		}
	}
	return ""
}

// SecretInDeclaration is Secret for a declaration with what is said of it. A
// plain word after "password:" is a password when a line says nothing else.
func SecretInDeclaration(text string) string { return inDeclaration(text, true) }

func inDeclaration(text string, wordsToo bool) string {
	if why := Secret(text); why != "" {
		return why
	}
	if !secretHint.MatchString(text) {
		return ""
	}
	text = permission.ReplaceAllString(text, "")
	if wordsToo && inWords(text, false) {
		return "value of a credential"
	}
	for _, line := range strings.Split(text, "\n") {
		if !secretHint.MatchString(line) {
			continue
		}
		if m := bareValue.FindStringSubmatch(line); m != nil && given(m[1]) {
			return "value of a credential"
		}
		for _, m := range quotedNear.FindAllStringSubmatch(line, -1) {
			if !handsOver.MatchString(m[0]) && given(m[1]) && (hasDigit.MatchString(m[1]) || !strings.ContainsAny(m[1], "./_-:")) {
				return "value of a credential"
			}
		}
		for _, m := range cellValue.FindAllStringSubmatch(line, -1) {
			if given(m[1]) && (hasDigit.MatchString(m[1]) || mixedCase.MatchString(m[1])) {
				return "value of a credential"
			}
		}
	}
	for _, m := range nextLine.FindAllStringSubmatch(text, -1) {
		if given(m[1]) && (hasDigit.MatchString(m[1]) || mixedCase.MatchString(m[1])) {
			return "value of a credential"
		}
	}
	return ""
}

// RedactDocument is redact with the check of SecretInDocument.
func RedactDocument(text string) (clean string, n int, why string) {
	return redact(text, SecretInDocument)
}
