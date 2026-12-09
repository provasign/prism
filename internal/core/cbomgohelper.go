package core

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// A Go key whose maker is a function of the repository, in another file or
// package (key, err := jwxtest.GenerateX25519Key(); key.Public()): the index
// fixes a receiver's origin only inside the calling function, so the maker
// is read here, from the source.

// cbomGoParsed is one parsed Go file.
type cbomGoParsed struct {
	fset *token.FileSet
	file *ast.File
}

func (b *cbomBuild) goParse(rel string) (cbomGoParsed, bool) {
	if b.goFiles == nil {
		b.goFiles = map[string]*cbomGoParsed{}
	}
	if p, ok := b.goFiles[rel]; ok {
		return *p, p != nil && p.file != nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(b.root, rel), nil, 0)
	if err != nil {
		b.goFiles[rel] = &cbomGoParsed{}
		return cbomGoParsed{}, false
	}
	p := &cbomGoParsed{fset: fset, file: f}
	b.goFiles[rel] = p
	return *p, true
}

// goHelperKey is the asset of the key site i's method is called on, when
// that key is the result of a repository function that makes exactly one
// key of that kind.
func (b *cbomBuild) goHelperKey(i int, a CryptoAsset) (CryptoAsset, bool) {
	w := b.work[i]
	p, ok := b.goParse(w.site.File)
	if !ok {
		return CryptoAsset{}, false
	}
	// The receiver: x in x.Method at the site.
	var recv *ast.Ident
	var fn ast.Node
	ast.Inspect(p.file, func(n ast.Node) bool {
		if recv != nil {
			return false
		}
		switch n := n.(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			at, end := p.fset.Position(n.Pos()), p.fset.Position(n.End())
			if at.Line <= w.site.Line && end.Line >= w.site.Line {
				fn = n
			}
		case *ast.SelectorExpr:
			at := p.fset.Position(n.Sel.Pos())
			if at.Line == w.site.Line && at.Column == w.site.Col {
				if id, ok := n.X.(*ast.Ident); ok {
					recv = id
				}
			}
		}
		return true
	})
	if recv == nil || fn == nil {
		return CryptoAsset{}, false
	}
	// Its one assignment in the function, from a call.
	var call *ast.CallExpr
	count := 0
	ast.Inspect(fn, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) == 0 {
			return true
		}
		if id, ok := as.Lhs[0].(*ast.Ident); ok && id.Name == recv.Name && p.fset.Position(as.Pos()).Line < w.site.Line {
			count++
			if len(as.Rhs) == 1 {
				call, _ = as.Rhs[0].(*ast.CallExpr)
			}
		}
		for _, l := range as.Lhs[1:] {
			if id, ok := l.(*ast.Ident); ok && id.Name == recv.Name {
				count += 2
			}
		}
		return true
	})
	if count != 1 || call == nil {
		return CryptoAsset{}, false
	}
	dir, name, ok := b.goCallee(p, w.site.File, call.Fun)
	if !ok {
		return CryptoAsset{}, false
	}
	file, start, end, ok := b.goFuncDecl(dir, name)
	if !ok {
		return CryptoAsset{}, false
	}
	// The key kinds the maker's sites name.
	var found CryptoAsset
	n := 0
	for line := start; line <= end; line++ {
		for _, j := range b.byLine[cbomPos{file, line, 0}] {
			m, ok := b.one(j)
			if !ok || m.Type != "algorithm" || !receiverRefines(a, m) {
				continue
			}
			if n == 0 || m.Name != found.Name {
				n++
			}
			found = m
		}
	}
	return found, n == 1
}

// receiverRefines reports whether m, the asset that made a key, names the
// key's algorithm a more exactly (ECDSA → ECDSA-P-256; ECDH → x25519).
func receiverRefines(a, m CryptoAsset) bool {
	return strings.HasPrefix(m.Name, a.Name+"-") || (a.Name == "ECDH" && m.Primitive == "key-agree" && m.Curve != "")
}

// goCallee is the repository directory and name of the function a call
// names: pkg.Func through an import of this module, or Func in the same
// package.
func (b *cbomBuild) goCallee(p cbomGoParsed, rel string, fun ast.Expr) (string, string, bool) {
	switch f := fun.(type) {
	case *ast.Ident:
		return path.Dir(rel), f.Name, true
	case *ast.SelectorExpr:
		pkg, ok := f.X.(*ast.Ident)
		if !ok {
			return "", "", false
		}
		mod, modDir, ok := b.goModule(path.Dir(rel))
		if !ok {
			return "", "", false
		}
		for _, imp := range p.file.Imports {
			ip, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			local := path.Base(ip)
			if imp.Name != nil {
				local = imp.Name.Name
			}
			if local != pkg.Name {
				continue
			}
			rest, ok := strings.CutPrefix(ip, mod)
			if !ok || (rest != "" && !strings.HasPrefix(rest, "/")) {
				return "", "", false
			}
			return path.Join(modDir, strings.TrimPrefix(rest, "/")), f.Sel.Name, true
		}
	}
	return "", "", false
}

// goModule is the module path and repository directory of the go.mod that
// holds dir.
func (b *cbomBuild) goModule(dir string) (string, string, bool) {
	for d := dir; ; d = path.Dir(d) {
		data, err := os.ReadFile(filepath.Join(b.root, filepath.FromSlash(d), "go.mod"))
		if err == nil {
			for _, l := range strings.Split(string(data), "\n") {
				if m, ok := strings.CutPrefix(strings.TrimSpace(l), "module "); ok {
					return strings.Trim(strings.TrimSpace(m), `"`), d, true
				}
			}
			return "", "", false
		}
		if d == "." || d == "/" || d == "" {
			return "", "", false
		}
	}
}

// goFuncDecl is the file and line span of the function (not method) name
// declares in dir.
func (b *cbomBuild) goFuncDecl(dir, name string) (string, int, int, bool) {
	entries, err := os.ReadDir(filepath.Join(b.root, filepath.FromSlash(dir)))
	if err != nil {
		return "", 0, 0, false
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		rel := path.Join(dir, e.Name())
		p, ok := b.goParse(rel)
		if !ok {
			continue
		}
		for _, d := range p.file.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == name && fd.Body != nil {
				return rel, p.fset.Position(fd.Body.Pos()).Line, p.fset.Position(fd.Body.End()).Line, true
			}
		}
	}
	return "", 0, 0, false
}
