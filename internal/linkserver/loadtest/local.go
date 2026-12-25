package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/provasign/prism/v2/internal/linkserver"
)

// -store-dir runs the link server inside this command, on a folder store
// whose every request waits -store-delay first. That stands in for the
// network between a server and an object store such as S3 or Azure Blob,
// and counts the requests the server makes.
var (
	storeDir   = flag.String("store-dir", "", "run the server in this process on this folder store, instead of -server")
	storeDelay = flag.Duration("store-delay", 0, "with -store-dir: wait this long before each storage request")
	cacheMB    = flag.Int("cache-mb", 256, "with -store-dir: the server's --cache-mb")
)

type slowBlob struct {
	linkserver.Blob
	delay    time.Duration
	requests atomic.Int64
	bytes    atomic.Int64
}

func (b *slowBlob) wait() {
	b.requests.Add(1)
	time.Sleep(b.delay)
}

func (b *slowBlob) Get(ctx context.Context, key, tag string) ([]byte, string, error) {
	b.wait()
	data, etag, err := b.Blob.Get(ctx, key, tag)
	b.bytes.Add(int64(len(data)))
	return data, etag, err
}

func (b *slowBlob) GetRange(ctx context.Context, key string, off, n int64) ([]byte, error) {
	b.wait()
	data, err := b.Blob.GetRange(ctx, key, off, n)
	b.bytes.Add(int64(len(data)))
	return data, err
}

func (b *slowBlob) Put(ctx context.Context, key string, data []byte) error {
	b.wait()
	return b.Blob.Put(ctx, key, data)
}

func (b *slowBlob) PutIf(ctx context.Context, key string, data []byte, ifMatch string) (string, error) {
	b.wait()
	return b.Blob.PutIf(ctx, key, data, ifMatch)
}

func (b *slowBlob) List(ctx context.Context, prefix string) ([]string, error) {
	b.wait()
	return b.Blob.List(ctx, prefix)
}

func (b *slowBlob) Delete(ctx context.Context, key string) error {
	b.wait()
	return b.Blob.Delete(ctx, key)
}

// local is the in-process server; nil when -store-dir is not given.
type local struct {
	blob  *slowBlob
	store atomic.Pointer[linkserver.Store]
	srv   atomic.Pointer[http.Handler]
}

// startLocal starts the in-process server and points server at it.
func startLocal(server *string) *local {
	if *storeDir == "" {
		return nil
	}
	fs, err := linkserver.OpenFS(*storeDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "store:", err)
		os.Exit(2)
	}
	l := &local{blob: &slowBlob{Blob: fs, delay: *storeDelay}}
	l.open()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "listen:", err)
		os.Exit(2)
	}
	go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*l.srv.Load()).ServeHTTP(w, r) }))
	*server = "http://" + ln.Addr().String()
	return l
}

// open opens a Store on the folder, as a server start does, and reports
// how long it took to index every repository.
func (l *local) open() {
	ctx := context.Background()
	l.blob.requests.Store(0)
	l.blob.bytes.Store(0)
	start := time.Now()
	store, err := linkserver.OpenStore(ctx, l.blob, linkserver.Options{CacheBytes: *cacheMB << 20})
	if err != nil {
		fmt.Fprintln(os.Stderr, "store:", err)
		os.Exit(2)
	}
	store.Warm(ctx)
	if st := store.Stats(); st.Repositories > 0 {
		fmt.Printf("start: %d repositories indexed in %s, %d storage requests, %.1f MB read (%s per request)\n", st.Indexed,
			time.Since(start).Round(time.Millisecond), l.blob.requests.Load(), float64(l.blob.bytes.Load())/1e6, l.blob.delay)
	}
	h := linkserver.NewServer(store, linkserver.ServerOptions{}).Handler()
	l.store.Store(store)
	l.srv.Store(&h)
	l.blob.requests.Store(0)
	l.blob.bytes.Store(0)
}

// restart replaces the server with one that has nothing in memory from the
// uploads, so the queries measure a server started on a filled store.
func (l *local) restart() {
	if l != nil {
		l.open()
	}
}

// report prints what the queries cost in storage requests and memory.
func (l *local) report(queries int) {
	if l == nil {
		return
	}
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	st := l.store.Load().Stats()
	fmt.Printf("storage: %.1f requests and %.1f KB a query; cache %.0f MB; index %d keys; heap %.0f MB (with this command's own)\n",
		float64(l.blob.requests.Load())/float64(queries), float64(l.blob.bytes.Load())/float64(queries)/1e3,
		float64(st.CachedBytes)/1e6, st.IndexKeys, float64(m.HeapInuse)/1e6)
}
