package scan

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fileshare/internal/objstore"
	"fileshare/internal/state"
)

func setup(t *testing.T) (*Scanner, string) {
	t.Helper()
	root := t.TempDir()
	meta := filepath.Join(root, ".gosync")
	os.MkdirAll(meta, 0o755)
	objs, err := objstore.New(filepath.Join(meta, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := state.Open(filepath.Join(meta, "state"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &Scanner{Root: root, DirName: ".gosync", Objects: objs, State: st, Replica: "r1"}, root
}

func write(t *testing.T, root, rel, data string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanLifecycle(t *testing.T) {
	ctx := context.Background()
	s, root := setup(t)
	write(t, root, "a.txt", "one")
	write(t, root, "dir/b.txt", "two")
	write(t, root, ".DS_Store", "junk")
	write(t, root, "~$doc.docx", "lock")

	res, err := s.Scan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Added) != 2 {
		t.Fatalf("added = %v", res.Added)
	}
	rec, _, _ := s.State.Get("a.txt")
	if rec.Version["r1"] != 1 || !rec.Pending || !s.Objects.Has(rec.Hash) {
		t.Fatalf("bad record after add: %+v", rec)
	}

	res, _ = s.Scan(ctx)
	if res.Changed() != 0 {
		t.Fatalf("rescan without edits reported changes: %+v", res)
	}
	rec, _, _ = s.State.Get("a.txt")
	if rec.Version["r1"] != 1 {
		t.Fatalf("version bumped without content change: %v", rec.Version)
	}

	write(t, root, "a.txt", "ONE")
	res, _ = s.Scan(ctx)
	if len(res.Modified) != 1 || res.Modified[0] != "a.txt" {
		t.Fatalf("modified = %v", res.Modified)
	}
	rec, _, _ = s.State.Get("a.txt")
	if rec.Version["r1"] != 2 {
		t.Fatalf("version after edit = %v", rec.Version)
	}

	past := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(root, "a.txt"), past, past)
	res, _ = s.Scan(ctx)
	if res.Changed() != 0 {
		t.Fatalf("touch without content change reported: %+v", res)
	}

	os.Remove(filepath.Join(root, "dir", "b.txt"))
	res, _ = s.Scan(ctx)
	if len(res.Deleted) != 1 || res.Deleted[0] != "dir/b.txt" {
		t.Fatalf("deleted = %v", res.Deleted)
	}
	rec, _, _ = s.State.Get("dir/b.txt")
	if !rec.Deleted || rec.Version["r1"] != 2 {
		t.Fatalf("tombstone = %+v", rec)
	}
}

func TestRacyFileRehashed(t *testing.T) {
	ctx := context.Background()
	s, root := setup(t)
	fixed := time.Now().Add(-time.Hour).Truncate(time.Second)
	s.Now = func() time.Time { return fixed.Add(500 * time.Millisecond) }
	write(t, root, "r.txt", "aaaa")
	p := filepath.Join(root, "r.txt")
	os.Chtimes(p, fixed, fixed)
	s.Scan(ctx)

	write(t, root, "r.txt", "bbbb")
	os.Chtimes(p, fixed, fixed)
	s.Now = time.Now
	res, _ := s.Scan(ctx)
	if len(res.Modified) != 1 {
		t.Fatalf("same size+mtime edit in racy window was missed: %+v", res)
	}
}

func TestCaseCollisionSkipped(t *testing.T) {
	s, root := setup(t)
	write(t, root, "Readme.md", "a")
	if _, err := os.Stat(filepath.Join(root, "README.md")); err == nil {
		t.Skip("case-insensitive filesystem")
	}
	write(t, root, "README.md", "b")
	res, err := s.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Added) != 1 || len(res.Skipped) != 1 {
		t.Fatalf("added=%v skipped=%v", res.Added, res.Skipped)
	}
}
