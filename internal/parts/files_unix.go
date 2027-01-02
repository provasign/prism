//go:build !windows

package parts

import (
	"os"
	"syscall"
)

func acquireWriter(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func openPublic(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

func releaseWriter(f *os.File) {
	// Closing alone leaves the lock held while another descriptor refers to
	// the same open file, e.g. between a concurrent fork and exec. CI can
	// immediately reacquire this lock after restoring a private generation.
	defer f.Close()
	for syscall.Flock(int(f.Fd()), syscall.LOCK_UN) == syscall.EINTR {
	}
}

func (s *Store) sync() error {
	d, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func singleFile(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink == 1 && info.Mode().IsRegular()
}
