package parts

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/provasign/prism/v2/internal/policy"
	"github.com/provasign/prism/v2/internal/sensitive"
)

// Changes to the built-in screening rules require a new screening version.
// An old cache must never vouch for input under a different policy.
const screeningVersion = "screen-9"

type exclusions struct {
	settings *policy.Policy
	rules    []string
	id       string
}

// This in-memory set never enters a manifest, cache or CLI report.
func (v inventory) excludedSource(name string) bool {
	for name != "." && name != "/" && name != "" {
		if v.denied[name] {
			return true
		}
		name = path.Dir(name)
	}
	return false
}

// Headers and project configs in explicit native models may be outside
// Grove's ordinary source inventory. Apply the same privacy boundary.
func screenedInput(root *os.Root, name string) ([]byte, error) {
	rules, err := readExclusions(root)
	if err != nil {
		return nil, err
	}
	blocked := errors.New("compiler input excluded by screening policy")
	if !fs.ValidPath(name) || name == "." {
		return nil, blocked
	}
	rules.settings, err = policy.Of(root.Name())
	if err != nil || !policy.Along(root.Name(), name, untrackedSetting).Text(name) {
		return nil, blocked
	}
	for p := name; p != "."; p = path.Dir(p) {
		if rules.deny(p, p != name) {
			return nil, blocked
		}
		st, e := root.Lstat(p)
		if e != nil || st.Mode()&os.ModeSymlink != 0 {
			return nil, blocked
		}
	}
	b, err := content(root, name)
	if err != nil {
		return nil, err
	}
	if unsafeContent(name, b) {
		return nil, blocked
	}
	return b, nil
}

func readExclusions(root *os.Root) (exclusions, error) {
	var x exclusions
	const name = ".prismignore"
	st, err := root.Lstat(name)
	var data []byte
	if !errors.Is(err, fs.ErrNotExist) {
		if err != nil || !st.Mode().IsRegular() || st.Size() > 64<<10 {
			return x, errors.New("expected a regular .prismignore up to 64 KiB")
		}
		data, err = content(root, name)
		if err != nil || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return x, errors.New("cannot read .prismignore as UTF-8")
		}
		for line := range strings.SplitSeq(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			rule := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(line, "/"), "/"))
			// A trailing /** denies the directory itself. A leading **/
			// may match any directory depth, including zero.
			rule = strings.TrimSuffix(rule, "/**")
			if _, err := path.Match(rule, ""); err != nil || !fs.ValidPath(rule) || rule == "." || strings.HasPrefix(rule, "!") || strings.Contains(rule, "\\") || strings.Contains(strings.TrimPrefix(rule, "**/"), "**") {
				return x, errors.New("invalid .prismignore rule, use relative paths or filename globs")
			}
			x.rules = append(x.rules, rule)
		}
	}
	x.id = digest(append([]byte(screeningVersion+"\n"), data...))
	return x, nil
}

var privateName = regexp.MustCompile(`(?i)(^|[_.-])(secrets?|credentials?|passwords?|passwd|private[-_]?keys?|api[-_]?keys?|access[-_]?tokens?|service[-_]?accounts?|kubeconfig|id_rsa|id_dsa|id_ecdsa|id_ed25519|keychain|keystore|shadow|confidential|pii)([_.-]|$)`)

// deny judges a path by its name. Call it for each directory above a file too.
func (x exclusions) deny(rel string, dir bool) bool {
	if !x.settings.Text(rel) || knownToken.MatchString(rel) {
		return true
	}
	rel = strings.ToLower(rel)
	base := path.Base(rel)
	switch base {
	case "prism.yaml", "prism.yml", ".prismignore", ".aws", ".ssh", ".gnupg", ".kube", ".docker", ".azure", ".config", ".netrc", "_netrc", ".npmrc", ".pypirc", ".envrc", "auth.json", "gradle.properties", "local.properties", "settings.xml", "terraform.tfstate", "terraform.tfvars":
		return true
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasPrefix(base, ".env-") || !dir && privateFileName(rel) {
		return true
	}
	switch path.Ext(base) {
	case ".env", ".pem", ".key", ".pfx", ".p12", ".jks", ".kdbx", ".der", ".crt", ".cer", ".tfvars", ".tfstate", ".ovpn", ".asc", ".gpg", ".har", ".log", ".bak", ".dump":
		return true
	}
	for _, rule := range x.rules {
		candidate := rel
		glob, recursive := strings.CutPrefix(rule, "**/")
		if !strings.Contains(rule, "/") {
			candidate = base
		}
		for {
			if match, _ := path.Match(glob, candidate); match {
				return true
			}
			if !recursive {
				break
			}
			var more bool
			_, candidate, more = strings.Cut(candidate, "/")
			if !more {
				break
			}
		}
	}
	return false
}

// Reject the entire file before any parser, graph, text or compiler cache
// receives it. Never include a matching value or line in diagnostics.
var knownToken = regexp.MustCompile(`(AKIA|ASIA)[0-9A-Z]{16}|gh[pousr]_[0-9a-zA-Z_]{16,}|github_pat_[0-9a-zA-Z_]{16,}|glpat-[a-zA-Z0-9_-]{12,}|xox[baprs]-[a-zA-Z0-9-]{10,}|\bsk-(proj-|ant-)?[a-zA-Z0-9_-]{16,}|[rs]k_(live|test)_[a-zA-Z0-9]{12,}|AIza[a-zA-Z0-9_-]{30,}|eyJ[a-zA-Z0-9_-]{8,}\.[a-zA-Z0-9_-]{5,}\.[a-zA-Z0-9_-]{5,}|npm_[a-zA-Z0-9]{20,}` +
	`|hooks\.slack\.com/services/T[A-Z0-9]{6,}/B[A-Z0-9]{6,}/[a-zA-Z0-9]{16,}|discord(?:app)?\.com/api/webhooks/[0-9]{10,}/[a-zA-Z0-9_-]{30,}` +
	`|\bSG\.[a-zA-Z0-9_-]{16,}\.[a-zA-Z0-9_-]{16,}|\b(?:AccountKey|SharedAccessKey)=[a-zA-Z0-9+/]{40,}|\bhv[sb]\.[a-zA-Z0-9_-]{24,}|\bhf_[a-zA-Z0-9]{30,}` +
	`|\bGOCSPX-[a-zA-Z0-9_-]{20,}|\bya29\.[a-zA-Z0-9_-]{20,}|\bdop_v1_[a-f0-9]{40,}|\bshp(?:at|ca|pa|ss)_[a-fA-F0-9]{32}|\bpypi-AgE[a-zA-Z0-9_-]{30,}` +
	`|\bdapi[a-f0-9]{32}\b|\bwhsec_[a-zA-Z0-9+/]{24,}|\bATATT3[a-zA-Z0-9_=-]{30,}|\b[0-9]{8,10}:AA[a-zA-Z0-9_-]{32,}|AGE-SECRET-KEY-1[A-Z0-9]{50,}`)

const sensitiveKey = `(?i)(?:password|passwd|passphrase|pwd|api[-_ ]?key|secret(?:[-_ ]?(?:key|access[-_ ]?key))?|token|private[-_ ]?key|access[-_ ]?key(?:[-_ ]?id)?|authorization|client[-_ ]?secret|connectionstring|accountkey|ssn|social[-_ ]?security|credit[-_ ]?card|card[-_ ]?number|date[-_ ]?of[-_ ]?birth)`

var credentials = regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*(PRIVATE KEY|PGP PRIVATE KEY BLOCK)-----|\bbearer\s+[a-z0-9+/_.=~-]{8,}|\bbasic\s+[a-z0-9+/]{10,}={1,2}|://[^\s/@:]+:[^\s/@]+@|://:[^\s/@:$%{<][^\s/@]*@|\bkind:\s*["']?secret\b|\b[0-9]{3}-[0-9]{2}-[0-9]{4}\b`)
var assignment = regexp.MustCompile(sensitiveKey + `["'\x60\s]*(?:(?:=>|:?=|:)\s*["'\x60]?[^\s"'<,;}\x60]|>\s*[^<\s])`)

// In source, a variable like "token" often represents a parser token.
// Match literal values and explicit assignments in comments.
// Bind values to their source keys. An identifier in a list, an expression
// that reads an environment variable, or a rate-limit prefix is not a value.
var literal = regexp.MustCompile(sensitiveKey + `["'\x60 \t]*(?:=>|:?=|:|\()[ \t\r\n]*[rubf]{0,2}["'\x60][^"'\x60\r\n]`)
var typedLiteral = regexp.MustCompile(sensitiveKey + `[ \t]*:[ \t]*[a-z0-9_.<>]+[ \t]*=[ \t]*[rubf]{0,2}["'\x60][^"'\x60\r\n]`)
var headerLiteral = regexp.MustCompile(`(?i)\b(?:set|add|header|put)\s*\(\s*["'\x60](?:x-)?` + sensitiveKey + `["'\x60]\s*,\s*["'\x60][^"'\x60\r\n]+["'\x60]\s*[,)]`)
var commentKey = regexp.MustCompile(`(?im)(?://|/\*|#)[ \t]*` + sensitiveKey + `[ \t]*[:=][ \t]*(?:[^\s="':<\x60]{2,}[ \t]*(?:$|\*/)|["'\x60][^"'\x60\n])`)

// Setter APIs bind a key to a value even when the key is namespaced
// (DB_PASSWORD, db.password). Match a complete literal, not a prefix that
// the program concatenates with a runtime value.
var setterLiteral = regexp.MustCompile(`(?i)\b(?:setenv|setdefault|setproperty|set|put|string(?:var)?)\s*\(\s*["'\x60][\w.-]*` + sensitiveKey + `["'\x60]\s*,\s*["'\x60][^"'\x60\r\n]+["'\x60]\s*[,)]`)

// Match indexed writes and typed declarations only when the RHS starts
// with a literal. A look-up or assignment from an environment variable
// alone carries no credential.
var indexedLiteral = regexp.MustCompile(`(?i)\[\s*["'\x60][\w.-]*` + sensitiveKey + `["'\x60]\s*\]\s*(?::?=)\s*[rubf]{0,2}["'\x60][^"'\x60\r\n]`)
var goStringLiteral = regexp.MustCompile(sensitiveKey + `[ \t]+string[ \t]*=[ \t]*["\x60][^"\x60\r\n]`)
var loginLiteral = regexp.MustCompile(`(?i)\b(?:login|authenticate|signin)\s*\([^()\r\n]*\b(?:password|passwd|passphrase|pwd)\s*,\s*["'\x60][^"'\x60\r\n]+["'\x60]\s*[,)]`)

// A comma also binds adjacent arguments and array entries. Avoid treating
// lists of field names as secrets or every parser token as a password.
var adjacentLiteral = regexp.MustCompile(`(?i)\b(?:password|passwd|passphrase|pwd|api[-_ ]?key|secret[-_ ]?key|client[-_ ]?secret)["'\x60]?\s*,\s*["'\x60]([^"'\x60\r\n]+)["'\x60]\s*[,)}\]]`)

// Bare words here are frequently field names or prose. Require more
// evidence for ambiguous pairs than for a setter or explicit assignment.
var credentialValue = regexp.MustCompile(`[0-9+/!@$%&=]`)

// Require a real opening tag, not an arrow or comparison operator.
// Unquoted prose after a colon needs context beyond a single ordinary word.
const proseStart = `(?i)(?://|/\*|#|<[a-z][a-z0-9-]*(?:[ \t]+[^<>\r\n]*)?>)`
const passwordLabel = `\b(?:password|passwd|passphrase|pwd)[ \t]*`

var passwordProse = regexp.MustCompile(proseStart + `[^\r\n<>]*?` + passwordLabel + `(?:=[ \t]*[a-z]{8,}\b|:[ \t]*[a-z]{8,}(?:[ \t]*</|[ \t]+for[ \t]+(?:the[ \t]+)?(?:staging|production|dev|test)\b))`)
var ordinaryLabel = regexp.MustCompile(`(?i):[ \t]*[a-z]+[ \t]*(?:\*/)?$`)
var proseCredential = regexp.MustCompile(proseStart + `[^\r\n<>]*?\b(?:password|passwd|passphrase|pwd|api[-_ ]?key|secret[-_ ]?key|client[-_ ]?secret|token)[ \t]*[:=][ \t]*([^\s="':<\x60]{2,})`)

// JSON can be embedded as a raw literal or with escaped quotes.
var secretObject = regexp.MustCompile(`(?i)\\?["']kind\\?["']\s*:\s*\\?["']secret\\?["']`)

var pseudoVersion = regexp.MustCompile(`\bv[0-9]+\.[0-9]+\.[0-9]+-(?:[A-Za-z0-9.-]+\.)?[0-9]{14}-[a-f0-9]{12}\b`)
var cardNumber = regexp.MustCompile(`\b(?:[0-9][ -]?){12,18}[0-9]\b`)

func unsafeContent(name string, data []byte) bool {
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return true
	}
	near, tokens, digits := screenedText(data)
	return unsafeText(name, near, tokens, digits)
}

// unsafeText applies every rule to the lines that could match it.
func unsafeText(name string, near, tokens, digits [][]byte) bool {
	source := sourceCode(name)
	for _, text := range near {
		if source {
			text = withoutLabels(text)
		}
		if source && (sourceSecret(text) || typedLiteral.Match(text)) ||
			!source && (credentials.Match(text) || assignedValue(text)) || credentialIn(text) {
			return true
		}
	}
	for _, text := range tokens {
		for _, hit := range knownToken.FindAllIndex(text, -1) {
			// SSH security key algorithm names share the sk- prefix.
			if !source || !sshAlgorithm.Match(text[hit[0]:]) {
				return true
			}
		}
	}
	for _, text := range digits {
		if credentials.Match(text) && (!source || sourceSecret(text)) || paymentCard(name, text) {
			return true
		}
	}
	return false
}

func paymentCard(name string, data []byte) bool {
	// Module pseudo-versions contain a 14-digit timestamp. An incidental
	// checksum match in that field is not a payment card number.
	if path.Base(name) == "go.mod" || path.Base(name) == "go.sum" {
		data = pseudoVersion.ReplaceAll(data, nil)
	}
	for _, v := range cardNumber.FindAll(data, -1) {
		sum, doubled, nonzero := 0, false, false
		for i := len(v) - 1; i >= 0; i-- {
			if v[i] < '0' || v[i] > '9' {
				continue
			}
			n := int(v[i] - '0')
			nonzero = nonzero || n != 0
			if doubled {
				n *= 2
				if n > 9 {
					n -= 9
				}
			}
			sum += n
			doubled = !doubled
		}
		// Issuers number their cards from 2 to 6. Limits of integer types and
		// counting digits also pass the checksum now and then.
		if nonzero && sum%10 == 0 && v[0] >= '2' && v[0] <= '6' {
			return true
		}
	}
	return false
}

func searchableDocument(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".rst", ".properties", ".gradle", ".adoc", ".asciidoc", ".mdx":
		return true
	}
	return name == "go.mod" || name == "go.work" || name == "build.gradle.kts"
}

// For extra directories in a checkout (including untracked build inputs),
// Along covers settings on disk. Of additionally handles missing tracked
// settings and the policies of parent directories.
func untrackedSetting(string) bool { return false }

// Common authentication scheme prefixes are composed with a runtime
// value. A nonempty literal after the prefix is still screened.
var sshAlgorithm = regexp.MustCompile(`^sk-(?:ecdsa-sha2-nistp256|ssh-ed25519)@openssh[.]com`)
var dynamicHeader = regexp.MustCompile(`(?i)^authorization["'\x60 \t]*:[ \t]*["'\x60](?:Bearer|Basic|SharedKey) ["'\x60]\s*\+`)
var sourceKey = regexp.MustCompile(`(?i)^\s*kind:\s*["']?secret["']?\s*(?:#.*)?$`)
var userPrefix = regexp.MustCompile(`^[a-zA-Z0-9._-]+@["']`)
var docURL = regexp.MustCompile(`(?i)^://[a-z0-9_-]+:(?:password|token|passwd|secret)@$`)

func sourceSecret(data []byte) bool {
	for _, hit := range setterLiteral.FindAll(data, -1) {
		if !filledAtRuntime(lastQuoted(hit)) {
			return true
		}
	}
	if secretObject.Match(data) || indexedLiteral.Match(data) ||
		goStringLiteral.Match(data) || loginLiteral.Match(data) || passwordProse.Match(data) {
		return true
	}
	for _, re := range []*regexp.Regexp{adjacentLiteral, proseCredential} {
		for _, pair := range re.FindAllSubmatch(data, -1) {
			if credentialValue.Match(pair[1]) {
				return true
			}
		}
	}
	for _, hit := range credentials.FindAllIndex(data, -1) {
		value := data[hit[0]:hit[1]]
		lower := strings.ToLower(string(value))
		if strings.HasPrefix(lower, "kind:") {
			if sourceKey.Match(sourceLine(data, hit[0])) {
				return true
			}
			continue
		}
		if hit[1] < len(data) && data[hit[1]] == '>' && lower == "bearer credential" {
			continue
		}
		// "bearer authentication" is prose. A quote after the word makes it a value.
		if word, ok := strings.CutPrefix(lower, "bearer "); ok && strings.Trim(strings.TrimRight(word, "."), "abcdefghijklmnopqrstuvwxyz") == "" &&
			(hit[1] == len(data) || strings.IndexByte("\"'`", data[hit[1]]) < 0) {
			continue
		}
		if docURL.Match(value) && bytes.HasPrefix(bytes.TrimSpace(sourceLine(data, hit[0])), []byte("//")) {
			continue
		}
		return true
	}
	for _, re := range []*regexp.Regexp{literal, headerLiteral, commentKey} {
		for _, hit := range re.FindAllIndex(data, -1) {
			if re == commentKey && ordinaryLabel.Match(bytes.TrimSpace(data[hit[0]:hit[1]])) {
				continue
			}
			start := hit[0]
			if re == literal && ordinaryLiteral(data, start, hit[1]) {
				continue
			}
			if re == headerLiteral && filledAtRuntime(lastQuoted(data[start:hit[1]])) {
				continue
			}
			line := bytes.TrimSpace(sourceLine(data, start))
			if bytes.HasPrefix(line, []byte("//")) {
				// In prose, distinguish examples from actual commented-out assignments.
				if re == literal && bytes.Contains(data[start:hit[1]], []byte(" (")) {
					continue
				}
				if re == literal && bytes.Contains(data[start:hit[1]], []byte(": ")) && userPrefix.Match(data[hit[1]-1:]) {
					continue
				}
				if placeholder.Match(data[start:]) {
					continue
				}
			}
			if dynamicHeader.Match(data[start:]) {
				continue
			}
			// The quote in "token:" terminates a label, it does not open a value.
			if start > 0 && strings.ContainsRune("\"'\x60", rune(data[start-1])) && bytes.HasPrefix(data[hit[1]-2:], []byte{data[start-1], '+'}) {
				continue
			}
			return true
		}
	}
	return false
}

func sourceLine(data []byte, offset int) []byte {
	start := bytes.LastIndexByte(data[:offset], '\n') + 1
	line, _, _ := bytes.Cut(data[start:], []byte{'\n'})
	return line
}

// "sensitive" is also a common name for packages implementing policy.
// Keep the conservative path default for data files, including those below
// such a directory. Explicit holds always apply to source too.
var sensitiveName = regexp.MustCompile(`(?i)(^|[/_.-])sensitive([/_.-]|$)`)

// Source code is judged by what it contains, as on the laptop: secret.go and
// serviceaccount/types.go implement something. Only the names that the laptop
// calls sensitive too (credentials.py, secrets.go) are enough by themselves.
// Anything else is private when its name, or a directory above it, says so.
func privateFileName(rel string) bool {
	if ext := strings.ToLower(path.Ext(rel)); sourceCode(rel) && ext != ".html" && ext != ".htm" {
		return sensitive.ByDefault(rel)
	}
	for dir := range strings.SplitSeq(rel, "/") {
		if privateName.MatchString(dir) {
			return true
		}
	}
	return sensitiveName.MatchString(rel) && path.Ext(rel) != "" && !sourceCode(rel)
}

func sourceCode(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm", ".java", ".kt", ".kts", ".go", ".scala", ".swift", ".js", ".jsx", ".ts", ".tsx", ".py", ".rb", ".rs", ".c", ".cc", ".cpp", ".h", ".hpp", ".cs", ".php", ".m", ".mm":
		return true
	}
	return false
}

var placeholder = regexp.MustCompile(`(?i)^(?://\s*)?(?:header\s*\(\s*["'](?:x-)?|set)?` + sensitiveKey + `["']?\s*[:=(,]\s*["'](?:x|\.\.\.)["']`)
