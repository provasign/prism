package linkserver

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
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

// packed is a request body, compressed, and its size when it is not.
type packed struct {
	data []byte
	size int64
}

// readPacked reads a body of at most limit bytes, counted uncompressed.
// wire is how many bytes were received.
func readPacked(w http.ResponseWriter, r *http.Request, limit int64) (p packed, wire int64, err error) {
	in := &countingReader{r: http.MaxBytesReader(w, r.Body, limit)}
	var buf bytes.Buffer
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))) {
	case "", "identity":
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if p.size, err = io.Copy(zw, in); err == nil {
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
		if p.size, err = io.Copy(io.Discard, io.LimitReader(zr, limit+1)); err == nil && p.size > limit {
			err = &http.MaxBytesError{Limit: limit}
		}
	default:
		err = errEncoding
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
func (srv *Server) readUpload(w http.ResponseWriter, r *http.Request, c *call, b *Bundle) (leave func(), ok bool) {
	ctl := http.NewResponseController(w)
	_ = ctl.SetWriteDeadline(time.Now().Add(uploadTime))
	body, wire, err := readPacked(w, r, srv.opt.MaxBundleBytes)
	c.bytesIn = wire
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), uploadWait)
		defer cancel()
		if leave, err = srv.uploads.enter(ctx, body.size); err != nil {
			w.Header().Set("Retry-After", "5")
			reply(w, http.StatusServiceUnavailable, map[string]string{"error": "the server is busy with other uploads; send this one again"})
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
	code := http.StatusBadRequest
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		code = http.StatusRequestEntityTooLarge
	case errors.Is(err, errEncoding):
		code = http.StatusUnsupportedMediaType
	}
	reply(w, code, map[string]string{"error": err.Error()})
	return nil, false
}
