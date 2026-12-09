package core

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/provasign/prism/v2/internal/grove"
)

// With no compiler pass, Go cryptography is read through each file's
// imports: calls and values on an imported package, their constant
// arguments, and a local declared from one such call. A name that shadows
// the import is not the package.
func TestCBOMGoNameRefs(t *testing.T) {
	root := t.TempDir()
	src := `package app

import (
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	sha "crypto/sha256"
	"fmt"
)

func Keys() {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	_ = rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA384, nil)
	block, _ := aes.NewCipher(nil)
	_, _ = cipher.NewGCM(block)
	_ = sha.Sum256(nil)
}

func shadow(aes fakeAES) { aes.NewCipher(nil) }

type signer interface{ Key() *rsa.PrivateKey }

func typesOnly(k *rsa.PublicKey) (*rsa.PrivateKey, error) {
	var p *rsa.PrivateKey
	_ = Export[*rsa.PrivateKey](nil)
	_ = rsa.PrivateKey{}
	_ = new(rsa.PublicKey)
	_, _ = any(k).(*rsa.PublicKey)
	_ = Register[rsa.PublicKey]()
	_ = fmt.Errorf("want %d bytes", rsa.PSSSaltLengthAuto)
	_ = k.Curve == elliptic.P256()
	_ = (*rsa.PublicKey)(nil)
	return p, nil
}

func sized(sum *[sha.Size]byte) {}

var hashes = []struct {
	h       crypto.Hash
	wantErr bool
	err     error
}{
	{h: crypto.SHA512, wantErr: false},
	{h: crypto.MD5, wantErr: true},
	{h: crypto.SHA1, err: errWeak},
}

var lists = []struct {
	in      []crypto.Hash
	wantErr bool
}{
	{in: []crypto.Hash{crypto.SHA256, 0}, wantErr: true},
	{in: []crypto.Hash{crypto.MD4}, wantErr: true},
}

var buf [sha.Size]byte
`
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range cbomGoNameRefs(root) {
		var args []string
		for _, a := range r.Args {
			if kind, l, c, ok := grove.ParseArgOrigin(a); ok {
				a = string(kind) + ":" + itoaT(l) + ":" + itoaT(c)
			}
			args = append(args, a)
		}
		got = append(got, r.File+":"+itoaT(r.Line)+" "+r.From+" "+r.Key+" ["+strings.Join(args, ",")+"]")
	}
	want := []string{
		"app.go:15 app.Keys go:crypto/rsa#GenerateKey [s:15:26,2048]",
		"app.go:15 app.Keys go:crypto/rand#Reader []",
		"app.go:16 app.Keys go:crypto/rsa#SignPKCS1v15 [s:16:23,s:15:10,s:16:39,]",
		"app.go:16 app.Keys go:crypto/rand#Reader []",
		"app.go:16 app.Keys go:crypto#SHA384 []",
		"app.go:17 app.Keys go:crypto/aes#NewCipher []",
		"app.go:18 app.Keys go:crypto/cipher#NewGCM [s:17:14]",
		"app.go:19 app.Keys go:crypto/sha256#Sum256 []",
		// The row expected to pass is kept; the rejected rows and the
		// size in a parameter type are not.
		"app.go:46 <top-level> go:crypto#SHA512 []",
		"app.go:55 <top-level> go:crypto#Hash []",
		"app.go:55 <top-level> go:crypto#SHA256 []",
		"app.go:59 <top-level> go:crypto/sha256#Size []",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	cov := []DepsCoverage{{Language: "go", Files: 1, State: "absent"}}
	if refs := cbomGoUntyped(cov, root); len(refs) != len(want) || cov[0].State != "partial" {
		t.Fatalf("untyped: %d refs, %+v", len(refs), cov[0])
	}
	cov = []DepsCoverage{{Language: "go", Files: 1, State: "complete"}}
	if refs := cbomGoUntyped(cov, root); refs != nil {
		t.Fatalf("complete Go read again: %d refs", len(refs))
	}
}

func itoaT(n int) string { return strconv.Itoa(n) }

// A JavaScript reference read only by typeof is a feature check.
func TestTypeofHead(t *testing.T) {
	for text, want := range map[string]bool{
		"typeof require('crypto').":   true,
		"if (typeof crypto.":          true,
		"typeof (globalThis.crypto?.": true,
		"const k = crypto.":           false,
		"typeof x === 'f' && crypto.": false,
		"typeofThing.":                false,
	} {
		if got := reTypeofHead.MatchString(text); got != want {
			t.Errorf("%q: got %v, want %v", text, got, want)
		}
	}
}
