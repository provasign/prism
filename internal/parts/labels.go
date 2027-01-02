package parts

import (
	"regexp"
	"strings"
)

// Literals that name something, in source code: an import or an API key
// ("kubernetes.io/service-account-token"), a file of the system, a mask.
var labelLiteral = regexp.MustCompile("([\"'`])(?:" +
	`[a-z][a-z0-9-]*(?:\.[a-z][a-z0-9-]*)+(?:/(?:v[0-9]{1,2}(?:(?:alpha|beta)[0-9]{1,2})?|[a-z]+(?:[-_.][a-z]+)*))+` +
	`|(?:/[a-z]+(?:[-_.][a-z]+)*){2,}` +
	`|(?i:\[?redacted\]?)` +
	")([\"'`])")

// name = "value", where the value may be the name again in another spelling.
var assignedLabel = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)([ \t]*(?:string[ \t]*)?:?=[ \t]*)"([a-z]+(?:[-_.][a-z]+)*)"`)

var credentialWord = regexp.MustCompile(`pass|pw|secret|token|key|cred|auth`)
var labelName = regexp.MustCompile(`flag|field|param|header|env|attr|label|column|option|name|arg`)

// withoutLabels empties the literals that cannot be credentials: constants
// for the names of settings and fields look just like passwords otherwise
// (SSHAuthPrivateKey = "ssh-privatekey").
func withoutLabels(data []byte) []byte {
	data = labelLiteral.ReplaceAll(data, []byte("$1$2"))
	return assignedLabel.ReplaceAllFunc(data, func(hit []byte) []byte {
		m := assignedLabel.FindSubmatch(hit)
		name := strings.ReplaceAll(strings.ToLower(string(m[1])), "_", "")
		words := strings.FieldsFunc(string(m[3]), func(c rune) bool { return c < 'a' || c > 'z' })
		// adminPassword = "admin" repeats its name and is a password.
		if !credentialWord.Match(m[3]) || len(words) == 1 && !labelName.MatchString(name) {
			return hit
		}
		for _, word := range words {
			if !strings.Contains(name, word) {
				return hit
			}
		}
		return []byte(string(m[1]) + string(m[2]) + `""`)
	})
}
