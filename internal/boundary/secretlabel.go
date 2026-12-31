package boundary

import (
	"regexp"
	"strings"
)

// "Password:" and several words. In code the value is an expression, and
// only its literals can be a secret. In a text nothing tells the value from
// a remark: "five golden digits" is a passphrase and "at least five digits"
// is not. So the words stay only when each of them is one that texts about
// credentials are made of. A single such word is not enough.

var (
	// labelAt: "Password:" at the start of a line, with up to three words
	// before it. labelIn: the same behind another part of the sentence.
	labelAt = regexp.MustCompile("(?i)(?:^[\\s>|*+#/;-]*(?:\\d+[.)]\\s+)?[*_`\"']*(?:(?:export|set|const|let|var|final|private|public|static)\\s+)?(?:[\\w./-]+\\s+){0,3}?)[\\w.-]*(?:" + secretNames + ")s?[*_`\"']*\\s*(?::=|[:=])[*_\\s]*(\\S+\\s+\\S.*)$")
	labelIn = regexp.MustCompile("(?i)[.,;!?(]\\s+(?:[\\w./-]+\\s+){0,3}?[\\w.-]*(?:" + secretNames + ")s?[*_`\"']*\\s*(?::=|[:=])[*_\\s]*(\\S+\\s+\\S.*)$")
	// labelCell: | Password | five golden digits |, where || is part of it
	labelCell    = regexp.MustCompile("(?i)\\|([\\s*_`]*(?:[\\w./-]+\\s+){0,2}?(?:" + secretNames + ")s?[\\s*_`]*)\\|[\\s*_`]*([^\\s|]+\\s+(?:[^|]|\\|\\|)*[^\\s|])\\s*(?:\\||$)")
	tableRule    = regexp.MustCompile(`^\s*\|?\s*:?-{2,}:?\s*\|[\s|:-]*$`)
	tableRemarks = regexp.MustCompile(`(?i)^\s*\|?[^|]*\|[\s*_]*(?:descriptions?|meaning|purpose|explanation|details|notes?|remarks?|comments?|distinguishing fields|what [^|]*)[\s*_]*(?:\||$)`)
	// labelAbove: the label, and the words alone on the next line
	labelAbove = regexp.MustCompile("(?im)^[\\s>|*+#-]*[*_`\"']*(?:[\\w./-]+[ \\t]+){0,3}?(?:" + secretNames + ")s?[*_`\"']*[ \\t]*[:=][*_ \\t]*\\r?\\n(?:[ \\t>]*\\r?\\n)?[ \\t>]*([^\\s|#>-]\\S*[ \\t]+\\S.*)$")
	// labelQuoted: the password `green apple pie`
	labelQuoted = regexp.MustCompile("(?i)\\b(?:password|passphrase|passcode|passwd)[*_]*(?:\\s*[:=]\\s*|\\s+(?:(?:is|of|as|to)\\s+)?)(?:`([^`\\n]*[^\\s`]\\s+[^`\\n]+)`|\"([^\"\\n]*[^\\s\"]\\s+[^\"\\n]+)\"|“([^”\\n]*\\s[^”\\n]+)”)")

	// aSetting: "type: string" or "token_url =" below an empty "token:"
	aSetting = regexp.MustCompile(`^(?:[^\s:=]+\s*[:=](?:\s|$)|\[)`)
	// valueFirst: `x` is the API key
	valueFirst = regexp.MustCompile("(?i)[`\"'“]([^\\s`\"'”]{6,})[`\"'”][^.!?\\n]{0,60}?\\b(?:is|as|for|=)\\s+(?:(?:the|your|our|my|an?)\\s+)?(?:[\\w-]+\\s+){0,2}?(?:" + secretNames + ")\\b")

	comment       = regexp.MustCompile(`\s(?:#|//)\s.*$`)
	stand         = regexp.MustCompile(`<[^<>\n]{1,80}>`)
	linkText      = regexp.MustCompile(`!?\[([^\[\]]*)\]\([^()\s]*\)|https?://[^\s)>\]]+`)
	shellGives    = regexp.MustCompile(`(?:^|\s)[A-Z][A-Z0-9_]*=$`)
	words         = regexp.MustCompile(`[\p{L}\p{N}_'’]+`)
	marks         = regexp.MustCompile("^[\\s.,;:()\"'`“”‘*_|/\\\\!?#\\[\\]{}=<>&…–—-]*$")
	nameOfSetting = regexp.MustCompile(`^[A-Z]+(?:_(?:[A-Z]+|\d{1,2}))+$`)

	aLiteral = regexp.MustCompile("\"([^\"\\n]*)\"?|'([^'\\n]*)'?|`([^`\\n]*)`?")
	inCode   = regexp.MustCompile(`[\w$>]\(|[\w$\])]\??\.[A-Za-z_$]|[\w$]\[|=>|\|\||\?\?|&&`)
	codeWord = regexp.MustCompile(`\b(?:await|async|new|return|typeof|if|else|or|and|not|in|is|as|function|void|const|throw)\b`)
	adjacent = regexp.MustCompile(`[\w$)\]"}]\s+[\w$"]`)
	aType    = regexp.MustCompile(`(?i)^(?:string|str|text|number|int(?:eger)?|bool(?:ean)?|bytes?|null|nil|none|undefined|optional|any)$`)
)

var (
	// ofCredentials: one of these must be there.
	ofCredentials = wordSet(`password passwords passwd passphrase passphrases passcode secret secrets token tokens credential credentials key keys
		user users username usernames account accounts login log auth authentication authorization
		see below above following must should cannot required optional needed least default changeme
		string str number integer boolean bool bytes null nil none undefined`)
	// aroundCredentials are the other words of such a text. A word that
	// also says something else (golden, safe, garden) is not here.
	aroundCredentials = wordSet(`a an the this that these those it its your our their his her my you we one each any all both either no not
		of for to from in on at by with without as if when where which who whose and or only also than before after until into per via
		is are was be been being can may will has have does do need needs used use uses using set sets sent read stored given provided provide specify
		enter type choose select change changed copy paste create created generate generated get obtain store pass leave put refer check rotate
		contain contains include includes depend depends depending same new current old existing first next previous last
		service services server client admin administrator administrators superuser root owner role roles database db api access refresh private public
		shared signing encryption master bearer basic oauth jwt json web certificate certificates encrypt decrypt pem der jwk hex base64 plain plaintext encoded encrypted hashed format
		value values field file files variable variables environment env config configuration setting settings option parameter argument header body query request response
		doc docs documentation guide readme page section table step steps details example here note id sufficient
		character characters digit digits letter letters length minimum maximum min max long empty blank unset
		two three four five six seven eight nine ten twelve sixteen
		application app connection permission permissions scope expires expiration expiry minutes hours days
		development production staging local session start end`)
)

var (
	// inLookups are more names that code has where it reads a credential.
	inLookups = wordSet(`process environ getenv os sys system dotenv item items storage cookie cookies req res ctx context self cfg conf props state params
		load fetch find lookup decode encode parse trim strip await async return typeof undefined true false else const function void
		meta import vault manager provider deps name email url uri headers cookiejar`)
	secretPart  = wordSet(`pass pwd apikey bearer auth oauth jwt authorization localstorage sessionstorage`)
	smallNumber = regexp.MustCompile(`=\s*\d{1,3}\b`)
)

// inWords finds what is given for a credential in more than one word.
func inWords(text string, prose bool) bool {
	lines := strings.Split(text, "\n")
	remarks := false // the second column of this table explains the first
	for i, line := range lines {
		if !strings.Contains(line, "|") {
			remarks = false
		} else if i+1 < len(lines) && tableRule.MatchString(lines[i+1]) {
			remarks = tableRemarks.MatchString(line)
		}
		if !secretHint.MatchString(line) {
			continue
		}
		if m := labelAt.FindStringSubmatchIndex(line); m != nil && wordsOfASecret(line[:m[2]], line[m[2]:m[3]]) {
			return true
		}
		if !prose {
			continue
		}
		if m := labelIn.FindStringSubmatchIndex(line); m != nil && wordsOfASecret(line[:m[2]], line[m[2]:m[3]]) {
			return true
		}
		for _, m := range labelCell.FindAllStringSubmatch(line, -1) {
			if !remarks && wordsOfASecret(m[1], m[2]) {
				return true
			}
		}
		for _, m := range valueFirst.FindAllStringSubmatch(line, -1) {
			if looksLikeAKey(m[1]) {
				return true
			}
		}
		for _, m := range labelQuoted.FindAllStringSubmatch(line, -1) {
			if wordsOfASecret("", m[1]+m[2]+m[3]) {
				return true
			}
		}
	}
	if prose {
		for _, m := range labelAbove.FindAllStringSubmatch(text, -1) {
			if !aSetting.MatchString(m[1]) && wordsOfASecret("", m[1]) {
				return true
			}
		}
	}
	return false
}

// looksLikeAKey: letters and digits mixed, and no name, version or path.
func looksLikeAKey(v string) bool {
	return len(v) >= 8 && len(hasDigit.FindAllString(v, 4)) == 4 && given(v) && !strings.ContainsAny(v, "/.(){}<>$=") && strings.ToUpper(v) != strings.ToLower(v)
}

// wordsOfASecret reports whether the words behind a label may be the value.
// Which of them is cannot be told, so all of the entry stays out.
func wordsOfASecret(label, text string) bool {
	text = strings.TrimRight(strings.TrimSuffix(strings.TrimRight(text, " \t\r\\"), "*/"), " \t")
	if !strings.ContainsAny(text, " \t") {
		return false // one word is judged by its looks
	}
	bare := stand.ReplaceAllString(hole.ReplaceAllString(text, "\x00"), "\x00")
	if v := strings.Trim(comment.ReplaceAllString(bare, ""), "\"'`;, "); v == "\x00" || aType.MatchString(v) {
		return false // filled in from elsewhere, and a remark
	}
	if first := strings.TrimLeft(bare, "\"'"); strings.HasPrefix(first, "\x00") && shellGives.MatchString(label) {
		return false // TOKEN=$(cat file) command
	}
	return !looksUp(text) && !describes(label, bare)
}

// looksUp: the text is code that takes a credential from somewhere. A dot or
// an operator is no sign of code by itself: "red.blue + green" is a
// passphrase as well. So each name in it must be one that such code is made
// of, and one of them must say that it is about a credential.
func looksUp(text string) bool {
	if !isExpression(text) {
		return false
	}
	about := false
	text = smallNumber.ReplaceAllString(comment.ReplaceAllString(text, ""), "=")
	for _, name := range words.FindAllString(text, -1) {
		for _, w := range wordParts.FindAllString(name, -1) {
			w = strings.ToLower(w)
			switch {
			case ofCredentials[w] || secretPart[w]:
				about = true
			case !aroundCredentials[w] && !inLookups[w]:
				return false
			}
		}
		if wordParts.ReplaceAllString(strings.Trim(name, "_"), "") != strings.Repeat("_", strings.Count(strings.Trim(name, "_"), "_")) {
			return false // letters that are not looked at
		}
	}
	return about
}

// isExpression: the text is code without a literal that may be a secret.
func isExpression(text string) bool {
	text = comment.ReplaceAllString(text, "")
	for _, m := range aLiteral.FindAllStringSubmatch(text, -1) {
		v := m[1] + m[2] + m[3]
		if strings.ContainsAny(strings.TrimSpace(v), " \t") && !describes("", v) || given(v) {
			return false
		}
	}
	text = aLiteral.ReplaceAllString(text, `""`)
	return inCode.MatchString(text) && !adjacent.MatchString(codeWord.ReplaceAllString(text, "+"))
}

// describes reports whether a text speaks about a credential and gives
// none: every word is a known one, or is in the label too ("SHELF_TOKEN: a
// Shelf token").
func describes(label, text string) bool {
	about := strings.Contains(text, "\x00") // <password>, ${PASS}
	text = strings.ReplaceAll(text, "\x00", " ")
	text = linkText.ReplaceAllStringFunc(text, func(l string) string {
		about = true
		return linkText.FindStringSubmatch(l)[1]
	})
	if !marks.MatchString(words.ReplaceAllString(text, "")) {
		return false
	}
	all := words.FindAllString(text, -1)
	for i, w := range all {
		low := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(strings.Trim(w, "_'’")), "'s"), "’s")
		switch {
		case ofCredentials[low]:
			about = true
		case low == "" || aroundCredentials[low]:
		case nameOfSetting.MatchString(w) && secretWord.MatchString(w), allLetters.MatchString(w) && mixedCase.MatchString(w) && secretWord.MatchString(w):
			about = true // DB_PASSWORD, LinkedToken
		case allDigits.MatchString(low) && len(low) <= 3 && i+1 < len(all) && lengthOf.MatchString(all[i+1]):
		case len(low) >= 3 && allLetters.MatchString(low) && inLabel(label, low):
		default:
			return false
		}
	}
	return about
}

var lengthOf = regexp.MustCompile(`(?i)^(?:characters?|digits?|letters?|bytes?|bits?|minutes?|hours?|days?)$`)

func inLabel(label, word string) bool {
	for _, p := range wordParts.FindAllString(label, -1) {
		if strings.EqualFold(p, word) {
			return true
		}
	}
	return false
}
