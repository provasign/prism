package core

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/provasign/prism/v2/internal/grove"
)

// When `go list` fails (a package needs a GOEXPERIMENT the toolchain does
// not set: jwx imports encoding/json/jsontext), Go is not type-checked and
// the index records no cryptography reference. The CBOM then reads each Go
// file's own syntax: a selector on an imported cryptography package
// (sha256.New, rsa.GenerateKey(rand.Reader, 2048), crypto.SHA384) is a
// reference, as the compiler pass would write it, with its constant
// arguments. A method on a value (h.Write) needs types and is not read.

// cbomGoUntyped is the references read from Go syntax when the compiler
// pass did not run, and marks Go coverage as read that way.
func cbomGoUntyped(cov []DepsCoverage, root string) []grove.ExternalRef {
	for i, c := range cov {
		if c.Language != "go" || c.Files == 0 || c.State == "complete" || c.State == "partial" {
			continue
		}
		refs := cbomGoNameRefs(root)
		cov[i].State = "partial"
		cov[i].Detail = "read through imported package names, not type-checked: the Go build did not load (" + c.State + "); methods on values are not read"
		return refs
	}
	return nil
}

// cbomGoNameRefs is the references the files under root make into
// cryptography packages, read through their imports.
func cbomGoNameRefs(root string) []grove.ExternalRef {
	var files []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch n := d.Name(); {
			case p == root:
			case n == "vendor", n == "testdata", n == "node_modules", strings.HasPrefix(n, "."), strings.HasPrefix(n, "_"):
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && strings.HasSuffix(p, ".go") {
			files = append(files, p)
		}
		return nil
	})
	sort.Strings(files)
	scope := newBOMScope(root)
	var out []grove.ExternalRef
	for _, p := range files {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			continue
		}
		if scope.leftOut(filepath.ToSlash(rel)) == "" {
			out = append(out, cbomGoFileRefs(p, filepath.ToSlash(rel))...)
		}
	}
	return out
}

func cbomGoFileRefs(abs, rel string) []grove.ExternalRef {
	src, err := os.ReadFile(abs)
	if err != nil {
		return nil
	}
	fset := token.NewFileSet()
	head, err := parser.ParseFile(fset, abs, src, parser.ImportsOnly)
	if err != nil {
		return nil
	}
	names := map[string]string{} // local name -> import path
	for _, im := range head.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil || !cryptoScope("go:"+p+"#") {
			continue
		}
		name := path.Base(p)
		if im.Name != nil {
			name = im.Name.Name
		}
		if name == "_" || name == "." {
			continue
		}
		names[name] = p
	}
	if len(names) == 0 {
		return nil
	}
	f, err := parser.ParseFile(fset, abs, src, 0)
	if err != nil {
		return nil
	}
	// pkgRef is the key a selector on an imported package names, or "".
	// A name declared in the file (a local, a parameter) shadows the
	// import: the parser resolves it to its declaration.
	pkgRef := func(e ast.Expr) (string, *ast.SelectorExpr) {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok {
			return "", nil
		}
		x, ok := sel.X.(*ast.Ident)
		if !ok || x.Obj != nil {
			return "", nil
		}
		p, ok := names[x.Name]
		if !ok {
			return "", nil
		}
		return "go:" + p + "#" + sel.Sel.Name, sel
	}
	pos := func(n ast.Node) (int, int) {
		at := fset.Position(n.Pos())
		return at.Line, at.Column
	}
	var out []grove.ExternalRef
	var stack []ast.Node
	from := func() string {
		for i := len(stack) - 1; i >= 0; i-- {
			if fd, ok := stack[i].(*ast.FuncDecl); ok {
				name := fd.Name.Name
				if fd.Recv != nil && len(fd.Recv.List) > 0 {
					t := fd.Recv.List[0].Type
					if s, ok := t.(*ast.StarExpr); ok {
						t = s.X
					}
					if ix, ok := t.(*ast.IndexExpr); ok {
						t = ix.X
					}
					if id, ok := t.(*ast.Ident); ok {
						name = id.Name + "." + name
					}
				}
				return f.Name.Name + "." + name
			}
		}
		return "<top-level>"
	}
	called := map[*ast.SelectorExpr]bool{}
	typeOnly := cbomGoTypePositions(f)
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		switch n := n.(type) {
		case *ast.CallExpr:
			key, sel := pkgRef(n.Fun)
			if sel == nil {
				return true
			}
			called[sel] = true
			if typeOnly[sel] != "" {
				return true
			}
			line, col := pos(sel)
			var args []string
			any := false
			for _, a := range n.Args {
				v := cbomGoArg(a, pkgRef, pos)
				any = any || v != ""
				args = append(args, v)
			}
			if !any {
				args = nil
			}
			out = append(out, grove.ExternalRef{Key: key, File: rel, From: from(), Line: line, Col: col, Args: args})
		case *ast.SelectorExpr:
			if called[n] || typeOnly[n] != "" {
				return true
			}
			if key, sel := pkgRef(n); sel != nil {
				line, col := pos(sel)
				out = append(out, grove.ExternalRef{Key: key, File: rel, From: from(), Line: line, Col: col})
			}
		}
		return true
	})
	return out
}

// cbomGoArg is an argument as the compiler pass records it: a literal's
// value, a selector on a cryptography package as the reference it is
// (crypto.SHA256), or "".
func cbomGoArg(a ast.Expr, pkgRef func(ast.Expr) (string, *ast.SelectorExpr), pos func(ast.Node) (int, int)) string {
	switch a := a.(type) {
	case *ast.BasicLit:
		switch a.Kind {
		case token.STRING:
			if s, err := strconv.Unquote(a.Value); err == nil {
				return s
			}
		case token.INT:
			if n, err := strconv.ParseInt(strings.ReplaceAll(a.Value, "_", ""), 0, 64); err == nil {
				return strconv.FormatInt(n, 10)
			}
		}
	case *ast.ParenExpr:
		return cbomGoArg(a.X, pkgRef, pos)
	case *ast.Ident:
		// A local declared from one call (block, err := aes.NewCipher(key)):
		// the call's reference gives its value. A later assignment is not
		// followed.
		if a.Obj == nil || a.Obj.Kind != ast.Var {
			return ""
		}
		var lhs []ast.Expr
		var rhs []ast.Expr
		switch d := a.Obj.Decl.(type) {
		case *ast.AssignStmt:
			lhs, rhs = d.Lhs, d.Rhs
		case *ast.ValueSpec:
			for _, n := range d.Names {
				lhs = append(lhs, n)
			}
			rhs = d.Values
		}
		if len(rhs) == 0 || len(lhs) == 0 {
			return ""
		}
		first, ok := lhs[0].(*ast.Ident)
		if !ok || first.Obj != a.Obj {
			return ""
		}
		if call, ok := rhs[0].(*ast.CallExpr); ok {
			if _, sel := pkgRef(call.Fun); sel != nil {
				line, col := pos(sel)
				return grove.ArgSite(line, col)
			}
		}
	case *ast.CallExpr:
		if _, sel := pkgRef(a.Fun); sel != nil {
			line, col := pos(sel)
			return grove.ArgSite(line, col)
		}
	case *ast.SelectorExpr:
		if _, sel := pkgRef(a); sel != nil {
			line, col := pos(sel)
			return grove.ArgSite(line, col)
		}
	}
	return ""
}

// Reasons a selector names a cryptography package's member without using
// it.
const (
	whyGoTypeOnly = "a type named in a declaration, signature, assertion or type argument, not a use"
	whyGoMessage  = "named in a message (an error or log text), not a use"
	whyGoCompared = "compared with another value, not a use"
	whyGoRejected = "a test input the code is expected to reject, not a use"
)

// cbomGoTypePositions is the selectors a file writes where a member of a
// package is named but not used, with the reason:
//   - only a type is named: a signature, a struct, interface or type
//     declaration, a variable's type, a type assertion, a type argument,
//     new(T), an empty composite literal (rsa.PrivateKey{} as a sample of
//     the type). A type switch's case is kept: the code handles that key.
//   - an argument of a message (fmt.Errorf("want %d", ed25519.PrivateKeySize)).
//   - an operand of == or != (curve == elliptic.P256()).
func cbomGoTypePositions(f *ast.File) map[*ast.SelectorExpr]string {
	out := map[*ast.SelectorExpr]string{}
	// sizes: a size constant counts too (a function's parameter types).
	var sizes bool
	mark := func(e ast.Node, why string) {
		if e == nil {
			return
		}
		ast.Inspect(e, func(n ast.Node) bool {
			s, ok := n.(*ast.SelectorExpr)
			if !ok || out[s] != "" {
				return true
			}
			// A size constant checks or holds key material of that
			// algorithm (len(k) != ed25519.PublicKeySize, [sha256.Size]byte),
			// unless it is only written into a message.
			if strings.HasSuffix(s.Sel.Name, "Size") && why != whyGoMessage && !sizes {
				return true
			}
			out[s] = why
			return true
		})
	}
	fields := func(l *ast.FieldList) {
		if l == nil {
			return
		}
		for _, f := range l.List {
			mark(f.Type, whyGoTypeOnly)
		}
	}
	typeArgs := func(e ast.Expr) {
		switch x := e.(type) {
		case *ast.IndexExpr:
			mark(x.Index, whyGoTypeOnly)
		case *ast.IndexListExpr:
			for _, i := range x.Indices {
				mark(i, whyGoTypeOnly)
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncType:
			// func f(nonce *[chacha20poly1305.NonceSize]byte): a signature,
			// sizes included.
			sizes = true
			fields(n.TypeParams)
			fields(n.Params)
			fields(n.Results)
			sizes = false
		case *ast.StructType:
			fields(n.Fields)
		case *ast.InterfaceType:
			mark(n, whyGoTypeOnly)
		case *ast.TypeSpec:
			mark(n.Type, whyGoTypeOnly)
		case *ast.ValueSpec:
			mark(n.Type, whyGoTypeOnly)
		case *ast.TypeAssertExpr:
			mark(n.Type, whyGoTypeOnly)
		case *ast.IndexExpr:
			if cbomGoTypeExpr(n.Index) {
				mark(n.Index, whyGoTypeOnly)
			}
		case *ast.IndexListExpr:
			for _, x := range n.Indices {
				if cbomGoTypeExpr(x) {
					mark(x, whyGoTypeOnly)
				}
			}
		case *ast.CompositeLit:
			if len(n.Elts) == 0 {
				mark(n.Type, whyGoTypeOnly)
			}
			// {sigAlg: x509.MD5WithRSA, wantErr: true}: a test table row
			// the code must refuse.
			if cbomGoRejectedRow(n) {
				for _, e := range n.Elts {
					kv, ok := e.(*ast.KeyValueExpr)
					if !ok || cbomGoErrField(kv) {
						continue
					}
					// A list of several: the error may be another
					// element's ({P256, 0x04FF}, err: errInvalid).
					if l, ok := kv.Value.(*ast.CompositeLit); ok && len(l.Elts) > 1 {
						continue
					}
					mark(kv.Value, whyGoRejected)
				}
			}
		case *ast.BinaryExpr:
			// curve == elliptic.P256(): a value compared. A call with
			// arguments compared with nil (rsa.VerifyPSS(...) != nil) runs.
			if n.Op == token.EQL || n.Op == token.NEQ {
				for _, x := range []ast.Expr{n.X, n.Y} {
					if c, ok := x.(*ast.CallExpr); ok && len(c.Args) > 0 {
						continue
					}
					mark(x, whyGoCompared)
				}
			}
		case *ast.CallExpr:
			// Export[*rsa.PublicKey](k), Register[rsa.PublicKey](): a
			// generic function's type arguments.
			typeArgs(n.Fun)
			// (*mldsa.PublicKey)(nil): a conversion to a pointer type.
			if p, ok := n.Fun.(*ast.ParenExpr); ok {
				if _, ok := p.X.(*ast.StarExpr); ok {
					mark(p, whyGoTypeOnly)
				}
			}
			// new(rsa.PrivateKey), make([]ecdsa.PublicKey, n): a type.
			if id, ok := n.Fun.(*ast.Ident); ok && (id.Name == "new" || id.Name == "make") && id.Obj == nil && len(n.Args) > 0 {
				mark(n.Args[0], whyGoTypeOnly)
			}
			if cbomGoMessageCall(n.Fun) {
				for _, a := range n.Args {
					// A value named in the text; a call made there still runs.
					if s, ok := a.(*ast.SelectorExpr); ok {
						mark(s, whyGoMessage)
					}
				}
			}
		}
		return true
	})
	return out
}

// reGoErrKey: a table field that says the row must fail (wantErr,
// expectError, shouldFail, err).
var reGoErrKey = regexp.MustCompile(`(?i)^(?:(?:want|expect(?:ed)?|should)_?(?:err(?:or)?|fail(?:ure)?|reject(?:ed)?)s?|err(?:or)?)$`)

// reGoErrName: a named error value (ErrUnsupported, errBadKey).
var reGoErrName = regexp.MustCompile(`^[Ee]rr[A-Z]`)

// cbomGoErrField reports a keyed field naming whether the row fails.
func cbomGoErrField(kv *ast.KeyValueExpr) bool {
	k, ok := kv.Key.(*ast.Ident)
	return ok && reGoErrKey.MatchString(k.Name)
}

// cbomGoRejectedRow reports a keyed composite literal whose error field
// is true or names an error (wantErr: true, err: ErrUnsupported).
func cbomGoRejectedRow(n *ast.CompositeLit) bool {
	for _, e := range n.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok || !cbomGoErrField(kv) {
			continue
		}
		var name string
		switch v := kv.Value.(type) {
		case *ast.Ident:
			name = v.Name
		case *ast.SelectorExpr:
			name = v.Sel.Name
		}
		// An error variable (err: err) is a result, not an expectation.
		if name == "true" || reGoErrName.MatchString(name) {
			return true
		}
	}
	return false
}

// cbomGoMessageCall: a call that formats a message (fmt.Errorf,
// errors.New, log.Printf, t.Fatalf, ...).
func cbomGoMessageCall(fun ast.Expr) bool {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if x, ok := sel.X.(*ast.Ident); ok && x.Obj == nil {
		switch x.Name {
		case "fmt":
			return strings.HasPrefix(sel.Sel.Name, "Errorf") || strings.HasPrefix(sel.Sel.Name, "Sprint") ||
				strings.HasPrefix(sel.Sel.Name, "Print") || strings.HasPrefix(sel.Sel.Name, "Fprint")
		case "errors", "log", "slog":
			return true
		}
	}
	switch sel.Sel.Name {
	case "Errorf", "Fatalf", "Logf", "Skipf", "Error", "Fatal", "Log", "Skip":
		return true // testing.T and friends
	}
	return false
}

// cbomGoTypeExpr: an index that can only be a type argument (*T, []T,
// map[K]V, func(...)). Without types, a bare pkg.Name in an index could
// be a value (an array index), so it is kept.
func cbomGoTypeExpr(e ast.Expr) bool {
	switch e.(type) {
	case *ast.StarExpr, *ast.ArrayType, *ast.MapType, *ast.FuncType, *ast.ChanType, *ast.InterfaceType, *ast.StructType:
		return true
	}
	return false
}

// goNonUse is the positions in a Go file where a member of a package is
// named but not used (cbomGoTypePositions), keyed by the line and column
// of both the package name and the member name: the compiler pass records
// the member's column, the syntax reader the package's.
func (b *cbomBuild) goNonUse(file string) map[[2]int]string {
	if b.goSkip == nil {
		b.goSkip = map[string]map[[2]int]string{}
	}
	if m, ok := b.goSkip[file]; ok {
		return m
	}
	m := map[[2]int]string{}
	b.goSkip[file] = m
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(b.root, file), nil, 0)
	if err != nil {
		return m
	}
	for sel, why := range cbomGoTypePositions(f) {
		for _, p := range []token.Pos{sel.Pos(), sel.Sel.Pos()} {
			at := fset.Position(p)
			m[[2]int{at.Line, at.Column}] = why
		}
	}
	return m
}
