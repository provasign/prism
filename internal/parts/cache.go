package parts

import (
	"bytes"
	"encoding/gob"
	"os"
	"path/filepath"
)

// The scan cache is a disposable local hint. It is neither part of the
// manifest nor replicated. A malformed cache drops back to byte hashing.
type stamp struct {
	Dev, Ino           uint64
	Size, Mtime, Ctime int64
}
type cachedFile struct {
	Stamp stamp
	Hash  string
}
type cache map[string]cachedFile

type screenedCache struct {
	Version, Settings            string
	Files                        cache
	Snapshot, Repository, Policy string
	Watch                        workspaceWatch
}

func (s *Store) loadCache() cache {
	return s.readScanCache().Files
}

func (s *Store) readScanCache() screenedCache {
	raw, err := os.ReadFile(filepath.Join(s.dir, "scan-cache"))
	if err != nil || len(raw) < 64 || digest(raw[64:]) != string(raw[:64]) {
		return screenedCache{}
	}
	var hints screenedCache
	if gob.NewDecoder(bytes.NewReader(raw[64:])).Decode(&hints) != nil || hints.Version != screeningVersion {
		return screenedCache{}
	}
	return hints
}
func (s *Store) saveCache(inv inventory, snapshot, dir string) {
	var buf bytes.Buffer
	hints := screenedCache{Version: screeningVersion, Settings: inv.Settings, Files: inv.hints(), Snapshot: snapshot, Repository: dir, Policy: inv.Policy, Watch: inv.watch}
	if gob.NewEncoder(&buf).Encode(hints) != nil {
		return
	}
	data := buf.Bytes()
	_ = s.atomic("scan-cache", append([]byte(digest(data)), data...))
}
func (v inventory) hints() cache {
	out := make(cache, len(v.Files))
	for _, f := range v.Files {
		// Keep the hash for freshness comparisons even when this platform
		// has no reliable stat identity. A zero stamp never permits reuse.
		out[f.Path] = cachedFile{v.stamps[f.Path], f.Hash}
	}
	return out
}
