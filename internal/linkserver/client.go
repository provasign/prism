package linkserver

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Token is the bearer token a client sends and a server requires:
// $PRISM_LINK_TOKEN. It is never read from a repository file, so it cannot
// be committed by accident.
func ClientToken() string { return strings.TrimSpace(os.Getenv("PRISM_LINK_TOKEN")) }

// ErrRateLimited is in the chain of an error whose cause is the server's
// limit on requests, after waiting as it asked did not help.
var ErrRateLimited = errors.New("the link server limits how many requests this token may make")

// rateLimitWaits is how often a request that is over the server's limit is
// sent again, each time after the wait the server asks for.
const rateLimitWaits = 8

func post(ctx context.Context, server, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if err := unreachable.known(server); err != nil {
		return err
	}
	r := request{server: server, path: path, body: body}
	for try := 0; ; try++ {
		wait, err := r.send(ctx, out)
		if wait == 0 || try == rateLimitWaits {
			unreachable.note(server, err)
			return err
		}
		if !sleep(ctx, wait) {
			return err
		}
	}
}

// sleep waits, and reports false when ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// uploadRetries are the waits before an upload is sent again after a
// failure that may pass: a server that restarts, a proxy without a backend,
// storage that does not answer. Storing a bundle twice is harmless.
var uploadRetries = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second}

// upload posts a bundle, compressed when the server reads that. notify,
// when set, is told of every retry; plain is set for a server that does not.
func upload(ctx context.Context, server string, b Bundle, out any, notify func(string), plain *bool) error {
	return postUpload(ctx, server, b, out, notify, plain)
}

// postUpload is upload for a bundle, or for one of the two messages that
// move a branch (uploadBody).
func postUpload(ctx context.Context, server string, b, out any, notify func(string), plain *bool) error {
	body, err := json.Marshal(b)
	if err != nil {
		return err
	}
	r := request{server: server, path: "/link/bundle", body: body, timeout: uploadTime}
	// Let the server classify a check even when it refuses the request
	// before reading the body (authentication, rate limiting).
	if probe, ok := b.(uploadBody); ok && probe.branchCheck() {
		r.path += "?check=branch"
	}
	if !*plain {
		r.body, r.gzip = compressed(body), true
	}
	limited, failed := 0, 0
	for {
		wait, err := r.send(ctx, out)
		switch {
		case err == nil:
			return nil
		case r.gzip && refusesGzip(err):
			// A server from before v2.24.
			r.body, r.gzip, *plain = body, false, true
			continue
		case wait > 0 && limited < rateLimitWaits:
			limited++
		case mayPass(err) && failed < len(uploadRetries):
			wait = uploadRetries[failed]
			failed++
			if notify != nil {
				notify(fmt.Sprintf("%v; trying again in %s (%d of %d)", err, wait, failed, len(uploadRetries)))
			}
		default:
			return err
		}
		if !sleep(ctx, wait) {
			return err
		}
	}
}

func compressed(body []byte) []byte {
	var small bytes.Buffer
	zw := gzip.NewWriter(&small)
	_, _ = zw.Write(body)
	_ = zw.Close()
	return small.Bytes()
}

// statusError is an answer other than 200.
type statusError struct {
	code int
	text string
}

func (e *statusError) Error() string { return e.text }

func refusesGzip(err error) bool {
	var st *statusError
	if !errors.As(err, &st) {
		return false
	}
	// Read as JSON, a compressed body fails at its first byte.
	return st.code == http.StatusUnsupportedMediaType || st.code == http.StatusBadRequest && strings.Contains(st.text, `invalid character '\x1f'`)
}

// mayPass reports whether the same request may succeed a little later.
func mayPass(err error) bool {
	var st *statusError
	if errors.As(err, &st) {
		return st.code == http.StatusInternalServerError || st.code == http.StatusBadGateway || st.code == http.StatusServiceUnavailable || st.code == http.StatusGatewayTimeout
	}
	var cert *tls.CertificateVerificationError
	var name *net.DNSError
	var op *net.OpError
	switch {
	case errors.Is(err, context.Canceled), errors.As(err, &cert):
		return false
	case errors.As(err, &name):
		return !name.IsNotFound
	case errors.As(err, &op) && op.Op == "remote error":
		return false // the server refused the TLS handshake: a client certificate
	}
	var sent *url.Error
	return errors.As(err, &sent)
}

// dialTimeout is how long connecting may take. An address that never
// answers used to hold every question for 15 seconds.
const dialTimeout = 3 * time.Second

// unreachableFor is how long a server whose address did not answer is not
// asked again by this process.
const unreachableFor = 30 * time.Second

var unreachable downServers

type downServers struct {
	mu sync.Mutex
	at map[string]downServer
}

type downServer struct {
	since time.Time
	err   error
}

func (d *downServers) known(server string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if v, ok := d.at[server]; ok && time.Since(v.since) < unreachableFor {
		return v.err
	}
	return nil
}

// note remembers a connection that timed out. One that is refused costs
// nothing to try again.
func (d *downServers) note(server string, err error) {
	var op *net.OpError
	if !errors.As(err, &op) || op.Op != "dial" || !op.Timeout() {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.at == nil {
		d.at = map[string]downServer{}
	}
	d.at[server] = downServer{time.Now(), err}
}

// retryAfter is how long a refused request is to wait, at most 5 seconds.
func retryAfter(h http.Header) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After")))
	if err != nil || n < 1 {
		n = 1
	}
	return min(time.Duration(n)*time.Second, 5*time.Second)
}

// request is one question or upload, sent until it is answered.
type request struct {
	server, path string
	body         []byte
	gzip         bool          // body is compressed
	timeout      time.Duration // for one attempt; 0 for the client's
}

// send sends it once; wait is set when the server is over its limit for
// this token and says to send it again.
func (q *request) send(ctx context.Context, out any) (wait time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(q.server, "/")+q.path, bytes.NewReader(q.body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if q.gzip {
		req.Header.Set("Content-Encoding", "gzip")
	}
	if t := ClientToken(); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	client, err := httpClient()
	if err != nil {
		return 0, err
	}
	if q.timeout > 0 {
		c := *client
		c.Timeout = q.timeout
		client = &c
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = strings.TrimSpace(string(data))
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			return retryAfter(resp.Header), fmt.Errorf("%w (%s)", ErrRateLimited, resp.Status)
		}
		return 0, &statusError{resp.StatusCode, resp.Status + ": " + e.Error}
	}
	if readErr != nil {
		return 0, readErr
	}
	return 0, json.Unmarshal(data, out)
}

// Push uploads a bundle.
func Push(ctx context.Context, server string, b Bundle) error {
	_, err := PushAny(ctx, server, b)
	return err
}

// PushAny uploads a bundle in the newest format the server accepts, and
// returns that format. A server from before format 3 refuses it; the
// bundle is then sent again in format 2, without boundaries.
func PushAny(ctx context.Context, server string, b Bundle) (format int, err error) {
	format, _, err = PushMap(ctx, server, b, nil)
	return format, err
}

// PushMap is PushAny, and says how much of the bundle's service map the
// server did not take. notify, when set, is told when a failed upload is
// about to be sent again.
func PushMap(ctx context.Context, server string, b Bundle, notify func(string)) (format, ignored int, err error) {
	var ack struct {
		MapIgnored int `json:"mapIgnored"`
		Reach      int `json:"reach"`
	}
	plain := false
	err = upload(ctx, server, b, &ack, notify, &plain)
	if err != nil && b.Format > 2 && strings.Contains(err.Error(), "is newer than this server accepts") {
		// The refusal names the newest format the server takes.
		accepted := 2
		if m := acceptsUpTo.FindStringSubmatch(err.Error()); m != nil {
			if n, convErr := strconv.Atoi(m[1]); convErr == nil && n >= 2 && n < b.Format {
				accepted = n
			}
		}
		b.Downgrade(accepted)
		err = upload(ctx, server, b, &ack, notify, &plain)
	}
	if err == nil && notify != nil && ack.Reach == 0 {
		if n := b.beyondOldReach(); n > 0 {
			notify(fmt.Sprintf("this link server is older than v2.28 and keeps the first 64 calls of a route and 32 routes of a call, so %d of them are not whole in its answers; upgrade it", n))
		}
	}
	return b.Format, ack.MapIgnored, err
}

// beyondOldReach counts the routes and calls that a server before v2.28
// cuts without a word.
func (b *Bundle) beyondOldReach() (n int) {
	for i := range b.Defs {
		if len(b.Defs[i].Reaches) > 64 {
			n++
		}
	}
	for i := range b.Refs {
		if len(b.Refs[i].Reached) > 32 {
			n++
		}
	}
	return n
}

var acceptsUpTo = regexp.MustCompile(`\(up to (\d+)\)`)

// AskConsumers asks a server who references keys.
func AskConsumers(ctx context.Context, server string, req ConsumersRequest) (ConsumersResponse, error) {
	var resp ConsumersResponse
	req.Folded = true
	err := post(ctx, server, "/link/consumers", req, &resp)
	if n := len(req.Keys); n > 1 && tooLarge(err) {
		// The answer to all of them is: ask for half at a time.
		one, two := req, req
		one.Keys, two.Keys = req.Keys[:n/2], req.Keys[n/2:]
		a, err := AskConsumers(ctx, server, one)
		if err != nil {
			return a, err
		}
		b, err := AskConsumers(ctx, server, two)
		if err != nil {
			return b, err
		}
		return a.with(b), nil
	}
	for i := range resp.Repos {
		resp.Repos[i].expand()
	}
	return resp, err
}

func tooLarge(err error) bool {
	var st *statusError
	return errors.As(err, &st) && st.code == http.StatusRequestEntityTooLarge
}

// with is the answer to the keys of both.
func (r ConsumersResponse) with(o ConsumersResponse) ConsumersResponse {
	r.Searched, r.Unreadable, r.Damaged = max(r.Searched, o.Searched), max(r.Unreadable, o.Unreadable), max(r.Damaged, o.Damaged)
	if r.Boundaries == nil {
		r.Boundaries = o.Boundaries
	} else if o.Boundaries != nil {
		r.Boundaries = &BoundaryCoverage{Without: max(r.Boundaries.Without, o.Boundaries.Without)}
	}
	at := map[string]int{}
	for i := range r.Repos {
		at[r.Repos[i].Repo+"\x00"+r.Repos[i].SHA] = i
	}
	for _, rs := range o.Repos {
		i, met := at[rs.Repo+"\x00"+rs.SHA]
		if !met {
			r.Repos = append(r.Repos, rs)
			continue
		}
		have := &r.Repos[i]
		pos := make([]int, len(rs.Dependencies)+1) // of its dependencies in the joined list, from 1
		for j, d := range rs.Dependencies {
			for k := range have.Dependencies {
				if have.Dependencies[k] == d {
					pos[j+1] = k + 1
				}
			}
			if pos[j+1] == 0 {
				have.Dependencies = append(have.Dependencies, d)
				pos[j+1] = len(have.Dependencies)
			}
		}
		for _, st := range rs.Sites {
			if st.Dep > 0 && st.Dep < len(pos) {
				st.Dep = pos[st.Dep]
			}
			have.Sites = append(have.Sites, st)
		}
		if have.Requires == "" {
			have.Requires = rs.Requires
		}
		sortSites(have.Sites)
	}
	sort.SliceStable(r.Repos, func(i, j int) bool { return r.Repos[i].Repo < r.Repos[j].Repo })
	return r
}

// DefineAnswer is a define reply: the declaring repositories, and how many
// uploaded repositories the caller's token may not read (not searched).
type DefineAnswer struct {
	Repos      []RepoDefs `json:"repos"`
	Unreadable int        `json:"unreadable,omitempty"`
	Damaged    int        `json:"damaged,omitempty"` // of these, how many the server's storage has lost
}

// AskDefine asks a server where key is declared.
func AskDefine(ctx context.Context, server, key string) (DefineAnswer, error) {
	var resp DefineAnswer
	err := post(ctx, server, "/link/define", map[string]string{"key": key}, &resp)
	return resp, err
}

// MaxConsumerKeys is how many keys one consumers request may name; Prism
// sends at most 2,000.
const MaxConsumerKeys = 20000

// MaxDefineKeys is how many keys one define request may name.
const MaxDefineKeys = 200

// AskDefineMany asks a server where each of keys is declared, in one
// request. many is false when the server, an older one, answers one key at
// a time.
func AskDefineMany(ctx context.Context, server string, keys []string) (answers map[string]DefineAnswer, many bool, err error) {
	var resp struct {
		Answers map[string]DefineAnswer `json:"answers"`
	}
	err = post(ctx, server, "/link/define", map[string][]string{"keys": keys}, &resp)
	if n := len(keys); n > 1 && tooLarge(err) {
		answers = map[string]DefineAnswer{}
		for _, half := range [][]string{keys[:n/2], keys[n/2:]} {
			part, many, err := AskDefineMany(ctx, server, half)
			if err != nil || !many {
				return nil, many, err
			}
			for k, a := range part {
				answers[k] = a
			}
		}
		return answers, true, nil
	}
	if err != nil {
		return nil, true, err
	}
	return resp.Answers, resp.Answers != nil, nil
}

// AskDefineName asks a server where a symbol with this name is declared.
func AskDefineName(ctx context.Context, server, name string) (DefineAnswer, error) {
	var resp DefineAnswer
	err := post(ctx, server, "/link/define", map[string]string{"name": name}, &resp)
	return resp, err
}

var (
	clientOnce sync.Once
	clientVal  *http.Client
	clientErr  error
)

// httpClient is the client every request uses. PRISM_LINK_CA adds trusted
// roots (a private CA) to the system's; PRISM_LINK_CLIENT_CERT and
// PRISM_LINK_CLIENT_KEY present a client certificate to a server that
// requires mTLS. Like the token, these come only from the environment.
func httpClient() (*http.Client, error) {
	clientOnce.Do(func() {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if ca := strings.TrimSpace(os.Getenv("PRISM_LINK_CA")); ca != "" {
			pool, err := systemPoolWith(ca)
			if err != nil {
				clientErr = fmt.Errorf("PRISM_LINK_CA: %w", err)
				return
			}
			cfg.RootCAs = pool
		}
		cert, key := strings.TrimSpace(os.Getenv("PRISM_LINK_CLIENT_CERT")), strings.TrimSpace(os.Getenv("PRISM_LINK_CLIENT_KEY"))
		if cert != "" || key != "" {
			pair, err := tls.LoadX509KeyPair(cert, key)
			if err != nil {
				clientErr = fmt.Errorf("PRISM_LINK_CLIENT_CERT/KEY: %w", err)
				return
			}
			cfg.Certificates = []tls.Certificate{pair}
		}
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = cfg
		tr.DialContext = (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext
		clientVal = &http.Client{Timeout: 60 * time.Second, Transport: tr}
	})
	return clientVal, clientErr
}
