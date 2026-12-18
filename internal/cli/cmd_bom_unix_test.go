//go:build unix

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestBOMOutputStreams(t *testing.T) {
	if os.Getenv("PRISM_TEST_BOM_STDOUT") == "1" {
		os.Exit(writeBOMText("sbom", "/dev/stdout", "stdout report"))
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBOMOutputStreams$")
	cmd.Env = append(os.Environ(), "PRISM_TEST_BOM_STDOUT=1")
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "stdout report" {
		t.Fatalf("stdout: %q, %v", out, err)
	}
	if err := replaceBOM(os.DevNull, []byte("discard")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pipe := filepath.Join(dir, "results")
	if err := syscall.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	reader, err := os.OpenFile(pipe, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := replaceBOM(pipe, []byte("report")); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(pipe); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("pipe replaced: %v %v", info, err)
	}
	buf := make([]byte, 12)
	if n, err := reader.Read(buf); err != nil || string(buf[:n]) != "report" {
		t.Fatalf("pipe: %q, %v", buf, err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(pipe, link); err != nil {
		t.Fatal(err)
	}
	// A link to a pipe is how /dev/fd/N looks on Linux (process
	// substitution): written through, the link kept.
	if err := replaceBOM(link, []byte("via link")); err != nil {
		t.Fatal(err)
	}
	if n, err := reader.Read(buf); err != nil || string(buf[:n]) != "via link" {
		t.Fatalf("pipe through link: %q, %v", buf, err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link replaced: %v %v", info, err)
	}
	// A link to a regular file is refused, not replaced or followed.
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	fileLink := filepath.Join(dir, "file-link")
	if err := os.Symlink(file, fileLink); err != nil {
		t.Fatal(err)
	}
	if err := replaceBOM(fileLink, []byte("unexpected")); err == nil {
		t.Fatal("followed a symlink to a regular file")
	}
	if data, _ := os.ReadFile(file); string(data) != "keep" {
		t.Fatalf("file behind the link changed: %q", data)
	}
}
