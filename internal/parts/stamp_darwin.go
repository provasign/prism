package parts

import (
	"io/fs"
	"syscall"
)

func fileStamp(info fs.FileInfo) stamp {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return stamp{}
	}
	return stamp{uint64(st.Dev), uint64(st.Ino), info.Size(), info.ModTime().UnixNano(), st.Ctimespec.Nano()}
}
