package objstore

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestPutDedupAndVerify(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h1, n, err := s.Put(strings.NewReader("hello"))
	if err != nil || n != 5 {
		t.Fatalf("put: %v n=%d", err, n)
	}
	h2, err := s.PutBytes([]byte("hello"))
	if err != nil || h1 != h2 || h1 != HashBytes([]byte("hello")) {
		t.Fatalf("dedup failed: %s %s %v", h1, h2, err)
	}
	b, err := s.Read(h1)
	if err != nil || !bytes.Equal(b, []byte("hello")) {
		t.Fatalf("read back %q %v", b, err)
	}
	err = s.PutVerified(h1, strings.NewReader("tampered"))
	if !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("expected mismatch, got %v", err)
	}
	count := 0
	s.List(func(string) error { count++; return nil })
	if count != 1 {
		t.Fatalf("expected 1 object, got %d", count)
	}
	if _, err := s.Open(strings.Repeat("0", 64)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}
