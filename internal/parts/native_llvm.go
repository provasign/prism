package parts

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"slices"

	"github.com/provasign/prism/v2/internal/parts/budget"
)

func isLLVM(language string) bool { return language == "rust" || language == "cpp" || language == "c" }
func llvmSource(language, ext string) bool {
	switch language {
	case "rust":
		return ext == ".rs"
	case "c":
		return ext == ".c"
	default:
		return slices.Contains([]string{".cc", ".C", ".cpp", ".cxx"}, ext)
	}
}

func (m *nativeModel) selectCompiler(ctx context.Context, dir string, t nativeTask, tools map[string]string) error {
	if t.Ambient != "" || t.Package != "" {
		return fmt.Errorf("unexpected compiler inputs for %s", t.Name)
	}
	if t.Language == "rust" {
		if !slices.Contains(t.Files, t.Entry) || len(t.Depends)+len(t.Headers)+len(t.Includes) != 0 {
			return fmt.Errorf("expected one Rust crate and explicit entry for %s", t.Name)
		}
	} else if t.Entry != "" {
		return fmt.Errorf("entry only applies to Rust")
	}
	for _, d := range t.Includes {
		if !fs.ValidPath(d) {
			return fmt.Errorf("invalid include directory %s", d)
		}
	}
	if len(t.Headers) > 0 {
		root, e := os.OpenRoot(dir)
		if e != nil {
			return e
		}
		defer root.Close()
		for _, f := range t.Headers {
			if !fs.ValidPath(f) || !slices.Contains([]string{".h", ".hpp", ".hh", ".hxx", ".inc", ".inl"}, path.Ext(f)) {
				return fmt.Errorf("invalid header %s", f)
			}
			b, e := screenedInput(root, f)
			if e != nil {
				return e
			}
			m.Hashes[f] = digest(b)
		}
	}
	if m.compilers[t.Language] != "" {
		return nil
	}
	tool := map[string]string{"rust": "rustc", "c": "clang", "cpp": "clang++"}[t.Language]
	exe, e := exec.LookPath(tool)
	if e != nil {
		return e
	}
	cmd := exec.CommandContext(ctx, exe, "--version", "--verbose")
	cmd.Dir = os.TempDir()
	id, e := budget.LLVM(ctx, cmd)
	if e != nil {
		return fmt.Errorf("cannot identify %s: %w: %s", tool, e, id)
	}
	m.compilers[t.Language] = exe
	tools[t.Language] = javaDigest([]string{"direct-llvm/v2", exe, string(id)})
	return nil
}
