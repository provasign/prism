package linkserver

import (
	"bytes"
	"compress/gzip"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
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
	w.Header().Set("Content-Type", "application/json")
	var body bytes.Buffer
	_ = json.NewEncoder(&body).Encode(v)
	if rec, ok := w.(*recorder); ok && rec.gzip && body.Len() >= gzipFrom {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Vary", "Accept-Encoding")
		w.WriteHeader(code)
		zw, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
		_, _ = zw.Write(body.Bytes())
		_ = zw.Close()
		return
	}
	w.WriteHeader(code)
	_, _ = w.Write(body.Bytes())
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
