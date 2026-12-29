package linkserver

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

// An upload is held compressed until there is room to work on it. Storing
// one takes several times its size in memory, and before this a few large
// ones at the same moment took the server past its limit (2026-12-26: eight
// of 61 MB reached 5 GB).

// uploadWait is how long an upload waits for the ones before it. After that
// the client is told to come back.
const uploadWait = 90 * time.Second

// uploadTime is how long one upload may take in all, waiting included.
const uploadTime = 5 * time.Minute

// bigUpload is the size from which an upload's memory is collected at once.
const bigUpload = 8 << 20

var errEncoding = errors.New("the server reads uploads as JSON, plain or with Content-Encoding: gzip")

// packed is a request body, compressed, with its size when it is not and
// what it holds.
type packed struct {
	data []byte
	size int64
	shape
}

// shape counts what a JSON text makes the server allocate: its objects, and
// the values in them and in lists. Two bytes of text can be a record of
// hundreds in memory, so the size of an upload alone does not bound what
// reading it takes.
type shape struct {
	objects, values int64
	inString, esc   bool
}

func (s *shape) Write(p []byte) (int, error) {
	for _, c := range p {
		switch {
		case s.esc:
			s.esc = false
		case s.inString:
			if c == '"' {
				s.inString = false
			} else if c == '\\' {
				s.esc = true
			}
		case c == '"':
			s.inString = true
		case c == '{':
			s.objects++
		case c == ',':
			s.values++
		}
	}
	return len(p), nil
}

// The most an upload may hold for each byte a server takes. In the uploads
// of eight repositories (2026-12-28) a record takes 196 bytes or more and a
// value 30; a line number of a folded record takes about five.
const (
	bytesPerObject = 128
	bytesPerValue  = 6
)

func (s *shape) check(limit int64) error {
	if most := max(limit/bytesPerObject, 1000); s.objects > most {
		return fmt.Errorf("%w: it holds %d records, and a server that takes %d MB takes %d", errTooMany, s.objects, limit>>20, most)
	}
	if most := max(limit/bytesPerValue, 10000); s.values > most {
		return fmt.Errorf("%w: it holds %d values, and a server that takes %d MB takes %d", errTooMany, s.values, limit>>20, most)
	}
	return nil
}

// weight is what an upload counts for among those in the works.
func (p *packed) weight() int64 {
	return max(p.size, p.objects*bytesPerObject, p.values*bytesPerValue)
}

var errTooMany = errors.New("the upload is too large")

// readPacked reads a body of at most limit bytes, counted uncompressed.
// wire is how many bytes were received.
func readPacked(w http.ResponseWriter, r *http.Request, body io.ReadCloser, limit int64) (p packed, wire int64, err error) {
	in := &countingReader{r: http.MaxBytesReader(w, body, limit)}
	var buf bytes.Buffer
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))) {
	case "", "identity":
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if p.size, err = io.Copy(io.MultiWriter(zw, &p.shape), in); err == nil {
			err = zw.Close()
		}
	case "gzip":
		if _, err = buf.ReadFrom(in); err != nil {
			break
		}
		var zr *gzip.Reader
		if zr, err = gzip.NewReader(bytes.NewReader(buf.Bytes())); err != nil {
			break
		}
		// Count before anything is kept: a small body can expand a lot.
		if p.size, err = io.Copy(&p.shape, io.LimitReader(zr, limit+1)); err == nil && p.size > limit {
			err = &http.MaxBytesError{Limit: limit}
		}
	default:
		err = errEncoding
	}
	if err == nil {
		err = p.check(limit)
	}
	p.data = buf.Bytes()
	return p, in.n, err
}

// decode reads the body into v.
func (p packed) decode(v any) error {
	zr, err := gzip.NewReader(bytes.NewReader(p.data))
	if err != nil {
		return err
	}
	plain := make([]byte, p.size)
	if _, err := io.ReadFull(zr, plain); err != nil {
		return err
	}
	return json.Unmarshal(plain, v)
}

var errUploadsBusy = errors.New("the server is busy with other uploads; send this one again")

var errStalled = errors.New("the upload stopped arriving; send it again")

// smallBody is how much of an upload is read without room for it.
const smallBody = 1 << 20

// bodyStall is how long an upload may send nothing.
var bodyStall = 30 * time.Second

// arriving reads an upload's body. Compressed, bodies are smaller, but there
// can be hundreds: past its first megabyte one waits until there is room for
// all of it. A token has half of the room at most, so that one whose uploads
// do not get on is in the way of its own.
type arriving struct {
	srv    *Server
	r      *http.Request
	ctl    *http.ResponseController
	sender string
	until  time.Time // by when all of it is to be here
	n      int64
	ended  bool
	leave  func()
}

func (a *arriving) Read(p []byte) (int, error) {
	if a.leave == nil && a.n >= smallBody {
		size := a.r.ContentLength
		if size < 0 {
			size = a.srv.opt.MaxBundleBytes
		}
		ctx, cancel := context.WithTimeout(a.r.Context(), uploadWait)
		defer cancel()
		leave, err := a.srv.senders.enter(ctx, a.sender, &a.srv.bodies, size)
		if err != nil {
			return 0, errUploadsBusy
		}
		a.leave = leave
	}
	if a.ended {
		return 0, io.EOF
	}
	by := time.Now().Add(bodyStall)
	if by.After(a.until) {
		by = a.until
	}
	_ = a.ctl.SetReadDeadline(by)
	n, err := a.r.Body.Read(p)
	a.n += int64(n)
	a.ended = errors.Is(err, io.EOF)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		err = errStalled
	}
	return n, err
}

func (a *arriving) Close() error { return a.r.Body.Close() }

// close gives the room back. net/http reads the rest of a body before it
// answers; of one that is given up it is not to wait for it. After one that
// is all here net/http has set the deadline itself.
func (a *arriving) close() {
	if !a.ended {
		_ = a.ctl.SetReadDeadline(time.Now())
	}
	if a.leave != nil {
		a.leave()
		a.leave = nil
	}
}

// shares are gates in front of a gate, one for each token, of half its size:
// what one caller holds up is its own.
type shares struct {
	mu sync.Mutex
	of map[string]*share
}

type share struct {
	gate
	users int
}

// enter waits for room in the caller's share, and then in g.
func (s *shares) enter(ctx context.Context, caller string, g *gate, weight int64) (leave func(), err error) {
	s.mu.Lock()
	if s.of == nil {
		s.of = map[string]*share{}
	}
	own := s.of[caller]
	if own == nil {
		own = &share{gate: gate{max: g.max / 2}}
		s.of[caller] = own
	}
	own.users++
	s.mu.Unlock()
	done := func() {
		s.mu.Lock()
		if own.users--; own.users == 0 {
			delete(s.of, caller)
		}
		s.mu.Unlock()
	}
	first, err := own.enter(ctx, weight)
	if err != nil {
		done()
		return nil, err
	}
	second, err := g.enter(ctx, weight)
	if err != nil {
		first()
		done()
		return nil, err
	}
	return func() { second(); first(); done() }, nil
}

// gate lets work in up to a total weight, first come first served. One
// heavier than the total goes alone.
type gate struct {
	mu    sync.Mutex
	max   int64
	used  int64
	queue []*waiter
}

type waiter struct {
	weight int64
	in     chan struct{}
}

// enter waits for room; leave gives it back.
func (g *gate) enter(ctx context.Context, weight int64) (leave func(), err error) {
	w := &waiter{weight: min(weight, g.max), in: make(chan struct{})}
	g.mu.Lock()
	g.queue = append(g.queue, w)
	g.admit()
	g.mu.Unlock()
	leave = func() {
		g.mu.Lock()
		g.used -= w.weight
		g.admit()
		g.mu.Unlock()
	}
	select {
	case <-w.in: // at once: whatever ctx says by now
		return leave, nil
	default:
	}
	select {
	case <-w.in:
		return leave, nil
	case <-ctx.Done():
	}
	g.mu.Lock()
	for i, q := range g.queue {
		if q == w {
			g.queue = append(g.queue[:i], g.queue[i+1:]...)
			g.admit() // the one behind may fit
			g.mu.Unlock()
			return nil, ctx.Err()
		}
	}
	g.mu.Unlock()
	leave() // let in at the same moment
	return nil, ctx.Err()
}

func (g *gate) admit() {
	for len(g.queue) > 0 && g.used+g.queue[0].weight <= g.max {
		g.used += g.queue[0].weight
		close(g.queue[0].in)
		g.queue = g.queue[1:]
	}
}

// readUpload reads the bundle of an upload once there is room for it. ok is
// false when the request was answered with an error; leave is to be called
// when the bundle is stored.
func (srv *Server) readUpload(w http.ResponseWriter, r *http.Request, c *call, b *uploadBody) (leave func(), ok bool) {
	ctl := http.NewResponseController(w)
	_ = ctl.SetWriteDeadline(time.Now().Add(2 * uploadTime)) // to arrive, and to be stored
	if r.ContentLength > srv.opt.MaxBundleBytes {
		reply(w, http.StatusRequestEntityTooLarge, map[string]string{"error": (&http.MaxBytesError{Limit: srv.opt.MaxBundleBytes}).Error()})
		return nil, false
	}
	in := &arriving{srv: srv, r: r, ctl: ctl, sender: c.p.ID, until: time.Now().Add(uploadTime)}
	defer in.close()
	body, wire, err := readPacked(w, r, in, srv.opt.MaxBundleBytes)
	c.bytesIn = wire
	if err == nil {
		// From now on: however long it took to arrive is not its wait.
		ctx, cancel := context.WithTimeout(r.Context(), uploadWait)
		defer cancel()
		if leave, err = srv.uploads.enter(ctx, body.weight()); err != nil {
			busy(w, errUploadsBusy)
			return nil, false
		}
		if body.size > bigUpload {
			next := leave
			leave = func() {
				runtime.GC() // what this one took is free before the next begins
				next()
			}
		}
		if err = body.decode(b); err == nil {
			return leave, true
		}
		leave()
	}
	for _, again := range []error{errUploadsBusy, errStalled} {
		if errors.Is(err, again) {
			busy(w, again)
			return nil, false
		}
	}
	code := http.StatusBadRequest
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig), errors.Is(err, errTooMany):
		code = http.StatusRequestEntityTooLarge
	case errors.Is(err, errEncoding):
		code = http.StatusUnsupportedMediaType
	}
	reply(w, code, map[string]string{"error": err.Error()})
	return nil, false
}
