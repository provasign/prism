// Package linkservercmd is the command line of the link server: serving,
// tokens, and the upkeep of a store. cmd/prism-link-server is this and
// nothing else; `prism link-server` runs it too, for scripts and charts
// written before the server was a program of its own.
package linkservercmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/provasign/prism/v2/internal/flagiter"
	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/version"
)

// usage is the help text; %[1]s is the command it is run as.
const usage = `usage:
  %[1]s <storage> [serve options]
  %[1]s token create --tokens <file> --name <name> [--upload <repo-glob>]... [--read <repo-glob>]... [--admin] [--expires 90d]
  %[1]s token list   --tokens <file>
  %[1]s token revoke --tokens <file> <id>
  %[1]s prune   <storage> [--repo <name>] [--keep N]
  %[1]s delete  <storage> --repo <name> [--sha <commit>]
  %[1]s check   <storage>
  %[1]s backup  <storage> --to <dir>
  %[1]s restore <storage> --from <dir>

storage, one of:
  --dir <store>                                   a local directory (one host)
  --s3 s3://bucket[/prefix] [--s3-endpoint URL] [--s3-region R] [--s3-path-style]
      AWS S3 or any S3-compatible store (MinIO, Ceph RGW, StorageGRID, ECS, ...)
      credentials: AWS_ACCESS_KEY_ID/AWS_SECRET_ACCESS_KEY[/AWS_SESSION_TOKEN], or AWS_ROLE_ARN + AWS_WEB_IDENTITY_TOKEN_FILE
  --azure https://<account>.blob.core.windows.net/<container>[/prefix] [--azure-path-style]
      Azure Blob Storage, Azure Stack Hub, Azurite
      credentials: AZURE_STORAGE_KEY, AZURE_STORAGE_SAS_TOKEN, AZURE_FEDERATED_TOKEN_FILE or AZURE_CLIENT_SECRET
      (+ AZURE_CLIENT_ID, AZURE_TENANT_ID), or AZURE_USE_MANAGED_IDENTITY=1
  --gcs gs://bucket[/prefix] [--gcs-endpoint URL]
      Google Cloud Storage; credentials: GOOGLE_APPLICATION_CREDENTIALS, else the metadata server
      (GKE workload identity, GCE, Cloud Run); STORAGE_EMULATOR_HOST for an emulator

serve options:
  --tokens <file>        per-token credentials (see token create); else PRISM_LINK_TOKEN, one shared token
  --authz-url <url>      ask your platform who a caller is and which repositories it may read: the
                         server POSTs the caller's credential, the platform answers with repository
                         patterns; no usable answer refuses the request. Tokens from --tokens are
                         still accepted and are not sent. PRISM_AUTHZ_TOKEN: the server's own
                         credential to that URL
  --authz-ttl D          how long an answer from --authz-url is used (default 60s)
  --no-auth              serve without credentials (refused otherwise)
  --addr <host>          listen address (default: every interface)   --port N (default 8890)
  --tls-cert F --tls-key F [--client-ca F]   HTTPS, and mTLS with --client-ca
  --ops-addr host:port   plain-HTTP /health and /metrics (for probes and scraping)
  --audit-log <file|->   one JSON line per request (default: stdout)
  --rate N               requests/s per token, burst 2N (default 50; 0 = off)
  --max-conns N          concurrent connections (default 512)
  --service-map <repo>   take a service map (prism-services.yaml) from this repository's uploads; none otherwise
  --max-bundle-mb N      upload size limit (default 64)
  --keep N               commits kept per repository (default 20; 0 = keep all)
  --refresh D            re-read other replicas' uploads every D (default 10s)
  --cache-mb N           memory for recently read parts of bundles (default 256; 0 = no limit);
                         the key index is held on top of it
  --trust-proxy          take client addresses from X-Forwarded-For, as your proxy added them
  --proxy-hops N         with --trust-proxy: how many of your proxies a request passes (default 1)
  --single-replica       run on a shared store that ignores conditional writes (start-up checks
                         them and refuses such a store otherwise); never run a second replica on it
Guide: docs/LINK_SERVER.md`

// prog is the command as the person typed it, for help and hints.
var prog = "prism-link-server"

// Run runs the link server's command line and returns its exit code. as is
// how it was called: "prism-link-server" or "prism link-server".
func Run(as string, args []string) int {
	prog = as
	if len(args) > 0 {
		switch args[0] {
		case "token":
			return token(args[1:])
		case "prune", "delete", "check", "backup", "restore":
			return admin(args[0], args[1:])
		case "version":
			fmt.Println(prog, version.Version)
			return 0
		case "help":
			fmt.Println(usageText())
			return 0
		}
	}
	return serve(args)
}

func usageText() string { return fmt.Sprintf(usage, prog) }

func unknown(it *flagiter.Iter) int { return flagiter.Unknown(it.Cmd, it.Flag, prog+" help") }

func usageErr(msg string) int {
	if msg != "" {
		fmt.Fprintln(os.Stderr, "link-server:", msg)
	}
	fmt.Fprintln(os.Stderr, usageText())
	return 2
}

// storageFlags select the backend.
type storageFlags struct {
	dir, s3, s3Endpoint, s3Region string
	azure, gcs, gcsEndpoint       string
	s3PathStyle, azurePathStyle   bool
}

// take consumes a storage flag; ok is false when the flag is not one.
func (sf *storageFlags) take(it *flagiter.Iter) (handled bool, rc int) {
	switch it.Flag {
	case "--dir", "--s3", "--s3-endpoint", "--s3-region", "--azure", "--gcs", "--gcs-endpoint":
		v, err := it.Value()
		if err != nil {
			return true, flagiter.UsageError(err)
		}
		switch it.Flag {
		case "--dir":
			sf.dir = v
		case "--s3":
			sf.s3 = v
		case "--s3-endpoint":
			sf.s3Endpoint = v
		case "--s3-region":
			sf.s3Region = v
		case "--azure":
			sf.azure = v
		case "--gcs":
			sf.gcs = v
		case "--gcs-endpoint":
			sf.gcsEndpoint = v
		}
		return true, -1
	case "--s3-path-style":
		sf.s3PathStyle = true
		return true, -1
	case "--azure-path-style":
		sf.azurePathStyle = true
		return true, -1
	}
	return false, -1
}

func (sf *storageFlags) open(ctx context.Context) (linkserver.Blob, error) {
	n := 0
	for _, v := range []string{sf.dir, sf.s3, sf.azure, sf.gcs} {
		if v != "" {
			n++
		}
	}
	switch {
	case n > 1:
		return nil, errors.New("pass one of --dir, --s3, --azure or --gcs")
	case sf.dir != "":
		return linkserver.OpenFS(sf.dir)
	case sf.s3 != "":
		return linkserver.OpenS3(ctx, linkserver.S3Config{URL: sf.s3, Endpoint: sf.s3Endpoint, Region: sf.s3Region, PathStyle: sf.s3PathStyle})
	case sf.azure != "":
		return linkserver.OpenAzure(ctx, linkserver.AzureConfig{URL: sf.azure, PathStyle: sf.azurePathStyle})
	case sf.gcs != "":
		return linkserver.OpenGCS(ctx, linkserver.GCSConfig{URL: sf.gcs, Endpoint: sf.gcsEndpoint})
	}
	return nil, errors.New("no storage: pass --dir <store>, --s3 s3://bucket[/prefix], --azure https://<account>.blob.core.windows.net/<container>[/prefix] or --gcs gs://bucket[/prefix]")
}

func serve(args []string) int {
	var sf storageFlags
	addr, port := "", 8890
	var lc linkserver.ListenConfig
	var af authFlags
	auditPath := "-"
	trustProxy, singleReplica := false, false
	serviceMap := ""
	rate, keep, maxMB, cacheMB, hops := 50.0, linkserver.DefaultKeep, 64, 256, 1
	refresh := 10 * time.Second
	it := flagiter.New("link-server", args)
	for it.Next() {
		handled, rc := sf.take(it)
		if !handled {
			handled, rc = af.take(it)
		}
		if handled {
			if rc >= 0 {
				return rc
			}
			continue
		}
		switch it.Flag {
		case "--addr":
			v, ok := it.Raw()
			if !ok || v == "" || strings.ContainsAny(v, "/ ") {
				fmt.Fprintln(os.Stderr, "link-server: --addr needs a host or IP address to listen on, such as 127.0.0.1")
				return 2
			}
			addr = strings.TrimSuffix(strings.TrimPrefix(v, "["), "]")
		case "--port":
			p, err := it.PositiveInt()
			if err != nil {
				return flagiter.UsageError(err)
			}
			port = p
		case "--audit-log", "--tls-cert", "--tls-key", "--client-ca", "--ops-addr", "--rate", "--max-conns", "--max-bundle-mb", "--keep", "--refresh", "--cache-mb", "--proxy-hops":
			flag := it.Flag
			v, err := it.Value()
			if err != nil {
				return flagiter.UsageError(err)
			}
			switch flag {
			case "--audit-log":
				auditPath = v
			case "--tls-cert":
				lc.TLSCert = v
			case "--tls-key":
				lc.TLSKey = v
			case "--client-ca":
				lc.ClientCA = v
			case "--ops-addr":
				lc.OpsAddr = v
			case "--rate":
				f, err := strconv.ParseFloat(v, 64)
				if err != nil || f < 0 {
					return usageErr("--rate needs a number >= 0")
				}
				rate = f
			case "--refresh":
				d, err := time.ParseDuration(v)
				if err != nil || d < 0 {
					return usageErr("--refresh needs a duration such as 10s")
				}
				refresh = d
			default:
				n, err := strconv.Atoi(v)
				if err != nil || n < 0 || (n == 0 && flag != "--keep" && flag != "--cache-mb") {
					return usageErr(flag + " needs a whole number")
				}
				*map[string]*int{"--max-conns": &lc.MaxConns, "--max-bundle-mb": &maxMB, "--keep": &keep, "--cache-mb": &cacheMB, "--proxy-hops": &hops}[flag] = n
			}
		case "--service-map":
			v, err := it.Value()
			if err != nil {
				return flagiter.UsageError(err)
			}
			serviceMap = strings.TrimSuffix(v, ".git")
		case "--trust-proxy":
			trustProxy = true
		case "--single-replica":
			singleReplica = true
		default:
			return unknown(it)
		}
	}
	if len(it.Pos) > 0 {
		return flagiter.Unknown("link-server", it.Pos[0], prog+" help")
	}
	if hops != 1 && !trustProxy {
		return usageErr("--proxy-hops needs --trust-proxy")
	}
	if lc.ClientCA != "" && lc.TLSCert == "" {
		return usageErr("--client-ca needs --tls-cert and --tls-key")
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	blob, err := sf.open(ctx)
	if err != nil {
		return usageErr(err.Error())
	}
	if sf.dir == "" && !sharedStoreUsable(ctx, blob, singleReplica, logger) {
		return 1
	}
	store, err := linkserver.OpenStore(ctx, blob, linkserver.Options{Keep: keep, CacheBytes: cacheMB << 20})
	if err != nil {
		fmt.Fprintln(os.Stderr, "link-server:", err)
		return 1
	}

	auth, checks, rc := af.open(logger)
	if rc >= 0 {
		return rc
	}
	audit, rc := openAudit(auditPath, logger)
	if rc >= 0 {
		return rc
	}
	srv := linkserver.NewServer(store, linkserver.ServerOptions{Auth: auth, Audit: audit, Log: logger, Rate: rate,
		MaxBundleBytes: int64(maxMB) << 20, TrustProxy: trustProxy, ProxyHops: hops, AccessChecks: checks, ServiceMap: serviceMap})
	go store.Run(ctx, refresh, func(err error) { logger.Error("catalog refresh failed", "err", err) })

	go store.Watch(ctx, logger)

	lc.Addr = net.JoinHostPort(addr, strconv.Itoa(port))
	scheme := "http"
	if lc.TLSCert != "" {
		scheme = "https"
		if lc.ClientCA != "" {
			scheme = "https+mTLS"
		}
	}
	logger.Info("prism link server", "version", version.Version, "listen", lc.Addr, "scheme", scheme, "store", store.Describe(), "auth", auth.Describe(),
		"ops", lc.OpsAddr, "keep", keep, "rate", rate, "refresh", refresh.String(), "cacheMB", cacheMB)
	// Kept for scripts that read the v1.3 start-up line.
	fmt.Fprintf(os.Stderr, "prism link server on %s: %s\n", lc.Addr, store.Describe())
	if err := linkserver.Serve(ctx, srv, lc); err != nil {
		fmt.Fprintln(os.Stderr, "link-server:", err)
		return 1
	}
	return 0
}

func parseExpiry(v string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(v, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days <= 0 {
			return 0, fmt.Errorf("bad --expires %q", v)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("bad --expires %q (use 90d or 720h)", v)
	}
	return d, nil
}

func token(args []string) int {
	if len(args) == 0 {
		return usageErr("token needs create, list or revoke")
	}
	sub := args[0]
	var file string
	var spec linkserver.TokenSpec
	it := flagiter.New("link-server token", args[1:])
	for it.Next() {
		switch it.Flag {
		case "--tokens", "--name", "--upload", "--read", "--expires":
			flag := it.Flag
			v, err := it.Value()
			if err != nil {
				return flagiter.UsageError(err)
			}
			switch flag {
			case "--tokens":
				file = v
			case "--name":
				spec.Name = v
			case "--upload":
				spec.Upload = append(spec.Upload, v)
			case "--read":
				spec.Read = append(spec.Read, v)
			case "--expires":
				d, err := parseExpiry(v)
				if err != nil {
					return usageErr(err.Error())
				}
				spec.Expires = d
			}
		case "--admin":
			spec.Admin = true
		default:
			return unknown(it)
		}
	}
	if file == "" {
		return usageErr("token " + sub + " needs --tokens <file>")
	}
	switch sub {
	case "create":
		secret, t, err := linkserver.CreateToken(file, spec)
		if err != nil {
			fmt.Fprintln(os.Stderr, "link-server token create:", err)
			return 1
		}
		fmt.Fprintf(os.Stderr, "created token %s (%s); the secret below is shown once and stored only as a hash:\n", t.ID, t.Name)
		fmt.Println(secret)
		return 0
	case "list":
		ts, err := linkserver.ListTokens(file)
		if err != nil {
			fmt.Fprintln(os.Stderr, "link-server token list:", err)
			return 1
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tUPLOAD\tREAD\tADMIN\tCREATED\tEXPIRES")
		for _, t := range ts {
			exp := t.Expires
			if exp == "" {
				exp = "never"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%v\t%s\t%s\n", t.ID, t.Name, strings.Join(t.Upload, ","), strings.Join(t.Read, ","), t.Admin, t.Created, exp)
		}
		tw.Flush()
		return 0
	case "revoke":
		if len(it.Pos) != 1 {
			return usageErr("token revoke needs one token id")
		}
		if err := linkserver.RevokeToken(file, it.Pos[0]); err != nil {
			fmt.Fprintln(os.Stderr, "link-server token revoke:", err)
			return 1
		}
		fmt.Printf("revoked %s; a running server stops accepting it within a second\n", it.Pos[0])
		return 0
	}
	return usageErr("token needs create, list or revoke")
}

func admin(sub string, args []string) int {
	var sf storageFlags
	repo, sha, to, from := "", "", "", ""
	keep := linkserver.DefaultKeep
	asJSON := false
	it := flagiter.New("link-server "+sub, args)
	destructive := sub == "delete" || sub == "prune"
	seen := make(map[string]bool)
	for it.Next() {
		if destructive {
			if seen[it.Flag] {
				return usageErr("repeated " + it.Flag)
			}
			seen[it.Flag] = true
		}
		if handled, rc := sf.take(it); handled {
			if rc >= 0 {
				return rc
			}
			continue
		}
		switch it.Flag {
		case "--repo", "--sha", "--to", "--from", "--keep":
			flag := it.Flag
			if destructive && flag != "--repo" && !(sub == "delete" && flag == "--sha") && !(sub == "prune" && flag == "--keep") {
				return unknown(it)
			}
			v, err := it.Value()
			if err != nil {
				return flagiter.UsageError(err)
			}
			if destructive && strings.TrimSpace(v) == "" {
				return usageErr(flag + " needs a value")
			}
			switch flag {
			case "--repo":
				repo = v
			case "--sha":
				sha = v
			case "--to":
				to = v
			case "--from":
				from = v
			case "--keep":
				n, err := strconv.Atoi(v)
				if err != nil || n < 1 {
					return usageErr("--keep needs a whole number >= 1")
				}
				keep = n
			}
		case "--json":
			if destructive {
				return unknown(it)
			}
			asJSON = true
		default:
			return unknown(it)
		}
	}
	if destructive {
		if len(it.Pos) != 0 {
			return usageErr(sub + " takes no positional arguments")
		}
		if sub == "delete" && repo == "" {
			return usageErr("delete needs --repo <name>")
		}
		if sf.dir != "" && (sf.s3 != "" || sf.azure != "" || sf.gcs != "") {
			return usageErr("pass just one storage backend")
		}
		if sf.s3 == "" && (sf.s3Endpoint != "" || sf.s3Region != "" || sf.s3PathStyle) ||
			sf.azure == "" && sf.azurePathStyle || sf.gcs == "" && sf.gcsEndpoint != "" {
			return usageErr("storage options must match the selected backend")
		}
	}
	ctx := context.Background()
	if sf.dir != "" && sub != "restore" {
		// Not created here: a mistyped store would be reported as an empty one.
		if _, err := linkserver.OpenExistingFS(sf.dir); err != nil {
			fmt.Fprintln(os.Stderr, "link-server "+sub+":", err)
			return 1
		}
	}
	blob, err := sf.open(ctx)
	if err != nil {
		return usageErr(err.Error())
	}
	switch sub {
	case "backup":
		if to == "" {
			return usageErr("backup needs --to <dir>")
		}
		dst, err := linkserver.OpenFS(to)
		if err != nil {
			fmt.Fprintln(os.Stderr, "link-server backup:", err)
			return 1
		}
		n, err := linkserver.Copy(ctx, blob, dst)
		if err != nil {
			fmt.Fprintln(os.Stderr, "link-server backup:", err)
			return 1
		}
		fmt.Printf("backed up %d objects from %s to %s\n", n, blob.Describe(), to)
		return 0
	case "restore":
		if from == "" {
			return usageErr("restore needs --from <dir>")
		}
		src, err := linkserver.OpenExistingFS(from)
		if err != nil {
			fmt.Fprintln(os.Stderr, "link-server restore:", err)
			return 1
		}
		n, err := linkserver.Copy(ctx, src, blob)
		if err != nil {
			fmt.Fprintln(os.Stderr, "link-server restore:", err)
			return 1
		}
		fmt.Printf("restored %d objects from %s to %s; run %s check on it\n", n, from, blob.Describe(), prog)
		return 0
	}
	store, err := linkserver.OpenStore(ctx, blob, linkserver.Options{})
	if err != nil {
		fmt.Fprintln(os.Stderr, "link-server "+sub+":", err)
		return 1
	}
	switch sub {
	case "check":
		return checkStore(ctx, store, blob.Describe(), asJSON)
	case "delete":
		if sha != "" {
			if err := store.DeleteCommit(ctx, repo, sha); err != nil {
				fmt.Fprintln(os.Stderr, "link-server delete:", err)
				return 1
			}
			fmt.Printf("deleted %s@%s\n", repo, sha)
			return 0
		}
		n, err := store.DeleteRepo(ctx, repo)
		if err != nil {
			fmt.Fprintln(os.Stderr, "link-server delete:", err)
			return 1
		}
		fmt.Printf("deleted %s (%d objects)\n", repo, n)
		return 0
	case "prune":
		return prune(ctx, store, repo, keep)
	}
	return usageErr("")
}

func checkStore(ctx context.Context, store *linkserver.Store, description string, asJSON bool) int {
	repos, bundles, problems, err := store.Check(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "link-server check:", err)
		return 1
	}
	if asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"repositories": repos, "bundles": bundles, "problems": problems})
	} else {
		fmt.Printf("%d repositories, %d bundles, %d problems in %s\n", repos, bundles, len(problems), description)
		for _, p := range problems {
			fmt.Printf("  %s: %s\n", p.Key, p.Issue)
		}
	}
	if len(problems) > 0 {
		return 1
	}
	return 0
}

// prune runs retention on one repository, or with repo "" on all.
func prune(ctx context.Context, store *linkserver.Store, repo string, keep int) int {
	deleted, repos := map[string][]string{}, 1
	var err error
	if repo == "" {
		repos = len(store.Repos())
		deleted, err = store.PruneAll(ctx, keep)
	} else {
		deleted[repo], err = store.Prune(ctx, repo, keep)
	}
	if err != nil && repo != "" {
		fmt.Fprintln(os.Stderr, "link-server prune:", err)
		return 1
	}
	total := 0
	for _, r := range slices.Sorted(maps.Keys(deleted)) {
		if n := len(deleted[r]); n > 0 {
			fmt.Printf("%s: deleted %d commits\n", r, n)
			total += n
		}
	}
	fmt.Printf("pruned %d commits across %d repositories (keeping %d per repository)\n", total, repos, keep)
	if err != nil {
		fmt.Fprintln(os.Stderr, "link-server prune:", err)
		return 1
	}
	return 0
}

// authFlags select who may call the server.
type authFlags struct {
	tokens, authzURL string
	authzTTL         time.Duration
	noAuth           bool
}

// take consumes a credential flag; handled is false when the flag is not one.
func (af *authFlags) take(it *flagiter.Iter) (handled bool, rc int) {
	switch it.Flag {
	case "--no-auth":
		af.noAuth = true
		return true, -1
	case "--tokens", "--authz-url", "--authz-ttl":
		flag := it.Flag
		v, err := it.Value()
		if err != nil {
			return true, flagiter.UsageError(err)
		}
		switch flag {
		case "--tokens":
			af.tokens = v
		case "--authz-url":
			af.authzURL = v
		default:
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return true, usageErr("--authz-ttl needs a duration such as 60s")
			}
			af.authzTTL = d
		}
		return true, -1
	}
	return false, -1
}

// open picks the credential model; rc >= 0 is an exit code. checks is the
// access webhook's counters, nil without --authz-url.
//
// Order: a token this server issued (--tokens), then the shared token
// (PRISM_LINK_TOKEN), then the access webhook (--authz-url), which sees
// only credentials the first two did not accept.
func (af *authFlags) open(logger *slog.Logger) (auth linkserver.Authenticator, checks func() (int64, int64, int64, int64), rc int) {
	shared := linkserver.ClientToken()
	var rest linkserver.Authenticator // for credentials that are not this server's tokens
	if shared != "" {
		rest = linkserver.SharedToken(shared)
	}
	switch {
	case af.authzTTL > 0 && af.authzURL == "":
		return nil, nil, usageErr("--authz-ttl needs --authz-url")
	case af.authzURL != "" && af.noAuth:
		return nil, nil, usageErr("--authz-url and --no-auth cannot be combined: one asks who may read, the other lets everyone in")
	case af.authzURL != "":
		wa, err := linkserver.NewWebhookAuth(linkserver.WebhookConfig{URL: af.authzURL, TTL: af.authzTTL,
			Token: os.Getenv("PRISM_AUTHZ_TOKEN"), Before: rest})
		if err != nil {
			return nil, nil, usageErr(err.Error())
		}
		if wa.ClearText() {
			logger.Warn("--authz-url is not HTTPS: callers' credentials cross the network to it unencrypted")
		}
		rest, checks = wa, wa.AccessChecks
	}
	switch {
	case af.tokens != "":
		ta, err := linkserver.OpenTokenFile(af.tokens)
		if err != nil {
			fmt.Fprintln(os.Stderr, "link-server: --tokens:", err)
			return nil, nil, 1
		}
		ta.Fallback = rest
		auth = ta
		if shared != "" {
			logger.Warn("PRISM_LINK_TOKEN is also accepted: one shared secret with every right; unset it once every client has its own token")
		}
	case rest != nil:
		auth = rest
		if shared != "" {
			logger.Warn("one shared token (PRISM_LINK_TOKEN) with every right; use --tokens for per-pipeline and per-team tokens")
		}
	case af.noAuth:
		auth = linkserver.OpenAuth{}
		logger.Warn("NO AUTHENTICATION: anyone who can reach this port can read and upload bundles")
	default:
		return nil, nil, usageErr("no credentials: pass --tokens <file> (see `" + prog + " token create`), --authz-url <url>, set PRISM_LINK_TOKEN, or pass --no-auth")
	}
	return auth, checks, -1
}

// openAudit opens the audit destination ("-" stdout, "off", or a
// file reopened on SIGHUP); rc >= 0 is an exit code.
func openAudit(auditPath string, logger *slog.Logger) (io.Writer, int) {
	var audit io.Writer = os.Stdout
	var reopen func() error
	switch auditPath {
	case "-", "":
	case "off":
		audit = nil
	default:
		f, err := linkserver.OpenAuditFile(auditPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "link-server: --audit-log:", err)
			return nil, 1
		}
		audit, reopen = f, f.Reopen
	}
	if reopen != nil {
		hup := make(chan os.Signal, 1)
		signal.Notify(hup, syscall.SIGHUP)
		go func() {
			for range hup {
				if err := reopen(); err != nil {
					logger.Error("audit log reopen failed", "err", err)
				}
			}
		}()
	}

	return audit, -1
}

// sharedStoreUsable checks a shared store honours compare-and-swap, or
// replicas lose each other's branch updates without an error. A store that
// ignores it is accepted only with --single-replica.
func sharedStoreUsable(ctx context.Context, blob linkserver.Blob, singleReplica bool, logger *slog.Logger) bool {
	err := linkserver.VerifyConditionalWrites(ctx, blob)
	if err == nil {
		return true
	}
	if !errors.Is(err, linkserver.ErrNoConditionalWrites) {
		fmt.Fprintf(os.Stderr, "link-server: %s: %v\n", blob.Describe(), err)
		return false
	}
	if singleReplica {
		logger.Warn("store without conditional writes: safe only as the single replica (--single-replica)", "store", blob.Describe())
		return true
	}
	fmt.Fprintf(os.Stderr, "link-server: %s: %v\n  Use a store that supports conditional writes, or run exactly one replica with --single-replica.\n", blob.Describe(), err)
	return false
}
