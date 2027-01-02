package parts

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Like scan-cache, this disposable directory is outside the content-addressed
// namespace. Sync follows manifest references only. One file per task bounds
// growth across edits. Cache failures must never prevent a correct build.
const javaCacheDir = "javac-local"

func (s *Store) javaCache() *Store {
	dir := filepath.Join(s.dir, javaCacheDir)
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return nil
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return nil
	}
	return &Store{dir: dir}
}

func classArchive(task string) string { return digest([]byte(task)) + ".zip" }

func (w *javaWorkspace) cacheClasses(t javaTask, out *javaOutput, dir string) error {
	if w.cache == nil && !t.StripPreview {
		return nil
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	// Input includes source hashes, toolchain, classpath surfaces and support pins.
	if err := z.SetComment(out.Input); err != nil {
		return err
	}
	err := fs.WalkDir(os.DirFS(dir), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(name, ".class") {
			return errors.New("unexpected javac output")
		}
		path := filepath.Join(dir, name)
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// Mirror Elasticsearch's MrjarPlugin for both warm and cold consumers.
		if t.StripPreview && len(b) >= 8 && string(b[:6]) == "\xca\xfe\xba\xbe\xff\xff" {
			b[4], b[5] = 0, 0
			if err := os.WriteFile(path, b, 0600); err != nil {
				return err
			}
		}
		entry, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			return err
		}
		_, err = entry.Write(b)
		return err
	})
	if err != nil {
		return err
	}
	if z.Close() == nil && w.cache != nil {
		data := buf.Bytes()
		_ = w.cache.atomic(classArchive(t.Task), append([]byte(digest(data)), data...))
	}
	return nil
}

// Treat missing, stale or corrupt local outputs as a miss. Never expose a
// partially restored directory to javac. The invocation removes it on exit.
func (w *javaWorkspace) cachedClasses(out *javaOutput) string {
	if w.cache == nil {
		return ""
	}
	path := filepath.Join(w.cache.dir, classArchive(out.Task))
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) < 64 || digest(raw[64:]) != string(raw[:64]) {
		return ""
	}
	z, err := zip.NewReader(bytes.NewReader(raw[64:]), int64(len(raw)-64))
	if err != nil || z.Comment != out.Input {
		return ""
	}
	dir, err := os.MkdirTemp(w.tmp, "dep-")
	if err != nil {
		return ""
	}
	for _, entry := range z.File {
		if entry.Method != zip.Store || !fs.ValidPath(entry.Name) || strings.ContainsAny(entry.Name, "\\:") || !strings.HasSuffix(entry.Name, ".class") {
			return ""
		}
		dst := filepath.Join(dir, entry.Name)
		if os.MkdirAll(filepath.Dir(dst), 0700) != nil {
			return ""
		}
		in, err := entry.Open()
		if err != nil {
			return ""
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			in.Close()
			return ""
		}
		_, err = io.Copy(f, in)
		in.Close()
		if f.Close() != nil || err != nil {
			return ""
		}
	}
	return dir
}
