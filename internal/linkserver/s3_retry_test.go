package linkserver

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestS3SlowDown(t *testing.T) {
	for _, mode := range []string{"read", "write", "exhausted", "conflict", "other", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if mode == "write" {
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != "payload" || r.Header.Get("If-Match") != "old" || r.Header.Get("Authorization") == "" {
						t.Errorf("conditional request changed on attempt %d", n)
					}
				}
				switch {
				case mode == "conflict":
					w.WriteHeader(409)
				case mode == "other":
					w.WriteHeader(503)
					io.WriteString(w, "<Error><Code>Other</Code></Error>")
				case mode == "cancel":
					// Whether this answer or the end of the request is seen
					// first, there is no second attempt.
					cancel()
					w.WriteHeader(503)
					io.WriteString(w, "<Error><Code>SlowDown</Code></Error>")
				case n == 1 || mode == "exhausted":
					w.WriteHeader(503)
					io.WriteString(w, "<Error><Code>SlowDown</Code></Error>")
				default:
					w.Header().Set("ETag", "new")
					io.WriteString(w, "payload")
				}
			}))
			defer srv.Close()
			base, _ := url.Parse(srv.URL)
			b := S3Blob{bucket: "test", base: base, pathStyle: true, client: srv.Client(), creds: staticCreds{id: "test", secret: "test"}}
			if mode == "write" || mode == "conflict" {
				tag, err := b.PutIf(ctx, "refs.json", []byte("payload"), "old")
				if mode == "write" && (err != nil || tag != "new" || calls.Load() != 2) ||
					mode == "conflict" && (!errors.Is(err, ErrConflict) || calls.Load() != 1) {
					t.Fatalf("tag=%q calls=%d err=%v", tag, calls.Load(), err)
				}
				return
			}
			data, _, err := b.Get(ctx, "a=123.json", "")
			n := calls.Load()
			if mode == "read" && (err != nil || string(data) != "payload" || n != 2) ||
				mode == "exhausted" && (n != 4 || err == nil || !strings.Contains(err.Error(), "SlowDown")) ||
				mode == "other" && (n != 1 || err == nil) ||
				mode == "cancel" && (n != 1 || !errors.Is(err, context.Canceled)) {
				t.Fatalf("data=%q calls=%d err=%v", data, n, err)
			}
		})
	}
}
