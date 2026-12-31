package linkserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/provasign/prism/v2/internal/boundary"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ServerOptions configure the HTTP front of a Store.
type ServerOptions struct {
	Auth Authenticator
	// Audit receives one JSON line per request; nil discards.
	Audit io.Writer
	// Log receives server events; nil discards.
	Log *slog.Logger
	// Rate is requests per second per credential (burst 2x); 0 disables.
	Rate float64
	// MaxBundleBytes caps an upload; 0 means 64 MiB.
	MaxBundleBytes int64
	// ServiceMap is the repository whose service map is taken; "" for none.
	ServiceMap string
	// TrustProxy takes the client address from X-Forwarded-For.
	TrustProxy bool
	// ProxyHops is how many proxies of yours a request passes; 0 means one.
	// Each adds the address it was called from at the end of the header;
	// what is before those is the caller's own word.
	ProxyHops int
	// AccessChecks, when an access webhook is in use, reports its counts
	// for /metrics (WebhookAuth.AccessChecks).
	AccessChecks func() (allowed, denied, failed, cached int64)
}

// Server is the link server's HTTP layer.
type Server struct {
	store   *Store
	opt     ServerOptions
	limiter *limiter
	bodies  gate   // uploads received, by their size on the wire
	uploads gate   // by uncompressed size, in the works at once
	asking  gate   // large question bodies, by size
	sending gate   // encoded answers not yet taken by their askers, by size
	senders shares // of bodies, for each token
	readers shares // of sending
	good    knownGood
	Metrics *Metrics
	auditMu sync.Mutex
}

// NewServer wraps a store.
func NewServer(s *Store, o ServerOptions) *Server {
	if o.Auth == nil {
		o.Auth = OpenAuth{}
	}
	if o.MaxBundleBytes <= 0 {
		o.MaxBundleBytes = 64 << 20
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	srv := &Server{store: s, opt: o, Metrics: newMetrics(s), uploads: gate{max: max(o.MaxBundleBytes, 64<<20)}, bodies: gate{max: 4 * max(o.MaxBundleBytes, 64<<20)}, asking: gate{max: maxQuestion}, sending: gate{max: sendingRoom}}
	if s.Log == nil {
		s.Log = o.Log
	}
	srv.Metrics.access = o.AccessChecks
	if o.Rate > 0 {
		srv.limiter = newLimiter(o.Rate, math.Max(1, 2*o.Rate))
	}
	return srv
}

// AcceptedFormats lists the bundle formats this server stores.
func AcceptedFormats() []int {
	out := make([]int, 0, FormatVersion+1)
	for v := 0; v <= FormatVersion; v++ {
		out = append(out, v)
	}
	return out
}

// Handler is the public API.
func (srv *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", srv.health)
	mux.Handle("POST /link/bundle", srv.api("upload", srv.handleUpload))
	mux.Handle("POST /link/parts/query", srv.api("parts-query", srv.handlePartsQuery))
	mux.Handle("POST /link/parts", srv.api("parts", srv.handleParts))
	mux.Handle("POST /link/consumers", srv.api("consumers", srv.handleConsumers))
	mux.Handle("POST /link/define", srv.api("define", srv.handleDefine))
	mux.Handle("GET /link/repos", srv.api("repos", srv.handleRepos))
	mux.Handle("POST /link/delete", srv.api("delete", srv.handleDelete))
	mux.Handle("POST /link/prune", srv.api("prune", srv.handlePrune))
	return mux
}

// OpsHandler serves /health and /metrics for probes and scraping, without
// credentials: bind it to a private address.
func (srv *Server) OpsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", srv.health)
	mux.HandleFunc("GET /metrics", srv.Metrics.serve)
	return mux
}

// call is one request in flight, filled in by handlers for the audit line.
type call struct {
	branchCheck       bool
	p                 *Principal
	repo, sha         string
	repos, unreadable int
	bytesIn           int64
	note              string
	release           []func() // the room the request holds
}

func (c *call) done() {
	for _, f := range c.release {
		f()
	}
	c.release = nil
}

type apiFunc func(w http.ResponseWriter, r *http.Request, c *call)

type recorder struct {
	http.ResponseWriter
	code  int
	bytes int64
	gzip  bool // the client reads a compressed answer
}

// Unwrap is for http.ResponseController.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *recorder) WriteHeader(code int) { r.code = code; r.ResponseWriter.WriteHeader(code) }
func (r *recorder) Write(b []byte) (int, error) {
	if r.code == 0 {
		r.code = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

func (srv *Server) clientAddr(r *http.Request) string {
	if srv.opt.TrustProxy {
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if i := len(hops) - max(srv.opt.ProxyHops, 1); i >= 0 {
			if a := strings.TrimSpace(hops[i]); a != "" && len(a) <= 64 {
				if host, _, err := net.SplitHostPort(a); err == nil {
					a = host // some proxies add the port, another one each time
				}
				return strings.Trim(a, "[]")
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func newRequestID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// api wraps a handler with request id, authentication, rate limiting,
// panic recovery, audit and metrics.
func (srv *Server) api(endpoint string, h apiFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := r.Header.Get("X-Request-Id")
		if id == "" || len(id) > 64 {
			id = newRequestID()
		}
		w.Header().Set("X-Request-Id", id)
		rec := &recorder{ResponseWriter: w, gzip: takesGzip(r)}
		c := &call{branchCheck: endpoint == "upload" && r.URL.Query().Get("check") == "branch"}
		addr := srv.clientAddr(r)
		defer func() {
			if v := recover(); v != nil {
				srv.opt.Log.Error("panic", "request", id, "endpoint", endpoint, "panic", fmt.Sprint(v))
				if rec.code == 0 {
					reply(rec, http.StatusInternalServerError, map[string]string{"error": "internal error", "request": id})
				}
			}
			c.done()
			srv.finish(endpoint, id, addr, r, rec, c, time.Since(start))
		}()
		p, err := srv.authenticate(r, addr)
		switch {
		case errors.Is(err, errTooManyGuesses):
			srv.Metrics.authFailure()
			srv.rateLimited(rec)
			return
		case errors.Is(err, ErrAccessCheck):
			// The platform that decides access did not answer: refuse,
			// and say it is not the caller's credential that failed.
			c.note = "access check failed"
			rec.Header().Set("Retry-After", "5")
			reply(rec, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		case err != nil:
			srv.Metrics.authFailure()
			reply(rec, http.StatusUnauthorized, map[string]string{"error": err.Error()})
			return
		}
		c.p = p
		if srv.limiter != nil && !srv.limiter.allow("token:"+p.ID) {
			srv.rateLimited(rec)
			return
		}
		h(rec, r, c)
	})
}

var errTooManyGuesses = errors.New("too many requests with a bad token from this address")

// authenticate checks a request's credential. Bad ones use up a bucket the
// callers of one address share, and once it is empty a credential is refused
// without being looked at: an answer that told the right one from the wrong
// ones would leave guessing as fast as before. One that was good lately is
// still taken, so that a neighbour's bad token does not lock others out.
func (srv *Server) authenticate(r *http.Request, addr string) (*Principal, error) {
	if srv.limiter == nil {
		return srv.opt.Auth.Authenticate(r)
	}
	cred, bucket := sha256.Sum256([]byte(bearer(r))), "addr:"+addr
	known := srv.good.has(cred)
	if !known {
		if !srv.limiter.begin(r.Context(), bucket) {
			return nil, errTooManyGuesses
		}
	}
	bad := false
	if !known {
		defer func() { srv.limiter.end(bucket, bad) }()
	}
	p, err := srv.opt.Auth.Authenticate(r)
	bad = err != nil && !errors.Is(err, ErrAccessCheck)
	switch {
	case err == nil:
		srv.good.add(cred)
	case known && bad: // revoked or expired
		srv.good.drop(cred)
		if !srv.limiter.allow(bucket) {
			return nil, errTooManyGuesses
		}
	}
	return p, err
}

// knownGood remembers the credentials that were accepted lately, as hashes.
// It only spares them the limit on bad ones; each is checked all the same.
type knownGood struct {
	mu sync.Mutex
	at map[[32]byte]time.Time
}

const (
	goodFor  = time.Hour
	goodMost = 50000
)

func (g *knownGood) has(c [32]byte) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	at, ok := g.at[c]
	return ok && time.Since(at) < goodFor
}

func (g *knownGood) add(c [32]byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.at == nil {
		g.at = map[[32]byte]time.Time{}
	}
	if _, ok := g.at[c]; !ok && len(g.at) >= goodMost {
		for k, at := range g.at {
			if time.Since(at) >= goodFor || len(g.at) > goodMost*9/10 {
				delete(g.at, k)
			}
		}
	}
	g.at[c] = time.Now()
}

func (g *knownGood) drop(c [32]byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.at, c)
}

func (srv *Server) rateLimited(w http.ResponseWriter) {
	srv.Metrics.rateLimited()
	w.Header().Set("Retry-After", "1")
	reply(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded; retry after 1 s"})
}

type auditLine struct {
	Time       string  `json:"time"`
	Request    string  `json:"request"`
	Endpoint   string  `json:"endpoint"`
	Method     string  `json:"method"`
	Path       string  `json:"path"`
	Status     int     `json:"status"`
	Client     string  `json:"client"`
	TokenID    string  `json:"tokenId,omitempty"`
	TokenName  string  `json:"tokenName,omitempty"`
	Repo       string  `json:"repo,omitempty"`
	SHA        string  `json:"sha,omitempty"`
	Repos      int     `json:"repos,omitempty"`
	Unreadable int     `json:"unreadable,omitempty"`
	BytesIn    int64   `json:"bytesIn,omitempty"`
	BytesOut   int64   `json:"bytesOut"`
	Millis     float64 `json:"ms"`
	Note       string  `json:"note,omitempty"`
}

func (srv *Server) finish(endpoint, id, addr string, r *http.Request, rec *recorder, c *call, d time.Duration) {
	if c.branchCheck {
		endpoint = "branch_check"
	}
	code := rec.code
	if code == 0 {
		code = http.StatusOK
	}
	srv.Metrics.observe(endpoint, code, d)
	if endpoint == "upload" || endpoint == "parts" && c.note != partsLacking {
		srv.Metrics.upload(code)
	}
	if srv.opt.Audit == nil {
		return
	}
	line := auditLine{Time: time.Now().UTC().Format(time.RFC3339Nano), Request: id, Endpoint: endpoint,
		Method: r.Method, Path: r.URL.Path, Status: code, Client: addr, Repo: c.repo, SHA: c.sha,
		Repos: c.repos, Unreadable: c.unreadable, BytesIn: c.bytesIn, BytesOut: rec.bytes,
		Millis: math.Round(float64(d.Microseconds())/10) / 100, Note: c.note}
	if c.p != nil {
		line.TokenID, line.TokenName = c.p.ID, c.p.Name
	}
	data, _ := json.Marshal(line)
	srv.auditMu.Lock()
	_, err := srv.opt.Audit.Write(append(data, '\n'))
	srv.auditMu.Unlock()
	if err != nil {
		srv.opt.Log.Error("audit write failed", "err", err)
	}
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func decode(w http.ResponseWriter, r *http.Request, limit int64, c *call, v any) bool {
	cr := &countingReader{r: http.MaxBytesReader(w, r.Body, limit)}
	err := json.NewDecoder(cr).Decode(v)
	c.bytesIn = cr.n
	if err != nil {
		code := http.StatusBadRequest
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			code = http.StatusRequestEntityTooLarge
		}
		reply(w, code, map[string]string{"error": err.Error()})
		return false
	}
	return true
}

func (srv *Server) handleUpload(w http.ResponseWriter, r *http.Request, c *call) {
	if !c.p.uploads() {
		// Before anything is read: the body is the caller's to choose.
		reply(w, http.StatusForbidden, map[string]string{"error": fmt.Sprintf("token %q may not upload", c.p.Name)})
		return
	}
	var body uploadBody
	leave, ok := srv.readPosted(w, r, c, &body)
	if !ok {
		return
	}
	defer func() {
		body = uploadBody{}
		leave()
	}()
	b := &body.Bundle
	// Once decoded, trust the actual operation, even if a proxy dropped
	// the query string or an upload was labelled as a check.
	c.branchCheck = body.branchCheck()
	c.repo, c.sha = b.Repo, b.SHA
	if !c.p.CanUpload(b.Repo) {
		reply(w, http.StatusForbidden, map[string]string{"error": fmt.Sprintf("token %q may not upload %q", c.p.Name, b.Repo)})
		return
	}
	var expected *branchState
	if order := body.Order; order != nil {
		if b.SHA != "" || b.Ref == "" || b.Repo == "" || checkNames(b) != nil {
			reply(w, http.StatusBadRequest, map[string]string{"error": "invalid conditional upload"})
			return
		}
		if c.branchCheck {
			srv.branchHead(w, r, c, b)
			return
		}
		expected = order.Expected
		if expected == nil || order.Target == "" || expected.Repo != b.Repo || expected.Ref != b.Ref || expected.Generation < 0 && expected.Head != "" {
			reply(w, http.StatusBadRequest, map[string]string{"error": "missing or inconsistent branch condition"})
			return
		}
		b.SHA, c.sha = order.Target, order.Target
	}
	ignored := 0
	if srv.opt.ServiceMap == "" || !strings.EqualFold(b.Repo, srv.opt.ServiceMap) {
		ignored = b.DropMap()
	}
	out := map[string]any{"stored": b.Repo + "@" + b.SHA, "refs": len(b.Refs), "defs": len(b.Defs), "reach": boundary.MaxReaches}
	if _, err := srv.store.put(r.Context(), *b, expected, nil); err != nil {
		if errors.Is(err, errBranchChanged) || errors.Is(err, errOrderRequired) {
			reply(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		if isClientError(err) {
			reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if errors.Is(err, errBusy) {
			busy(w, err)
			return
		}
		srv.storageFailed(w, c, "upload", err)
		return
	}
	if expected != nil {
		out["ordered"] = true
	}
	if ignored > 0 {
		out["mapIgnored"] = ignored
	}
	reply(w, http.StatusOK, out)
}

// storageFailed answers a request the storage failed. What it said goes to
// the log: it can name paths, hosts and, in an address, a credential.
func (srv *Server) storageFailed(w http.ResponseWriter, c *call, what string, err error) {
	srv.opt.Log.Error(what+" failed", "repo", c.repo, "sha", c.sha, "err", err)
	reply(w, http.StatusInternalServerError, map[string]string{"error": what + " failed: the server's storage did not take it; its log says why"})
}

func busy(w http.ResponseWriter, err error) {
	w.Header().Set("Retry-After", "5")
	reply(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
}

func (srv *Server) deleteFailed(w http.ResponseWriter, c *call, what string, err error) {
	if errors.Is(err, errBusy) {
		busy(w, err)
		return
	}
	if msg := err.Error(); strings.HasPrefix(msg, "no repository ") || strings.HasPrefix(msg, "no commit ") {
		reply(w, http.StatusNotFound, map[string]string{"error": msg})
		return
	}
	srv.storageFailed(w, c, what, err)
}

// isClientError tells a bad bundle (400) from a storage failure (500).
func isClientError(err error) bool {
	msg := err.Error()
	for _, s := range []string{"bundle needs", "uncommitted changes", "newer than this server", "bundle field", "parts upload"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// maxQuestion is the size of the largest question; those over smallQuestion
// go one after another, from their first byte to their answer.
const (
	maxQuestion   = 8 << 20
	smallQuestion = 512 << 10
	questionTime  = 20 * time.Second // for a large one to arrive
)

func (srv *Server) handleConsumers(w http.ResponseWriter, r *http.Request, c *call) {
	limit := int64(smallQuestion)
	if r.ContentLength < 0 || r.ContentLength > smallQuestion {
		limit = maxQuestion
		ctx, cancel := context.WithTimeout(r.Context(), answerWait)
		leave, err := srv.asking.enter(ctx, maxQuestion)
		cancel()
		if err != nil {
			busy(w, errAnswersBusy)
			return
		}
		c.release = append(c.release, leave)
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(questionTime))
	}
	var req ConsumersRequest
	if !decode(w, r, limit, c, &req) {
		return
	}
	if len(req.Keys) > MaxConsumerKeys {
		reply(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("a request may name %d keys; this one has %d", MaxConsumerKeys, len(req.Keys))})
		return
	}
	ctx, unread, done := startReading(r.Context())
	c.release = append(c.release, done)
	resp := srv.store.ConsumersFor(ctx, req, c.p.CanRead)
	if srv.couldNotRead(w, c, unread) {
		return
	}
	c.repos, c.unreadable = len(resp.Repos), resp.Unreadable
	srv.answer(w, r, c, resp)
}

func (srv *Server) handleDefine(w http.ResponseWriter, r *http.Request, c *call) {
	var req struct {
		Key  string   `json:"key"`
		Name string   `json:"name"`
		Keys []string `json:"keys"`
	}
	if !decode(w, r, 1<<20, c, &req) {
		return
	}
	ctx, unread, done := startReading(r.Context())
	c.release = append(c.release, done)
	if len(req.Keys) > 0 {
		if len(req.Keys) > MaxDefineKeys {
			reply(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("a request may name %d keys; this one has %d", MaxDefineKeys, len(req.Keys))})
			return
		}
		answers := srv.store.DefineMany(ctx, req.Keys, c.p.CanRead)
		found := map[string]bool{}
		for _, a := range answers {
			c.unreadable = max(c.unreadable, a.Unreadable)
			for _, x := range a.Repos {
				found[x.Repo] = true
			}
		}
		if srv.couldNotRead(w, c, unread) {
			return
		}
		c.repos = len(found)
		srv.answer(w, r, c, map[string]any{"answers": answers})
		return
	}
	repos, hidden, damaged := srv.store.DefineFor(ctx, req.Key, req.Name, c.p.CanRead)
	if srv.couldNotRead(w, c, unread) {
		return
	}
	c.repos, c.unreadable = len(repos), hidden
	out := map[string]any{"repos": repos}
	if hidden > 0 {
		out["unreadable"] = hidden
	}
	if damaged > 0 {
		out["damaged"] = damaged
	}
	srv.answer(w, r, c, out)
}

// RepoSummary is one row of GET /link/repos.
type RepoSummary struct {
	Repo    string            `json:"repo"`
	Refs    map[string]string `json:"refs"`
	Latest  string            `json:"latest"`
	Commits int               `json:"commits"`
}

func (srv *Server) handleRepos(w http.ResponseWriter, _ *http.Request, c *call) {
	out := []RepoSummary{}
	for _, r := range srv.store.Repos() {
		if c.p.CanRead(r.Repo) {
			out = append(out, r)
		}
	}
	c.repos = len(out)
	reply(w, http.StatusOK, map[string]any{"repos": out})
}

// Omission widens the scope of these requests. Require exactly one object
// with exact, unique field names and nonblank selectors when present.
func decodeAdmin(w http.ResponseWriter, r *http.Request, c *call, fields map[string]any) bool {
	cr := &countingReader{r: http.MaxBytesReader(w, r.Body, 1<<20)}
	defer func() { c.bytesIn = cr.n }()
	bad := func(err error) bool {
		code := http.StatusBadRequest
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			code = http.StatusRequestEntityTooLarge
		}
		reply(w, code, map[string]string{"error": "expected one object with valid, unique fields and nonempty selectors"})
		return false
	}
	d := json.NewDecoder(cr)
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return bad(err)
	}
	for d.More() {
		tok, err := d.Token()
		name, ok := tok.(string)
		dst := fields[name]
		if err != nil || !ok || dst == nil {
			return bad(err)
		}
		delete(fields, name)
		if err := d.Decode(dst); err != nil {
			return bad(err)
		}
		if p, ok := dst.(*string); ok && strings.TrimSpace(*p) == "" {
			return bad(nil)
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return bad(err)
	}
	if _, err := d.Token(); err != io.EOF {
		return bad(err)
	}
	return true
}

func (srv *Server) handleDelete(w http.ResponseWriter, r *http.Request, c *call) {
	var req struct {
		Repo string `json:"repo"`
		SHA  string `json:"sha"`
	}
	if !decodeAdmin(w, r, c, map[string]any{"repo": &req.Repo, "sha": &req.SHA}) {
		return
	}
	c.repo, c.sha = req.Repo, req.SHA
	if req.Repo == "" {
		reply(w, http.StatusBadRequest, map[string]string{"error": "repo is required"})
		return
	}
	if !c.p.Admin {
		reply(w, http.StatusForbidden, map[string]string{"error": "deleting needs an admin token"})
		return
	}
	if req.SHA != "" {
		if err := srv.store.DeleteCommit(r.Context(), req.Repo, req.SHA); err != nil {
			srv.deleteFailed(w, c, "delete", err)
			return
		}
		reply(w, http.StatusOK, map[string]any{"deleted": req.Repo + "@" + req.SHA})
		return
	}
	n, err := srv.store.DeleteRepo(r.Context(), req.Repo)
	if err != nil {
		srv.deleteFailed(w, c, "delete", err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"deleted": req.Repo, "objects": n})
}

func (srv *Server) handlePrune(w http.ResponseWriter, r *http.Request, c *call) {
	var req struct {
		Repo string `json:"repo"` // omitted: every repository
		Keep int    `json:"keep"`
	}
	if !decodeAdmin(w, r, c, map[string]any{"repo": &req.Repo, "keep": &req.Keep}) {
		return
	}
	c.repo = req.Repo
	if !c.p.Admin {
		reply(w, http.StatusForbidden, map[string]string{"error": "retention needs an admin token"})
		return
	}
	if req.Keep <= 0 {
		reply(w, http.StatusBadRequest, map[string]string{"error": "keep must be at least 1"})
		return
	}
	deleted := map[string][]string{}
	var err error
	if req.Repo == "" {
		deleted, err = srv.store.PruneAll(r.Context(), req.Keep)
	} else {
		var gone []string
		if gone, err = srv.store.Prune(r.Context(), req.Repo, req.Keep); len(gone) > 0 {
			deleted[req.Repo] = gone
		}
	}
	if err != nil {
		srv.deleteFailed(w, c, "prune", err)
		return
	}
	c.note = "pruned " + strconv.Itoa(len(deleted)) + " repositories"
	reply(w, http.StatusOK, map[string]any{"deleted": deleted})
}

// Repos lists the catalog.
func (s *Store) Repos() []RepoSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]RepoSummary, 0, len(s.repos))
	for _, e := range s.repos {
		out = append(out, RepoSummary{Repo: e.refs.Repo, Refs: e.refs.Refs, Latest: e.refs.Latest, Commits: len(e.refs.History)})
	}
	sortRepoSummaries(out)
	return out
}

func sortRepoSummaries(s []RepoSummary) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j].Repo < s[j-1].Repo; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// limiter is a token bucket per key.
type limiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	buckets map[string]*bucket
	swept   time.Time
}

type bucket struct {
	tokens  float64
	last    time.Time
	pending int // begun and not ended
}

func newLimiter(rate, burst float64) *limiter {
	return &limiter{rate: rate, burst: burst, buckets: map[string]*bucket{}}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.fill(key)
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// beginWait is how long a check waits for those before it from its address.
const beginWait = 10 * time.Second

// begin is for something that costs a token only if it fails, which end
// says. No more are let begin at a time than could all fail; the others wait
// for them. false when the tokens are gone.
func (l *limiter) begin(ctx context.Context, key string) bool {
	for deadline := time.Now().Add(beginWait); ; {
		l.mu.Lock()
		b := l.fill(key)
		empty, free := b.tokens < 1, b.tokens-float64(b.pending) >= 1
		if free {
			b.pending++
		}
		l.mu.Unlock()
		if free {
			return true
		}
		if empty || time.Now().After(deadline) || !sleep(ctx, 10*time.Millisecond) {
			return false
		}
	}
}

func (l *limiter) end(key string, failed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.fill(key)
	b.pending--
	if failed {
		b.tokens--
	}
}

// fill returns a key's bucket as it is now. The caller holds mu.
func (l *limiter) fill(key string) *bucket {
	now := time.Now()
	if now.Sub(l.swept) > time.Minute {
		for k, b := range l.buckets {
			if now.Sub(b.last) > 10*time.Minute && b.pending == 0 {
				delete(l.buckets, k)
			}
		}
		l.swept = now
	}
	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = math.Min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	return b
}

// ReopenFile is an audit destination that reopens its file on Reopen (call
// it on SIGHUP after logrotate moves the file).
type ReopenFile struct {
	path string
	mu   sync.Mutex
	f    *os.File
}

// OpenAuditFile opens path for appending.
func OpenAuditFile(path string) (*ReopenFile, error) {
	r := &ReopenFile{path: path}
	return r, r.Reopen()
}

func (r *ReopenFile) Reopen() error {
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	r.mu.Lock()
	old := r.f
	r.f = f
	r.mu.Unlock()
	if old != nil {
		old.Close()
	}
	return nil
}

func (r *ReopenFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.f.Write(p)
}
