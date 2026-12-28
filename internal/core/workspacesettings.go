package core

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/provasign/prism/v2/internal/boundary"
	"github.com/provasign/prism/v2/internal/linkserver"
)

// A call is often written against a setting: "${ORDERS_URL}/orders". When
// the repository that makes it does not say where that is, another one may:
// the deployment's, which gives ORDERS_URL its value. The server holds both,
// each under the setting's name, and they are put together here, where the
// question is asked.
//
// A setting's name alone is weak: a hundred services read API_URL. So a
// value from another repository counts only when it is given to the caller
// (its workload is named as the caller is), or when the setting is named
// after the service it leads to.

const maxSettingsAsked = 1000

type settingResolver struct {
	define definer
	seen   map[string][]boundary.Setting
}

func newSettingResolver(define definer) *settingResolver {
	return &settingResolver{define: define, seen: map[string][]boundary.Setting{}}
}

// values are what the uploaded repositories give a setting. File names the
// repository too.
func (s *settingResolver) values(name string) []boundary.Setting {
	if got, ok := s.seen[name]; ok {
		return got
	}
	var out []boundary.Setting
	for _, r := range s.define(boundary.SettingKey(name)).Repos {
		for _, d := range r.Defs {
			if d.Kind != "setting" || d.Setting == nil {
				continue
			}
			x := boundary.Setting{Name: linkserver.CleanName(d.Name, 256), Host: linkserver.CleanName(d.Setting.Host, 256), Path: linkserver.CleanName(boundary.MaskPath(d.Setting.Host, d.Setting.Path), 512),
				Workload: linkserver.CleanName(d.Setting.Workload, 256), Via: linkserver.CleanName(d.Via, 64), File: linkserver.CleanName(r.Repo, 256) + ":" + linkserver.CleanName(d.File, 1024), Line: d.Line}
			out = append(out, x)
		}
	}
	// What the organisation's own map says is what holds.
	var mapped []boundary.Setting
	for _, x := range out {
		if x.Via == boundary.ServiceMapVia {
			mapped = append(mapped, x)
		}
	}
	if len(mapped) > 0 {
		out = mapped
	}
	s.seen[name] = out
	return out
}

// mapDefs are what a service map says under a key, with where it says it.
func (s *settingResolver) mapDefs(key string) (defs []linkserver.Def, at []string) {
	for _, r := range s.define(key).Repos {
		for _, d := range r.Defs {
			if d.Kind == "map" {
				defs = append(defs, d)
				at = append(at, linkserver.CleanName(r.Repo, 256)+":"+linkserver.CleanName(d.File, 1024)+":"+strconv.Itoa(d.Line))
			}
		}
	}
	return defs, at
}

// hostService is the service a map says a public host is.
func (s *settingResolver) hostService(host string) (service, at string, ok bool) {
	if _, public := boundary.PublicHost(host); !public {
		return "", "", false
	}
	if defs, where := s.mapDefs(boundary.MapHostKey(host)); len(defs) > 0 {
		return strings.ToLower(linkserver.CleanName(defs[0].Service, 256)), where[0], true
	}
	return "", "", false
}

// repoService is the service a map says a repository is.
func (s *settingResolver) repoService(repo string) string {
	if defs, _ := s.mapDefs(boundary.MapRepoKey(repo)); len(defs) == 1 {
		return strings.ToLower(linkserver.CleanName(defs[0].Service, 256))
	}
	return ""
}

// external reports whether a map says a host is somebody else's, and where.
func (s *settingResolver) external(target string) (at string, ok bool) {
	host, public := boundary.PublicHost(strings.ToLower(target))
	if !public {
		return "", false
	}
	defs, where := s.mapDefs(boundary.MapExternalKey)
	for i, d := range defs {
		pattern := strings.ToLower(d.Name)
		if rest, any := strings.CutPrefix(pattern, "*"); pattern == host || any && strings.HasPrefix(rest, ".") && strings.HasSuffix(host, rest) {
			return where[i], true
		}
	}
	return "", false
}

// outside is the note of a call to a host that is somebody else's.
func outside(host, at string) string {
	return "outside the organisation: " + linkserver.CleanName(host, 256) + ", as " + at + " says"
}

// otherNames are the keys of the other names a map gives a queue, a topic
// or a table.
func (s *settingResolver) otherNames(key string) []string {
	var out []string
	if boundary.IsMessageKey(key) || boundary.IsTableKey(key) {
		defs, _ := s.mapDefs(boundary.MapNameKey(key))
		for _, d := range defs {
			out = append(out, linkserver.CleanName(d.Service, 1024))
		}
	}
	return out
}

// defineNamed asks who declares a queue, a topic or a table under any of
// its names; each answer is given the key asked for.
func defineNamed(ctx context.Context, server, key string) (linkserver.DefineAnswer, error) {
	ans, err := linkserver.AskDefine(ctx, server, key)
	if err != nil {
		return ans, err
	}
	var also error
	for _, k := range newSettingResolver(cachedDefine(ctx, server, &also)).otherNames(key) {
		more, err := linkserver.AskDefine(ctx, server, k)
		if err != nil {
			return ans, err
		}
		for _, r := range more.Repos {
			for i := range r.Defs {
				r.Defs[i].Key = key
			}
			ans.Repos = append(ans.Repos, r)
		}
	}
	return ans, also
}

// consumersNamed is defineNamed for those who use it.
func consumersNamed(ctx context.Context, server, key string) (linkserver.ConsumersResponse, error) {
	var also error
	keys := append([]string{key}, newSettingResolver(cachedDefine(ctx, server, &also)).otherNames(key)...)
	resp, err := linkserver.AskConsumers(ctx, server, linkserver.ConsumersRequest{Keys: keys})
	if err == nil {
		err = also
	}
	renameSites(resp.Repos, key, keys[1:])
	return resp, err
}

func renameSites(repos []linkserver.RepoSites, key string, others []string) {
	for _, r := range repos {
		for i := range r.Sites {
			if slices.Contains(others, r.Sites[i].Key) {
				r.Sites[i].Key = key
			}
		}
	}
}

var settingTarget = regexp.MustCompile(`^\$\{([^{}]+)\}$`)

var serviceEnd = regexp.MustCompile(`-(?:service|svc|api|app|server)$`)

// callerNames are what a workload that runs the calling code may be called.
func callerNames(repo, file string) []string {
	names := append([]string{strings.ToLower(repo[strings.LastIndexByte(repo, '/')+1:])}, boundary.CallerNames(file)...)
	for _, n := range names {
		if short := serviceEnd.ReplaceAllString(n, ""); short != n {
			names = append(names, short)
		}
	}
	return names
}

// address is where a call's setting leads.
func (s *settingResolver) address(repo, file, target string) (name string, a boundary.Address, ok bool) {
	m := settingTarget.FindStringSubmatch(strings.TrimSpace(target))
	if m == nil {
		return "", a, false
	}
	caller, find := s.valuesFor(repo, file)
	a, ok = boundary.AddressOf(m[1], caller, find)
	if !ok {
		a, ok = s.agreed(boundary.AddressesOf(m[1], caller, find))
	}
	if ok {
		if svc, at, mapped := s.hostService(a.Target); mapped {
			a.Target = svc
			if i := strings.LastIndexByte(at, ':'); i > 0 {
				a.From.File = at[:i]
				a.From.Line, _ = strconv.Atoi(at[i+1:])
			}
		}
	}
	return m[1], a, ok
}

// agreed is where the addresses a setting has in different environments
// lead, when that is one place: one service, hosts that are all somebody
// else's, or one host but for the environment in its name. It is
// production's, or the first that says.
func (s *settingResolver) agreed(all []boundary.Address) (boundary.Address, bool) {
	if len(all) < 2 {
		return boundary.Address{}, false
	}
	var first boundary.Address
	service, several, outside, same := "", false, 0, 0
	for _, a := range all {
		svc := strings.ToLower(boundary.ServiceName(a.Target))
		if svc == "" {
			svc, _, _ = s.hostService(a.Target)
		}
		if _, out := s.external(a.Target); out {
			outside++
		}
		if boundary.SameButForEnvironment(all[0].Target, a.Target) {
			same++
		}
		switch {
		case svc == "":
		case service == "":
			service, first = svc, a
		case service != svc:
			several = true
		}
	}
	switch {
	case same == len(all) && (service == "" || several):
		return all[0], true
	case several:
		return first, false
	case service != "":
		return first, outside == 0
	}
	return all[0], outside == len(all)
}

// places are the hosts a setting has in different environments, with where
// each is set, when they lead to different places.
func (s *settingResolver) places(repo, file, target string) string {
	m := settingTarget.FindStringSubmatch(strings.TrimSpace(target))
	if m == nil {
		return ""
	}
	caller, find := s.valuesFor(repo, file)
	all := boundary.AddressesOf(m[1], caller, find)
	if len(all) < 2 {
		return ""
	}
	var out []string
	for _, a := range all {
		out = append(out, linkserver.CleanName(a.Target, 256)+" ("+a.From.File+":"+strconv.Itoa(a.From.Line)+")")
	}
	return linkserver.CleanName(m[1], 256) + " leads to different places: " + strings.Join(out, ", ")
}

// hostKeys are the keys it takes to say whose the hosts of a setting are.
func (s *settingResolver) hostKeys(repo, file, target string) []string {
	m := settingTarget.FindStringSubmatch(strings.TrimSpace(target))
	if m == nil {
		return nil
	}
	caller, find := s.valuesFor(repo, file)
	var out []string
	for _, a := range boundary.AddressesOf(m[1], caller, find) {
		if host, public := boundary.PublicHost(a.Target); public {
			out = append(out, boundary.MapHostKey(host))
		}
	}
	return out
}

// valuesFor are the names a caller goes by, and the values that settings
// have for it.
func (s *settingResolver) valuesFor(repo, file string) (caller []string, find func(string) []boundary.Setting) {
	caller = callerNames(repo, file)
	is := map[string]bool{}
	for _, n := range caller {
		is[n] = true
	}
	group := repo[:strings.LastIndexByte(repo, '/')+1]
	return caller, func(n string) []boundary.Setting {
		var list, near, mine []boundary.Setting
		given := false // to the caller, or by the organisation's map
		for _, x := range s.values(n) {
			if short := serviceEnd.ReplaceAllString(x.Workload, ""); is[short] && !is[x.Workload] {
				x.Workload = short
			}
			if is[x.Workload] || x.Via == boundary.ServiceMapVia {
				given = true
			} else if strings.HasPrefix(x.File, repo+":") {
				mine = append(mine, x)
				continue
			} else if !namedAfter(x) {
				continue
			}
			list = append(list, x)
			if group != "" && strings.HasPrefix(x.File, group) {
				near = append(near, x)
			}
		}
		// The caller's own files, one for each environment, say more than a
		// setting of that name elsewhere.
		if !given && len(mine) > 0 {
			return mine
		}
		// Two systems may each have a "frontend": the one beside the caller
		// is meant.
		if len(near) > 0 {
			return near
		}
		return list
	}
}

// namedAfter reports whether a setting is named after the service it leads
// to: ORDERS_URL of orders-service.
func namedAfter(x boundary.Setting) bool {
	svc := boundary.SettingName(serviceEnd.ReplaceAllString(boundary.ServiceOfHost(x.Host), ""))
	return len(svc) >= 4 && strings.Contains(boundary.SettingName(x.Name), svc)
}

// keysTo are the keys of the calls made through a setting that leads to a
// service.
//
// more is how many further settings lead to it than are asked about.
func (s *settingResolver) keysTo(service string) (keys []string, more int) {
	keys = s.allKeysTo(service)
	if more = len(keys) - maxSettingsAsked; more > 0 {
		return keys[:maxSettingsAsked], more
	}
	return keys, 0
}

func (s *settingResolver) allKeysTo(service string) []string {
	if service == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range s.define(boundary.SettingToKey(service)).Repos {
		for _, d := range r.Defs {
			name, _, _ := strings.Cut(d.Name, " ")
			if key := boundary.CallBySettingKey(name); d.Kind == "setting" && !seen[key] {
				seen[key] = true
				out = append(out, key)
			}
		}
	}
	hosts, _ := s.mapDefs(boundary.MapServiceKey(service))
	for _, d := range hosts {
		host := linkserver.CleanName(d.Name, 256)
		out = append(out, boundary.CallByHostKey(host))
		// The settings that lead to the host lead to the service.
		for _, r := range s.define(boundary.SettingToKey(host)).Repos {
			for _, x := range r.Defs {
				if key := boundary.CallBySettingKey(x.Name); x.Kind == "setting" && !seen[key] {
					seen[key] = true
					out = append(out, key)
				}
			}
		}
	}
	return out
}

// settle gives the calls of one repository that go through a setting the
// service it leads to: what matches them then sees a call that names it.
func (s *settingResolver) settle(repo string, sites []linkserver.Site) []linkserver.Site {
	out := make([]linkserver.Site, 0, len(sites))
	for _, st := range sites {
		through := strings.HasPrefix(st.Key, "httpset:") || strings.HasPrefix(st.Key, "httphost:")
		if !through && !strings.HasPrefix(st.Key, "http:") {
			out = append(out, st)
			continue
		}
		name, a, ok := s.address(repo, st.File, st.Target)
		if svc, at, mapped := s.hostService(st.Target); mapped {
			if through {
				st.Key = boundary.ServiceKey(svc)
			}
			st.Setting, st.SetIn, st.Target = st.Target, at, svc
			out = append(out, st)
			continue
		}
		if !ok {
			if !through { // nothing says where it goes: matched by its path, as before
				out = append(out, st)
			}
			continue
		}
		st.Target, st.Setting, st.SetIn = a.Target, name, a.From.File+":"+strconv.Itoa(a.From.Line)
		if through {
			st.Route = boundary.UnderPath(a.Path, st.Route)
			st.Key = boundary.ServiceKey(a.Target)
			if boundary.ServiceName(a.Target) != "" {
				out = append(out, st)
			}
			continue
		}
		if boundary.UnderPath(a.Path, st.Key) == st.Key {
			out = append(out, st)
		}
	}
	return out
}
