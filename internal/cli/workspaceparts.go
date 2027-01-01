package cli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/linkbundle"
	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/policy"
	"github.com/provasign/prism/v2/internal/trust"
	"github.com/provasign/prism/v2/internal/version"
)

// partsReader names what reads the checkout: two readings of one tree by
// the same reader give the same parts. What the repository keeps back is a
// part of it: settings that are in no commit change what is sent of one.
func partsReader(root string, may *policy.Policy) string {
	grove := "unknown"
	if g, ok := version.LinkedGrove(); ok {
		grove = g.Version
	}
	mode := "trusted"
	if trust.For(root).Untrusted {
		mode = "untrusted"
	}
	for _, k := range []string{"GROVE_NATIVE", "GROVE_NATIVE_LANGUAGES", "GROVE_NATIVE_DISABLED_LANGUAGES"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			mode += " " + strings.ToLower(k) + "=" + v
		}
	}
	if said := may.String(); said != "" {
		mode += fmt.Sprintf(", keeps back %x", sha256.Sum256([]byte(said)))[:26]
	}
	return fmt.Sprintf("prism %s, grove %s, format %d, %s", version.Version, grove, linkserver.FormatVersion, mode)
}

// gitRun runs git in dir. code is its exit status, -1 when it did not run.
func gitRun(dir string, wait time.Duration, args ...string) (out string, code int) {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	if cmd.Env = trust.GitEnv(dir); cmd.Env == nil {
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	}
	data, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return strings.TrimSpace(string(data)), 0
	case errors.As(err, &exit):
		return "", exit.ExitCode()
	}
	return "", -1
}

// pushSameTree is the first step of `workspace push --missing-only`: a
// commit whose files the server holds already, read by the same Prism, is
// stored without reading them. done says that the push is finished, with its
// exit code. Otherwise the checkout is read, and how, unless the server takes
// bundles whole only, says how it is sent.
func pushSameTree(root, server, repo, ref string) (how *linkserver.PartsPush, done bool, code int) {
	fail := func(v any) (*linkserver.PartsPush, bool, int) {
		fmt.Fprintln(os.Stderr, "workspace push:", v)
		return nil, true, 1
	}
	head, _ := gitRun(root, 30*time.Second, "rev-parse", "HEAD")
	tree, _ := gitRun(root, 30*time.Second, "rev-parse", "HEAD^{tree}")
	if head == "" || tree == "" {
		return fail("--missing-only needs a git commit to compare with what the server holds")
	}
	if out, _ := gitRun(root, 60*time.Second, "status", "--porcelain", "--untracked-files=no", "--ignore-submodules=dirty"); out != "" {
		return fail("the tree has uncommitted changes, so its commit does not describe it; commit first")
	}
	if repo == "" {
		repo = linkbundle.LocalRepoName(root)
	}
	if ref == "" {
		ref, _ = gitRun(root, 30*time.Second, "symbolic-ref", "--quiet", "--short", "HEAD")
	}
	may, err := policyOf(root)
	if err != nil {
		return fail(err)
	}
	how = &linkserver.PartsPush{Reader: partsReader(root, may), Tree: tree,
		Advance: func(held string) (bool, error) { return advanceBranch(root, ref, head, held) },
		Notify:  func(retry string) { fmt.Fprintln(os.Stderr, "workspace push:", retry) }}
	res, base, err := linkserver.PushSameTree(context.Background(), server,
		linkserver.Bundle{Repo: repo, SHA: head, Ref: ref, Created: time.Now().UTC().Format(time.RFC3339)}, *how)
	switch {
	case errors.Is(err, linkserver.ErrNoParts):
		fmt.Fprintln(os.Stderr, "workspace push: this link server is from before uploads in parts, so the whole bundle is sent; upgrade it for --missing-only")
		return nil, false, 0
	case errors.Is(err, linkserver.ErrSuperseded):
		fmt.Fprintln(os.Stderr, "workspace push:", err)
		return nil, true, 0
	case err != nil:
		return fail(err)
	case res.Stored == "":
		return how, false, 0
	}
	branch := ref
	if branch == "" {
		branch = "no branch"
	}
	fmt.Printf("pushed %s@%s (%s) to %s: %d reference(s), %d declaration(s); its files are those of %s, which the server holds, so nothing was read or sent\n",
		repo, shortSHA(head), branch, server, res.Refs, res.Defs, shortSHA(base))
	return nil, true, 0
}
