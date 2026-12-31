package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/provasign/prism/v2/internal/config"
	"github.com/provasign/prism/v2/internal/sensitive"
	"github.com/provasign/prism/v2/internal/sourceread"
	"github.com/provasign/prism/v2/internal/trust"
	"github.com/provasign/prism/v2/internal/workspace"
)

// workspaceRead prints lines of a file of another repository at one commit.
// The link server is not asked, and does not hear of it.
func workspaceRead(args []string) int {
	const usage = "usage: prism workspace read <repository>@<commit> <file> [<from>-<to>] [--json]"
	asJSON := false
	it := newArgIter("workspace read", args)
	for it.next() {
		if it.Flag != "--json" {
			return it.unknown()
		}
		asJSON = true
	}
	if len(it.Pos) < 2 || len(it.Pos) > 3 {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	lines := ""
	if len(it.Pos) == 3 {
		lines = it.Pos[2]
	}
	r, err := sourceread.Parse(it.Pos[0], it.Pos[1], lines)
	if err != nil {
		fmt.Fprintf(os.Stderr, "workspace read: %v\n%s\n", err, usage)
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, "workspace read:", err)
		return 1
	}
	root, _ := cliRoot("")
	if trust.For(root).Untrusted {
		return fail(errors.New("this repository is not trusted, so other repositories are not read from here"))
	}
	cfg, err := config.LoadFromDir(root)
	if err != nil {
		return fail(err)
	}
	if cfg.WarnProblems(); cfg.SensitiveUnclear {
		return fail(errors.New("the prism.yaml here may name files in sensitive_paths, and is written in a way that Prism does not read"))
	}
	sensitive.Add(cfg.SensitivePaths...)
	hosts, err := sourceread.Hosts(os.Getenv("PRISM_SOURCE_HOSTS"))
	if err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a, err := sourceread.Read(ctx, r, sourceread.Options{Dirs: checkouts(root, cfg), Hosts: hosts})
	if err != nil {
		return fail(err)
	}
	if asJSON {
		data, _ := json.MarshalIndent(a, "", " ")
		if _, err := fmt.Println(string(data)); err != nil {
			return 1
		}
		return 0
	}
	fmt.Printf("// %s  %s:%d-%d of %d  @%s\n", a.Repo, a.File, a.From, a.To, a.Lines, a.SHA)
	fmt.Print(a.Text)
	if a.Next > 0 {
		end := min(a.Lines, a.Next+sourceread.MaxLines-1)
		if r.To > 0 {
			end = min(end, r.To)
		}
		fmt.Printf("// go on with %d-%d\n", a.Next, end)
	}
	return 0
}

// checkouts lists the repositories on this machine that Prism knows of.
func checkouts(root string, cfg *config.Config) []string {
	dirs := []string{root}
	add := func(dir string) {
		if dir != "" && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	if ws := workspace.Load(root, cfg); ws != nil {
		for _, r := range ws.Linked() {
			add(r.Path)
		}
	}
	for _, r := range workspace.Known() {
		add(r.Path)
	}
	return dirs
}
