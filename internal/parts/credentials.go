package parts

import (
	"bytes"
	"regexp"
	"strings"
)

// The rules in this file read a value together with the name or the call it
// is bound to. Names that always mean a password accept any value that could
// be one. Names with other common meanings (a parser's token, a test's pass)
// need a value that looks generated or chosen as a secret.
const (
	passwordName = `(?:password|passwd|passphrase|passcode|pwd|(?:db|user|usr|admin|root|login|smtp|mail|ftp|ssh|redis|mysql|pg|postgres|mongo|rabbit|ldap|proxy|default|test)[_-]?pass)`
	secretName   = `(?:api[-_]?key|secret(?:[-_]?(?:key|access[-_]?key))?|token|private[-_]?key|access[-_]?key|client[-_]?secret|account[-_]?key|shared[-_]?access[-_]?key|signing[-_]?key|encryption[-_]?key)`
	// A short name must be a whole word of its identifier: dbPass, WS-PW and
	// pass, never bypass, compass or passed.
	shortName = `(?:(?:\b|[_0-9])(?:pass|pw|PASS|PW)|[a-z0-9](?:Pass|Pw|PW))`

	// What may stand between a name and its value: the end of a quoted or
	// indexed key, array bounds, a declared type, property accessors.
	declared = `\\?["'\x60]?[ \t]*\]?(?:[ \t]*\[[\w \t]*\]){0,2}(?:[ \t]*:[ \t]*[\w.<>?&'!\[\] \t]{1,60}?)?(?:[ \t]*\{[^{}\r\n]{0,60}\})?`
	bound    = `[ \t]*(?:={1,3}|:=|=>|:)[ \t\r\n]*`
	// A literal in any of the usual spellings. Its contents are the value.
	quoted = `\\?[rRuUbBfFlL@$]{0,2}(?:"""|'''|["'\x60])([^"'\x60\r\n]+)["'\x60]`
)

type credentialRule struct {
	match *regexp.Regexp
	// any accepts ordinary words as the value.
	any bool
}

var credentialRules = []credentialRule{
	// password = "…", let password: String? = "…", const PW: &'static str = "…",
	// char password[] = "…", string Password { get; } = "…"
	{regexp.MustCompile(`(?i)` + passwordName + declared + bound + quoted), true},
	{regexp.MustCompile(`(?i)` + secretName + declared + bound + quoted), false},
	{regexp.MustCompile(shortName + declared + bound + quoted), false},
	// #define DB_PASSWORD "…", password "…" (Gradle)
	{regexp.MustCompile(`(?i)(?:` + passwordName + `|` + secretName + `)[ \t]+` + quoted), false},
	// define('DB_PASSWORD', '…'), entry("db.password", "…")
	{regexp.MustCompile(`(?i)(?:` + passwordName + `|` + secretName + `)["'\x60][ \t]*,[ \t\r\n]*` + quoted), false},
	// 01 WS-PASSWORD PIC X(8) VALUE '…'.
	{regexp.MustCompile(`(?i)(?:` + passwordName + `|` + secretName + `|\bpw)[ \t]+(?:pic|picture)\b[^"'\r\n]*?\bvalue[ \t]+(?:is[ \t]+)?` + quoted), false},
	// "host=db password=…" and "Server=db;Password=…;"
	{regexp.MustCompile(`(?i)["'\x60][^"'\x60\r\n]*?\b(?:password|passwd|pwd|pass|account[-_]?key|shared[-_]?access[-_]?key)[ \t]*=[ \t]*([^\s;,"'\x60&()]+)`), false},
	// An environment or properties line, also inside a longer string.
	{regexp.MustCompile(`(?im)^[ \t]*(?:export[ \t]+)?[\w.-]*(?:` + passwordName + `|` + secretName + `|[_.-]pass|[_.-]pw)[ \t]?[=:][ \t]?([^\s;,"'\x60()\[\]]+)[ \t]*\r?$`), false},
}

// Calls which take a password by position. The arguments run to the end of
// the line, or of the call when its parentheses balance before.
var credentialCall = regexp.MustCompile(`(?i)(?:\b(?:UsernamePasswordCredentials|PasswordCredentials|PasswordAuthentication|NetworkCredential|HTTPBasicAuth|HTTPDigestAuth|BasicAuth|SetBasicAuth|BasicCredentials|BasicAWSCredentials|PlainAuth|getConnection|mysqli|mysqli_connect|mysql_connect|pg_connect|PDO|login|signin|authenticate)[ \t]*|\bCredentials\.basic|\bauth["']?[ \t]*[:=][ \t]*)[(\[]([^\r\n]*(?:\r?\n[^\r\n]*){0,4})`)
var anyQuoted = regexp.MustCompile(`"([^"\r\n]*)"|'([^'\r\n]*)'|` + "`([^`\r\n]*)`")

// A connection string that names its user carries a real password even when
// the password is an ordinary word.
var connectionUser = regexp.MustCompile(`(?i)\b(?:user|username|user id|uid)[ \t]*=`)
var connectionValue = credentialRules[6].match

// Every rule needs one of these words, in any case.
var credentialWords = [][]byte{
	[]byte("pass"), []byte("pw"), []byte("secret"), []byte("token"), []byte("key"),
	[]byte("auth"), []byte("credential"), []byte("getconnection"), []byte("mysqli"), []byte("mysql_connect"),
	[]byte("pg_connect"), []byte("pdo"), []byte("login"), []byte("signin"),
}

// boundCredential looks at the lines around each credential word. Most text
// has none, and matching every rule against it costs more than parsing it.
func boundCredential(data []byte) bool {
	lower := bytes.ToLower(data)
	if len(lower) != len(data) {
		lower = data // a letter changed width; the rules ignore case anyway
	}
	marked := map[int]bool{}
	for _, word := range credentialWords {
		for at := 0; ; {
			i := bytes.Index(lower[at:], word)
			if i < 0 {
				break
			}
			start := bytes.LastIndexByte(data[:at+i], '\n') + 1
			marked[start] = true
			next := bytes.IndexByte(data[at+i:], '\n')
			if next < 0 {
				break
			}
			at += i + next + 1
		}
	}
	for start := range marked {
		// A value may follow its name on a later line, as call arguments do.
		end := start
		for range 5 {
			next := bytes.IndexByte(data[end:], '\n')
			if next < 0 {
				end = len(data)
				break
			}
			end += next + 1
		}
		if text := data[start:end]; bytes.ContainsAny(text, "\"'`=:") && credentialIn(text) {
			return true
		}
	}
	return false
}

func credentialIn(data []byte) bool {
	for _, rule := range credentialRules {
		for _, hit := range rule.match.FindAllSubmatchIndex(data, -1) {
			value := strings.TrimSuffix(string(data[hit[2]:hit[3]]), `\`)
			if generatedValue(value) || rule.any && plainValue(value) {
				return true
			}
			if rule.match == connectionValue && plainValue(value) && connectionUser.Match(sourceLine(data, hit[2])) {
				return true
			}
		}
	}
	for _, hit := range credentialCall.FindAllSubmatch(data, -1) {
		for i, arg := range anyQuoted.FindAllSubmatch(callArguments(hit[1]), -1) {
			// The first literal is a user, a host or a URL.
			if i > 0 && generatedValue(string(bytes.Join(arg[1:], nil))) {
				return true
			}
		}
	}
	return false
}

// callArguments cuts text after the parenthesis which closes the call.
func callArguments(text []byte) []byte {
	depth, quote := 1, byte(0)
	for i, c := range text {
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			if depth--; depth == 0 {
				return text[:i]
			}
		}
	}
	return text
}

// plainValue reports whether a value could be a password at all: one word
// which is not a template, a reference, a path or a mask.
func plainValue(v string) bool {
	if len(v) < 4 || strings.ContainsAny(v, " \t<>{}\\") || strings.Contains(v, "://") || strings.Contains(v, "$(") {
		return false
	}
	switch v[0] {
	case '$', '%', ':', '?', '/', '.', '-', '#', '&', '@':
		return false
	}
	if environmentName.MatchString(v) {
		return false
	}
	if v[len(v)-1] == '@' {
		return false // the user part of an address
	}
	return strings.Trim(strings.ToLower(v), v[:1]+"x*.") != ""
}

// generatedValue asks for more: letters together with digits or with the
// marks people add to passwords.
func generatedValue(v string) bool {
	if len(v) < 6 || !plainValue(v) {
		return false
	}
	var letter, digit, mark bool
	for _, c := range v {
		switch {
		case c >= '0' && c <= '9':
			digit = true
		case strings.ContainsRune("!@#$%^&*+~", c):
			mark = true
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			letter = true
		case c > 127:
			return false
		}
	}
	return letter && (digit || mark)
}

// A configuration file often names a secret without holding it: a reference
// to the environment or to the CI system, a permission, or a call in an
// example. None of these is the value.
var (
	assignedKey     = regexp.MustCompile(sensitiveKey)
	reference       = regexp.MustCompile(`^["'\x60]?(?:\$\{|\$\(|\$[A-Za-z_]|\{\{|%[A-Za-z_]+%|<[A-Za-z])`)
	permission      = regexp.MustCompile(`^(?:write|read|none)[ \t]*(?:#[^\r\n]*)?(?:\r?\n|$)`)
	expression      = regexp.MustCompile(`^[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*\(`)
	environmentName = regexp.MustCompile(`^[A-Z]+(?:_[A-Z]+)*_(?:TOKEN|KEY|SECRET|PASSWORD|PASSWD|PWD|PASS)$`)
)

func assignedValue(data []byte) bool {
	for _, hit := range assignment.FindAllIndex(data, -1) {
		text := data[hit[0]:hit[1]]
		key := assignedKey.FindIndex(text)
		// Skip the operator and blanks to where the value starts.
		at := hit[0] + key[1]
		for at < len(data) && strings.IndexByte("\"'`:=> \t\r\n", data[at]) >= 0 {
			at++
		}
		value := data[at:]
		name := bytes.ToLower(text[:key[1]])
		if at > hit[0]+key[1] && !valueFollows(data, hit[0], name, data[hit[0]+key[1]:at], value) {
			continue
		}
		if reference.Match(value) || expression.Match(value) || permission.Match(value) && bytes.HasSuffix(name, []byte("token")) {
			continue
		}
		return true
	}
	return false
}

var (
	typeName   = regexp.MustCompile(`^(?:string|str|number|int|bool|boolean|null|nil|none|undefined|true|false)\b[^\w.-]*(?:\r?\n|$)`)
	nestedKey  = regexp.MustCompile(`^([\w.-]+):(?:[ \t\r\n]|$)`)
	scopedName = regexp.MustCompile(`@[\w.-]+/[\w.-]*$`)
	authScheme = regexp.MustCompile(`(?i)^(?:bearer|basic|token|digest|sharedkey)[ \t]+`)
	inserted   = regexp.MustCompile(`\$?\{[^{}\r\n]*\}`)
	longRun    = regexp.MustCompile(`[A-Za-z0-9+/=_-]{6,}`)
)

// valueFollows weeds out key-like text in configuration and documents which
// binds no value: a type, an opened object, a package name, the public half
// of a .NET assembly name.
func valueFollows(data []byte, start int, name, operator, value []byte) bool {
	line := data[bytes.LastIndexByte(data[:start], '\n')+1 : start]
	switch {
	case typeName.Match(value),
		len(value) > 0 && value[0] == '{' && (len(value) == 1 || value[1] == '\n' || value[1] == '\r' || value[1] == '}'),
		scopedName.Match(line),
		string(name) == "token" && bytes.HasSuffix(bytes.ToLower(line), []byte("publickey")),
		string(name) == "token" && bytes.Equal(operator, []byte("> ")):
		return false
	}
	if bytes.IndexByte(operator, '\n') >= 0 {
		// password: followed by the keys of a nested map.
		nested := nestedKey.FindSubmatch(value)
		return nested == nil || string(nested[1]) == "value" || string(nested[1]) == "default"
	}
	return true
}

func lastQuoted(text []byte) string {
	all := anyQuoted.FindAllSubmatch(text, -1)
	if len(all) == 0 {
		return ""
	}
	return string(bytes.Join(all[len(all)-1][1:], nil))
}

// filledAtRuntime reports a template such as `Bearer ${token}` whose fixed
// part is too short to be a secret.
func filledAtRuntime(v string) bool {
	v = authScheme.ReplaceAllString(v, "")
	rest := inserted.ReplaceAllString(v, " ")
	return rest != v && !longRun.MatchString(rest)
}

// ordinaryLiteral recognizes matches of the literal rule which hold no
// value: the quote that ends a label, the name of an environment variable,
// one or two characters, and a parser's own functions.
func ordinaryLiteral(data []byte, start, end int) bool {
	open := end - 1
	for open > start && strings.IndexByte("\"'`", data[open]) < 0 {
		open--
	}
	quote := data[open]
	value, _, closed := bytes.Cut(data[open+1:], []byte{quote})
	if quote != '\'' && data[open-1] != '\\' {
		line := bytes.LastIndexByte(data[:start], '\n') + 1
		before := data[line:open]
		if (bytes.Count(before, []byte{quote})-bytes.Count(before, []byte{'\\', quote}))%2 == 1 {
			return true
		}
	}
	if !closed || bytes.IndexByte(value, '\n') >= 0 {
		return false
	}
	key := assignedKey.FindIndex(data[start:end])
	name := strings.ToLower(string(data[start : start+key[1]]))
	if len(value) < 3 || environmentName.Match(value) || filledAtRuntime(string(value)) || bytes.HasSuffix(value, []byte("...")) {
		return true
	}
	if strings.HasPrefix(name, "pass") || name == "pwd" {
		return false
	}
	// Selectors, and the words of a parser or a log format. An issued token
	// has no blanks, braces or leading underscore.
	if value[0] == '.' || value[0] == '#' || name == "token" && (value[0] == '_' || bytes.ContainsAny(authScheme.ReplaceAll(value, nil), " {}<>()")) {
		return true
	}
	// secret_key="secret-key" names the setting again.
	plain := strings.NewReplacer("-", "", "_", "", " ", "")
	if plain.Replace(strings.ToLower(string(value))) == plain.Replace(name) {
		return true
	}
	called := bytes.HasPrefix(bytes.TrimLeft(data[start+key[1]:end], " \t"), []byte("("))
	return name == "token" && called && !generatedValue(string(value))
}
