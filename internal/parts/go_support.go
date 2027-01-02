package parts

import (
	"context"
	"go/scanner"
	gotoken "go/token"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/provasign/grove/pkg/backend"
)

// Compilers read build files that the index does not hold (go.sum,
// tsconfig.json), and go list needs the files an embed names even though
// their contents cannot influence type checking. Keep them out of text packs.
// Only candidates admitted by the ordinary policy and ignore walk qualify.
func (v *inventory) buildSupport(ctx context.Context, root *os.Root, candidates []string) error {
	patterns := map[string][]string{}
	for _, src := range v.Files {
		if !strings.HasSuffix(src.Path, ".go") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := content(root, src.Path)
		if err != nil {
			return err
		}
		if !strings.Contains(string(data), "//go:embed") {
			continue
		}
		var scan scanner.Scanner
		file := gotoken.NewFileSet().AddFile(src.Path, -1, len(data))
		scan.Init(file, data, func(gotoken.Position, string) {}, scanner.ScanComments)
		for {
			_, tok, lit := scan.Scan()
			if tok == gotoken.EOF {
				break
			}
			if tok != gotoken.COMMENT {
				continue
			}
			args, ok := strings.CutPrefix(lit, "//go:embed")
			if !ok || len(args) == 0 || args[0] != ' ' && args[0] != '\t' {
				continue
			}
			dir := path.Dir(src.Path)
			patterns[dir] = append(patterns[dir], embedPatterns(args)...)
		}
	}
	for _, name := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(backend.CompilerInputs(name)) == 0 && !matchesEmbed(patterns, name) {
			continue
		}
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > backend.MaxFile {
			continue
		}
		b, err := content(root, name)
		if err != nil {
			return err
		}
		if unsafeContent(name, b) {
			v.excluded++
			continue
		}
		v.Support = append(v.Support, source{Path: name, Hash: digest(b)})
	}
	return nil
}

func embedPatterns(args string) []string {
	var out []string
	for args = strings.TrimSpace(args); len(args) > 0; args = strings.TrimSpace(args) {
		var pattern string
		if args[0] == '"' || args[0] == 96 {
			q, err := strconv.QuotedPrefix(args)
			if err != nil {
				break
			}
			pattern, err = strconv.Unquote(q)
			if err != nil {
				break
			}
			args = args[len(q):]
		} else {
			pattern = strings.Fields(args)[0]
			args = args[len(pattern):]
		}
		out = append(out, strings.TrimPrefix(pattern, "all:"))
	}
	return out
}

func matchesEmbed(patterns map[string][]string, name string) bool {
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		rel := strings.TrimPrefix(name, dir+"/")
		for _, p := range patterns[dir] {
			for item := rel; item != "."; item = path.Dir(item) {
				if ok, _ := path.Match(p, item); ok {
					return true
				}
			}
		}
		if dir == "." {
			return false
		}
	}
}
