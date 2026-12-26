package boundary

import (
	"fmt"
	"strings"
)

// What no file of a repository says, an organisation can: which service a
// public host is, which repository a service is in, which hosts are
// somebody else's, and which names are one queue. It is kept in one
// repository, reviewed there, and uploaded as every other:
//
//	# prism-services.yaml
//	services:
//	  orders:
//	    repository: git.example.org/shop/orders
//	    hosts: [orders.example.com]
//	    settings: [LEGACY_ORDER_HOST]     # or { ORDERS_API_URL: /orders/v1 }
//	external: [api.stripe.com, "*.atlassian.net"]
//	queues:
//	  PAYMENT.REQUEST: ["${payment.queue}", PAY_REQ]
//	tables:
//	  customer: [cust_master]
//
// A link server takes it only from the repository its operator names.

// ServiceMapFile is the file's name, at the root of its repository.
const ServiceMapFile = "prism-services.yaml"

// ServiceMapVia marks what a service map says.
const ServiceMapVia = "service-map"

// MapEntry is one thing a service map says.
type MapEntry struct {
	Key  string // see the MapKey functions
	Name string // what is mapped, as written
	To   string // the service, or for a name the key of another name of it
	Line int
}

// MapHostKey is the key of what a map says of a host; MapRepoKey of a
// repository; MapServiceKey of the hosts of a service; MapNameKey of the
// other names of a queue, a topic or a table.
func MapHostKey(host string) string       { return "maphost:" + strings.ToLower(host) }
func MapRepoKey(repo string) string       { return "maprepo:" + strings.ToLower(repo) }
func MapServiceKey(service string) string { return "mapsvc:" + strings.ToLower(service) }
func MapNameKey(key string) string        { return "mapname:" + key }

// MapExternalKey is the key of the hosts that are not the organisation's.
const MapExternalKey = "map:external"

// IsMapKey reports whether a key is of a service map.
func IsMapKey(key string) bool {
	for _, p := range []string{"maphost:", "maprepo:", "mapsvc:", "mapname:", "map:"} {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// ServiceMap reads a service map: what it says, the settings it gives an
// address, and what in it could not be read.
func ServiceMap(lines []string) (entries []MapEntry, settings []Setting, gaps []Gap) {
	bad := func(line int, format string, args ...any) {
		gaps = append(gaps, Gap{ServiceMapFile, line, "service map: " + fmt.Sprintf(format, args...)})
	}
	add := func(key, name, to string, line int) {
		entries = append(entries, MapEntry{Key: key, Name: name, To: to, Line: line})
	}
	for _, doc := range readYAML(lines) {
		for _, top := range doc.keys {
			section := doc.kids[confName(top)]
			switch confName(top) {
			case "services":
				for _, name := range section.keys {
					svc, n := strings.ToLower(name), section.kids[confName(name)]
					if ServiceName(svc) == "" {
						bad(n.line, "%q is no service name (letters, digits, - and _)", name)
						continue
					}
					for _, k := range n.keys {
						v := n.kids[confName(k)]
						if c := confName(k); (c == "setting" || c == "settings") && len(v.list) == 0 && len(v.keys) > 0 {
							// With the path the setting's address ends in.
							for _, setting := range v.keys {
								at := v.kids[confName(setting)]
								base := strings.TrimRight(strings.TrimSpace(at.text), "/")
								if base != "" && !strings.HasPrefix(base, "/") {
									bad(at.line, "%q of setting %s is no path (/orders/v1)", at.text, setting)
									continue
								}
								settings = append(settings, Setting{Name: setting, Host: svc, Path: base, Via: ServiceMapVia, File: ServiceMapFile, Line: at.line})
							}
							continue
						}
						for _, item := range v.items() {
							text := strings.TrimSpace(item.text)
							if text == "" {
								continue
							}
							switch confName(k) {
							case "repository":
								add(MapRepoKey(strings.TrimSuffix(text, ".git")), text, svc, item.line)
							case "host", "hosts":
								host := hostOf(strings.TrimSuffix(text[strings.Index(text, "://")+1:], "/"))
								host = strings.TrimPrefix(host, "//")
								if !plainHost.MatchString(host) {
									bad(item.line, "%q is no host name", text)
									continue
								}
								add(MapHostKey(host), host, svc, item.line)
								add(MapServiceKey(svc), host, svc, item.line)
							case "setting", "settings":
								settings = append(settings, Setting{Name: text, Host: svc, Via: ServiceMapVia, File: ServiceMapFile, Line: item.line})
							default:
								bad(item.line, "%q of service %s is not read (repository, hosts, settings)", k, name)
							}
						}
					}
				}
			case "external":
				for _, item := range section.items() {
					add(MapExternalKey, strings.ToLower(strings.TrimSpace(item.text)), "", item.line)
				}
			case "queues", "topics", "tables":
				key := TopicKey
				if confName(top) == "tables" {
					key = TableKey
				}
				for _, name := range section.keys {
					n := section.kids[confName(name)]
					names := []string{name}
					for _, item := range n.items() {
						names = append(names, strings.TrimSpace(item.text))
					}
					for _, a := range names {
						for _, b := range names {
							if a != b && a != "" && b != "" {
								add(MapNameKey(key(a)), b, key(b), n.line)
							}
						}
					}
				}
			default:
				bad(section.line, "%q is not read (services, external, queues, topics, tables)", top)
			}
		}
	}
	return entries, settings, gaps
}
