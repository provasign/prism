package parts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func storageMode(t *testing.T, s *Store, mode string) {
	t.Helper()
	a := struct {
		access
		Storage string
	}{access{"demo", []int{os.Geteuid()}, []int{os.Geteuid()}}, mode}
	b, err := json.Marshal(a)
	must(t, err)
	must(t, s.atomic("access.json", b))
}

func storageFixture(t *testing.T) (*Store, *Store, *Store, string, string) {
	t.Helper()
	builder, dir := setup(t)
	write(t, dir, "docs/guide.md", "First document\n")
	write(t, dir, "src/work.py", "def work(): pass\n")
	update(t, builder, dir, Options{})
	dest, head := seedReceiver(t, builder)
	storageMode(t, dest, "sealed")
	db, rules, err := dest.authorize("demo", true)
	must(t, err)
	m, _, err := db.inventory(head, "demo", rules.id)
	must(t, err)
	var text string
	for _, p := range m.Parts {
		if p.Name == "docs" {
			text = p.Text
		}
	}
	if text == "" {
		t.Fatal("no docs part")
	}
	write(t, dir, "src/work.py", "def work(): return 2\n")
	update(t, builder, dir, Options{})
	upload, _ := staged(t, builder, "demo", "", head)
	return dest, db, upload, head, text
}

func TestStorageSeals(t *testing.T) {
	dest, db, upload, base, text := storageFixture(t)
	ctx := t.Context()
	path := filepath.Join(db.dir, "public-"+text)
	must(t, os.Chmod(path, 0600)) // legacy receiver
	audit, err := dest.Scrub(ctx, "demo", 3, false)
	must(t, err)
	if audit.Snapshot != base || audit.Objects != int(audit.Reads) || audit.SealHits != 0 || audit.HashedBytes == 0 {
		t.Fatal(audit)
	}
	db.startChecks(base, false)
	original := db.view.storage.before[text]
	if original.Checked == 0 {
		t.Fatal("missing seal")
	}
	tr, stats, err := dest.ReceiveWithStats(ctx, upload.dir, "demo", 3)
	must(t, err)
	if tr.Revisions != 1 || stats.SealHits == 0 || !stats.Sealed || stats.HashedBytes == 0 {
		t.Fatal(tr, stats)
	}
	retry := func() StorageStats {
		tr2, st, e := dest.ReceiveWithStats(ctx, upload.dir, "demo", 2)
		must(t, e)
		if tr2.Revisions != 0 || tr2.Snapshot != tr.Snapshot {
			t.Fatal(tr2)
		}
		return st
	}
	warm := retry()
	if warm.SealHits == 0 || warm.SkippedBytes <= 0 {
		t.Fatal(warm)
	}
	db.startChecks(tr.Snapshot, false)
	proofs := db.view.storage.before
	if proofs[text] != original {
		t.Fatal("renewed untouched object")
	}
	// Expire one entry, then damage the entire file. Both must rehash.
	expire := proofs[text]
	expire.Checked -= int64(sealLifetime / time.Second)
	proofs[text] = expire
	replace := func(head string) {
		b, e := json.Marshal(sealIndex{"demo", db.view.storage.policy, head, proofs})
		must(t, e)
		must(t, db.atomic(sealFile, append([]byte(digest(b)), b...)))
	}
	replace(tr.Snapshot)
	if st := retry(); st.SealHits != warm.SealHits-1 || st.HashedBytes != warm.HashedBytes+expire.Stamp.Size {
		t.Fatal(st, warm)
	}
	replace(base)
	if retry().SealHits != 0 {
		t.Fatal("wrong snapshot")
	}
	must(t, db.atomic(sealFile, []byte("bad checksum")))
	if retry().SealHits != 0 || retry().SealHits == 0 {
		t.Fatal("fallback or reseeding failed")
	}
	audit, err = dest.Scrub(ctx, "demo", 2, true)
	must(t, err)
	if audit.Revisions != 2 || audit.SealHits != 0 || audit.Snapshot != tr.Snapshot {
		t.Fatal(audit)
	}
	storageMode(t, dest, "strict")
	if st := retry(); st.Sealed || st.SealHits != 0 || st.HashedBytes != warm.HashedBytes+warm.SkippedBytes {
		t.Fatal(st, warm)
	}
	storageMode(t, dest, "typo")
	if _, err = dest.Scrub(ctx, "demo", 1, false); err == nil {
		t.Fatal("unknown mode")
	}
}

func TestStorageDamage(t *testing.T) {
	dest, db, upload, head, text := storageFixture(t)
	ctx := t.Context()
	_, err := dest.Scrub(ctx, "demo", 3, false)
	must(t, err)
	path := filepath.Join(db.dir, "public-"+text)
	info, err := os.Stat(path)
	must(t, err)
	b, err := db.read(text)
	must(t, err)
	reject := func() {
		if _, err := dest.Receive(ctx, upload.dir, "demo", 3); err == nil {
			t.Fatal("accepted damaged object")
		}
		id, e := db.head()
		must(t, e)
		if id != head {
			t.Fatal("changed head")
		}
	}
	// Same size, same mtime and inode. ctime must invalidate the seal.
	time.Sleep(5 * time.Millisecond)
	bad := append([]byte(nil), b...)
	bad[0] ^= 1
	must(t, os.Chmod(path, 0600))
	must(t, os.WriteFile(path, bad, 0600))
	must(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
	must(t, os.Chmod(path, 0400))
	reject()
	// Simulate undetectable media damage by matching the recorded metadata
	// to the damaged inode. Actual reads and an audit always hash the bytes.
	db.startChecks(head, false)
	info, err = os.Stat(path)
	must(t, err)
	db.view.storage.after[text] = seal{fileStamp(info), time.Now().Unix()}
	must(t, db.saveChecks(head, map[string]string{text: "text"}))
	db.startChecks(head, false)
	must(t, db.checkStored(text))
	if db.view.storage.stats.SealHits != 1 {
		t.Fatal("expected simulated metadata match")
	}
	reader, err := dest.Published(ctx, "demo", head)
	must(t, err)
	if _, err = reader.read(text); err == nil {
		t.Fatal("reader trusted seal")
	}
	if err = reader.Verify(ctx, head, "", Options{Jobs: 2}); err == nil {
		t.Fatal("verify trusted seal")
	}
	if _, err = dest.Scrub(ctx, "demo", 2, false); err == nil {
		t.Fatal("scrub trusted seal")
	}
	reject()
	must(t, db.atomic("public-"+text, b))
	_, err = dest.Scrub(ctx, "demo", 2, false)
	must(t, err)
	must(t, db.atomic("public-"+text, bad))
	must(t, os.Chmod(path, 0400))
	reject()
	must(t, os.Remove(path))
	reject()
	other := filepath.Join(t.TempDir(), "other")
	must(t, os.WriteFile(other, b, 0600))
	must(t, os.Symlink(other, path))
	reject()
	must(t, os.Remove(path))
	must(t, os.Link(other, path))
	if _, err := dest.Scrub(ctx, "demo", 2, false); err == nil {
		t.Fatal("sealed shared object")
	}
	info, err = os.Stat(other)
	must(t, err)
	if info.Mode().Perm() != 0600 {
		t.Fatal("changed unrelated permissions")
	}
}

func TestStorageNoReplace(t *testing.T) {
	dest, db, upload, head, _ := storageFixture(t)
	ctx := t.Context()
	b, err := os.ReadFile(filepath.Join(upload.dir, "PUBLICATION"))
	must(t, err)
	var p publication
	must(t, json.Unmarshal(b, &p))
	name := "public-" + p.Snapshot
	must(t, db.atomic(name, []byte("old damaged bytes")))
	if _, err := dest.Receive(ctx, upload.dir, "demo", 2); err == nil {
		t.Fatal("replaced damaged object")
	}
	current, err := db.head()
	must(t, err)
	if current != head {
		t.Fatal(current)
	}
	b, err = os.ReadFile(filepath.Join(upload.dir, p.Snapshot))
	must(t, err)
	must(t, db.atomic(name, b))
	info, err := os.Stat(filepath.Join(db.dir, name))
	must(t, err)
	_, err = dest.Receive(ctx, upload.dir, "demo", 2)
	must(t, err)
	after, err := os.Stat(filepath.Join(db.dir, name))
	must(t, err)
	if !os.SameFile(info, after) {
		t.Fatal("overwrote previously installed object")
	}
	must(t, db.atomic(validationFile, []byte("lost")))
	must(t, db.atomic(name, []byte("damaged installed root")))
	if _, err := dest.Receive(ctx, upload.dir, "demo", 2); err == nil {
		t.Fatal("acknowledged damaged root on fallback")
	}
}

func TestScrubAuthorization(t *testing.T) {
	dest, db, _, _, _ := storageFixture(t)
	ctx := t.Context()
	if _, err := dest.Scrub(ctx, "other", 1, false); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := dest.Scrub(cancelCtx, "demo", 1, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	unlock, err := db.lock()
	must(t, err)
	defer unlock()
	if _, err := dest.Scrub(ctx, "demo", 1, false); err == nil {
		t.Fatal("ignored writer lock")
	}
}
