package sourceread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/provasign/prism/v2/internal/linkbundle"
	"github.com/provasign/prism/v2/internal/policy"
)

// errIncomplete: the checkout has the commit, and not all of its files.
var errIncomplete = errors.New("the checkout does not have this file")

// checkout reads a commit from the objects of a repository on this machine.
// What is checked out there, changed or not, does not count.
type checkout struct{ dir, sha string }

func (checkout) String() string { return "local" }

// git runs git on the objects alone: nothing is fetched, and no replacement
// that the checkout defines is used.
func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "--literal-pathspecs", "--no-replace-objects"}, args...)...)
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(v, "="); !slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_NAMESPACE"}, name) {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	return cmd.Output()
}

// checkouts are those of one repository on this machine.
type checkouts struct {
	dirs []string // the top folder of each
	sure []bool   // false: by a name that may mean the same repository
}

// checkoutsOf looks for the checkouts of a repository. A checkout is one of it
// when it, or a remote it has, bears the name. Which commits it has does not
// matter here.
func checkoutsOf(ctx context.Context, repo string, o Options) checkouts {
	type found struct {
		dir      string
		is, sure bool
	}
	all := make([]found, len(o.Dirs))
	var wg sync.WaitGroup
	room := make(chan struct{}, 8)
	for i, dir := range o.Dirs {
		wg.Add(1)
		room <- struct{}{}
		go func() {
			defer func() { <-room; wg.Done() }()
			is, sure := isOf(ctx, dir, repo, o.Hosts)
			if !is {
				return
			}
			// Settings and files are named from the top, also when Prism
			// knows a folder further down.
			if top, err := git(ctx, dir, "rev-parse", "--show-toplevel"); err == nil {
				dir = filepath.FromSlash(strings.TrimSuffix(string(top), "\n"))
			}
			all[i] = found{dir, true, sure}
		}()
	}
	wg.Wait()
	var c checkouts
	for _, f := range all {
		if f.is {
			c.dirs, c.sure = append(c.dirs, f.dir), append(c.sure, f.sure)
		}
	}
	return c
}

// with gives the first checkout that has the commit.
func (c checkouts) with(ctx context.Context, sha string) (place, bool) {
	for i, dir := range c.dirs {
		if !c.sure[i] {
			continue
		}
		out, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", sha+"^{commit}")
		if err == nil && strings.TrimSpace(string(out)) == sha {
			return checkout{dir, sha}, true
		}
	}
	return nil, false
}

// refuse is the error for a file that one of the checkouts keeps back today.
// It keeps it back of every commit, wherever that is read from: the same
// that its links leave out. One checkout is enough.
func (c checkouts) refuse(ctx context.Context, file string) error {
	for _, dir := range c.dirs {
		tracked := map[string]bool{}
		if out, err := git(ctx, dir, append([]string{"ls-files", "-z", "--"}, policy.Settings(file)...)...); err == nil {
			for _, name := range strings.Split(string(out), "\x00") {
				tracked[name] = true
			}
		}
		if err := refused(policy.Along(dir, file, func(name string) bool { return tracked[name] }), file); err != nil {
			return fmt.Errorf("%w (by the settings of the checkout in %s)", err, dir)
		}
	}
	return nil
}

// isOf compares the names of a checkout with that of a repository. Not sure
// is a remote with the same path on a host that is an SSH alias nobody has
// explained: enough to ask for its settings, not to read from it.
func isOf(ctx context.Context, dir, repo string, hosts map[string]string) (is, sure bool) {
	want := normal(repo, hosts)
	urls, _ := git(ctx, dir, "config", "--get-regexp", `^remote\..*\.url$`)
	// As git rewrites them (url.<base>.insteadOf).
	rewritten, _ := git(ctx, dir, "remote", "-v")
	names := 0
	for _, l := range strings.Split(string(urls)+"\n"+string(rewritten), "\n") {
		_, url, ok := strings.Cut(strings.ReplaceAll(l, "\t", " "), " ")
		if !ok {
			continue
		}
		for _, kind := range []string{" (fetch)", " (push)"} {
			url = strings.TrimSuffix(url, kind)
		}
		names++
		name := normal(linkbundle.RepoName(url, dir), hosts)
		if name == want {
			return true, true
		}
		host, path, _ := strings.Cut(name, "/")
		_, wanted, _ := strings.Cut(want, "/")
		is = is || path == wanted && !strings.ContainsAny(host, ".") && hosts[host] == "" && host != "localhost" && !isFolder(url)
	}
	if names == 0 {
		same := normal(linkbundle.LocalRepoName(dir), hosts) == want
		return same, same
	}
	return is, false
}

// isFolder reports whether a remote is a folder and no host: /srv/shop, also
// on Windows, where filepath.IsAbs wants a drive, and C:/srv/shop.
func isFolder(url string) bool {
	return strings.HasPrefix(url, "/") || strings.HasPrefix(url, `\`) || len(url) > 2 && url[1] == ':' && (url[2] == '/' || url[2] == '\\')
}

// normal is the name of a repository without what differs between two ways
// to reach it: the user, the port, the case, and the alias of a host.
func normal(name string, hosts map[string]string) string {
	host, path, _ := strings.Cut(strings.ToLower(name), "/")
	host = host[strings.LastIndexByte(host, '@')+1:]
	if h, after, ok := strings.Cut(host, ":"); ok {
		host = h
		if strings.Trim(after, "0123456789") != "" {
			path = after + "/" + path // user@host:owner/name
		}
	}
	if at := hosts[host]; at != "" {
		host, _, _ = strings.Cut(at, ":")
	}
	if host == "ssh.github.com" {
		host = "github.com" // GitHub's SSH on the port of HTTPS
	}
	return host + "/" + strings.TrimSuffix(strings.Trim(path, "/"), ".git")
}

func (c checkout) entries(ctx context.Context, paths []string) ([]entry, error) {
	out, err := git(ctx, c.dir, append([]string{"ls-tree", "-z", "-l", "--full-tree", c.sha, "--"}, paths...)...)
	if err != nil {
		return nil, errIncomplete
	}
	at := map[string]entry{}
	for _, l := range bytes.Split(out, []byte{0}) {
		about, name, ok := strings.Cut(string(l), "\t")
		f := strings.Fields(about) // mode, type, object, size
		if !ok || len(f) != 4 {
			continue
		}
		e := entry{mode: f[0], oid: f[2]}
		e.size, _ = strconv.ParseInt(f[3], 10, 64)
		at[name] = e
	}
	got := make([]entry, len(paths))
	for i, p := range paths {
		got[i] = at[p]
	}
	return got, nil
}

func (c checkout) blob(ctx context.Context, oid string, _ int64) ([]byte, error) {
	data, err := git(ctx, c.dir, "cat-file", "blob", oid)
	if err != nil {
		return nil, errIncomplete
	}
	return data, nil
}
