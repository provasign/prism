package boundary

import (
	"regexp"
	"strings"
)

// serviceHost is a host name of a cluster: one label, or a Kubernetes
// service's longer names; with a port or without.
var serviceHost = regexp.MustCompile(`^[a-z][a-z0-9-]*(?:\.[a-z0-9-]+)*(?::\d+)?$`)

var localHost = regexp.MustCompile(`^(?:[a-z+]+://)?(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\]|host\.docker\.internal)(?:[:/]|$)`)

// localURL reports whether a URL is of the machine the code runs on. As
// the default of a setting it names no service: it is what a developer
// starts by hand.
func localURL(u string) bool { return localHost.MatchString(strings.ToLower(u)) }

// addressName is a name that holds an address.
var addressName = regexp.MustCompile(`(?i)(?:url|uri|addr|address|host|hostname|endpoint|base|server|gateway)$`)

var onlySetting = regexp.MustCompile(`^\$\{([^{}]+)\}`)

// settingName is the setting a URL starts with.
func settingName(url string) (string, bool) {
	m := onlySetting.FindStringSubmatch(url)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// SettingOf is the setting a call's target is, when it is one.
func SettingOf(target string) (string, bool) {
	name, ok := settingName(target)
	return name, ok && target == "${"+name+"}"
}

// settingAt is a setting whose default is url, as the start of a URL: its
// name, and the path the default has after the host.
func settingAt(name, url string) string {
	_, p := SplitURL(url)
	return "${" + name + "}" + strings.TrimRight(p, "/")
}

// SettingKey is the key of what a deployment gives a setting, SettingToKey
// of the settings that lead to a service, and CallBySettingKey of the calls
// made through one.
func SettingKey(name string) string       { return "setting:" + SettingName(name) }
func SettingToKey(service string) string  { return "settingto:" + strings.ToLower(service) }
func CallBySettingKey(name string) string { return "httpset:" + SettingName(name) }

// CallByHostKey is the key of the calls to a host that is no service's
// name, in whose place a service map can put one.
func CallByHostKey(host string) string { return "httphost:" + strings.ToLower(host) }

// PublicHost is the host a call's target is, when it is one that a service
// map could name.
func PublicHost(target string) (string, bool) {
	return target, strings.Contains(target, ".") && plainHost.MatchString(target) && ServiceName(target) == ""
}

// WrittenUnder is the path of a call with a setting's path before its own,
// each as written; the key gives its own when nothing else does.
func WrittenUnder(prefix, key, path string) string {
	if path == "" {
		_, path, _ = splitKey(key)
	}
	if prefix == "" {
		return path
	}
	return NormalPath(joinPath(prefix, path))
}

// UnderPath is a route's key with a path before its own.
func UnderPath(prefix, key string) string {
	method, path, ok := splitKey(key)
	if !ok || prefix == "" {
		return key
	}
	return Key(method, joinPath(prefix, path))
}
