package linkserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// platform is a stand-in for the host platform's access webhook.
type platform struct {
	t      *testing.T
	hs     *httptest.Server
	calls  atomic.Int64
	mu     sync.Mutex
	seen   []string // credentials received
	auth   []string // Authorization headers received
	answer func(cred string) (status int, body string)
	delay  time.Duration
}

func newPlatform(t *testing.T) *platform {
	p := &platform{t: t}
	p.answer = func(cred string) (int, string) {
		switch cred {
		case "alice-credential":
			return 200, `{"subject":"alice","name":"Alice A.","read":["gitlab.example.com/pay/**","gitlab.example.com/shared/lib"],"ttl":300}`
		case "ci-credential":
			return 200, `{"subject":"ci","upload":["gitlab.example.com/pay/**"],"read":[]}`
		}
		return 401, `{"error":"unknown"}`
	}
	p.hs = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.calls.Add(1)
		var req struct {
			Credential string `json:"credential"`
		}
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &req)
		p.mu.Lock()
		p.seen = append(p.seen, req.Credential)
		p.auth = append(p.auth, r.Header.Get("Authorization"))
		answer, delay := p.answer, p.delay
		p.mu.Unlock()
		select {
		case <-time.After(delay):
		case <-r.Context().Done(): // the asker gave up
		}
		status, body := answer(req.Credential)
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(p.hs.Close)
	return p
}

func (p *platform) set(fn func(cred string) (int, string)) {
	p.mu.Lock()
	p.answer = fn
	p.mu.Unlock()
}

// webhookServer is a link server whose callers are decided by pf, with
// three repositories uploaded.
func webhookServer(t *testing.T, pf *platform, cfg WebhookConfig) (*WebhookAuth, *httptest.Server, *syncBuf) {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"gitlab.example.com/pay/api", "gitlab.example.com/pay/core/ledger", "gitlab.example.com/hr/payroll", "gitlab.example.com/shared/lib"} {
		if err := s.Put(Bundle{Format: 1, Repo: repo, SHA: "c1", Ref: "main", Refs: []Site{{Key: "go:x#F", File: "a.go", Line: 1}}}); err != nil {
			t.Fatal(err)
		}
	}
	cfg.URL = pf.hs.URL + "/access?tenant=acme"
	auth, err := NewWebhookAuth(cfg)
	if err != nil {
		t.Fatal(err)
	}
	audit := &syncBuf{}
	srv := NewServer(s, ServerOptions{Auth: auth, Audit: audit, AccessChecks: auth.AccessChecks})
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	ops := httptest.NewServer(srv.OpsHandler())
	t.Cleanup(ops.Close)
	t.Cleanup(func() { _ = ops })
	return auth, hs, audit
}

func consumersAs(t *testing.T, hs *httptest.Server, cred string) (int, ConsumersResponse, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, hs.URL+"/link/consumers", strings.NewReader(`{"keys":["go:x#F"]}`))
	req.Header.Set("Authorization", "Bearer "+cred)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var out ConsumersResponse
	_ = json.Unmarshal(data, &out)
	return resp.StatusCode, out, string(data)
}

func TestWebhookDecidesWhoReadsWhat(t *testing.T) {
	pf := newPlatform(t)
	auth, hs, audit := webhookServer(t, pf, WebhookConfig{Token: "server-secret"})
	code, resp, _ := consumersAs(t, hs, "alice-credential")
	if code != 200 || len(resp.Repos) != 3 || resp.Unreadable != 1 {
		t.Fatalf("alice: status %d, %d repositories, %d unreadable; want 200, 3 (pay/api, pay/core/ledger, shared/lib), 1", code, len(resp.Repos), resp.Unreadable)
	}
	for _, r := range resp.Repos {
		if strings.Contains(r.Repo, "/hr/") {
			t.Fatalf("alice was shown %s", r.Repo)
		}
	}
	if pf.auth[0] != "Bearer server-secret" || pf.seen[0] != "alice-credential" {
		t.Fatalf("the platform received credential %q with Authorization %q", pf.seen[0], pf.auth[0])
	}
	// Someone the platform does not know.
	if code, _, body := consumersAs(t, hs, "mallory"); code != 401 || strings.Contains(body, "gitlab.example.com") {
		t.Fatalf("unknown caller: %d %s", code, body)
	}
	// No credential: the platform is not asked.
	before := pf.calls.Load()
	if code, _, _ := consumersAs(t, hs, ""); code != 401 || pf.calls.Load() != before {
		t.Fatalf("no credential: status %d, platform asked %d times", code, pf.calls.Load()-before)
	}
	// A caller that may upload but not read.
	up := func(cred, repo string) int {
		req, _ := http.NewRequest(http.MethodPost, hs.URL+"/link/bundle", strings.NewReader(bundleJSON(repo, "c2")))
		req.Header.Set("Authorization", "Bearer "+cred)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if got := up("ci-credential", "gitlab.example.com/pay/core/ledger"); got != 200 {
		t.Fatalf("ci upload to its group: %d", got)
	}
	if got := up("ci-credential", "gitlab.example.com/hr/payroll"); got != 403 {
		t.Fatalf("ci upload outside its group: %d", got)
	}
	if got := up("alice-credential", "gitlab.example.com/pay/api"); got != 403 {
		t.Fatalf("alice has no upload right: %d", got)
	}
	if code, resp, _ := consumersAs(t, hs, "ci-credential"); code != 200 || len(resp.Repos) != 0 || resp.Unreadable != 4 {
		t.Fatalf("ci reads nothing: %d %+v", code, resp)
	}
	// The audit log names the subject and never holds a credential.
	log := audit.String()
	if !strings.Contains(log, `"tokenId":"authz:alice"`) || !strings.Contains(log, `"tokenName":"Alice A."`) {
		t.Fatalf("audit does not name the subject:\n%s", log)
	}
	for _, secret := range []string{"alice-credential", "ci-credential", "mallory", "server-secret"} {
		if strings.Contains(log, secret) {
			t.Fatalf("audit log holds %q", secret)
		}
	}
	if strings.Contains(auth.Describe(), "tenant=acme") {
		t.Fatalf("Describe prints the query string: %s", auth.Describe())
	}
}

func TestWebhookAnswersAreUsedForTheTTLOnly(t *testing.T) {
	pf := newPlatform(t)
	auth, hs, _ := webhookServer(t, pf, WebhookConfig{TTL: time.Minute})
	clock := time.Now()
	var cmu sync.Mutex
	auth.now = func() time.Time { cmu.Lock(); defer cmu.Unlock(); return clock }
	advance := func(d time.Duration) { cmu.Lock(); clock = clock.Add(d); cmu.Unlock() }

	for i := 0; i < 5; i++ {
		if code, _, _ := consumersAs(t, hs, "alice-credential"); code != 200 {
			t.Fatalf("request %d: %d", i, code)
		}
	}
	if n := pf.calls.Load(); n != 1 {
		t.Fatalf("5 requests within the TTL asked the platform %d times, want 1", n)
	}
	// The platform said 300 s; the server's 60 s is the shorter and wins.
	advance(61 * time.Second)
	// Alice has lost access to the pay group meanwhile.
	pf.set(func(string) (int, string) { return 200, `{"subject":"alice","read":["gitlab.example.com/shared/lib"]}` })
	code, resp, _ := consumersAs(t, hs, "alice-credential")
	if code != 200 || len(resp.Repos) != 1 || resp.Repos[0].Repo != "gitlab.example.com/shared/lib" {
		t.Fatalf("after the TTL: %d %+v", code, resp.Repos)
	}
	if n := pf.calls.Load(); n != 2 {
		t.Fatalf("platform asked %d times, want 2", n)
	}
	// An answer can shorten the TTL.
	pf.set(func(string) (int, string) { return 200, `{"subject":"bob","read":["*"],"ttl":5}` })
	consumersAs(t, hs, "bob-credential")
	advance(6 * time.Second)
	consumersAs(t, hs, "bob-credential")
	if n := pf.calls.Load(); n != 4 {
		t.Fatalf("a 5 s answer was reused after 6 s: platform asked %d times, want 4", n)
	}
	// A refusal is remembered briefly, so guessing does not hammer the platform.
	pf.set(func(string) (int, string) { return 403, `` })
	for i := 0; i < 3; i++ {
		if code, _, _ := consumersAs(t, hs, "mallory"); code != 401 {
			t.Fatalf("refused caller: %d", code)
		}
	}
	if n := pf.calls.Load(); n != 5 {
		t.Fatalf("3 refused requests asked the platform %d times, want 1", n-4)
	}
	allowed, denied, failed, cached := auth.AccessChecks()
	if allowed != 4 || denied != 1 || failed != 0 || cached != 6 {
		t.Fatalf("counts: allowed %d denied %d failed %d cached %d; want 4 1 0 6", allowed, denied, failed, cached)
	}
}

// Whatever goes wrong with the platform, the caller gets nothing: not a
// stale answer, not a partial one.
func TestWebhookFailureDenies(t *testing.T) {
	pf := newPlatform(t)
	auth, hs, audit := webhookServer(t, pf, WebhookConfig{TTL: time.Minute, Timeout: 2 * time.Second})
	clock := time.Now()
	var cmu sync.Mutex
	auth.now = func() time.Time { cmu.Lock(); defer cmu.Unlock(); return clock }
	if code, _, _ := consumersAs(t, hs, "alice-credential"); code != 200 {
		t.Fatalf("while the platform is up: %d", code)
	}
	cmu.Lock()
	clock = clock.Add(2 * time.Minute) // alice's answer has expired
	cmu.Unlock()
	failures := map[string]func(string) (int, string){
		"a server error":         func(string) (int, string) { return 500, `{"subject":"alice","read":["*"]}` },
		"a redirect-like status": func(string) (int, string) { return 204, `` },
		"not JSON":               func(string) (int, string) { return 200, `<html>login</html>` },
		"no subject":             func(string) (int, string) { return 200, `{"read":["*"]}` },
		"a blank subject":        func(string) (int, string) { return 200, `{"subject":"  ","read":["*"]}` },
	}
	n := 0
	for name, fn := range failures {
		pf.set(fn)
		code, resp, body := consumersAs(t, hs, "alice-credential")
		if code != 503 || len(resp.Repos) != 0 || strings.Contains(body, "gitlab.example.com") {
			t.Fatalf("%s: status %d, body %s; want 503 and no repository", name, code, body)
		}
		n++
		if _, _, failed, _ := auth.AccessChecks(); failed != int64(n) {
			t.Fatalf("%s: %d failed checks counted, want %d (a failure must not be remembered)", name, failed, n)
		}
	}
	// No answer in time.
	pf.mu.Lock()
	pf.delay = time.Minute
	pf.mu.Unlock()
	pf.set(func(string) (int, string) { return 200, `{"subject":"alice","read":["*"]}` })
	start := time.Now()
	if code, _, _ := consumersAs(t, hs, "alice-credential"); code != 503 {
		t.Fatalf("a platform that does not answer in time: %d", code)
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Fatalf("waited %s for a timeout of 2 s", d)
	}
	// The platform unreachable.
	pf.hs.Close()
	if code, _, _ := consumersAs(t, hs, "alice-credential"); code != 503 {
		t.Fatalf("platform down: %d", code)
	}
	if !strings.Contains(audit.String(), `"status":503`) || !strings.Contains(audit.String(), "access check failed") {
		t.Fatalf("audit does not record the failed check:\n%s", audit.String())
	}
}

func TestWebhookSeesOnlyCredentialsThatAreNotThisServersTokens(t *testing.T) {
	pf := newPlatform(t)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Bundle{Format: 1, Repo: "gitlab.example.com/pay/api", SHA: "c1", Ref: "main", Refs: []Site{{Key: "go:x#F"}}}); err != nil {
		t.Fatal(err)
	}
	tf := filepath.Join(t.TempDir(), "tokens.json")
	ciToken := mustToken(t, tf, TokenSpec{Name: "ci", Upload: []string{"gitlab.example.com/**"}, Read: []string{"gitlab.example.com/**"}})
	revoked, tok, err := CreateToken(tf, TokenSpec{Name: "old", Read: []string{"*"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := RevokeToken(tf, tok.ID); err != nil {
		t.Fatal(err)
	}
	wa, err := NewWebhookAuth(WebhookConfig{URL: pf.hs.URL, Before: SharedToken("the-shared-token")})
	if err != nil {
		t.Fatal(err)
	}
	ta, err := OpenTokenFile(tf)
	if err != nil {
		t.Fatal(err)
	}
	ta.Fallback = wa
	hs := httptest.NewServer(NewServer(s, ServerOptions{Auth: ta}).Handler())
	defer hs.Close()
	for cred, want := range map[string]int{ciToken: 200, revoked: 401, "the-shared-token": 200} {
		if code, _, _ := consumersAs(t, hs, cred); code != want {
			t.Fatalf("credential %.8s...: %d, want %d", cred, code, want)
		}
	}
	if n := pf.calls.Load(); n != 0 {
		t.Fatalf("the platform was sent %d of this server's own tokens: %v", n, pf.seen)
	}
	if code, resp, _ := consumersAs(t, hs, "alice-credential"); code != 200 || len(resp.Repos) != 1 || pf.calls.Load() != 1 {
		t.Fatalf("a platform credential: %d, %d repositories, platform asked %d times", code, len(resp.Repos), pf.calls.Load())
	}
	if !strings.Contains(ta.Describe(), "access webhook") || !strings.Contains(ta.Describe(), "token file") {
		t.Fatalf("Describe: %s", ta.Describe())
	}
}

func TestWebhookAsksOncePerCredentialUnderLoad(t *testing.T) {
	pf := newPlatform(t)
	pf.delay = 50 * time.Millisecond
	_, hs, _ := webhookServer(t, pf, WebhookConfig{})
	var wg sync.WaitGroup
	var bad atomic.Int64
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, resp, _ := consumersAs(t, hs, "alice-credential"); code != 200 || len(resp.Repos) != 3 {
				bad.Add(1)
			}
		}()
	}
	wg.Wait()
	if bad.Load() != 0 {
		t.Fatalf("%d of 40 concurrent requests got a wrong answer", bad.Load())
	}
	if n := pf.calls.Load(); n != 1 {
		t.Fatalf("40 concurrent requests with one credential asked the platform %d times", n)
	}
}

func TestWebhookConfigIsChecked(t *testing.T) {
	for _, u := range []string{"", "authz.internal/access", "ftp://x/y", "https://"} {
		if _, err := NewWebhookAuth(WebhookConfig{URL: u}); err == nil {
			t.Errorf("URL %q accepted", u)
		}
	}
	for u, clear := range map[string]bool{"https://authz.example.com/a": false, "http://authz.platform.svc:8080/a": true,
		"http://127.0.0.1:9/a": false, "http://localhost:9/a": false, "http://[::1]:9/a": false, "http://10.0.0.5/a": true} {
		a, err := NewWebhookAuth(WebhookConfig{URL: u})
		if err != nil {
			t.Fatalf("%s: %v", u, err)
		}
		if a.ClearText() != clear {
			t.Errorf("%s: ClearText %v, want %v", u, a.ClearText(), clear)
		}
	}
}

// A long list of repository names decides the same as trying each pattern,
// and fast enough to filter 20,000 repositories per query.
func TestGlobSetMatchesLikeThePatternList(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	var globs, repos []string
	for i := 0; i < 20000; i++ {
		repos = append(repos, fmt.Sprintf("gitlab.example.com/g%02d/s%d/repo%05d", i%40, i%7, i))
	}
	for i := 0; i < 3000; i++ {
		globs = append(globs, repos[rng.Intn(len(repos))])
	}
	globs = append(globs, "gitlab.example.com/g07/**", "gitlab.example.com/g1?/s3/*", "gitlab.example.com/g2[0-3]/*/repo0000*")
	set := newGlobSet(globs)
	start := time.Now()
	for _, r := range repos {
		if got, want := set.match(r), matchAny(globs, r); got != want {
			t.Fatalf("%s: set says %v, the list says %v", r, got, want)
		}
	}
	_ = start
	t0 := time.Now()
	n := 0
	for _, r := range repos {
		if set.match(r) {
			n++
		}
	}
	if d := time.Since(t0); d > 500*time.Millisecond {
		t.Fatalf("filtering 20,000 repositories against 3,003 patterns took %s", d)
	}
	if n == 0 || n == len(repos) {
		t.Fatalf("%d of %d matched: the test decides nothing", n, len(repos))
	}
	if !newGlobSet([]string{"*"}).match("anything/at/all") || newGlobSet(nil).match("x") {
		t.Fatal(`"*" must match everything and an empty list nothing`)
	}
}

func TestMetricsCountAccessChecks(t *testing.T) {
	pf := newPlatform(t)
	s, _ := OpenStore(context.Background(), mustFS(t), Options{})
	wa, err := NewWebhookAuth(WebhookConfig{URL: pf.hs.URL})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(s, ServerOptions{Auth: wa, AccessChecks: wa.AccessChecks})
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()
	ops := httptest.NewServer(srv.OpsHandler())
	defer ops.Close()
	consumersAs(t, hs, "alice-credential")
	consumersAs(t, hs, "alice-credential")
	consumersAs(t, hs, "mallory")
	resp, err := http.Get(ops.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, want := range []string{`prism_link_access_checks_total{result="allowed"} 1`, `prism_link_access_checks_total{result="denied"} 1`,
		`prism_link_access_checks_total{result="failed"} 0`, `prism_link_access_checks_total{result="cached"} 1`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("metrics lack %q", want)
		}
	}
	// Without a webhook the series is absent.
	plain := httptest.NewServer(NewServer(s, ServerOptions{}).OpsHandler())
	defer plain.Close()
	resp, _ = http.Get(plain.URL + "/metrics")
	data, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(data), "prism_link_access_checks_total") {
		t.Error("access check metrics printed without a webhook")
	}
}
