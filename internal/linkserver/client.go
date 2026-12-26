package linkserver

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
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
	for try := 0; ; try++ {
		wait, err := postOnce(ctx, server, path, body, out)
		if wait == 0 || try == rateLimitWaits {
			return err
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return err
		case <-t.C:
		}
	}
}

// retryAfter is how long a refused request is to wait, at most 5 seconds.
func retryAfter(h http.Header) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After")))
	if err != nil || n < 1 {
		n = 1
	}
	return min(time.Duration(n)*time.Second, 5*time.Second)
}

// postOnce sends one request; wait is set when the server is over its limit
// for this token and says to send it again.
func postOnce(ctx context.Context, server, path string, body []byte, out any) (wait time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(server, "/")+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if t := ClientToken(); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	client, err := httpClient()
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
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
		return 0, fmt.Errorf("%s: %s", resp.Status, e.Error)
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
	format, _, err = PushMap(ctx, server, b)
	return format, err
}

// PushMap is PushAny, and says how much of the bundle's service map the
// server did not take.
func PushMap(ctx context.Context, server string, b Bundle) (format, ignored int, err error) {
	var ack struct {
		MapIgnored int `json:"mapIgnored"`
	}
	err = post(ctx, server, "/link/bundle", b, &ack)
	if err != nil && b.Format > 2 && strings.Contains(err.Error(), "is newer than this server accepts") {
		// The refusal names the newest format the server takes.
		accepted := 2
		if m := acceptsUpTo.FindStringSubmatch(err.Error()); m != nil {
			if n, convErr := strconv.Atoi(m[1]); convErr == nil && n >= 2 && n < b.Format {
				accepted = n
			}
		}
		b.Downgrade(accepted)
		err = post(ctx, server, "/link/bundle", b, &ack)
	}
	return b.Format, ack.MapIgnored, err
}

var acceptsUpTo = regexp.MustCompile(`\(up to (\d+)\)`)

// AskConsumers asks a server who references keys.
func AskConsumers(ctx context.Context, server string, req ConsumersRequest) (ConsumersResponse, error) {
	var resp ConsumersResponse
	err := post(ctx, server, "/link/consumers", req, &resp)
	return resp, err
}

// DefineAnswer is a define reply: the declaring repositories, and how many
// uploaded repositories the caller's token may not read (not searched).
type DefineAnswer struct {
	Repos      []RepoDefs `json:"repos"`
	Unreadable int        `json:"unreadable,omitempty"`
}

// AskDefine asks a server where key is declared.
func AskDefine(ctx context.Context, server, key string) (DefineAnswer, error) {
	var resp DefineAnswer
	err := post(ctx, server, "/link/define", map[string]string{"key": key}, &resp)
	return resp, err
}

// MaxDefineKeys is how many keys one define request may name.
const MaxDefineKeys = 200

// AskDefineMany asks a server where each of keys is declared, in one
// request. many is false when the server, an older one, answers one key at
// a time.
func AskDefineMany(ctx context.Context, server string, keys []string) (answers map[string]DefineAnswer, many bool, err error) {
	var resp struct {
		Answers map[string]DefineAnswer `json:"answers"`
	}
	if err := post(ctx, server, "/link/define", map[string][]string{"keys": keys}, &resp); err != nil {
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
		clientVal = &http.Client{Timeout: 60 * time.Second, Transport: tr}
	})
	return clientVal, clientErr
}
