package core

import (
	"regexp"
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

const maxSettingsAsked = 40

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
			x := boundary.Setting{Name: linkserver.CleanName(d.Name, 256), Host: linkserver.CleanName(d.Setting.Host, 256), Path: linkserver.CleanName(d.Setting.Path, 512),
				Workload: linkserver.CleanName(d.Setting.Workload, 256), Via: linkserver.CleanName(d.Via, 64), File: linkserver.CleanName(r.Repo, 256) + ":" + linkserver.CleanName(d.File, 1024), Line: d.Line}
			out = append(out, x)
		}
	}
	s.seen[name] = out
	return out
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
	caller := callerNames(repo, file)
	is := map[string]bool{}
	for _, n := range caller {
		is[n] = true
	}
	group := repo[:strings.LastIndexByte(repo, '/')+1]
	a, ok = boundary.AddressOf(m[1], caller, func(n string) []boundary.Setting {
		var list, near []boundary.Setting
		for _, x := range s.values(n) {
			if short := serviceEnd.ReplaceAllString(x.Workload, ""); is[short] && !is[x.Workload] {
				x.Workload = short
			}
			if !is[x.Workload] && !namedAfter(x) {
				continue
			}
			list = append(list, x)
			if group != "" && strings.HasPrefix(x.File, group) {
				near = append(near, x)
			}
		}
		// Two systems may each have a "frontend": the one beside the caller
		// is meant.
		if len(near) > 0 {
			return near
		}
		return list
	})
	return m[1], a, ok
}

// namedAfter reports whether a setting is named after the service it leads
// to: ORDERS_URL of orders-service.
func namedAfter(x boundary.Setting) bool {
	svc := boundary.SettingName(serviceEnd.ReplaceAllString(boundary.ServiceOfHost(x.Host), ""))
	return len(svc) >= 4 && strings.Contains(boundary.SettingName(x.Name), svc)
}

// keysTo are the keys of the calls made through a setting that leads to a
// service.
func (s *settingResolver) keysTo(service string) []string {
	if service == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range s.define(boundary.SettingToKey(service)).Repos {
		for _, d := range r.Defs {
			name, _, _ := strings.Cut(d.Name, " ")
			if key := boundary.CallBySettingKey(name); d.Kind == "setting" && !seen[key] && len(out) < maxSettingsAsked {
				seen[key] = true
				out = append(out, key)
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
		through := strings.HasPrefix(st.Key, "httpset:")
		if !through && !strings.HasPrefix(st.Key, "http:") {
			out = append(out, st)
			continue
		}
		name, a, ok := s.address(repo, st.File, st.Target)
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
