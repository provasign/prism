package linkserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The access webhook (--authz-url) lets the host platform say who a caller
// is and which repositories it may read, instead of tokens this server
// issued. The server sends the caller's credential:
//
//	POST <url>
//	Authorization: Bearer <PRISM_AUTHZ_TOKEN>      (when set)
//	{"credential": "<the caller's bearer credential>"}
//
// and the platform answers 200 with
//
//	{"subject": "alice", "name": "Alice A.", "read": ["gitlab.com/acme/**"],
//	 "upload": [], "admin": false, "ttl": 300}
//
// or 401/403 for a caller it does not know. read and upload are repository
// patterns as in a token file. An answer is used for the TTL, then asked
// again. Anything else (no answer in time, another status, a body that is
// not this JSON, no subject) is a failed check: the request is refused
// with 503 and nothing is read. An expired answer is never reused.

// ErrAccessCheck is a failed access check: the platform did not answer, so
// the caller gets nothing.
var ErrAccessCheck = errors.New("the access check did not answer; nothing was read")

const (
	defaultAuthzTTL     = time.Minute
	defaultAuthzTimeout = 5 * time.Second
	authzDenyTTL        = 10 * time.Second // how long a 401/403 is remembered
	authzMaxBody        = 8 << 20
	authzMaxCached      = 50000
)

// WebhookConfig configures the access webhook.
type WebhookConfig struct {
	URL string
	// Token is this server's own credential to the webhook; empty sends none.
	Token string
	// TTL is how long an answer is used; 0 means one minute. The webhook
	// can shorten it per answer, never lengthen it.
	TTL time.Duration
	// Timeout for one check; 0 means five seconds.
	Timeout time.Duration
	// Before is tried first; a credential it accepts never reaches the
	// webhook. nil for none.
	Before Authenticator
	Client *http.Client
}

// WebhookAuth authenticates callers through the access webhook.
type WebhookAuth struct {
	cfg WebhookConfig
	now func() time.Time // the clock; tests move it

	mu      sync.Mutex
	cache   map[[32]byte]*authzEntry
	flights map[[32]byte]*authzFlight

	allowed, denied, failed, cached atomic.Int64
}

type authzEntry struct {
	p       *Principal // nil: the platform refused this credential
	expires time.Time
}

type authzFlight struct {
	done chan struct{}
	p    *Principal
	err  error
}

// NewWebhookAuth checks the configuration; it does not call the webhook.
func NewWebhookAuth(cfg WebhookConfig) (*WebhookAuth, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("--authz-url needs an http or https URL, got %q", cfg.URL)
	}
	if cfg.TTL <= 0 {
		cfg.TTL = defaultAuthzTTL
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultAuthzTimeout
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{}
	}
	return &WebhookAuth{cfg: cfg, now: time.Now, cache: map[[32]byte]*authzEntry{}, flights: map[[32]byte]*authzFlight{}}, nil
}

// ClearText reports whether credentials would cross a network unencrypted
// on the way to the webhook.
func (a *WebhookAuth) ClearText() bool {
	u, _ := url.Parse(a.cfg.URL)
	if u == nil || u.Scheme == "https" {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return false
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

func (a *WebhookAuth) Describe() string {
	u, _ := url.Parse(a.cfg.URL)
	where := a.cfg.URL
	if u != nil {
		where = u.Scheme + "://" + u.Host + u.Path // no query string or user info in logs
	}
	d := fmt.Sprintf("access webhook %s (answers used for %s)", where, a.cfg.TTL)
	if a.cfg.Before != nil {
		d = a.cfg.Before.Describe() + ", then " + d
	}
	return d
}

// AccessChecks reports how many requests each outcome decided: allowed and
// denied by the webhook, failed checks, and answers reused within the TTL.
func (a *WebhookAuth) AccessChecks() (allowed, denied, failed, cached int64) {
	return a.allowed.Load(), a.denied.Load(), a.failed.Load(), a.cached.Load()
}

func (a *WebhookAuth) Authenticate(r *http.Request) (*Principal, error) {
	if a.cfg.Before != nil {
		if p, err := a.cfg.Before.Authenticate(r); err == nil {
			return p, nil
		}
	}
	cred := bearer(r)
	if cred == "" {
		return nil, ErrUnauthenticated
	}
	key := sha256.Sum256([]byte(cred))
	now := a.now()
	a.mu.Lock()
	if e := a.cache[key]; e != nil && now.Before(e.expires) {
		a.mu.Unlock()
		a.cached.Add(1)
		if e.p == nil {
			return nil, ErrUnauthenticated
		}
		return e.p, nil
	}
	// One check at a time per credential: callers arriving meanwhile wait
	// for its answer.
	f := a.flights[key]
	if f == nil {
		f = &authzFlight{done: make(chan struct{})}
		a.flights[key] = f
		a.mu.Unlock()
		f.p, f.err = a.check(key, cred)
		a.mu.Lock()
		delete(a.flights, key)
		a.mu.Unlock()
		close(f.done)
	} else {
		a.mu.Unlock()
		select {
		case <-f.done:
		case <-r.Context().Done():
			return nil, ErrAccessCheck
		}
	}
	return f.p, f.err
}

// authzAnswer is the webhook's 200 body.
type authzAnswer struct {
	Subject string   `json:"subject"`
	Name    string   `json:"name"`
	Read    []string `json:"read"`
	Upload  []string `json:"upload"`
	Admin   bool     `json:"admin"`
	TTL     float64  `json:"ttl"` // seconds
}

// check asks the webhook and remembers a definite answer.
func (a *WebhookAuth) check(key [32]byte, cred string) (*Principal, error) {
	ans, status, err := a.ask(cred)
	switch {
	case err == nil && (status == http.StatusUnauthorized || status == http.StatusForbidden):
		a.denied.Add(1)
		ttl := authzDenyTTL
		if a.cfg.TTL < ttl {
			ttl = a.cfg.TTL
		}
		a.remember(key, nil, ttl)
		return nil, ErrUnauthenticated
	case err != nil || status != http.StatusOK || ans == nil || strings.TrimSpace(ans.Subject) == "" || len(ans.Subject) > 256:
		a.failed.Add(1)
		return nil, ErrAccessCheck
	}
	p := &Principal{ID: "authz:" + ans.Subject, Name: ans.Name, Upload: ans.Upload, Read: ans.Read, Admin: ans.Admin}
	if p.Name == "" {
		p.Name = ans.Subject
	}
	p.readSet, p.uploadSet = newGlobSet(p.Read), newGlobSet(p.Upload)
	ttl := a.cfg.TTL
	if ans.TTL > 0 && time.Duration(ans.TTL*float64(time.Second)) < ttl {
		ttl = time.Duration(ans.TTL * float64(time.Second))
	}
	a.allowed.Add(1)
	a.remember(key, p, ttl)
	return p, nil
}

func (a *WebhookAuth) ask(cred string) (*authzAnswer, int, error) {
	body, _ := json.Marshal(map[string]string{"credential": cred})
	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "prism-link-server")
	if a.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+a.cfg.Token)
	}
	resp, err := a.cfg.Client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, authzMaxBody+1))
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, nil
	}
	if len(data) > authzMaxBody {
		return nil, 0, errors.New("access webhook answer is too large")
	}
	var ans authzAnswer
	if err := json.Unmarshal(data, &ans); err != nil {
		return nil, 0, err
	}
	return &ans, http.StatusOK, nil
}

func (a *WebhookAuth) remember(key [32]byte, p *Principal, ttl time.Duration) {
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.cache) >= authzMaxCached {
		for k, e := range a.cache {
			if now.After(e.expires) {
				delete(a.cache, k)
			}
		}
		for k := range a.cache { // still full of live answers: make room
			if len(a.cache) < authzMaxCached*9/10 {
				break
			}
			delete(a.cache, k)
		}
	}
	a.cache[key] = &authzEntry{p: p, expires: now.Add(ttl)}
}

// globSet answers "does any of these patterns match" for long lists: a
// platform may name every repository a caller can read. Names without a
// wildcard are looked up; only real patterns are tried one by one.
type globSet struct {
	all      bool
	exact    map[string]struct{}
	patterns []string
}

func newGlobSet(globs []string) *globSet {
	s := &globSet{exact: map[string]struct{}{}}
	for _, g := range globs {
		switch {
		case g == "*":
			s.all = true
		case strings.ContainsAny(g, `*?[\`):
			s.patterns = append(s.patterns, g)
		default:
			s.exact[g] = struct{}{}
		}
	}
	return s
}

func (s *globSet) match(repo string) bool {
	if s.all {
		return true
	}
	if _, ok := s.exact[repo]; ok {
		return true
	}
	for _, g := range s.patterns {
		if matchRepo(g, repo) {
			return true
		}
	}
	return false
}
