package linkserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Blob is the storage a Store runs on: named objects with an ETag, and a
// compare-and-swap write so several server replicas can move a
// repository's branches without losing each other's updates. Keys are
// slash-separated ("github.com~acme~app/refs.json").
type Blob interface {
	// Get returns the object and its ETag. With ifNoneMatch equal to the
	// current ETag it returns ErrNotModified; a missing object is ErrNotFound.
	Get(ctx context.Context, key, ifNoneMatch string) ([]byte, string, error)
	// GetRange returns n bytes of the object starting at off; a missing
	// object is ErrNotFound. Fewer bytes are returned when the object ends
	// before off+n.
	GetRange(ctx context.Context, key string, off, n int64) ([]byte, error)
	// Put writes an object unconditionally.
	Put(ctx context.Context, key string, data []byte) error
	// PutIf writes only if the object's ETag is still ifMatch; an empty
	// ifMatch means the object must not exist yet. A lost race is ErrConflict.
	PutIf(ctx context.Context, key string, data []byte, ifMatch string) (string, error)
	// List returns every key under prefix, sorted.
	List(ctx context.Context, prefix string) ([]string, error)
	// Delete removes an object; a missing one is not an error.
	Delete(ctx context.Context, key string) error
	// Describe names the backend for logs ("dir /var/lib/prism-links").
	Describe() string
}

var (
	ErrNotFound    = errors.New("not found")
	ErrNotModified = errors.New("not modified")
	ErrConflict    = errors.New("changed by another writer")
)

// FSBlob stores objects as files under a directory. It serves one host:
// compare-and-swap holds a lock file per key, which is safe between the
// processes of one machine but not across machines sharing a network file
// system. Several replicas need the S3 backend.
type FSBlob struct {
	dir    string
	opened os.FileInfo // dir as it was at open, for Ping
	mu     sync.Mutex  // serialises PutIf inside this process
}

// OpenFS returns a filesystem backend rooted at dir, creating it.
func OpenFS(dir string) (*FSBlob, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	st, err := statDir(dir)
	if err != nil {
		return nil, err
	}
	return &FSBlob{dir: dir, opened: st}, nil
}

// OpenExistingFS is OpenFS for a directory that is to be there: a mistyped
// one would be created, and be an empty store.
func OpenExistingFS(dir string) (*FSBlob, error) {
	if st, err := os.Stat(dir); err != nil {
		return nil, err
	} else if !st.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	return OpenFS(dir)
}

func (b *FSBlob) Describe() string { return "dir " + b.dir }

func (b *FSBlob) path(key string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(key))
	if key == "" || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("bad object key " + key)
	}
	return filepath.Join(b.dir, clean), nil
}

func etagOf(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func (b *FSBlob) Get(_ context.Context, key, ifNoneMatch string) ([]byte, string, error) {
	p, err := b.path(key)
	if err != nil {
		return nil, "", err
	}
	data, err := readFileShared(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	tag := etagOf(data)
	if ifNoneMatch != "" && ifNoneMatch == tag {
		return nil, tag, ErrNotModified
	}
	return data, tag, nil
}

func (b *FSBlob) GetRange(_ context.Context, key string, off, n int64) ([]byte, error) {
	p, err := b.path(key)
	if err != nil {
		return nil, err
	}
	var f *os.File
	err = retryWhileLocked(func() (err error) { f, err = os.Open(p); return err })
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	got, err := f.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:got], nil
}

// rangeOf cuts [off, off+n) out of a whole object, for a server that
// answered a ranged read with the whole object.
func rangeOf(data []byte, off, n int64) []byte {
	if off >= int64(len(data)) {
		return nil
	}
	end := off + n
	if end > int64(len(data)) {
		end = int64(len(data))
	}
	return data[off:end]
}

// storeClient is the HTTP client of an object-store backend. A server has
// many reads to one host in flight; connections are kept for the next read
// instead of being opened again.
func storeClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 2 * maxStoreReads
	tr.MaxIdleConnsPerHost = maxStoreReads + 64
	return &http.Client{Timeout: 2 * time.Minute, Transport: tr}
}

func rangeHeader(off, n int64) string { return fmt.Sprintf("bytes=%d-%d", off, off+n-1) }

func (b *FSBlob) Put(_ context.Context, key string, data []byte) error {
	p, err := b.path(key)
	if err != nil {
		return err
	}
	return writeFileAtomic(p, data)
}

func (b *FSBlob) PutIf(ctx context.Context, key string, data []byte, ifMatch string) (string, error) {
	p, err := b.path(key)
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	unlock, err := lockFile(ctx, p+".lock")
	if err != nil {
		return "", err
	}
	defer unlock()
	cur, err := readFileShared(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if ifMatch != "" {
			return "", ErrConflict
		}
	case err != nil:
		return "", err
	default:
		if ifMatch == "" || etagOf(cur) != ifMatch {
			return "", ErrConflict
		}
	}
	if err := writeFileAtomic(p, data); err != nil {
		return "", err
	}
	return etagOf(data), nil
}

func (b *FSBlob) List(_ context.Context, prefix string) ([]string, error) {
	var out []string
	// A prefix that names a directory is listed from that directory. The
	// walk used to start at the store's root for every prefix, so each
	// upload's retention read all of a 20,000-repository store.
	start := b.dir
	if i := strings.LastIndexByte(prefix, '/'); i > 0 {
		sub, err := b.path(prefix[:i] + "/x")
		if err != nil {
			return nil, err
		}
		start = filepath.Dir(sub)
		if _, err := os.Stat(start); errors.Is(err, fs.ErrNotExist) {
			_, err := os.Stat(b.dir) // nothing there yet, or no store
			return nil, err
		}
	}
	visit := func(p string, d fs.DirEntry, err error) error {
		// Of the store itself, an empty list would say it holds nothing; of
		// a directory another writer holds, that its repository is gone.
		if err != nil && (p == start && !(start != b.dir && errors.Is(err, fs.ErrNotExist)) || lockedByAnother(runtime.GOOS, err)) {
			return err
		}
		if err != nil || d.IsDir() {
			return nil
		}
		name := d.Name()
		if strings.HasSuffix(name, ".tmp") || strings.HasSuffix(name, ".lock") {
			return nil
		}
		rel, err := filepath.Rel(b.dir, p)
		if err != nil {
			return nil
		}
		key := filepath.ToSlash(rel)
		if strings.HasPrefix(key, prefix) {
			out = append(out, key)
		}
		return nil
	}
	err := retryWhileLocked(func() error {
		out = nil
		return filepath.WalkDir(start, visit)
	})
	sort.Strings(out)
	return out, err
}

func (b *FSBlob) Delete(ctx context.Context, key string) error {
	p, err := b.path(key)
	if err != nil {
		return err
	}
	unlock := func() {}
	if strings.HasSuffix(key, "/refs.json") {
		// The one kind of object that is swapped: a swap that had compared
		// it already would bring it back.
		if unlock, err = lockFile(ctx, p+".lock"); err != nil {
			return err
		}
	}
	err = retryWhileLocked(func() error { return os.Remove(p) })
	unlock()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// Drop the repository directory once it is empty.
	_ = os.Remove(filepath.Dir(p))
	return nil
}

// inDirOf creates path's directory and runs op, again when the directory was
// removed in between: Delete drops one that is empty.
func inDirOf(path string, op func() error) error {
	for attempt := 0; ; attempt++ {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := op(); !errors.Is(err, fs.ErrNotExist) || attempt >= 50 {
			return err
		}
	}
}

func writeFileAtomic(path string, data []byte) error {
	var f *os.File
	err := inDirOf(path, func() (err error) {
		f, err = os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
		return err
	})
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := retryWhileLocked(func() error { return os.Rename(tmp, path) }); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// retryWhileLocked runs op, retrying briefly on Windows while the file is
// held by another process, or by another store on the same directory. A
// rename over, or a removal of, a file that is open fails with "Access is
// denied" until it is closed. Opening a file while a rename is replacing
// it fails with a sharing violation for as long as the rename takes: a
// replica reading refs.json while another writes it (the Windows test job
// of 2026-12-25).
func retryWhileLocked(op func() error) error {
	for attempt := 0; ; attempt++ {
		err := op()
		if err == nil || !heldOnWindows(runtime.GOOS, err) || attempt >= 50 {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// heldOnWindows reports whether err is Windows refusing a file because
// another handle holds it: access denied, a sharing violation (32) or a
// lock violation (33).
func heldOnWindows(goos string, err error) bool {
	if goos != "windows" {
		return false
	}
	if errors.Is(err, fs.ErrPermission) {
		return true
	}
	return lockedByAnother(goos, err)
}

// lockedByAnother is heldOnWindows without "access denied", which can also
// be for good: a system folder at the root of a drive.
func lockedByAnother(goos string, err error) bool {
	var errno syscall.Errno
	return goos == "windows" && errors.As(err, &errno) && (errno == 32 || errno == 33)
}

// readFileShared reads a file another store may be replacing.
func readFileShared(path string) (data []byte, err error) {
	err = retryWhileLocked(func() (err error) { data, err = os.ReadFile(path); return err })
	return data, err
}

// lockFile takes an exclusive lock by creating path; a lock older than 30 s
// is taken to belong to a crashed process and is broken.
func lockFile(ctx context.Context, path string) (func(), error) {
	deadline := time.Now().Add(10 * time.Second)
	for {
		var f *os.File
		err := inDirOf(path, func() (err error) {
			f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			return err
		})
		if err == nil {
			f.Close()
			return func() { os.Remove(path) }, nil
		}
		// Windows reports a lock file another writer is deleting at this
		// moment as "Access is denied", not "exists": contention, so wait.
		if !errors.Is(err, fs.ErrExist) && !(runtime.GOOS == "windows" && errors.Is(err, fs.ErrPermission)) {
			return nil, err
		}
		if fi, serr := os.Stat(path); serr == nil && time.Since(fi.ModTime()) > 30*time.Second {
			os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, ErrConflict
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// probePrefix is listed at open to check the storage is reachable; nothing
// is stored under it.
const probePrefix = ".prism-link-probe/"

// ErrNoConditionalWrites is a store that ignores If-Match / If-None-Match.
var ErrNoConditionalWrites = errors.New("the store ignores conditional writes (If-Match / If-None-Match: *), " +
	"so replicas sharing it would lose each other's branch updates")

// VerifyConditionalWrites probes a store: a create-only write over an
// existing object and a write with a stale ETag must both be refused. Some
// S3 implementations accept the headers and ignore them (LocalStack 3.8,
// 2026-11-27); on such a store several replicas would overwrite each
// other's refs without an error.
func VerifyConditionalWrites(ctx context.Context, b Blob) error {
	key := probePrefix + "cas-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	defer b.Delete(ctx, key)
	tag, err := b.PutIf(ctx, key, []byte("1"), "")
	if err != nil {
		return fmt.Errorf("conditional-write probe: %w", err)
	}
	if _, err := b.PutIf(ctx, key, []byte("2"), ""); err == nil {
		return fmt.Errorf("%w (a create-only write over an existing object was accepted)", ErrNoConditionalWrites)
	} else if !errors.Is(err, ErrConflict) {
		return fmt.Errorf("conditional-write probe: checking create-only rejection: %w", err)
	}
	stale := `"0000000000000000"`
	if stale == tag {
		stale = `"1111111111111111"`
	}
	if _, err := b.PutIf(ctx, key, []byte("3"), stale); err == nil {
		return fmt.Errorf("%w (a write with a stale ETag was accepted)", ErrNoConditionalWrites)
	} else if !errors.Is(err, ErrConflict) {
		return fmt.Errorf("conditional-write probe: checking stale ETag rejection: %w", err)
	}
	if _, err := b.PutIf(ctx, key, []byte("4"), tag); err != nil {
		return fmt.Errorf("conditional-write probe: a write with the current ETag failed: %w", err)
	}
	return nil
}
