//go:build ignore

// Lists every exported identifier of the Go standard library's crypto
// packages and of golang.org/x/crypto, as grove keys them:
// go:<import path>#<Name>, a method or field as <Type>.<Name>. Internal
// packages are left out. Run:
//
//	go run gokeys.go $(go env GOROOT)/src $(go env GOMODCACHE)/golang.org/x/crypto@v0.58.0 > go-keys.txt
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func main() {
	goroot, xcrypto := os.Args[1], os.Args[2]
	keys := map[string]bool{}
	walk := func(root, prefix string, keep func(rel string) bool) {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			if d.Name() == "testdata" || d.Name() == "internal" || strings.HasPrefix(d.Name(), ".") || d.Name() == "_asm" {
				return filepath.SkipDir
			}
			if !keep(rel) {
				return nil
			}
			pkg := prefix + rel
			if rel == "." {
				pkg = strings.TrimSuffix(prefix, "/")
			}
			fset := token.NewFileSet()
			pkgs, _ := parser.ParseDir(fset, p, func(fi fs.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
			for name, pk := range pkgs {
				if name == "main" || strings.HasSuffix(name, "_test") {
					continue
				}
				for _, f := range pk.Files {
					collect(f, "go:"+pkg+"#", keys)
				}
			}
			return nil
		})
	}
	walk(filepath.Join(goroot, "crypto"), "crypto/", func(string) bool { return true })
	walk(xcrypto, "golang.org/x/crypto/", func(rel string) bool { return rel != "." })
	var out []string
	for k := range keys {
		out = append(out, k)
	}
	sort.Strings(out)
	for _, k := range out {
		fmt.Println(k)
	}
}

func collect(f *ast.File, prefix string, keys map[string]bool) {
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if !d.Name.IsExported() {
				continue
			}
			if d.Recv == nil {
				keys[prefix+d.Name.Name] = true
				continue
			}
			t := d.Recv.List[0].Type
			if s, ok := t.(*ast.StarExpr); ok {
				t = s.X
			}
			switch x := t.(type) {
			case *ast.IndexExpr:
				t = x.X
			case *ast.IndexListExpr:
				t = x.X
			}
			if id, ok := t.(*ast.Ident); ok && id.IsExported() {
				keys[prefix+id.Name+"."+d.Name.Name] = true
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.ValueSpec:
					for _, n := range s.Names {
						if n.IsExported() {
							keys[prefix+n.Name] = true
						}
					}
				case *ast.TypeSpec:
					if !s.Name.IsExported() {
						continue
					}
					keys[prefix+s.Name.Name] = true
					switch t := s.Type.(type) {
					case *ast.StructType:
						for _, fl := range t.Fields.List {
							for _, n := range fl.Names {
								if n.IsExported() {
									keys[prefix+s.Name.Name+"."+n.Name] = true
								}
							}
						}
					case *ast.InterfaceType:
						for _, m := range t.Methods.List {
							for _, n := range m.Names {
								if n.IsExported() {
									keys[prefix+s.Name.Name+"."+n.Name] = true
								}
							}
						}
					}
				}
			}
		}
	}
}
