package linkserver

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Handler serves the store over HTTP with one shared token (the v1.3
// model); an empty token serves everyone. Server builds the full handler
// with per-token scopes, audit, limits and metrics.
func (s *Store) Handler(token string) http.Handler {
	var auth Authenticator = OpenAuth{}
	if token != "" {
		auth = SharedToken(token)
	}
	return NewServer(s, ServerOptions{Auth: auth}).Handler()
}

func reply(w http.ResponseWriter, code int, v any) {
	body := encoded(w, v)
	w.WriteHeader(code)
	_, _ = w.Write(body)
}

// encoded is v as the body of an answer, compressed if it is worth it.
func encoded(w http.ResponseWriter, v any) []byte {
	w.Header().Set("Content-Type", "application/json")
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	if rec, ok := w.(*recorder); !ok || !rec.gzip || body.Len() < gzipFrom {
		return body.Bytes()
	}
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Set("Vary", "Accept-Encoding")
	var small bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&small, gzip.BestSpeed)
	_, _ = zw.Write(body.Bytes())
	_ = zw.Close()
	return small.Bytes()
}

const (
	// sendingRoom is how much of large encoded answers waits to be read by
	// those who asked, a token's at most half of it.
	sendingRoom = 128 << 20
	// sendStall is how long an asker may take for each sendPiece of one.
	sendStall = 30 * time.Second
	sendPiece = 256 << 10
)

// answer sends what a question found. The room the request took to find it
// is given back first: how fast the asker reads is up to the asker.
func (srv *Server) answer(w http.ResponseWriter, r *http.Request, c *call, v any) {
	body := encoded(w, v)
	if len(body) <= sendPiece {
		c.done()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
		return
	}
	// At once or not at all: it would wait with the room others need.
	now, cancel := context.WithCancel(r.Context())
	cancel()
	leave, err := srv.readers.enter(now, c.p.ID, &srv.sending, int64(len(body)))
	c.done()
	if err != nil {
		w.Header().Del("Content-Encoding")
		busy(w, errAnswersBusy)
		return
	}
	defer leave()
	ctl := http.NewResponseController(w)
	w.WriteHeader(http.StatusOK)
	for len(body) > 0 {
		_ = ctl.SetWriteDeadline(time.Now().Add(sendStall))
		n := min(len(body), sendPiece)
		if _, err := w.Write(body[:n]); err != nil {
			return
		}
		body = body[n:]
	}
}

// gzipFrom is the size from which an answer is worth compressing.
const gzipFrom = 1400

func takesGzip(r *http.Request) bool {
	for _, v := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, q, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(v, " ", "")), ";")
		if name == "gzip" {
			return q != "q=0" && q != "q=0.0"
		}
	}
	return false
}

// constantEq compares secrets without leaking their length through time.
func constantEq(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
