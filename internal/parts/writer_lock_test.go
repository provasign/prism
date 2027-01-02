//go:build !windows

package parts

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWriterReleaseWithDuplicateDescriptor(t *testing.T) {
	// A concurrent fork can hold a second reference until the child execs.
	// Reproduce that interval without depending on process scheduling.
	dir := t.TempDir()
	db, err := Open(dir)
	must(t, err)
	file, err := os.Create(filepath.Join(dir, "LOCK"))
	must(t, err)
	defer file.Close()
	must(t, syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	duplicate, err := syscall.Dup(int(file.Fd()))
	must(t, err)
	defer syscall.Close(duplicate)
	if unlock, err := db.lock(); err == nil {
		unlock()
		t.Fatal("second writer admitted before release")
	}
	releaseWriter(file)
	unlock, err := db.lock()
	must(t, err)
	unlock()
}
