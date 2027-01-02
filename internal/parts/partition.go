package parts

import (
	"crypto/sha256"
	"encoding/binary"
	"strings"
)

// Bound the work of a single pack using measurements already available
// during discovery. Bytes are source bytes. A single file cannot be split.
const (
	splitBytes = 512 << 10
	splitFiles = 32
	maxDepth   = 16
)

type partitionFile struct {
	index int
	hash  uint32
	size  int64
}

// Each leaf's name records its path-hash prefix, so a replica can recover
// the split history without local caches. A prefix is kept until its two
// children together fall below half of both thresholds. No other module
// or sibling needs to move. Explicit bucket counts bypass this policy.
func (v inventory) autoPartition(previous []Part) {
	if v.sizes == nil {
		return
	}
	split := map[string]bool{}
	for _, p := range previous {
		i := strings.LastIndex(p.Name, "#~")
		if i < 0 {
			continue
		}
		bits := p.Name[i+2:]
		if len(bits) == 0 || len(bits) > maxDepth || strings.Trim(bits, "01") != "" {
			continue
		}
		// Literal '#' in a module name is doubled. Only odd runs
		// before '~' contain a real separator.
		j := i
		for j > 0 && p.Name[j-1] == '#' {
			j--
		}
		if (i-j)%2 != 0 {
			continue
		}
		for k := 0; k < len(bits); k++ {
			split[p.Name[:i+2+k]] = true
		}
	}
	groups := map[string][]partitionFile{}
	for i, f := range v.Files {
		key := strings.ReplaceAll(f.Part, "#", "##")
		groups[key] = append(groups[key], partitionFile{index: i, size: v.sizes[f.Path]})
	}
	for root, files := range groups {
		for i := range files {
			sum := sha256.Sum256([]byte(v.Files[files[i].index].Path))
			files[i].hash = binary.BigEndian.Uint32(sum[:])
		}
		v.partition(root, "", files, split)
	}
}

func (v inventory) partition(root, bits string, files []partitionFile, split map[string]bool) {
	var size int64
	for _, f := range files {
		size += f.size
	}
	key := root + "#~" + bits
	large := size > splitBytes || len(files) > splitFiles
	retain := split[key] && (size > splitBytes/2 || len(files) > splitFiles/2)
	if len(files) > 1 && len(bits) < maxDepth && (large || retain) {
		var children [2][]partitionFile
		for _, f := range files {
			side := (f.hash >> (31 - len(bits))) & 1
			children[side] = append(children[side], f)
		}
		for i, child := range children {
			if len(child) > 0 {
				v.partition(root, bits+string("01"[i]), child, split)
			}
		}
		return
	}
	if bits == "" {
		key = root
	}
	for _, f := range files {
		v.Files[f.index].Part = key
	}
}
