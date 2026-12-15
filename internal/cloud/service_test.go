package cloud

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"fileshare/internal/objstore"
	"fileshare/internal/protocol"
	"fileshare/internal/vclock"
)

func newService(t *testing.T, store Store) (*Service, *objstore.Store) {
	t.Helper()
	blobs, err := objstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return NewService(store, FSBlobs{S: blobs}, nil), blobs
}

func stores(t *testing.T) map[string]Store {
	b, err := OpenBoltStore(filepath.Join(t.TempDir(), "meta.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return map[string]Store{"mem": NewMemStore(), "bolt": b}
}

func TestPushOrdering(t *testing.T) {
	ctx := context.Background()
	for name, store := range stores(t) {
		t.Run(name, func(t *testing.T) {
			svc, blobs := newService(t, store)
			h1, _ := blobs.PutBytes([]byte("v1"))
			h2, _ := blobs.PutBytes([]byte("v2"))
			missing := objstore.HashBytes([]byte("nope"))

			steps := []struct {
				name    string
				replica string
				fv      protocol.FileVersion
				want    protocol.Status
			}{
				{"first write", "a", protocol.FileVersion{Path: "f.txt", Hash: h1, Version: vclock.Vector{"a": 1}}, protocol.StatusAccepted},
				{"retry is duplicate", "a", protocol.FileVersion{Path: "f.txt", Hash: h1, Version: vclock.Vector{"a": 1}}, protocol.StatusDuplicate},
				{"descendant accepted", "b", protocol.FileVersion{Path: "f.txt", Hash: h2, Version: vclock.Vector{"a": 1, "b": 1}}, protocol.StatusAccepted},
				{"ancestor is stale", "a", protocol.FileVersion{Path: "f.txt", Hash: h1, Version: vclock.Vector{"a": 1}}, protocol.StatusStale},
				{"concurrent conflicts", "a", protocol.FileVersion{Path: "f.txt", Hash: h1, Version: vclock.Vector{"a": 2}}, protocol.StatusConflict},
				{"merged resolution accepted", "a", protocol.FileVersion{Path: "f.txt", Hash: h1, Version: vclock.Vector{"a": 2, "b": 1}}, protocol.StatusAccepted},
				{"tombstone accepted", "b", protocol.FileVersion{Path: "f.txt", Deleted: true, Version: vclock.Vector{"a": 2, "b": 2}}, protocol.StatusAccepted},
				{"missing blob", "a", protocol.FileVersion{Path: "g.txt", Hash: missing, Version: vclock.Vector{"a": 1}}, protocol.StatusMissingBlob},
				{"path traversal rejected", "a", protocol.FileVersion{Path: "../evil", Hash: h1, Version: vclock.Vector{"a": 1}}, protocol.StatusInvalid},
			}
			for _, s := range steps {
				resp, err := svc.Push(ctx, protocol.PushRequest{Replica: s.replica, Changes: []protocol.FileVersion{s.fv}})
				if err != nil {
					t.Fatalf("%s: %v", s.name, err)
				}
				if got := resp.Results[0].Status; got != s.want {
					t.Fatalf("%s: status %s, want %s", s.name, got, s.want)
				}
			}

			pull, err := svc.Pull(ctx, 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(pull.Changes) != 1 || !pull.Changes[0].Deleted || pull.Changes[0].Origin != "b" {
				t.Fatalf("pull should show only the latest tombstone: %+v", pull.Changes)
			}
			again, _ := svc.Pull(ctx, pull.Cursor, 10)
			if len(again.Changes) != 0 {
				t.Fatalf("cursor did not advance: %+v", again)
			}
		})
	}
}

func TestPullPaging(t *testing.T) {
	ctx := context.Background()
	svc, blobs := newService(t, NewMemStore())
	h, _ := blobs.PutBytes([]byte("x"))
	var changes []protocol.FileVersion
	for _, p := range strings.Split("a b c d e", " ") {
		changes = append(changes, protocol.FileVersion{Path: p, Hash: h, Version: vclock.Vector{"r": 1}})
	}
	svc.Push(ctx, protocol.PushRequest{Replica: "r", Changes: changes})
	var cursor uint64
	var got []string
	for {
		resp, err := svc.Pull(ctx, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range resp.Changes {
			got = append(got, c.Path)
		}
		cursor = resp.Cursor
		if !resp.More {
			break
		}
	}
	if strings.Join(got, "") != "abcde" {
		t.Fatalf("paged pull = %v", got)
	}
}
