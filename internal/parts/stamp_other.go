//go:build !darwin && !linux

package parts

import "io/fs"

func fileStamp(fs.FileInfo) stamp { return stamp{} }
