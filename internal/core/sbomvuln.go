package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	versions "deps.dev/util/semver"
	"golang.org/x/mod/semver"
)

// Asking for vulnerabilities. By default nothing leaves the machine and an
// SBOM says nothing about vulnerabilities. With SBOMOptions.Vulnerabilities
// each listed package version is looked up at OSV (osv.dev), the public
// vulnerability database Google runs, which gathers the GitHub Advisory
// Database, the Go, Rust, Python and other ecosystems' own databases.
// What is sent is each package's package URL: its ecosystem, name and
// version, nothing else. Never asked about: a package the repository
// builds from a directory, an npm package its lockfile takes from a
// registry other than the public one, a Go module GOPRIVATE covers, a
// package with no version, and an ecosystem OSV does not index.

const (
	osvAPI          = "https://api.osv.dev"
	osvBatch        = 500
	osvWorkers      = 8
	osvTimeout      = 30 * time.Second
	osvSource       = "OSV (api.osv.dev)"
	osvVulnPage     = "https://osv.dev/vulnerability/"
	osvMaxFollowups = 50
)

// osvEcosystems: the ecosystems whose package URLs OSV answers for.
var osvEcosystems = map[string]string{"npm": "npm", "go": "Go", "maven": "Maven", "pypi": "PyPI", "cargo": "crates.io", "nuget": "NuGet",
	"composer": "Packagist", "swift": "SwiftURL"}

// SBOMVulnerability is one known vulnerability of listed package versions.
type SBOMVulnerability struct {
	ID      string   `json:"id"`
	Aliases []string `json:"aliases,omitempty"` // the CVE, other databases' ids
	Summary string   `json:"summary,omitempty"`
	// Severity: critical, high, medium or low as the database rates it;
	// "unknown" when it gives only a vector or nothing.
	Severity  string            `json:"severity"`
	Vector    string            `json:"vector,omitempty"` // CVSS
	Published string            `json:"published,omitempty"`
	Modified  string            `json:"modified,omitempty"`
	Affects   []SBOMVulnAffects `json:"affects"`
}

// SBOMVulnAffects is a listed component a vulnerability affects.
type SBOMVulnAffects struct {
	Ref string `json:"ref"`
	// Fixed: the versions the database says fix it for this package.
	Fixed []string `json:"fixed,omitempty"`
}

// SBOMVulnLookup says what a vulnerability lookup covered.
type SBOMVulnLookup struct {
	Source string `json:"source"`
	At     string `json:"at"`
	Asked  int    `json:"asked"`
	// NotAsked: packages left out, by reason.
	NotAsked map[string]int `json:"notAsked,omitempty"`
	// Failed: what the lookup could not do; the list is then partial.
	Failed string `json:"failed,omitempty"`
}

// notAskedText is "3 built from a directory, 1 without a version".
func (l *SBOMVulnLookup) notAskedText() string {
	keys := make([]string, 0, len(l.NotAsked))
	for k := range l.NotAsked {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%d %s", l.NotAsked[k], k))
	}
	return strings.Join(parts, ", ")
}

// goPrivate reports whether GOPRIVATE, GONOPROXY or GONOSUMDB names the
// module: its path is the organisation's own, not to be sent anywhere.
func goPrivate(module string) bool {
	// Respect go env -w without starting a tool in the checkout. Take the
	// union with the process environment to avoid dropping an exclusion.
	persisted := map[string]string{}
	file := os.Getenv("GOENV")
	if file == "" {
		if dir, err := os.UserConfigDir(); err == nil {
			file = filepath.Join(dir, "go", "env")
		}
	}
	if file != "" && file != "off" {
		data, err := os.ReadFile(file)
		if err != nil && !os.IsNotExist(err) {
			return true
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			k, v, _ := strings.Cut(line, "=")
			persisted[k] = v
		}
	}
	for _, env := range []string{"GOPRIVATE", "GONOPROXY", "GONOSUMDB"} {
		for _, glob := range strings.Split(os.Getenv(env)+","+persisted[env], ",") {
			glob = strings.TrimSpace(glob)
			if glob == "" {
				continue
			}
			// A pattern matches a path prefix, element by element.
			n := strings.Count(glob, "/") + 1
			parts := strings.SplitN(module, "/", n+1)
			if len(parts) < n {
				continue
			}
			if ok, _ := path.Match(glob, strings.Join(parts[:n], "/")); ok {
				return true
			}
		}
	}
	return false
}

// lookupVulnerabilities asks OSV about every component it may ask about.
// The list is never nil: empty means none known for what was asked.
func lookupVulnerabilities(ctx context.Context, lr *licenseReader, api string, comps []*SBOMComponent, now time.Time) ([]SBOMVulnerability, *SBOMVulnLookup) {
	if api == "" {
		api = osvAPI
	}
	api = strings.TrimSuffix(api, "/")
	look := &SBOMVulnLookup{Source: osvSource, At: now.UTC().Format(time.RFC3339)}
	ask := osvAskable(lr, comps, look)
	out := []SBOMVulnerability{}
	if len(ask) == 0 {
		return out, look
	}
	look.Asked = len(ask)
	client := &http.Client{Timeout: osvTimeout}
	var mu sync.Mutex
	fail := func(err error) {
		mu.Lock()
		if look.Failed == "" {
			look.Failed = "the lookup did not finish, so the list is partial (" + err.Error() + ")"
		}
		mu.Unlock()
	}
	affected := osvQuery(ctx, client, api, ask, fail)
	ids := make([]string, 0, len(affected))
	for id := range affected {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	details := osvDetails(ctx, client, api, ids, fail)
	for i, id := range ids {
		d := details[i]
		if d != nil && d.Withdrawn != "" {
			continue // the database took it back
		}
		v := SBOMVulnerability{ID: id, Severity: "unknown"}
		if d != nil {
			v.Aliases, v.Summary, v.Published, v.Modified = d.Aliases, d.Summary, d.Published, d.Modified
			v.Severity, v.Vector = d.rating()
		}
		seen := map[string]bool{}
		for _, c := range affected[id] {
			if seen[c.Ref] {
				continue
			}
			seen[c.Ref] = true
			a := SBOMVulnAffects{Ref: c.Ref}
			if d != nil {
				a.Fixed = d.fixedFor(c)
			}
			v.Affects = append(v.Affects, a)
		}
		out = append(out, v)
	}
	out = mergeAliases(out)
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := severityRank[out[i].Severity], severityRank[out[j].Severity]; a != b {
			return a < b
		}
		return out[i].ID < out[j].ID
	})
	return out, look
}

// osvAskable is the components that may be asked about, by reference;
// the rest are counted in look by the reason they are left out.
func osvAskable(lr *licenseReader, comps []*SBOMComponent, look *SBOMVulnLookup) []*SBOMComponent {
	not := map[string]int{}
	var ask []*SBOMComponent
	for _, c := range comps {
		switch {
		case c.Local:
			not["built from a directory"]++
		case c.Version == "" || !strings.HasPrefix(c.Ref, "pkg:"):
			not["without a version"]++
		case c.POMOnly:
			not["with no artifact (a Maven platform or BOM)"]++
		case osvEcosystems[c.Ecosystem] == "":
			not["in an ecosystem OSV does not index ("+c.Ecosystem+")"]++
		case c.Ecosystem == "npm" && lr.privateNPM(c):
			not["with private or unknown npm origin"]++
		case c.Ecosystem == "go" && goPrivate(c.Name):
			not["private Go modules"]++
		default:
			ask = append(ask, c)
		}
	}
	if len(not) > 0 {
		look.NotAsked = not
	}
	sort.Slice(ask, func(i, j int) bool { return ask[i].Ref < ask[j].Ref })
	return ask
}

type osvQueryItem struct {
	Package   map[string]string `json:"package"`
	PageToken string            `json:"page_token,omitempty"`
}

type osvAnswer struct {
	Results []struct {
		Vulns []struct {
			ID string `json:"id"`
		} `json:"vulns"`
		NextPageToken string `json:"next_page_token"`
	} `json:"results"`
}

func osvPost(ctx context.Context, client *http.Client, api string, qs []osvQueryItem) (osvAnswer, error) {
	var a osvAnswer
	body, _ := json.Marshal(map[string]any{"queries": qs})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"/v1/querybatch", bytes.NewReader(body))
	if err != nil {
		return a, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return a, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return a, fmt.Errorf("OSV answered %s", resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&a); err != nil {
		return a, err
	}
	if len(a.Results) != len(qs) {
		return a, fmt.Errorf("OSV answered %d of %d queries", len(a.Results), len(qs))
	}
	return a, nil
}

// osvQuery asks, in batches, which vulnerabilities each component has:
// vulnerability id -> the components. A package with many answers in
// pages, which are followed.
func osvQuery(ctx context.Context, client *http.Client, api string, ask []*SBOMComponent, fail func(error)) map[string][]*SBOMComponent {
	affected := map[string][]*SBOMComponent{}
	followups := 0
	for start := 0; start < len(ask); start += osvBatch {
		batch := ask[start:min(start+osvBatch, len(ask))]
		qs := make([]osvQueryItem, len(batch))
		for i, c := range batch {
			qs[i] = osvQueryItem{Package: map[string]string{"purl": c.Ref}}
		}
		for len(qs) > 0 {
			a, err := osvPost(ctx, client, api, qs)
			if err != nil {
				fail(err)
				return affected
			}
			var nextQ []osvQueryItem
			var nextC []*SBOMComponent
			for i, r := range a.Results {
				for _, v := range r.Vulns {
					affected[v.ID] = append(affected[v.ID], batch[i])
				}
				if r.NextPageToken != "" {
					nextQ = append(nextQ, osvQueryItem{Package: qs[i].Package, PageToken: r.NextPageToken})
					nextC = append(nextC, batch[i])
				}
			}
			qs, batch = nextQ, nextC
			if followups++; followups > osvMaxFollowups && len(qs) > 0 {
				fail(fmt.Errorf("too many pages of results"))
				return affected
			}
		}
	}
	return affected
}

// osvDetails reads each vulnerability's record; nil where it failed.
func osvDetails(ctx context.Context, client *http.Client, api string, ids []string, fail func(error)) []*osvVuln {
	details := make([]*osvVuln, len(ids))
	var wg sync.WaitGroup
	next := make(chan int)
	for w := 0; w < osvWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				v, err := osvDetail(ctx, client, api, ids[i])
				if err != nil {
					fail(err)
				}
				details[i] = v
			}
		}()
	}
	for i := range ids {
		next <- i
	}
	close(next)
	wg.Wait()
	return details
}

// mergeAliases folds records that are one vulnerability under several
// databases' identifiers (a GHSA record and the Go database's record of
// the same CVE) into one: the record with a stated severity, a GitHub
// advisory before others, keeps its id; the rest become its aliases.
func mergeAliases(vs []SBOMVulnerability) []SBOMVulnerability {
	parent := make([]int, len(vs))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		if parent[i] != i {
			parent[i] = find(parent[i])
		}
		return parent[i]
	}
	byName := map[string]int{} // an id or alias -> a record that carries it
	for i, v := range vs {
		for _, n := range append([]string{v.ID}, v.Aliases...) {
			if j, ok := byName[n]; ok {
				parent[find(i)] = find(j)
			} else {
				byName[n] = i
			}
		}
	}
	better := func(a, b SBOMVulnerability) bool {
		if ra, rb := severityRank[a.Severity], severityRank[b.Severity]; (ra == 4) != (rb == 4) {
			return ra != 4
		}
		if ga, gb := strings.HasPrefix(a.ID, "GHSA-"), strings.HasPrefix(b.ID, "GHSA-"); ga != gb {
			return ga
		}
		return a.ID < b.ID
	}
	groups := map[int][]int{}
	var order []int
	for i := range vs {
		r := find(i)
		if _, ok := groups[r]; !ok {
			order = append(order, r)
		}
		groups[r] = append(groups[r], i)
	}
	out := make([]SBOMVulnerability, 0, len(order))
	for _, r := range order {
		best := groups[r][0]
		for _, i := range groups[r][1:] {
			if better(vs[i], vs[best]) {
				best = i
			}
		}
		v := vs[best]
		fixed := map[string][]string{}
		var refs, names []string
		for _, i := range groups[r] {
			names = append(append(names, vs[i].ID), vs[i].Aliases...)
			for _, a := range vs[i].Affects {
				if _, ok := fixed[a.Ref]; !ok {
					refs = append(refs, a.Ref)
					fixed[a.Ref] = nil
				}
				for _, f := range a.Fixed {
					fixed[a.Ref] = appendUnique(fixed[a.Ref], f)
				}
			}
			if v.Vector == "" {
				v.Vector = vs[i].Vector
			}
			if v.Summary == "" {
				v.Summary = vs[i].Summary
			}
		}
		v.Aliases = nil
		for _, n := range names {
			if n != v.ID {
				v.Aliases = appendUnique(v.Aliases, n)
			}
		}
		sort.Strings(refs)
		v.Affects = nil
		for _, ref := range refs {
			v.Affects = append(v.Affects, SBOMVulnAffects{Ref: ref, Fixed: fixed[ref]})
		}
		out = append(out, v)
	}
	return out
}

var severityRank = map[string]int{"critical": 0, "high": 1, "medium": 2, "low": 3, "unknown": 4}

// osvVuln is the part of an OSV record (ossf.github.io/osv-schema) read.
type osvVuln struct {
	ID        string   `json:"id"`
	Summary   string   `json:"summary"`
	Details   string   `json:"details"`
	Aliases   []string `json:"aliases"`
	Published string   `json:"published"`
	Modified  string   `json:"modified"`
	Withdrawn string   `json:"withdrawn"`
	Severity  []struct {
		Type  string `json:"type"`
		Score string `json:"score"`
	} `json:"severity"`
	DatabaseSpecific struct {
		Severity string `json:"severity"`
	} `json:"database_specific"`
	Affected []struct {
		Package struct {
			Name      string `json:"name"`
			Ecosystem string `json:"ecosystem"`
			PURL      string `json:"purl"`
		} `json:"package"`
		Ranges []osvRange `json:"ranges"`
	} `json:"affected"`
}

type osvRange struct {
	Type   string `json:"type"`
	Events []struct {
		Introduced   string `json:"introduced"`
		LastAffected string `json:"last_affected"`
		Limit        string `json:"limit"`
		Fixed        string `json:"fixed"`
	} `json:"events"`
}

func osvDetail(ctx context.Context, client *http.Client, api, id string) (*osvVuln, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api+"/v1/vulns/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OSV answered %s for %s", resp.Status, id)
	}
	var v osvVuln
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&v); err != nil {
		return nil, err
	}
	if v.Summary == "" {
		// The first line of the details, for a record with no summary.
		v.Summary, _, _ = strings.Cut(strings.TrimSpace(v.Details), "\n")
		if len(v.Summary) > 200 {
			v.Summary = v.Summary[:200]
		}
	}
	return &v, nil
}

// rating is the severity the database states in words (the GitHub
// Advisory Database's LOW, MODERATE, HIGH, CRITICAL) and its CVSS vector,
// the newest version given. A vector alone is not turned into a word here.
func (v *osvVuln) rating() (severity, vector string) {
	severity = "unknown"
	switch strings.ToUpper(v.DatabaseSpecific.Severity) {
	case "CRITICAL":
		severity = "critical"
	case "HIGH":
		severity = "high"
	case "MODERATE", "MEDIUM":
		severity = "medium"
	case "LOW":
		severity = "low"
	}
	best := ""
	for _, s := range v.Severity {
		if strings.HasPrefix(s.Type, "CVSS") && s.Type > best && strings.HasPrefix(s.Score, "CVSS:") {
			best, vector = s.Type, s.Score
		}
	}
	return severity, vector
}

// An OSV ECOSYSTEM range uses the package manager's version ordering.
// SEMVER ranges use the same strict acceptance rules across ecosystems.
var osvVersionSystem = map[string]versions.System{
	"Maven": versions.Maven, "NuGet": versions.NuGet,
	"PyPI": versions.PyPI, "Packagist": versions.Composer,
}

// Composer's stability names are case insensitive. Passing RC1 straight to
// a lexical prerelease comparison would place it before beta1. Normalize
// known prereleases to ordered numeric identifiers. Skip branch aliases and
// patch suffixes that the generic parser would order before the release.
var composerRelease = regexp.MustCompile(`^v?([0-9]+(?:\.[0-9]+){0,3})(?:[-._]?(dev|alpha|a|beta|b|rc|stable)[.-]?([0-9]*))?(?:\+[a-z0-9.-]+)?$`)

func composerComparable(s string) string {
	m := composerRelease.FindStringSubmatch(strings.ToLower(s))
	if m == nil {
		return ""
	}
	if m[2] == "" || m[2] == "stable" {
		return m[1]
	}
	rank := map[string]string{"dev": "0", "a": "1", "alpha": "1", "b": "2", "beta": "2", "rc": "3"}
	n := strings.TrimLeft(m[3], "0")
	if n == "" {
		n = "0"
	}
	return m[1] + "-" + rank[m[2]] + "." + n
}

func (r osvRange) fix(eco, installed string) string {
	var system versions.System
	switch r.Type {
	case "SEMVER":
		system = versions.DefaultSystem
	case "ECOSYSTEM":
		var ok bool
		if system, ok = osvVersionSystem[eco]; !ok {
			return ""
		}
	default:
		return ""
	}
	parse := func(s string) *versions.Version {
		if r.Type == "SEMVER" {
			s = strings.TrimPrefix(semver.Canonical("v"+strings.TrimPrefix(s, "v")), "v")
		} else if system == versions.Composer {
			s = composerComparable(s)
		}
		if s == "" || strings.ContainsAny(s, "*<>=, \t\n") {
			return nil
		}
		v, err := system.Parse(s)
		if err != nil || v.IsWildcard() {
			return nil
		}
		return v
	}
	current := parse(installed)
	if current == nil {
		return ""
	}
	// OSV events need not arrive in version order. Never sort the shared
	// advisory in place. "0" is a sentinel for the beginning of history.
	type boundary struct {
		version *versions.Version
		fixed   string
	}
	var events []boundary
	active := len(r.Events) == 1 && r.Events[0].Fixed != ""
	for _, e := range r.Events {
		// A last affected version or a limit is not a fix. Withhold
		// advice on ambiguous or malformed ranges.
		if e.LastAffected != "" || e.Limit != "" || (e.Fixed == "") == (e.Introduced == "") {
			return ""
		}
		if e.Introduced == "0" {
			active = true
			continue
		}
		version := e.Introduced
		if e.Fixed != "" {
			version = e.Fixed
		}
		v := parse(version)
		if v == nil {
			return ""
		}
		events = append(events, boundary{v, e.Fixed})
	}
	sort.Slice(events, func(i, j int) bool { return events[i].version.Compare(events[j].version) < 0 })
	for i, e := range events {
		if i+1 < len(events) && e.version.Compare(events[i+1].version) == 0 {
			return ""
		}
		if e.version.Compare(current) > 0 {
			if active {
				return e.fixed
			}
			return ""
		}
		active = e.fixed == ""
	}
	return ""
}

func osvIdentity(eco, name string) string {
	switch eco {
	case "PyPI":
		return pyNameSeparator.ReplaceAllString(strings.ToLower(name), "-")
	case "NuGet", "Packagist":
		return strings.ToLower(name)
	}
	return name
}

// fixedFor only recommends fixes for the affected interval containing c.
func (v *osvVuln) fixedFor(c *SBOMComponent) []string {
	eco := osvEcosystems[c.Ecosystem]
	if eco == "" || c.Version == "" {
		return nil
	}
	base, _, _ := strings.Cut(c.Ref, "@")
	var out []string
	for _, a := range v.Affected {
		if a.Package.Ecosystem != eco || osvIdentity(eco, a.Package.Name) != osvIdentity(eco, depsDevName(c)) {
			continue
		}
		if a.Package.PURL != "" && osvIdentity(eco, a.Package.PURL) != osvIdentity(eco, base) {
			continue
		}
		for _, r := range a.Ranges {
			if fix := r.fix(eco, c.Version); fix != "" {
				out = appendUnique(out, fix)
			}
		}
	}
	return out
}

// cdxMethod is CycloneDX's name for a CVSS vector's version.
func cdxMethod(vector string) string {
	switch {
	case strings.HasPrefix(vector, "CVSS:4"):
		return "CVSSv4"
	case strings.HasPrefix(vector, "CVSS:3.1"):
		return "CVSSv31"
	case strings.HasPrefix(vector, "CVSS:3"):
		return "CVSSv3"
	}
	return "other"
}

// aliasSource names the database an identifier belongs to.
func aliasSource(id string) string {
	switch p, _, _ := strings.Cut(id, "-"); p {
	case "CVE":
		return "NVD"
	case "GHSA":
		return "GitHub Advisories"
	case "GO":
		return "Go Vulnerability Database"
	case "RUSTSEC":
		return "RustSec"
	case "PYSEC":
		return "PyPI Advisory Database"
	default:
		return p
	}
}

// cdxVulnerabilities writes the report's vulnerabilities as CycloneDX's.
func cdxVulnerabilities(rep SBOMReport) []CDXVulnerability {
	out := []CDXVulnerability{}
	for _, v := range rep.Vulnerabilities {
		x := CDXVulnerability{ID: v.ID, Source: &CDXVulnSource{Name: "OSV", URL: osvVulnPage + v.ID}, Description: v.Summary,
			Published: v.Published, Updated: v.Modified}
		for _, a := range v.Aliases {
			x.References = append(x.References, CDXVulnReference{ID: a, Source: CDXVulnSource{Name: aliasSource(a)}})
		}
		r := CDXVulnRating{Source: &CDXVulnSource{Name: "OSV"}, Severity: v.Severity, Vector: v.Vector}
		if v.Vector != "" {
			r.Method = cdxMethod(v.Vector)
		}
		x.Ratings = []CDXVulnRating{r}
		var fixes []string
		for _, a := range v.Affects {
			x.Affects = append(x.Affects, CDXVulnAffects{Ref: a.Ref})
			if len(a.Fixed) > 0 {
				name, _, _ := strings.Cut(a.Ref, "@")
				fixes = append(fixes, name+": fixed in "+strings.Join(a.Fixed, ", "))
			}
		}
		x.Recommendation = strings.Join(fixes, "; ")
		out = append(out, x)
	}
	return out
}

// vulnLookupProps says, in the document, what the lookup covered.
func vulnLookupProps(l *SBOMVulnLookup) []CDXProperty {
	text := fmt.Sprintf("%s, asked %s about %d package(s)", l.Source, l.At, l.Asked)
	props := []CDXProperty{{Name: "prism:vulnerabilities:lookup", Value: text}}
	if n := l.notAskedText(); n != "" {
		props = append(props, CDXProperty{Name: "prism:vulnerabilities:not-asked", Value: n})
	}
	if l.Failed != "" {
		props = append(props, CDXProperty{Name: "prism:vulnerabilities:incomplete", Value: l.Failed})
	}
	return props
}

// VulnLookupText says what a lookup covered, in a sentence.
func VulnLookupText(l *SBOMVulnLookup) string {
	text := fmt.Sprintf("Asked %s about %d package(s) at %s", l.Source, l.Asked, l.At)
	if n := l.notAskedText(); n != "" {
		text += "; not asked about: " + n
	}
	if l.Failed != "" {
		text += "; " + l.Failed
	}
	return text
}

// formatVulnerabilities is the text report's vulnerability section.
func formatVulnerabilities(rep SBOMReport) string {
	l := rep.VulnerabilityLookup
	if l == nil {
		return ""
	}
	var b strings.Builder
	hit := map[string]bool{}
	for _, v := range rep.Vulnerabilities {
		for _, a := range v.Affects {
			hit[a.Ref] = true
		}
	}
	fmt.Fprintf(&b, "vulnerabilities: %d known, in %d of %d package(s) asked about (%s, %s)", len(rep.Vulnerabilities), len(hit), l.Asked, l.Source, l.At)
	if n := l.notAskedText(); n != "" {
		fmt.Fprintf(&b, "; not asked about: %s", n)
	}
	if l.Failed != "" {
		fmt.Fprintf(&b, "; %s", l.Failed)
	}
	b.WriteString("\n")
	for _, v := range rep.Vulnerabilities {
		id := v.ID
		for _, a := range v.Aliases {
			if strings.HasPrefix(a, "CVE-") {
				id += " (" + a + ")"
				break
			}
		}
		var where []string
		for _, a := range v.Affects {
			w := strings.TrimPrefix(a.Ref, "pkg:")
			if len(a.Fixed) > 0 {
				w += " fixed in " + strings.Join(a.Fixed, ", ")
			}
			where = append(where, w)
		}
		fmt.Fprintf(&b, "  %-8s %-38s %s\n           %s\n", v.Severity, id, strings.Join(where, "; "), v.Summary)
	}
	return b.String()
}
