package boundary

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Every package of a large repository has a field called URL, filled from a
// field called URL of another. Following each of them from every use
// multiplied the work with every step: an upload of a repository with 21,000
// files was never done (2026-12-26).
func TestFieldsOfOneNameAcrossManyPackages(t *testing.T) {
	src := map[string][]string{}
	var files []string
	var syms []Symbol
	for i := range 60 {
		file := fmt.Sprintf("pkg/p%02d/client.go", i)
		text := fmt.Sprintf(`package p%02d

import "net/http"

type Config struct{ URL, Host, Addr string }

func New(o Other) Config { return Config{URL: o.Addr, Host: o.URL, Addr: o.Host} }

func Get(c Config) { http.Get(c.URL + "/api/items/%d") }
`, i, i)
		src[file], files = strings.Split(text, "\n"), append(files, file)
		syms = append(syms,
			Symbol{Kind: "function", Name: "New", Qualified: "New", File: file, Line: 7, End: 7, Key: "go:example.com/m/" + file + "#New"},
			Symbol{Kind: "function", Name: "Get", Qualified: "Get", File: file, Line: 9, End: 9, Key: "go:example.com/m/" + file + "#Get"})
	}
	done := make(chan Result, 1)
	go func() {
		done <- Scripts(files, func() []string { return nil }, syms, func(f string) []string { return src[f] })
	}()
	select {
	case res := <-done:
		calls := 0
		for _, e := range res.Endpoints {
			if e.Role != Serves {
				calls++
			}
		}
		if calls != 60 {
			t.Errorf("%d calls, want one per package: 60", calls)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("still reading 60 small files after 20 s")
	}
}
