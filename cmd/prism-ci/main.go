// Command prism-ci builds and queries immutable local structural indexes.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/provasign/prism/v2/internal/parts"
	"github.com/provasign/prism/v2/internal/parts/budget"
)

const usage = `prism-ci <command> -store DIR [options]
  ci      -repo TREE -repository ID -to NEW_DIR (-plan FILE | -checkpoint | -base PUBLIC_ID) [-recover-from FILE] [index options]
  ci-plan -repository ID [-from OFFER_DIR | -reset-policy]
  ci-base -repository ID
  index   -repo TREE [-module DIR ...] [-buckets N] [-jobs N] [-check] [-analyzers LIST [-untrusted] | -java-context FILE -native-context FILE] [-resolver] [-memory-mib N]
  status  [-snapshot ID] [-freshness]
  sync    -to SECOND_STORE [-snapshot ID] [-checkpoint]
  stage   -to NEW_DIR -repository ID [-snapshot LOCAL_ID] [-base PUBLIC_ID]
  receive -from DIR -repository ID [-storage-stats | -reset-policy -base OLD_HEAD] [-jobs N] [-memory-mib N]
  scrub   -repository ID [-history] [-jobs N] [-memory-mib N]
  lookup  [-snapshot ID] NAME
  search  [-snapshot ID] [-path FILE_OR_DIR] [-limit N] TEXT
  callers [-snapshot ID] NAME
  refs    [-snapshot ID] [-kind EDGE] NAME
  verify  [-snapshot ID] [-repo TREE] [-module DIR ...] [-buckets N] [-analyzers LIST [-untrusted] | -java-context FILE -native-context FILE] [-memory-mib N]

Use -repository ID with read commands for an authorized published snapshot.
Use an external, dedicated store directory. -java-context runs local javac on
an exported Gradle model. -check compares the result with a fresh build.
For ci, -store defaults to PRISM_CACHE_DIR. Keep this directory private to trusted builders.
Use -memory-mib or PRISM_PARTS_MEMORY_MIB for a sampled index/verify/receive/scrub/ci budget.
Zero disables the guard. Memory reports go to stderr. Successful commands emit JSON.`

type workerCommand struct {
	store, repo, snap, kind, to, from, repository, base string
	checkpoint, freshnessOnly                           bool
	resetPolicy, storageStats, history                  bool
	path                                                string
	limit                                               int
	opt                                                 parts.Options
	memory                                              string
	recovery, plan                                      string
	arg                                                 string
}

func run(ctx context.Context, args []string) (result error) {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd := args[0]
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		fmt.Println(usage)
		return nil
	}
	var c workerCommand
	if err := c.parse(cmd, args[1:]); err != nil {
		return err
	}
	s, err := parts.Open(c.store)
	if err != nil {
		return err
	}
	if c.memory != "" && c.memory != "0" {
		mib, e := strconv.ParseInt(c.memory, 10, 64)
		if e != nil {
			return errors.New("memory-mib must be an integer in MiB")
		}
		var g *budget.Guard
		ctx, g, err = budget.Start(ctx, mib, c.opt.JavaContext != "" || c.opt.NativeContext != "" || c.opt.Analyzers != "", func(e error) {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(75)
		})
		if err != nil {
			return err
		}
		defer func() {
			info, e := g.Stop()
			fmt.Fprintln(os.Stderr, info)
			if e != nil {
				result = e
			}
		}()
	}
	return c.execute(ctx, cmd, s)
}

func (c *workerCommand) parse(cmd string, args []string) error {
	untrusted := false
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	if cmd == "ci" {
		c.store = os.Getenv("PRISM_CACHE_DIR")
	}
	f.StringVar(&c.store, "store", c.store, "directory for immutable objects")
	if cmd == "status" {
		f.BoolVar(&c.freshnessOnly, "freshness", false, "report the pin, Git context and source changes without the part list")
	}
	if cmd != "index" && cmd != "sync" {
		f.StringVar(&c.repository, "repository", "", "public repository ID")
	}
	if cmd == "stage" || cmd == "ci" {
		f.StringVar(&c.to, "to", "", "new staging directory")
		f.StringVar(&c.base, "base", "", "accepted public parent, empty for checkpoint")
	}
	if cmd == "ci" {
		f.BoolVar(&c.checkpoint, "checkpoint", false, "seed an empty receiver")
		f.StringVar(&c.plan, "plan", "", "initial receiver ci-plan JSON")
		f.StringVar(&c.recovery, "recover-from", "", "force a fresh build using the ci-base JSON for -base")
	}
	if cmd == "ci-plan" || cmd == "receive" {
		f.BoolVar(&c.resetPolicy, "reset-policy", false, "plan or install a new policy checkpoint, cutting off all previous history")
	}
	if cmd == "receive" {
		f.StringVar(&c.base, "base", "", "expected old head for -reset-policy")
	}
	if cmd == "ci-plan" {
		f.StringVar(&c.from, "from", "", "directory containing only the offered manifest files")
	}
	if cmd == "receive" {
		f.StringVar(&c.from, "from", "", "staged publication")
		f.BoolVar(&c.storageStats, "storage-stats", false, "include installed object read counts and bytes")
	}
	if cmd == "scrub" {
		f.BoolVar(&c.history, "history", false, "include all accepted ancestors")
	}
	if cmd != "index" && cmd != "receive" && cmd != "scrub" && cmd != "ci" && cmd != "ci-base" && cmd != "ci-plan" {
		f.StringVar(&c.snap, "snapshot", "", "pinned snapshot digest (defaults to CURRENT)")
	}
	if cmd == "index" || cmd == "verify" || cmd == "receive" || cmd == "scrub" || cmd == "ci" {
		c.memory = os.Getenv("PRISM_PARTS_MEMORY_MIB")
		f.Func("memory-mib", "sampled process and compiler memory budget in MiB, 0 disables", func(value string) error {
			if value == "" {
				return errors.New("memory-mib requires an integer")
			}
			c.memory = value
			return nil
		})
		f.IntVar(&c.opt.Jobs, "jobs", 4, "parallel readers and parsers")
	}
	if cmd == "index" || cmd == "verify" || cmd == "ci" {
		f.StringVar(&c.repo, "repo", "", "source checkout")
		f.StringVar(&c.opt.Analyzers, "analyzers", "", "run Grove's compiler passes: all, or a list such as go,java")
		f.BoolVar(&untrusted, "untrusted", envTrue("GROVE_UNTRUSTED"), "for outside code: -analyzers runs none of the repository's own build tools")
		f.StringVar(&c.opt.NativeContext, "native-context", "", "trusted compiler targets for Go, TypeScript/JavaScript, Rust, C and C++")
		f.StringVar(&c.opt.JavaContext, "java-context", "", "trusted Java compile contexts exported by scripts/parts/java-context.gradle")
		f.IntVar(&c.opt.Buckets, "buckets", 0, "0 sizes modules automatically, 1..1024 selects fixed buckets per module")
		f.Func("module", "additional module root relative to the checkout (repeatable)", func(s string) error { c.opt.Modules = append(c.opt.Modules, s); return nil })
	}
	if cmd == "index" || cmd == "ci" {
		f.BoolVar(&c.opt.Resolver, "resolver", false, "cache declarations and resolve eligible method and function edits locally")
		f.BoolVar(&c.opt.Check, "check", false, "validate with a clean rebuild before publishing")
	}
	if cmd == "search" {
		f.StringVar(&c.path, "path", "", "repository-relative file or directory")
		f.IntVar(&c.limit, "limit", 50, "maximum matching lines, 1..1000")
	}
	if cmd == "refs" {
		f.StringVar(&c.kind, "kind", "*", "edge kind or *")
	}
	if cmd == "sync" {
		f.StringVar(&c.to, "to", "", "local replica store")
		f.BoolVar(&c.checkpoint, "checkpoint", false, "seed an empty replica with just the selected snapshot")
	}
	if cmd == "callers" {
		c.kind = "calls"
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	// As on a laptop, the repository is the operator's own unless they say
	// otherwise. A file in it has no say.
	c.opt.TrustBuild = c.opt.Analyzers != "" && !untrusted
	need := 0
	if cmd == "lookup" || cmd == "callers" || cmd == "refs" || cmd == "search" {
		need = 1
	}
	if f.NArg() != need || need == 1 && f.Arg(0) == "" {
		return errors.New(usage)
	}
	c.arg = f.Arg(0)
	return nil
}

// envTrue reads a switch by Grove's rules for it.
func envTrue(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func readPlan(file, kind string, limit int64, dest any) error {
	in, err := os.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > limit || json.Unmarshal(raw, dest) != nil {
		return fmt.Errorf("invalid %s file", kind)
	}
	return nil
}

func (c workerCommand) receive(ctx context.Context, s *parts.Store) (any, error) {
	if c.resetPolicy {
		if c.storageStats {
			return nil, errors.New("-storage-stats is unavailable with -reset-policy")
		}
		return s.ResetPolicy(ctx, c.from, c.repository, c.base, c.opt.Jobs)
	}
	if c.base != "" {
		return nil, errors.New("-base requires -reset-policy")
	}
	if !c.storageStats {
		return s.Receive(ctx, c.from, c.repository, c.opt.Jobs)
	}
	tr, stats, err := s.ReceiveWithStats(ctx, c.from, c.repository, c.opt.Jobs)
	return struct {
		parts.Transfer
		Storage parts.StorageStats
	}{tr, stats}, err
}

// printNotes tells the job's log why an analyzer fell short.
func printNotes(r parts.Result) {
	for _, note := range r.Notes {
		fmt.Fprintln(os.Stderr, "prism-ci: "+note)
	}
}

func (c workerCommand) execute(ctx context.Context, cmd string, s *parts.Store) error {
	var err error
	var data any
	if c.repository != "" && cmd != "stage" && cmd != "receive" && cmd != "scrub" && cmd != "ci" && cmd != "ci-base" && cmd != "ci-plan" {
		if c.repo != "" || c.opt.JavaContext != "" || c.opt.NativeContext != "" || c.opt.Analyzers != "" {
			return errors.New("published snapshots support offline verification only")
		}
		s, err = s.Published(ctx, c.repository, c.snap)
		if err != nil {
			return err
		}
	}
	switch cmd {
	case "ci-plan":
		if c.resetPolicy {
			if c.from != "" {
				return errors.New("policy reset planning cannot accept an offer")
			}
			var head string
			head, err = s.ResetBase(ctx, c.repository)
			data = struct{ Expected string }{head}
		} else {
			data, err = s.CIPlan(ctx, c.repository, c.from)
		}
	case "ci-base":
		data, err = s.CIBase(ctx, c.repository)
	case "ci":
		config := parts.CIOptions{Options: c.opt, Repository: c.repository, Base: c.base, Checkpoint: c.checkpoint}
		if c.plan != "" {
			config.Plan = &parts.CIPlan{}
			if err := readPlan(c.plan, "ci-plan", 65536, config.Plan); err != nil {
				return err
			}
		}
		if c.recovery != "" {
			config.Recovery = &parts.CIBase{}
			if err := readPlan(c.recovery, "ci-base", 64<<20, config.Recovery); err != nil {
				return err
			}
		}
		var r parts.CIResult
		r, err = s.CI(ctx, c.repo, c.to, config)
		data = r
		printNotes(r.Index)
	case "stage":
		data, err = s.Stage(ctx, c.to, c.repository, c.snap, c.base)
	case "receive":
		data, err = c.receive(ctx, s)
	case "scrub":
		data, err = s.Scrub(ctx, c.repository, c.opt.Jobs, c.history)
	case "sync":
		dest, e := parts.Open(c.to)
		if e != nil {
			return e
		}
		if c.checkpoint {
			data, err = s.Checkpoint(ctx, dest, c.snap)
		} else {
			data, err = s.Sync(ctx, dest, c.snap)
		}
	case "index":
		if c.repo == "" {
			return errors.New("index requires -repo")
		}
		var r parts.Result
		r, err = s.Index(ctx, c.repo, c.opt)
		data = r
		printNotes(r)
	case "status", "verify":
		var m parts.Manifest
		c.snap, m, err = s.Snapshot(c.snap)
		if cmd == "status" && errors.Is(err, parts.ErrUnindexed) {
			data = struct{ Freshness parts.Freshness }{parts.Freshness{State: "unindexed"}}
			err = nil
			break
		}
		if err != nil {
			return err
		}
		var freshness *parts.Freshness
		if cmd == "status" {
			info, e := s.SourceStatus(ctx, c.snap)
			if e != nil {
				return e
			}
			freshness = &info
			if c.freshnessOnly {
				data = struct {
					Snapshot  string
					Freshness parts.Freshness
				}{c.snap, info}
				break
			}
		}
		if cmd == "verify" {
			if err = s.Verify(ctx, c.snap, c.repo, c.opt); err != nil {
				return err
			}
		}
		for i := range m.Parts {
			m.Parts[i].Declarations = nil
			m.Parts[i].References = nil
		}
		data = struct {
			Snapshot                   string
			Freshness                  *parts.Freshness `json:",omitempty"`
			Verified, ComparedToSource bool
			parts.Manifest
		}{c.snap, freshness, cmd == "verify", c.repo != "", m}
	case "search":
		result, e := s.Search(ctx, c.snap, c.arg, c.path, c.limit)
		if e != nil {
			return e
		}
		var hits []string
		for _, hit := range result.Matches {
			hits = append(hits, hit.File)
		}
		data = struct {
			parts.TextResult
			Freshness parts.Freshness
		}{result, s.QueryFreshness(ctx, result.Snapshot, hits, c.path, true)}
	case "lookup", "refs", "callers":
		result, e := s.Query(ctx, c.snap, c.arg, c.kind)
		if e != nil {
			return e
		}
		var hits []string
		for _, def := range result.Declarations {
			hits = append(hits, def.File)
		}
		data = struct {
			parts.Matches
			Freshness parts.Freshness
		}{result, s.QueryFreshness(ctx, result.Snapshot, hits, "", false)}
	default:
		return errors.New(usage)
	}
	if err != nil {
		return err
	}
	if budget.From(ctx) != nil {
		if err = budget.Commit(ctx); err != nil {
			return err
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(data)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, budget.ErrLimit) {
			os.Exit(75)
		}
		os.Exit(1)
	}
}
