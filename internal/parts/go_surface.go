package parts

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"strconv"
)

// Source covers a target's own files, task specification, build metadata,
// archives and toolchain. Declarations includes the corresponding dependency
// keys. It deliberately retains private declarations and inferred initializers.
type goKey struct {
	Source       string
	Declarations string
}

// Called in dependency order. The original complete model digest still pins
// every input to the revision. Only the reusable evidence keys are narrowed.
func (m *nativeModel) prepareGoKeys(ctx context.Context, dir string, old *NativeSnapshot, fresh bool) error {
	if m == nil || len(m.goKeys) == 0 {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	prior := map[string]NativeTarget{}
	if old != nil && !fresh {
		for _, t := range old.Targets {
			prior[t.Name] = t
		}
	}
	for _, t := range m.Tasks {
		if t.Language != "go" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		k := m.goKeys[t.Name]
		deps := []string{"go-body/v1"}
		for _, d := range t.Depends {
			key := m.goKeys[d].Declarations
			if key == "" {
				return fmt.Errorf("missing Go dependency metadata for %s", d)
			}
			deps = append(deps, key)
		}
		m.Inputs[t.Name] = javaDigest([]any{k.Source, deps})
		previous := prior[t.Name]
		if previous.Go != nil && previous.Go.Source == k.Source && previous.Input == m.Inputs[t.Name] {
			k.Declarations = previous.Go.Declarations
		} else {
			// Include the entire task so an archive, import, platform, or build option
			// change cannot be mistaken for an implementation-only source edit.
			shapes := []any{t, deps}
			for _, f := range t.Files {
				data, e := content(root, f)
				if e != nil {
					return e
				}
				if digest(data) != m.Hashes[f] {
					return fmt.Errorf("changed Go source: %s", f)
				}
				shape, e := goDeclarations(f, data)
				if e != nil {
					return e
				}
				shapes = append(shapes, shape)
			}
			k.Declarations = javaDigest(shapes)
		}
		m.goKeys[t.Name] = k
	}
	m.ID = javaDigest([]string{"go-body/v1", m.ID})
	return nil
}

// Only erase the interior of a top-level function or method. Imports, aliases,
// generics, embedded types, variables, constants and their initializers stay in
// the digest. Compiler call targets use physical lines, including after //line
// directives, so moving a declaration must invalidate its consumers too.
func goDeclarations(name string, data []byte) (string, error) {
	fset := gotoken.NewFileSet()
	tree, e := parser.ParseFile(fset, name, data, parser.SkipObjectResolution)
	if e != nil {
		return "", e
	}
	file := fset.File(tree.Pos())
	var fields []string
	start := 0
	for _, decl := range tree.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		fields = append(fields, strconv.Itoa(fset.PositionFor(fn.Name.Pos(), false).Line))
		if fn.Body != nil {
			fields = append(fields, digest(data[start:file.Offset(fn.Body.Lbrace)+1]))
			start = file.Offset(fn.Body.Rbrace)
		}
	}
	fields = append(fields, digest(data[start:]))
	return javaDigest(fields), nil
}
