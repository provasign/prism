package sourceread

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// github reads a commit from GitHub, or from a GitHub Enterprise server.
// What is there and how large it is comes first (GraphQL, one request); a
// file is fetched, whole, when it may be shown.
type github struct {
	host, graph, rest string // rest and graph are addresses
	owner, name, sha  string
	token             string
	client            *http.Client
}

func (g *github) String() string { return g.host }

var (
	hostName = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?(?::\d{1,5})?$`)
	repoPart = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// Hosts reads PRISM_SOURCE_HOSTS: "github.com, git.example.org", or
// "work=github.com" where repositories have the name of an SSH alias.
func Hosts(list string) (map[string]string, error) {
	hosts := map[string]string{}
	for _, h := range strings.FieldsFunc(strings.ToLower(list), func(r rune) bool { return r == ',' || r == ' ' }) {
		name, at, ok := strings.Cut(h, "=")
		if !ok {
			at = name
		}
		if !hostName.MatchString(at) || !hostName.MatchString(name) {
			return nil, fmt.Errorf("PRISM_SOURCE_HOSTS: %q is not the name of a host", h)
		}
		hosts[name] = at
	}
	return hosts, nil
}

// openHost asks for no more than what the developer allowed on this machine:
// a name from a link server says which repository is meant, not where to send
// a credential.
func openHost(ctx context.Context, r Request, o Options) (place, error) {
	parts := strings.Split(r.Repo, "/")
	host := o.Hosts[strings.ToLower(parts[0])]
	if host == "" {
		return nil, fmt.Errorf("%w: no checkout on this machine has %s@%s, and %s is not in PRISM_SOURCE_HOSTS", ErrNotOn, r.Repo, r.SHA, parts[0])
	}
	if len(parts) != 3 || !repoPart.MatchString(parts[1]) || !repoPart.MatchString(parts[2]) || strings.Trim(parts[1], ".") == "" || strings.Trim(parts[2], ".") == "" {
		return nil, fmt.Errorf("%w: %s is not the name of a repository on GitHub, the one kind of host that is read from", ErrNotOn, r.Repo)
	}
	token := o.Token
	if token == nil {
		token = ownToken
	}
	g := &github{host: host, graph: "https://" + host + "/api/graphql", rest: "https://" + host + "/api/v3", owner: parts[1], name: parts[2], sha: r.SHA, token: token(ctx, host)}
	if host == "github.com" || strings.HasSuffix(host, ".ghe.com") {
		g.graph, g.rest = "https://api."+host+"/graphql", "https://api."+host
	}
	if g.token == "" {
		return nil, fmt.Errorf("%w: there is no access to %s on this machine (gh auth login, or GH_TOKEN)", ErrNoAccess, host)
	}
	c := http.Client{Timeout: 25 * time.Second}
	if o.Client != nil {
		c = *o.Client
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	g.client = &c
	return g, nil
}

// ownToken is the access the developer has, found where GitHub's own command
// looks for it.
func ownToken(ctx context.Context, host string) string {
	names := []string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}
	if host == "github.com" || strings.HasSuffix(host, ".ghe.com") {
		names = []string{"GH_TOKEN", "GITHUB_TOKEN"}
	}
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", host).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ask sends one request and reads at most limit bytes of the answer. A
// failure of the network or the server is tried once more.
func (g *github) ask(ctx context.Context, method, url, accept string, body []byte, limit int64) ([]byte, error) {
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+g.token)
		req.Header.Set("Accept", accept)
		req.Header.Set("User-Agent", "prism")
		res, err := g.client.Do(req)
		if err == nil && res.StatusCode < 500 {
			defer res.Body.Close()
			return g.answer(res, limit)
		}
		if err == nil {
			res.Body.Close()
			err = errors.New(res.Status)
		}
		if try > 0 || ctx.Err() != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrNoAccess, g.host, err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (g *github) answer(res *http.Response, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrNoAccess, g.host, err)
	}
	if res.StatusCode == http.StatusOK {
		if int64(len(data)) > limit {
			return nil, fmt.Errorf("%w: %s sent more than %d bytes", ErrNoAccess, g.host, limit)
		}
		return data, nil
	}
	said := struct{ Message string }{}
	_ = json.Unmarshal(data, &said)
	why := res.Status
	if said.Message != "" {
		why += ", " + short(said.Message)
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		why += " (the access on this machine is no longer good: gh auth login, or GH_TOKEN)"
	case res.Header.Get("Retry-After") != "":
		why += " (try again in " + short(res.Header.Get("Retry-After")) + " seconds)"
	case res.Header.Get("X-RateLimit-Remaining") == "0":
		why += " (the hourly limit of this access is used up)"
	case res.StatusCode >= 300 && res.StatusCode < 400:
		why += " (it points elsewhere, which is not followed)"
	}
	return nil, fmt.Errorf("%w: %s: %s", ErrNoAccess, g.host, why)
}

func short(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		s = strings.ToValidUTF8(s[:200], "") + "..."
	}
	return s
}

func (g *github) entries(ctx context.Context, paths []string) ([]entry, error) {
	vars := map[string]string{"owner": g.owner, "name": g.name, "sha": g.sha}
	var params, fields strings.Builder
	for i, p := range paths {
		vars[fmt.Sprintf("p%d", i)] = p
		fmt.Fprintf(&params, ",$p%d:String!", i)
		fmt.Fprintf(&fields, " f%d:file(path:$p%d){mode object{oid ... on Blob{byteSize}}}", i, i)
	}
	query := "query($owner:String!,$name:String!,$sha:GitObjectID!" + params.String() + "){repository(owner:$owner,name:$name){object(oid:$sha){oid ... on Commit{commit:oid" + fields.String() + "}}}}"
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return nil, err
	}
	data, err := g.ask(ctx, http.MethodPost, g.graph, "application/json", body, 1<<20)
	if err != nil {
		return nil, err
	}
	var a struct {
		Data struct {
			Repository *struct{ Object map[string]json.RawMessage }
		}
		Errors []struct {
			Type, Message string
			Path          []any
		}
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("%w: %s did not answer as GitHub does", ErrNoAccess, g.host)
	}
	none := map[string]bool{} // what the errors say is not there
	for _, e := range a.Errors {
		if e.Type != "NOT_FOUND" || len(e.Path) == 0 {
			return nil, fmt.Errorf("%w: %s: %s", ErrNoAccess, g.host, short(e.Message))
		}
		none[fmt.Sprint(e.Path[len(e.Path)-1])] = true
	}
	switch {
	case a.Data.Repository == nil:
		return nil, fmt.Errorf("%w: %s has no repository %s/%s, or you may not read it", ErrNoAccess, g.host, g.owner, g.name)
	case a.Data.Repository.Object["commit"] == nil:
		return nil, fmt.Errorf("%w: %s/%s/%s has no %s any more; search again for the present one", ErrNoCommit, g.host, g.owner, g.name, g.sha)
	}
	// What was sent has to say that it is the commit that was asked for.
	for _, key := range []string{"oid", "commit"} {
		var is string
		if json.Unmarshal(a.Data.Repository.Object[key], &is) != nil || is != g.sha {
			return nil, fmt.Errorf("%w: %s answered about another commit than %s", ErrNoAccess, g.host, g.sha)
		}
	}
	got := make([]entry, len(paths))
	for i := range paths {
		key := fmt.Sprintf("f%d", i)
		var f *struct {
			Mode   int
			Object *struct {
				OID      string
				ByteSize int64
			}
		}
		if err := json.Unmarshal(a.Data.Repository.Object[key], &f); err != nil || f == nil && !none[key] {
			return nil, fmt.Errorf("%w: %s did not say what %s is", ErrNoAccess, g.host, paths[i])
		}
		if f == nil {
			continue
		}
		got[i].mode = fmt.Sprintf("%06o", f.Mode)
		if f.Object != nil {
			got[i].oid, got[i].size = f.Object.OID, f.Object.ByteSize
		}
	}
	return got, nil
}

func (g *github) blob(ctx context.Context, oid string, size int64) ([]byte, error) {
	if !fullSHA.MatchString(oid) {
		return nil, fmt.Errorf("%w: %s did not say which file it is", ErrNoAccess, g.host)
	}
	return g.ask(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s/%s/git/blobs/%s", g.rest, g.owner, g.name, oid), "application/vnd.github.raw+json", nil, size)
}
