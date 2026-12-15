package agent_test

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fileshare/internal/agent"
	"fileshare/internal/client"
	"fileshare/internal/cloud"
	"fileshare/internal/daemon"
	"fileshare/internal/objstore"
	"fileshare/internal/repo"
	"fileshare/internal/scan"
)

type replica struct {
	t     *testing.T
	repo  *repo.Repo
	scan  *scan.Scanner
	agent *agent.Agent
}

func newServer(t *testing.T) string {
	t.Helper()
	blobs, err := objstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := cloud.NewService(cloud.NewMemStore(), cloud.FSBlobs{S: blobs}, nil)
	srv := httptest.NewServer(cloud.NewHandler(svc, "secret"))
	t.Cleanup(srv.Close)
	return srv.URL
}

func newReplica(t *testing.T, url, device string) *replica {
	t.Helper()
	root := t.TempDir()
	if err := repo.Init(root); err != nil {
		t.Fatal(err)
	}
	r, err := repo.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	r.Config.Device = device
	sc := daemon.NewScanner(r, nil)
	ag := daemon.NewAgent(r, sc, client.New(url, "secret"), nil)
	return &replica{t: t, repo: r, scan: sc, agent: ag}
}

func (r *replica) write(rel, data string) {
	r.t.Helper()
	p := filepath.Join(r.repo.Root, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *replica) read(rel string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(r.repo.Root, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	return string(b), true
}

func (r *replica) remove(rel string) {
	os.Remove(filepath.Join(r.repo.Root, filepath.FromSlash(rel)))
}

func (r *replica) sync() agent.Report {
	r.t.Helper()
	ctx := context.Background()
	if _, err := r.scan.Scan(ctx); err != nil {
		r.t.Fatal(err)
	}
	rep, err := r.agent.Sync(ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.repo.Snapshot(); err != nil {
		r.t.Fatal(err)
	}
	return rep
}

func (r *replica) head() string {
	h, _ := r.repo.ReadRef(repo.HEAD)
	return h
}

func (r *replica) files() []string {
	files, _ := r.repo.Files()
	var out []string
	for p := range files {
		out = append(out, p)
	}
	return out
}

func converge(t *testing.T, rs ...*replica) {
	t.Helper()
	for round := 0; round < 3; round++ {
		for _, r := range rs {
			r.sync()
		}
	}
	for _, r := range rs[1:] {
		if r.head() != rs[0].head() {
			t.Fatalf("replicas diverged: %s has %v, %s has %v", rs[0].repo.Config.Device, rs[0].files(), r.repo.Config.Device, r.files())
		}
	}
	for _, r := range rs {
		pending, _ := r.repo.State.Pending()
		if len(pending) != 0 {
			t.Fatalf("%s still has pending changes: %+v", r.repo.Config.Device, pending)
		}
	}
}

func TestPropagateAddModifyDelete(t *testing.T) {
	url := newServer(t)
	a, b := newReplica(t, url, "mac"), newReplica(t, url, "win")

	a.write("notes/todo.txt", "buy milk\n")
	a.write("papers/x.pdf", "%PDF-1.7 binary\x00\x01")
	a.sync()
	b.sync()
	if got, _ := b.read("notes/todo.txt"); got != "buy milk\n" {
		t.Fatalf("b did not receive file, got %q", got)
	}
	if a.head() != b.head() {
		t.Fatal("root hashes differ after sync")
	}

	rec, _, _ := b.repo.State.Get("notes/todo.txt")
	if _, bumped := rec.Version[b.repo.Config.ReplicaID]; bumped {
		t.Fatal("applying a remote update must not bump the local counter")
	}
	if rep := b.sync(); !rep.Empty() {
		t.Fatalf("second sync was not a no-op: %+v", rep)
	}

	b.write("notes/todo.txt", "buy milk\nand eggs\n")
	b.sync()
	a.sync()
	if got, _ := a.read("notes/todo.txt"); got != "buy milk\nand eggs\n" {
		t.Fatalf("edit did not propagate, got %q", got)
	}

	a.remove("papers/x.pdf")
	a.sync()
	b.sync()
	if _, ok := b.read("papers/x.pdf"); ok {
		t.Fatal("delete did not propagate")
	}
	if _, err := os.Stat(filepath.Join(b.repo.Root, "papers")); err == nil {
		t.Fatal("empty directory left behind")
	}
	converge(t, a, b)
}

func TestConcurrentTextEditsMerge(t *testing.T) {
	url := newServer(t)
	a, b := newReplica(t, url, "mac"), newReplica(t, url, "linux")
	a.write("essay.md", "intro\nbody\nconclusion\n")
	a.sync()
	b.sync()

	a.write("essay.md", "INTRO\nbody\nconclusion\n")
	b.write("essay.md", "intro\nbody\nCONCLUSION\n")
	a.sync()
	rep := b.sync()
	if len(rep.Merged) != 1 {
		t.Fatalf("expected a merge, got %+v", rep)
	}
	converge(t, a, b)
	for _, r := range []*replica{a, b} {
		if got, _ := r.read("essay.md"); got != "INTRO\nbody\nCONCLUSION\n" {
			t.Fatalf("%s has %q", r.repo.Config.Device, got)
		}
	}
}

func TestConcurrentBinaryEditsKeepBoth(t *testing.T) {
	url := newServer(t)
	a, b := newReplica(t, url, "mac"), newReplica(t, url, "win")
	a.write("report.docx", "PK\x03\x04 original")
	a.sync()
	b.sync()

	a.write("report.docx", "PK\x03\x04 edited on mac")
	b.write("report.docx", "PK\x03\x04 edited on windows")
	a.sync()
	rep := b.sync()
	if len(rep.ConflictCopies) != 1 {
		t.Fatalf("expected one conflict copy, got %+v", rep)
	}
	converge(t, a, b)
	if got, _ := b.read("report.docx"); got != "PK\x03\x04 edited on mac" {
		t.Fatalf("original path should hold the version the server accepted first, got %q", got)
	}
	copyName := rep.ConflictCopies[0]
	if !strings.Contains(copyName, "conflict win") || !strings.HasSuffix(copyName, ".docx") {
		t.Fatalf("bad conflict copy name %q", copyName)
	}
	if got, _ := a.read(copyName); got != "PK\x03\x04 edited on windows" {
		t.Fatalf("conflict copy did not reach the other replica, got %q", got)
	}
}

func TestOverlappingTextEditsFallBackToCopy(t *testing.T) {
	url := newServer(t)
	a, b := newReplica(t, url, "mac"), newReplica(t, url, "win")
	a.write("n.txt", "line\n")
	a.sync()
	b.sync()
	a.write("n.txt", "mac line\n")
	b.write("n.txt", "win line\n")
	a.sync()
	rep := b.sync()
	if len(rep.ConflictCopies) != 1 || len(rep.Merged) != 0 {
		t.Fatalf("expected conflict copy, got %+v", rep)
	}
	converge(t, a, b)
}

func TestEditBeatsDelete(t *testing.T) {
	url := newServer(t)
	a, b := newReplica(t, url, "mac"), newReplica(t, url, "win")
	a.write("keep.txt", "v1\n")
	a.sync()
	b.sync()

	a.remove("keep.txt")
	b.write("keep.txt", "v2\n")
	a.sync()
	b.sync()
	converge(t, a, b)
	for _, r := range []*replica{a, b} {
		if got, _ := r.read("keep.txt"); got != "v2\n" {
			t.Fatalf("%s: edit should survive concurrent delete, got %q", r.repo.Config.Device, got)
		}
	}

	b.write("keep.txt", "v3\n")
	a.remove("keep.txt")
	b.sync()
	a.sync()
	converge(t, a, b)
	if got, _ := a.read("keep.txt"); got != "v3\n" {
		t.Fatalf("remote edit should beat local delete, got %q", got)
	}
}

func TestUnscannedLocalEditIsNotClobbered(t *testing.T) {
	url := newServer(t)
	a, b := newReplica(t, url, "mac"), newReplica(t, url, "win")
	a.write("f.bin", "\x00base")
	a.sync()
	b.sync()

	a.write("f.bin", "\x00from a")
	a.sync()
	b.write("f.bin", "\x00unsaved b edit")
	if _, err := b.agent.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	found := false
	entries, _ := os.ReadDir(b.repo.Root)
	for _, e := range entries {
		if strings.Contains(e.Name(), "conflict") {
			data, _ := os.ReadFile(filepath.Join(b.repo.Root, e.Name()))
			found = bytes.Equal(data, []byte("\x00unsaved b edit"))
		}
	}
	if !found {
		t.Fatal("local edit made after the last scan was overwritten")
	}
	converge(t, a, b)
}

func TestThreeReplicasOffline(t *testing.T) {
	url := newServer(t)
	a, b, c := newReplica(t, url, "mac"), newReplica(t, url, "win"), newReplica(t, url, "cachy")
	a.write("shared.txt", "1\n2\n3\n4\n5\n")
	converge(t, a, b, c)

	a.write("a-only.txt", "from a")
	b.write("b-only.txt", "from b")
	c.write("shared.txt", "1\n2\n3\n4\nfive\n")
	a.write("shared.txt", "one\n2\n3\n4\n5\n")
	converge(t, a, b, c)
	if got, _ := b.read("shared.txt"); got != "one\n2\n3\n4\nfive\n" {
		t.Fatalf("three-way merge across replicas failed: %q", got)
	}
	if len(a.files()) != 3 {
		t.Fatalf("expected 3 files, got %v", a.files())
	}
}

func TestWrongTokenRejected(t *testing.T) {
	url := newServer(t)
	c := client.New(url, "wrong")
	if _, err := c.Pull(context.Background(), 0, 10); err == nil {
		t.Fatal("expected auth failure")
	}
}

func TestCaseOnlyRename(t *testing.T) {
	url := newServer(t)
	a, b := newReplica(t, url, "linux"), newReplica(t, url, "win")
	a.write("notes.txt", "important\n")
	a.sync()
	b.sync()

	a.remove("notes.txt")
	a.write("Notes.txt", "important\n")
	a.sync()
	b.sync()
	converge(t, a, b)
	got, ok := b.read("Notes.txt")
	if !ok || got != "important\n" {
		t.Fatalf("case-only rename lost the file on the other replica: ok=%v content=%q files=%v", ok, got, b.files())
	}
}

func TestBlockedWriteIsRetried(t *testing.T) {
	if os.Getenv("GOOS") == "windows" || filepath.Separator == '\\' {
		t.Skip("directory permissions do not block writes on Windows")
	}
	url := newServer(t)
	a, b := newReplica(t, url, "mac"), newReplica(t, url, "win")
	a.write("locked/doc.txt", "v1\n")
	a.write("other.txt", "x\n")
	a.sync()
	b.sync()

	a.write("locked/doc.txt", "v2\n")
	a.write("other.txt", "y\n")
	a.sync()
	dir := filepath.Join(b.repo.Root, "locked")
	os.Chmod(dir, 0o555)
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	if _, err := b.agent.Sync(context.Background()); !errors.Is(err, agent.ErrRetryLater) {
		t.Fatalf("expected a retryable error, got %v", err)
	}
	if got, _ := b.read("other.txt"); got != "y\n" {
		t.Fatalf("unrelated change was blocked, got %q", got)
	}
	os.Chmod(dir, 0o755)
	converge(t, a, b)
	if got, _ := b.read("locked/doc.txt"); got != "v2\n" {
		t.Fatalf("deferred change never applied, got %q", got)
	}
}
