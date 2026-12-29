package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/trust"
)

// A remote server supplies held. Never interpret it as a Git option,
// revision expression or abbreviated object name.
func commitID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// advanceBranch returns false,nil for a superseded build or when origin
// confirms a different tip and local history cannot establish the order.
// A shallow checkout, a rewrite and a missing object can all make
// merge-base fail. Only the exact origin tip can authorize a rewrite.
func advanceBranch(root, ref, target, held string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1")
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	remoteRef := "refs/heads/" + ref
	if _, err := git("check-ref-format", remoteRef); err != nil || !commitID(target) {
		return false, errors.New("invalid target commit or branch")
	}
	ancestor := func(a, b string) bool {
		if !commitID(a) || !commitID(b) {
			return false
		}
		_, err := git("merge-base", "--is-ancestor", a, b)
		return err == nil
	}
	ahead := ancestor(held, target)
	behind := ancestor(target, held)
	if ahead {
		// A checkout can be from an abandoned fork of an older published
		// commit. If local tracking information disagrees, consult origin.
		tracked, err := git("rev-parse", "--verify", "refs/remotes/origin/"+ref)
		if err != nil || tracked == target || ancestor(tracked, target) {
			return true, nil
		}
	}
	if _, err := git("remote", "get-url", "origin"); err != nil {
		if behind {
			return false, nil
		}
		return false, errors.New("history is inconclusive and no origin is configured")
	}
	if trust.For(root).Untrusted {
		if behind {
			return false, nil
		}
		return false, errors.New("history is inconclusive and an untrusted checkout cannot query origin")
	}
	out, err := git("ls-remote", "--exit-code", "--refs", "origin", remoteRef)
	tip, name, ok := strings.Cut(out, "\t")
	if err != nil || !ok || name != remoteRef || !commitID(tip) {
		return false, fmt.Errorf("cannot confirm %s at origin, check branch existence and CI credentials", remoteRef)
	}
	if tip == target {
		return true, nil
	}
	// A shallow CI checkout may have neither the previous upload nor
	// the next merge. A readable, different tip is enough to skip safely.
	fmt.Fprintf(os.Stderr, "workspace push: origin/%s now points to %s, this job built %s\n", ref, shortSHA(tip), shortSHA(target))
	return false, nil
}
