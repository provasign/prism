package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Asking for licenses. By default a license comes only from this machine.
// With SBOMOptions.FetchLicenses, a package whose license is not here is
// looked up at deps.dev, Google's public index of open-source packages:
// one request per package, carrying its ecosystem, name and version and
// nothing else. A package the repository builds from a directory, and an
// npm package its lockfile takes from a registry other than the public
// one, is never asked about.

// depsDevAPI is the service asked; depsDevSystems its names for the
// ecosystems it indexes.
const depsDevAPI = "https://api.deps.dev"

var depsDevSystems = map[string]string{"npm": "NPM", "go": "GO", "maven": "MAVEN", "pypi": "PYPI", "cargo": "CARGO",
	"nuget": "NUGET"}

// publicNPMRegistries: the hosts whose packages are public.
var publicNPMRegistries = map[string]bool{"registry.npmjs.org": true, "registry.yarnpkg.com": true}

const (
	licenseFetchWorkers = 8
	licenseFetchTimeout = 15 * time.Second
	licenseSourceNote   = "license: from deps.dev, not from this machine"
)

// fetchLicenses fills in the licenses of the components that have none,
// and returns what it could not: "" when every one asked was answered.
func fetchLicenses(ctx context.Context, lr *licenseReader, api string, comps []*SBOMComponent) string {
	if api == "" {
		api = depsDevAPI
	}
	var ask []*SBOMComponent
	for _, c := range comps {
		system := depsDevSystems[c.Ecosystem]
		if system == "" || len(c.Licenses) > 0 || c.Local || c.Version == "" || c.POMOnly {
			continue
		}
		if c.Ecosystem == "npm" && lr.privateNPM(c) {
			c.Notes = appendUnique(c.Notes, "license: the lockfile takes the package from a registry that is not the public one; not looked up")
			continue
		}
		ask = append(ask, c)
	}
	if len(ask) == 0 {
		return ""
	}
	sort.Slice(ask, func(i, j int) bool { return ask[i].Ref < ask[j].Ref })
	client := &http.Client{Timeout: licenseFetchTimeout}
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		failures int
		firstErr string
		down     bool // the service did not answer: stop asking
	)
	next := make(chan *SBOMComponent)
	for w := 0; w < licenseFetchWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range next {
				mu.Lock()
				skip := down
				mu.Unlock()
				if skip {
					continue
				}
				licenses, found, err := depsDevLicenses(ctx, client, api, c)
				mu.Lock()
				switch {
				case err != nil:
					failures++
					if firstErr == "" {
						firstErr = err.Error()
					}
					if failures >= 3 {
						down = true
					}
				case !found:
					c.Notes = appendUnique(c.Notes, "license: deps.dev does not know this version")
				case len(licenses) == 0:
					c.Notes = appendUnique(c.Notes, "license: deps.dev states none for this version")
				default:
					c.Licenses = licenses
					c.Notes = licenseNotes(c.Notes, licenseSourceNote)
				}
				mu.Unlock()
			}
		}()
	}
	for _, c := range ask {
		next <- c
	}
	close(next)
	wg.Wait()
	if failures > 0 {
		return fmt.Sprintf("license lookup failed for some packages (%s)", firstErr)
	}
	return ""
}

// licenseNotes replaces a component's notes about a missing license with
// one saying where the license came from.
func licenseNotes(notes []string, source string) []string {
	var out []string
	for _, n := range notes {
		if !strings.HasPrefix(n, "license:") {
			out = append(out, n)
		}
	}
	return append(out, source)
}

// depsDevName is a component's name as deps.dev keys it.
func depsDevName(c *SBOMComponent) string {
	switch {
	case c.Ecosystem == "maven":
		return c.Group + ":" + c.Name
	case c.Group != "":
		return c.Group + "/" + c.Name
	}
	return c.Name
}

// depsDevLicenses asks for one package version's licenses. found is false
// when the service does not know the version.
func depsDevLicenses(ctx context.Context, client *http.Client, api string, c *SBOMComponent) (licenses []string, found bool, err error) {
	// Every character a name can hold that a path gives meaning to is
	// percent-encoded: "/", and the "@" and ":" PathEscape leaves.
	escape := func(s string) string {
		return strings.NewReplacer("@", "%40", ":", "%3A").Replace(url.PathEscape(s))
	}
	u := strings.TrimSuffix(api, "/") + "/v3/systems/" + depsDevSystems[c.Ecosystem] + "/packages/" +
		escape(depsDevName(c)) + "/versions/" + escape(c.Version)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", "prism-sbom")
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, false, nil
	case resp.StatusCode != http.StatusOK:
		return nil, false, fmt.Errorf("deps.dev answered %s", resp.Status)
	}
	var v struct {
		Licenses []string `json:"licenses"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, false, fmt.Errorf("deps.dev: %w", err)
	}
	for _, l := range v.Licenses {
		// "non-standard": a license text deps.dev could not name.
		if l = strings.TrimSpace(l); l != "" && !strings.EqualFold(l, "non-standard") && !strings.EqualFold(l, "unknown") {
			licenses = append(licenses, l)
		}
	}
	return licenses, true, nil
}

// privateNPM reports an npm component one of whose lockfile entries names
// a tarball on a host other than the public registry's.
func (lr *licenseReader) privateNPM(c *SBOMComponent) bool {
	name := depsDevName(c)
	for _, source := range c.Sources {
		paths := c.Paths
		if len(paths) == 0 {
			paths = []string{""}
		}
		for _, p := range paths {
			resolved := lr.caches.entry(lr, source, p, name, c.Version).resolved
			if resolved == "" {
				continue
			}
			if u, err := url.Parse(resolved); err != nil || !publicNPMRegistries[strings.ToLower(u.Hostname())] {
				return true
			}
		}
	}
	return false
}
