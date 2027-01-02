package parts

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// Explicitly supplied by a trusted build, never inferred from the checkout.
// The jar and the selection of binary names are local model inputs only.
type javaSupport struct {
	Jar    string `json:"jar"`
	SHA256 string `json:"sha256"`
}

func (m *javaModel) validateSupport(t javaTask, excluded []string) error {
	pin := t.BinarySupport
	if !valid(pin.SHA256) || !filepath.IsAbs(pin.Jar) || !strings.HasSuffix(pin.Jar, ".jar") {
		return errors.New("expected an absolute class jar and SHA-256 pin")
	}
	selected := map[string]bool{}
	for _, file := range excluded {
		root := ""
		for _, r := range t.Roots {
			if r == "." && root == "" || strings.HasPrefix(file, r+"/") && (root == "." || len(r) > len(root)) {
				root = r
			}
		}
		name := strings.TrimSuffix(strings.TrimPrefix(file, root+"/"), ".java")
		if root == "" || !strings.HasSuffix(file, ".java") || !fs.ValidPath(name) || path.Base(name) == "module-info" || path.Base(name) == "package-info" || strings.ContainsAny(name, "$\\:") || selected[name] {
			return errors.New("need unique package-relative top-level Java sources")
		}
		selected[name] = true
	}
	if err := pin.visit(selected, ""); err != nil {
		return err
	}
	m.support[t.Task] = selected
	return nil
}

// Check the exact open file on every use. Extract only required .class
// entries and their nested types, never processors, sources or manifests.
func (pin javaSupport) visit(selected map[string]bool, dir string) error {
	f, err := os.Open(pin.Jar)
	if err != nil {
		return errors.New("cannot open support jar")
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		return errors.New("invalid support jar")
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil || hex.EncodeToString(h.Sum(nil)) != pin.SHA256 {
		return errors.New("support jar digest mismatch")
	}
	z, err := zip.NewReader(f, stat.Size())
	if err != nil {
		return errors.New("invalid support archive")
	}
	found := map[string]bool{}
	for _, entry := range z.File {
		name, ok := strings.CutSuffix(entry.Name, ".class")
		if !ok || strings.HasPrefix(name, "META-INF/") {
			continue
		}
		top, _, _ := strings.Cut(name, "$")
		if !selected[top] {
			continue
		}
		if !fs.ValidPath(entry.Name) || strings.ContainsAny(name, "\\:\r\n\t") || !entry.Mode().IsRegular() || found[name] || entry.UncompressedSize64 > 64<<20 {
			return errors.New("invalid or duplicate support class")
		}
		found[name] = true
		if dir == "" {
			continue
		}
		file := filepath.Join(dir, entry.Name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			return err
		}
		in, err := entry.Open()
		if err != nil {
			return errors.New("cannot open support class")
		}
		out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			in.Close()
			return errors.New("cannot create support class")
		}
		n, err := io.Copy(out, io.LimitReader(in, 64<<20+1))
		end := out.Close()
		in.Close()
		if err != nil || end != nil || uint64(n) != entry.UncompressedSize64 {
			return errors.New("invalid support class data")
		}
	}
	for k := range selected {
		if !found[k] {
			return errors.New("support jar lacks a required top-level class")
		}
	}
	return nil
}

// A binary-only provider is never a graph endpoint. Original classpath
// slots are unchanged. An extra self slot exists only in javac's input.
func (m *javaModel) pruneSupportCalls(out *javaOutput) error {
	var kept []byte
	for line := range bytes.Lines(out.Facts) {
		if bytes.HasPrefix(line, []byte("C\t")) {
			fields := bytes.Split(bytes.TrimSpace(line), []byte{'\t'})
			if len(fields) != 5 {
				return errors.New("invalid compiler fact")
			}
			slot, err := strconv.Atoi(string(fields[4]))
			if err != nil || slot < -1 || slot > len(out.Slots) {
				return errors.New("invalid compiler slot")
			}
			if slot == len(out.Slots) {
				continue
			}
			task := out.Task
			if slot >= 0 {
				task = out.Slots[slot]
			}
			owner, _, _ := strings.Cut(string(fields[3]), "#")
			owner, _, _ = strings.Cut(owner, "$")
			if m.support[task][strings.ReplaceAll(owner, ".", "/")] {
				continue
			}
		}
		kept = append(kept, line...)
	}
	out.Facts = kept
	return nil
}
