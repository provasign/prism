package core

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/provasign/prism/v2/internal/grove"
	"github.com/provasign/prism/v2/internal/linkbundle"
	"github.com/provasign/prism/v2/internal/linkserver"
	"github.com/provasign/prism/v2/internal/version"
	"github.com/provasign/prism/v2/internal/workspace"
)

// An index is made of what is in the files and nothing of the machine: a
// file is known by its content. So one that CI built serves a laptop, which
// then indexes only what differs. The compiler passes over a large
// repository take minutes, and loading an index a second.
//
// A saved index is a line of JSON that says what it is, then the database,
// compressed. It holds names, signatures, doc comments and the call graph.
// It is for the repository's own people: whoever can write it can make
// Prism say what they like about the code, so it is taken only from where
// the user says, and only for the same repository and the same resolver.

// SavedIndex describes a saved index.
type SavedIndex struct {
	Format   int    `json:"format"`
	Repo     string `json:"repo"`
	Head     string `json:"head,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Resolver string `json:"resolver"`
	Prism    string `json:"prism"`
	Created  string `json:"created"`
	Size     int64  `json:"size"`   // of the database, not compressed
	SHA256   string `json:"sha256"` // of the same
}

const (
	savedIndexFormat = 1
	// rootMark stands for the checkout's directory, which the compilers'
	// messages kept with the index name.
	rootMark        = "\x02root\x02"
	maxSavedIndex   = 20 << 30
	savedHeaderSize = 64 << 10
)

// readOnly is the address of a database that is not to be changed.
func readOnly(file string) string {
	return "file:" + strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(filepath.ToSlash(file)) + "?mode=ro"
}

func indexPath(root string) string { return filepath.Join(root, ".grove", "grove.db") }

// SaveIndex writes the index under root to file.
func SaveIndex(ctx context.Context, root, file string) (SavedIndex, error) {
	var s SavedIndex
	if _, err := os.Stat(indexPath(root)); err != nil {
		return s, fmt.Errorf("no index under %s", root)
	}
	st, err := grove.ReadIndexState(ctx, root)
	if err != nil {
		return s, err
	}
	if st.Unfinished {
		return s, fmt.Errorf("the index under %s is not finished; run prism index first", root)
	}
	dir, err := os.MkdirTemp(filepath.Dir(mustAbsolute(file)), ".prism-index-")
	if err != nil {
		return s, err
	}
	defer os.RemoveAll(dir)
	copied := filepath.Join(dir, "index.db")
	// A consistent copy, without the pages an index in use leaves behind.
	db, err := sql.Open("sqlite", readOnly(indexPath(root)))
	if err != nil {
		return s, err
	}
	_, err = db.ExecContext(ctx, "VACUUM INTO ?", copied)
	db.Close()
	if err != nil {
		return s, fmt.Errorf("copy the index: %w", err)
	}
	if err := rewriteMeta(ctx, copied, func(k, v string) (string, bool) {
		if k == "native-retry" || k == "index-progress" {
			return "", false // when this machine tries again is not another's business
		}
		for _, r := range rootSpellings(root) {
			v = strings.ReplaceAll(v, r, rootMark)
		}
		return v, true
	}); err != nil {
		return s, err
	}
	s = SavedIndex{Format: savedIndexFormat, Repo: linkbundle.LocalRepoName(root), Head: st.Head, Ref: st.Ref, Resolver: st.Resolver,
		Prism: version.Version, Created: time.Now().UTC().Format(time.RFC3339)}
	in, err := os.Open(copied)
	if err != nil {
		return s, err
	}
	defer in.Close()
	h := sha256.New()
	if s.Size, err = io.Copy(h, in); err != nil {
		return s, err
	}
	s.SHA256 = hex.EncodeToString(h.Sum(nil))
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return s, err
	}
	tmp := filepath.Join(dir, "out")
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return s, err
	}
	z := gzip.NewWriter(out)
	head, _ := json.Marshal(s)
	_, err = z.Write(append(head, '\n'))
	if err == nil {
		_, err = io.Copy(z, in)
	}
	if e := z.Close(); err == nil {
		err = e
	}
	if e := out.Close(); err == nil {
		err = e
	}
	if err != nil {
		return s, err
	}
	return s, os.Rename(tmp, file)
}

func mustAbsolute(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// rootSpellings are the ways a message may name a directory, the longest
// first: on macOS /tmp is also /private/tmp.
func rootSpellings(root string) []string {
	out := []string{root}
	if r, err := filepath.EvalSymlinks(root); err == nil && r != root {
		if len(r) > len(root) {
			out = []string{r, root}
		} else {
			out = append(out, r)
		}
	}
	return out
}

func rewriteMeta(ctx context.Context, file string, change func(k, v string) (string, bool)) error {
	db, err := sql.Open("sqlite", file)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT key, value FROM meta")
	if err != nil {
		return err
	}
	type kv struct{ k, v string }
	var all []kv
	for rows.Next() {
		var x kv
		if err := rows.Scan(&x.k, &x.v); err != nil {
			rows.Close()
			return err
		}
		all = append(all, x)
	}
	rows.Close()
	for _, x := range all {
		v, keep := change(x.k, x.v)
		switch {
		case !keep:
			_, err = db.ExecContext(ctx, "DELETE FROM meta WHERE key = ?", x.k)
		case v != x.v:
			_, err = db.ExecContext(ctx, "UPDATE meta SET value = ? WHERE key = ?", v, x.k)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ErrIndexExists is returned by LoadIndex when root has an index and it was
// not told to replace it.
var ErrIndexExists = errors.New("this checkout has an index already")

// LoadIndex puts a saved index under root, which an index run then brings
// up to date. from is a file or an https address.
func LoadIndex(ctx context.Context, root, from string, replace bool) (SavedIndex, error) {
	var s SavedIndex
	if _, err := os.Stat(indexPath(root)); err == nil && !replace {
		return s, ErrIndexExists
	}
	src, err := openSaved(ctx, from)
	if err != nil {
		return s, err
	}
	from = shownAddress(from) // from here on it is only named
	defer src.Close()
	z, err := gzip.NewReader(bufio.NewReader(src))
	if err != nil {
		return s, fmt.Errorf("%s is not a saved index: %w", from, err)
	}
	r := bufio.NewReaderSize(z, savedHeaderSize)
	line, err := r.ReadSlice('\n')
	if err != nil || json.Unmarshal(line, &s) != nil || s.Format == 0 {
		return s, fmt.Errorf("%s is not a saved index", from)
	}
	switch {
	case s.Format > savedIndexFormat:
		return s, fmt.Errorf("%s was saved by a newer Prism (%s)", from, s.Prism)
	case s.Resolver != grove.ResolverVersion:
		return s, fmt.Errorf("%s was saved by Prism %s, whose resolver differs from this one's: nothing of it could be kept", from, s.Prism)
	case s.Repo != linkbundle.LocalRepoName(root):
		return s, fmt.Errorf("%s is the index of %s, and this is %s", from, linkserver.CleanName(s.Repo, 256), linkbundle.LocalRepoName(root))
	case s.Size <= 0 || s.Size > maxSavedIndex:
		return s, fmt.Errorf("%s says it holds %d bytes", from, s.Size)
	}
	groveDir := filepath.Dir(indexPath(root))
	if err := os.MkdirAll(groveDir, 0o700); err != nil {
		return s, err
	}
	tmp, err := os.CreateTemp(groveDir, "loading-*.db")
	if err != nil {
		return s, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, s.Size+1))
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return s, fmt.Errorf("read %s: %w", from, err)
	}
	if n != s.Size || hex.EncodeToString(h.Sum(nil)) != s.SHA256 {
		return s, fmt.Errorf("%s is damaged: its content is not what it says", from)
	}
	if err := checkSaved(ctx, tmp.Name()); err != nil {
		return s, fmt.Errorf("%s: %w", from, err)
	}
	if err := rewriteMeta(ctx, tmp.Name(), func(_, v string) (string, bool) {
		return strings.ReplaceAll(v, rootMark, root), true
	}); err != nil {
		return s, err
	}
	if _, err := grove.RemoveIndex(ctx, root); err != nil {
		return s, err
	}
	// What is written beside it is this checkout's own, and no part of git's.
	if ignore := filepath.Join(groveDir, ".gitignore"); !exists(ignore) {
		_ = os.WriteFile(ignore, []byte("*\n"), 0o600)
	}
	return s, os.Rename(tmp.Name(), indexPath(root))
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// checkSaved refuses a database that is more than an index: one with code
// in it, or broken.
func checkSaved(ctx context.Context, file string) error {
	db, err := sql.Open("sqlite", readOnly(file))
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT type, name FROM sqlite_master")
	if err != nil {
		return fmt.Errorf("not an index: %w", err)
	}
	tables := map[string]bool{}
	for rows.Next() {
		var typ, name string
		if err := rows.Scan(&typ, &name); err != nil {
			rows.Close()
			return err
		}
		switch {
		case typ == "trigger", typ == "view" && name != "edges_v":
			rows.Close()
			return fmt.Errorf("not an index: it has a %s named %s", typ, linkserver.CleanName(name, 64))
		case typ == "table":
			tables[name] = true
		}
	}
	rows.Close()
	for _, t := range []string{"symbols", "file_index", "meta"} {
		if !tables[t] {
			return fmt.Errorf("not an index: it has no table %s", t)
		}
	}
	var ok string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&ok); err != nil || ok != "ok" {
		return fmt.Errorf("the database is damaged: %s %v", ok, err)
	}
	return nil
}

// SavedIndexAddress fills in {repo} in an address of PRISM_INDEX_CACHE. That
// is read from the environment and not from prism.yaml: a repository must
// not be able to say where its reader's token is sent.
func SavedIndexAddress(pattern, root string) string {
	repo := linkbundle.LocalRepoName(root)
	if strings.Contains(pattern, "://") {
		repo = url.PathEscape(repo)
	} else {
		repo = strings.NewReplacer("/", "__", ":", "_").Replace(repo)
	}
	return strings.ReplaceAll(pattern, "{repo}", repo)
}

// openSaved opens a file, or an address with the token of
// PRISM_INDEX_CACHE_TOKEN.
// shownAddress is a file or an address as a message names it: a build log
// keeps what it is given, and an address can carry a password or a signed
// query.
func shownAddress(from string) string {
	if !strings.Contains(from, "://") {
		return from
	}
	from = workspace.RedactURL(from)
	if i := strings.IndexAny(from, "?#"); i >= 0 {
		from = from[:i]
	}
	return from
}

func openSaved(ctx context.Context, from string) (io.ReadCloser, error) {
	if !strings.Contains(from, "://") {
		return os.Open(from)
	}
	u, err := url.Parse(from)
	if err != nil {
		return nil, fmt.Errorf("%s is not an address", shownAddress(from))
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, fmt.Errorf("%s: a saved index is fetched over https", shownAddress(from))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "prism")
	if t := os.Getenv("PRISM_INDEX_CACHE_TOKEN"); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	// A redirect to another host does not take the token along: net/http
	// drops the header then.
	client := &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many redirects")
		}
		if r.URL.Scheme != "https" && !local {
			return errors.New("redirected away from https")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the outer error quotes the whole address
		}
		return nil, fmt.Errorf("%s: %w", shownAddress(from), err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", shownAddress(from), resp.Status)
	}
	return resp.Body, nil
}
