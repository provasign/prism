package boundary

import (
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Lines of a file carry text people wrote: comments, documents, fixed values. A token whose form says what it is and where it
// ends is replaced (redact). A text that may hold a secret in any other way
// is not kept at all (Secret).

type secretRule struct {
	name string
	re   *regexp.Regexp
}

// tokenForms are the rules of knownSecrets for one token with a form of its
// own. The others stand for a block or a pair: a private key, an access key
// beside its secret.
var tokenForms = map[string]bool{"GitHub token": true, "GitLab token": true, "Slack token": true, "Google key": true, "API key": true, "signed token": true, "Grafana token": true}

const redacted = "[REDACTED]"

// redact replaces the tokens of a text that are recognised by their form
// or by standing in an authorization header, and says how many. why is not
// empty when the text may still hold a secret: it must not be kept then.
func redact(text string, check func(string) string) (clean string, n int, why string) {
	if check(text) == "" {
		return text, 0, ""
	}
	if brokenToken(text) {
		return "", 0, "token over two lines"
	}
	spans := [][2]int{}
	for _, r := range knownSecrets {
		if tokenForms[r.name] {
			for _, at := range r.re.FindAllStringIndex(text, -1) {
				spans = append(spans, [2]int{at[0], at[1]})
			}
		}
	}
	spans = append(spans, authValues(text)...)
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	var b strings.Builder
	last := 0
	for i := 0; i < len(spans); {
		from, to := spans[i][0], spans[i][1]
		for i++; i < len(spans) && spans[i][0] <= to; i++ {
			to = max(to, spans[i][1])
		}
		if !tokenEnds(text, from, to) {
			return "", 0, "token without a clear end"
		}
		b.WriteString(text[last:from] + redacted)
		last = to
		n++
	}
	b.WriteString(text[last:])
	clean = b.String()
	if why = check(clean); why != "" {
		return "", 0, why
	}
	return clean, n, ""
}

// brokenToken finds the start of a token at the end of a line whose rest
// seems to be in the next one. Neither half may look like a token.
func brokenToken(text string) bool {
	for _, m := range tokenStart.FindAllStringSubmatchIndex(text, -1) {
		start, rest := text[m[2]:m[3]], text[m[4]:m[5]]
		if strings.HasSuffix(start, "...") || m[5] < len(text) && text[m[5]] == ':' {
			continue // shortened by its author; or "Accept: ...", the next header
		}
		if !oneWord.MatchString(rest) {
			return true
		}
		if len(rest) >= 7 && !inSentence.MatchString(text[m[5]:]) {
			return true // a word alone may be the rest of it
		}
		whole := false
		for _, r := range knownSecrets {
			whole = whole || tokenForms[r.name] && r.re.MatchString(start)
		}
		if !whole && (strings.ContainsAny(start, "0123456789") || mixedCase.MatchString(start)) {
			return true // an unfinished token, whatever follows
		}
	}
	return false
}

// tokenEnds reports whether text[from:to] stands between marks that cannot
// belong to a token, and does not go on in the next line.
func tokenEnds(text string, from, to int) bool {
	if from > 0 && !strings.ContainsRune(" \t\n\"'`=:,;()[]{}<>|", rune(text[from-1])) {
		return false
	}
	rest := text[to:]
	if rest == "" {
		return true
	}
	if strings.HasPrefix(rest, "...") || strings.HasPrefix(rest, "…") {
		return true // shortened by its author
	}
	if strings.HasPrefix(rest, ". ") || strings.HasPrefix(rest, ".\n") || rest == "." {
		return true
	}
	if !strings.ContainsRune(" \t\r\n\"'`,;()[]{}<>|", rune(rest[0])) {
		return false
	}
	rest = strings.TrimLeft(rest, " \t\r\\")
	if !strings.HasPrefix(rest, "\n") {
		return true
	}
	next, _, _ := strings.Cut(strings.TrimLeft(rest, "\n \t>|*#/"), "\n")
	next = strings.TrimRight(next, " \t\r\\\"'`,;")
	return !wrapped.MatchString(next)
}

// knownSecrets are the forms that say themselves what they are.
var knownSecrets = []secretRule{
	{"private key", regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY`)},
	{"AWS key", regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA)[A-Z2-7]{16}\b`)},
	{"GitHub token", regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})`)},
	{"GitLab token", regexp.MustCompile(`\bgl(?:pat|dt|rt|ptt|cbt)-[\w-]{18,}`)},
	{"Slack token", regexp.MustCompile(`\bxox[abeoprs]-[\w-]{10,}`)},
	{"Google key", regexp.MustCompile(`\bAIza[\w-]{35}|\bya29\.[\w-]{20,}|\bGOCSPX-[\w-]{20,}`)},
	{"API key", regexp.MustCompile(`\b(?:sk|rk|pk)[-_](?:live|test|ant|proj|or)[-_][\w-]{12,}|\bsk-[A-Za-z0-9]{32,}|\bSG\.[\w-]{16,}\.[\w-]{16,}|\bnpm_[A-Za-z0-9]{36}|\bpypi-[\w-]{40,}|\bhf_[A-Za-z]{30,}|\bdop_v1_[a-f0-9]{40,}|\bhvs\.[\w-]{20,}`)},
	{"signed token", regexp.MustCompile(`\beyJ[\w-]{8,}\.[\w-]{8,}\.[\w-]*`)},
	{"storage key", regexp.MustCompile(`(?i)\b(?:AccountKey|SharedAccessKey|SharedAccessSignature)=[^\s;"'<{$]{12,}|[?&]sig=[^\s&"'<{$]{12,}`)},
	{"Grafana token", regexp.MustCompile(`\bgl(?:sa|c)_\w{20,}`)},
}

var (
	// name = value, "name": "value", name("value"), --name value
	namedValue = regexp.MustCompile("(?i)(?:^|[^\\w])[\\w.-]*?(password|passwd|pwd|passphrase|secret|token|credentials?|api[ _-]?key|private[ _-]?key|access[ _-]?key|client[ _-]?key|encryption[ _-]?key|signing[ _-]?key|master[ _-]?key|passcode|pass\\b)([\\w.-]*)[\"'`]?\\s*(?:(?::=|=>|==|[:=]|\\((?:[\"'`]))\\s*|\\s(?:is|of)\\s+)[bBfFrRuU@$]{0,2}([\"'`]?)([^\\s\"'`,;)}\\]]+)")
	// secretHint is in every line the patterns by name can match.
	secretHint = regexp.MustCompile(`(?i)pass|pwd|secret|token|credential|key|bearer|basic|authorization|cookie|identified|-u|--user|-b\s`)
	flagValue  = regexp.MustCompile("(?i)\\s--?[\\w-]*(?:password|passwd|secret|token|api-?key)[ =]([\"'`]?)([^\\s\"'`]+)")
	authHeader = regexp.MustCompile(`(?i)\b(?:Bearer|Basic)\s+([A-Za-z0-9+/_.~-]{16,}=*)`)
	// "token", "value": a name and its value as two arguments
	pairValue = regexp.MustCompile("(?i)[\"'`][\\w.-]*(password|passwd|pwd|passphrase|secret|token|api[_-]?key|private[_-]?key|access[_-]?key|client[_-]?key|pass)[\"'`]\\s*,\\s*[\"'`]([^\\s\"'`]+)[\"'`]")
	// DB_PASS || "x", api_key | default("x")
	orElse     = regexp.MustCompile("(?i)(?:pass|pwd|secret|token|credential|api[_-]?key|access[_-]?key|private[_-]?key)[^\n]*?(?:\\|\\||\\?\\?|\\bor\\b|\\bdefault\\b\\(?)\\s*[\"'`]([^\\s\"'`]+)[\"'`]")
	inSentence = regexp.MustCompile(`^[,;]? +[A-Za-z(]`)
	mixedCase  = regexp.MustCompile(`[a-z][A-Z]|[A-Z]{2}[a-z]`)
	oneWord    = regexp.MustCompile(`^(?:[A-Z]?[a-z]+|[A-Z]+|-{1,2}[a-z][a-z-]*|-[A-Z]{1,6})$`)
	tokenStart = regexp.MustCompile("(\\b(?:gh[pousr]_|github_pat_|gl(?:pat|dt|rt|ptt|cbt)-|gl(?:sa|c)_|xox[abeoprs]-|AIza|ya29\\.|GOCSPX-|sk-|SG\\.|npm_|pypi-|hf_|hvs\\.|eyJ)[\\w.-]*)[\\\\\"'` \\t]*\\r?\\n[ \\t>|*#/]*([\\w.+/=-]{4,})")
	// wrapped: a line that is only the rest of a long token
	wrapped    = regexp.MustCompile(`^[\w+/=.~-]{12,}$`)
	userInfo   = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s/"'<>@:]*:([^\s/"'<>@]+)@`)
	longRun    = regexp.MustCompile(`[A-Za-z0-9+/_=-]{24,}`)
	uuidLike   = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	hexRun     = regexp.MustCompile(`(?i)^[0-9a-f]+$`)
	digestNear = regexp.MustCompile(`(?i)sha-?\d*|md5|digest|checksum|integrity|commit|revision|hash|\brev\b|blob|tree/`)
	standIn    = regexp.MustCompile(`(?i)^(?:[*x.…-]+|<.*|\{[^0-9]*|\[[^0-9]*|the|a|an|any|no|not|none|null|nil|undefined|true|false|yes|required|optional(?:[<\[(].*)?|redacted|removed|hidden|string|str|text|bool(?:ean)?|int(?:eger)?|number|object|array|bytes?|(?:var)?char(?:acter)?(?:\(.*)?|foo|bar|test|abc|abcd?123|123+4*5*6*)$`)
	secretWord = regexp.MustCompile(`(?i)pass|pwd|secret|token|credential|key|auth|user|login|bearer|cookie|session`)
	allDigits  = regexp.MustCompile(`^\d+$`)
	plainWord  = regexp.MustCompile(`^[A-Za-z]+$`)
	codeLike   = regexp.MustCompile(`[(){}\[\]<>|]|\w\.\w+[.(]|^[a-z]+(?:[A-Z][a-z]+)+\d*$|^[A-Z]\w*\.[A-Za-z]\w*$|^&|^\*|::|->`)
)

// Secret says why a text may hold a secret, or "" when it seems to hold
// none. It errs on the side of holding a text back.
func Secret(text string) string {
	if brokenToken(text) {
		return "token over two lines"
	}
	for _, r := range knownSecrets {
		if r.re.MatchString(text) {
			return r.name
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if why := secretInLine(line); why != "" {
			return why
		}
	}
	return ""
}

func secretInLine(line string) string {
	if len(line) < 6 {
		return ""
	}
	if strings.Contains(line, "://") {
		if why := secretInURL(line); why != "" {
			return why
		}
	}
	if secretHint.MatchString(line) {
		if why := secretByName(line); why != "" {
			return why
		}
	}
	for _, at := range longRun.FindAllStringIndex(line, -1) {
		if randomLooking(line[at[0]:at[1]], line[max(0, at[0]-40):at[0]]) {
			return "long random text"
		}
	}
	return ""
}

func inURL(v string) bool {
	rest, instead, open := filled(v)
	return open && (slices.ContainsFunc(instead, given) || len(rest) >= 6 && given(rest)) || !open && !isStandIn(v)
}

func secretInURL(line string) string {
	for _, m := range userInfo.FindAllStringSubmatch(line, -1) {
		if v := m[1]; inURL(v) && !(plainWord.MatchString(v) && secretWord.MatchString(v)) {
			return "password in a URL"
		}
	}
	for _, m := range urlInText.FindAllStringSubmatch(line, -1) {
		if m[3] != "" && m[4] != "" && hookNamed.MatchString(m[3]+m[4]) && MaskPath(m[3], m[4]) != m[4] {
			return "address that is a secret"
		}
	}
	return ""
}

func secretByName(line string) string {
	for _, m := range namedValue.FindAllStringSubmatch(line, -1) {
		name := strings.ToLower(m[1])
		if mayBeSecret(m[4], m[3] != "" || strings.Contains(m[0], "(")) || uuidLike.MatchString(m[4]) && (name == "secret" || name == "token" || strings.HasPrefix(name, "pass")) {
			return "value of a " + name
		}
	}
	for _, m := range pairValue.FindAllStringSubmatch(line, -1) {
		if mayBeSecret(m[2], true) {
			return "value of a " + strings.ToLower(m[1])
		}
	}
	for _, m := range orElse.FindAllStringSubmatch(line, -1) {
		if mayBeSecret(m[1], true) {
			return "value of a credential"
		}
	}
	if len(authValues(line)) > 0 {
		return "authorization header"
	}
	if why := secretGiven(line); why != "" {
		return why
	}
	for _, m := range flagValue.FindAllStringSubmatch(line, -1) {
		if mayBeSecret(m[2], true) {
			return "value of a flag"
		}
	}
	return ""
}

// mayBeSecret reports whether v, given to something named as a secret, may be
// one: not a stand-in, a reference, a type, or the name of a setting.
func mayBeSecret(v string, quoted bool) bool {
	v = strings.TrimRight(v, ".:!?")
	if rest, instead, open := filled(v); open {
		for _, d := range instead {
			if mayBeSecret(d, quoted) {
				return true
			}
		}
		return len(rest) >= 6 && !strings.ContainsAny(rest, "-_./: ") && !secretWord.MatchString(rest) && mayBeSecret(rest, true)
	}
	digits := strings.IndexFunc(v, func(r rune) bool { return r >= '0' && r <= '9' }) >= 0
	if len(v) < 6 && !(quoted && len(v) >= 4 && digits && !allDigits.MatchString(v)) || isStandIn(v) || strings.Contains(v, "://") || uuidLike.MatchString(v) {
		return false
	}
	if !digits && secretWord.MatchString(v) {
		return false // "x-auth-token": the name of one
	}
	if quoted {
		// A path, a name with parts ("user.reset") is no password.
		return digits || !strings.ContainsAny(v, "./_-:") && !strings.HasPrefix(v, "/")
	}
	// Without quotes it is code or prose more often than a value.
	return digits && len(v) >= 8 && !codeLike.MatchString(v)
}

// randomLooking tells a run of characters that nobody wrote from a long
// name or a path. before is the text in front of it.
func randomLooking(s, before string) bool {
	s = strings.Trim(s, "=-_/")
	if len(s) < 24 || uuidLike.MatchString(s) {
		return false
	}
	if hexRun.MatchString(s) {
		return len(s) >= 32 && entropy(s) > 3 && !digestNear.MatchString(before) && !strings.HasSuffix(before, "@")
	}
	var upper, lower, digit, turns int
	last := 0
	for _, r := range s {
		class := 0
		switch {
		case r >= 'A' && r <= 'Z':
			upper++
			class = 1
		case r >= 'a' && r <= 'z':
			lower++
			class = 2
		case r >= '0' && r <= '9':
			digit++
			class = 3
		}
		if class != last {
			turns++
		}
		last = class
	}
	return upper >= 3 && lower >= 3 && digit >= 2 && turns*5 >= len(s)*2 && entropy(s) > 3.9 && !digestNear.MatchString(before)
}

func entropy(s string) float64 {
	n := map[rune]float64{}
	for _, r := range s {
		n[r]++
	}
	e := 0.0
	for _, c := range n {
		p := c / float64(len(s))
		e -= p * math.Log2(p)
	}
	return e
}
