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
	pathToken = regexp.MustCompile(`^[\w@%+=.~!$-]{16,}$`)
	urlInText = regexp.MustCompile("(?i)\\bhttps?://([\\w.-]+(?::\\d+)?)(/[^\\s\"'`<>|\\\\?#)]*)")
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

// MaskURLs is MaskPath for every URL in a line of text.
func MaskURLs(text string) string {
	if !strings.Contains(text, "://") {
		return text
	}
	return urlInText.ReplaceAllStringFunc(text, func(u string) string {
		m := urlInText.FindStringSubmatchIndex(u)
		return u[:m[4]] + MaskPath(u[m[2]:m[3]], u[m[4]:])
	})
}
