package parts

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func acquireWriter(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}

func releaseWriter(f *os.File) {
	defer f.Close()
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{})
}

// Refuse reparse points on the handle we actually opened.
func openPublic(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.NumberOfLinks != 1 {
		windows.CloseHandle(h)
		if err != nil {
			return nil, err
		}
		return nil, errors.New("invalid public object")
	}
	return os.NewFile(uintptr(h), path), nil
}

// FileInfo does not expose link counts. Never accept a seal on this platform.
func singleFile(os.FileInfo) bool { return false }

// Windows cannot fsync a directory handle. Atomic writes flush the data file
// before renaming. There is no POSIX directory durability guarantee here.
func (s *Store) sync() error { return nil }
