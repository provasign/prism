package boundary

import (
	"regexp"
	"strings"
)

// Some addresses are a credential: whoever has the URL of a webhook
// (https://hooks.example.com/services/T01/B02/aBcD1234…) may post to it, and
// the secret is in the path. It is of no use for finding a route, where it
// would be a parameter, and is recorded as one.

var (
	pathToken = regexp.MustCompile(`^[\w@%+=.~!$:-]{16,}$`)
	// scheme, user, host, path, query
	urlInText = regexp.MustCompile("(?i)\\b([a-z][a-z0-9+.-]*://)([^\\s/\"'`<>|\\\\?#]*@)?([\\w.-]+(?::\\d+)?)?(/[^\\s\"'`<>|\\\\?#)]*)?(\\?[^\\s\"'`<>|\\\\)]*)?")
	hookNamed = regexp.MustCompile(`(?i)(?:^|[^a-z])hooks?(?:$|[^a-z])|webhook`)
)

// MaskPath puts {} in place of each segment of a URL's path that may be a
// secret: a long one of letters and digits mixed, and of a webhook's URL
// every one with a digit.
func MaskPath(host, path string) string {
	if len(path) < 8 {
		return path
	}
	hook := hookNamed.MatchString(host) || hookNamed.MatchString(path)
	segs := strings.Split(path, "/")
	for i, s := range segs {
		digits, letters := 0, 0
		for _, c := range s {
			switch {
			case c >= '0' && c <= '9':
				digits++
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
				letters++
			}
		}
		if strings.ContainsAny(s, "{}") || len(s) < 16 && hookNamed.MatchString(s) {
			continue
		}
		if hook && digits > 0 && len(s) >= 6 || digits >= 4 && letters >= 4 && pathToken.MatchString(s) || digits >= 16 && len(s) == digits {
			segs[i] = "{}"
		}
	}
	return strings.Join(segs, "/")
}

// MaskKey is MaskPath for the key of a call to a host.
func MaskKey(host, key string) string {
	if _, public := PublicHost(host); !public || !strings.HasPrefix(key, "http:") {
		return key
	}
	method, path, ok := strings.Cut(key, " ")
	if !ok {
		return key
	}
	return method + " " + MaskPath(host, path)
}

// MaskURLs blanks what may be a credential in every URL of a line of text:
// the user name and password, the secrets in the path (MaskPath), and the
// values of the query (?api_key=...), those filled in when the code runs
// excepted.
func MaskURLs(text string) string {
	if !strings.Contains(text, "://") {
		return text
	}
	return urlInText.ReplaceAllStringFunc(text, func(u string) string {
		m := urlInText.FindStringSubmatch(u)
		scheme, user, host, path, query := m[1], m[2], m[3], m[4], m[5]
		if user != "" && (strings.Contains(user, ":") || !strings.Contains(strings.ToLower(scheme), "ssh")) {
			user = "" // "git@" of an ssh address is no secret
		}
		return scheme + user + host + MaskPath(host, path) + maskQuery(query)
	})
}

func maskQuery(q string) string {
	if q == "" {
		return ""
	}
	parts := strings.Split(q[1:], "&")
	for i, p := range parts {
		if name, value, ok := strings.Cut(p, "="); ok && value != "" && !strings.ContainsAny(value, "{}$%") {
			parts[i] = name + "={}"
		}
	}
	return "?" + strings.Join(parts, "&")
}

var (
	secretName = `[\w.-]*(?:password|passwd|pwd|passphrase|secret|token|credential|api[_-]?key|private[_-]?key|access[_-]?key)[\w.-]*`
	// password = "x", "token": 'x', setSecret("x"), .header("X-Api-Key", "x")
	secretValue = regexp.MustCompile("(?i)(" + secretName + "[\"'`]?\\s*(?::=|=>|[:=,(])\\s*[bBfFrRuU@$]{0,2})(\"[^\"]+\"|'[^']+'|`[^`]+`)")
	literal     = regexp.MustCompile("\"(?:[^\"\\\\]|\\\\.)+\"|'(?:[^'\\\\]|\\\\.)+'|`[^`]+`")
	// cryptoLibrary: packages whose calls take a key or a password.
	cryptoLibrary = regexp.MustCompile(`(?i)crypto|cipher|hmac|hashlib|bcrypt|scrypt|argon|pbkdf|jwt|jsonwebtoken|jose|nacl|sodium|fernet|passlib|javax?\.security|keyvault|secrets?manager`)
)

// MaskSecrets blanks the string given to something named as a secret
// (password = "...", withToken("...")) in a line of source.
func MaskSecrets(text string) string {
	return secretValue.ReplaceAllStringFunc(text, func(s string) string {
		m := secretValue.FindStringSubmatch(s)
		if v := m[2][1 : len(m[2])-1]; strings.ContainsAny(v, "{}$") || strings.Contains(v, "://") {
			return s // a reference (${DB_PASSWORD}), or a URL, which has its own rule
		}
		return m[1] + m[2][:1] + "…" + m[2][len(m[2])-1:]
	})
}

// MaskCryptoCall blanks every string of a line that uses a cryptography
// library: which of them is the key, only the library knows.
func MaskCryptoCall(key, text string) string {
	if !cryptoLibrary.MatchString(key) {
		return text
	}
	return literal.ReplaceAllStringFunc(text, func(s string) string { return s[:1] + "…" + s[len(s)-1:] })
}
