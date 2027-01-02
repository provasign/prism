package parts

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/provasign/grove/pkg/backend"
)

type goArchive = backend.GoExport

func fileDigest(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return "", e
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("not a regular file: %s", path)
	}
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return "", e
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (m *nativeModel) openArchive(name string) (io.ReadCloser, error) {
	a, ok := m.archives[name]
	if !ok {
		return nil, fmt.Errorf("no verified export for %q", name)
	}
	return os.Open(a.Path)
}

// Build exports are trusted local inputs. Never resolve a missing archive from
// a different checkout or silently substitute a package from a network proxy.
func (m *nativeModel) validateBuildInputs(ctx context.Context, dir string, cfg nativeConfig) error {
	root, e := os.OpenRoot(dir)
	if e != nil {
		return e
	}
	defer root.Close()
	validated := map[string]string{}
	m.archives = map[string]goArchive{}
	platform := runtime.Version() + "/" + runtime.GOOS + "/" + runtime.GOARCH
	for _, task := range cfg.Targets {
		if len(task.Exports) > 0 || task.GoPlatform != "" {
			if task.Language != "go" || task.GoPlatform != platform {
				return fmt.Errorf("Go export toolchain mismatch for %s, need %s", task.Name, platform)
			}
		}
		for name, want := range task.Inputs {
			if !fs.ValidPath(name) || !valid(want) {
				return fmt.Errorf("bad build input for %s", task.Name)
			}
			if validated[name] != want {
				b, err := screenedInput(root, name)
				if err != nil {
					return err
				}
				if digest(b) != want {
					return fmt.Errorf("build input %s changed, re-export the model", name)
				}
				validated[name] = want
			}
		}
		for name, a := range task.Exports {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !fs.ValidPath(name) || !filepath.IsAbs(a.Path) || !valid(a.SHA256) {
				return fmt.Errorf("invalid archive %s", name)
			}
			if prev, ok := m.archives[name]; ok {
				if prev != a {
					return fmt.Errorf("conflicting Go exports for %s", name)
				}
				continue
			}
			got, err := fileDigest(a.Path)
			if err != nil {
				return fmt.Errorf("read Go export %s, re-export the model: %w", name, err)
			}
			if got != a.SHA256 {
				return fmt.Errorf("Go export %s changed, re-export the model", name)
			}
			m.archives[name] = a
		}
	}
	for _, task := range cfg.Targets {
		if task.Language == "go" {
			if _, exists := m.archives[task.Package]; exists {
				return fmt.Errorf("package %s has both source and export owners", task.Package)
			}
		}
	}
	return nil
}
