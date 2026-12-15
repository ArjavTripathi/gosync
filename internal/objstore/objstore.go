package objstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var (
	ErrNotFound     = errors.New("object not found")
	ErrBadHash      = errors.New("invalid object hash")
	ErrHashMismatch = errors.New("content does not match hash")
)

type Store struct {
	dir string
}

func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create object dir: %w", err)
	}
	return &Store{dir: dir}, nil
}

func ValidHash(h string) bool {
	if len(h) != 64 {
		return false
	}
	for _, c := range h {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func HashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func HashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Store) Path(hash string) string {
	return filepath.Join(s.dir, hash[:2], hash[2:])
}

func (s *Store) Has(hash string) bool {
	if !ValidHash(hash) {
		return false
	}
	_, err := os.Stat(s.Path(hash))
	return err == nil
}

func (s *Store) Put(r io.Reader) (string, int64, error) {
	return s.put(r, "")
}

func (s *Store) PutBytes(b []byte) (string, error) {
	h, _, err := s.put(bytes.NewReader(b), "")
	return h, err
}

func (s *Store) PutVerified(hash string, r io.Reader) error {
	if !ValidHash(hash) {
		return ErrBadHash
	}
	_, _, err := s.put(r, hash)
	return err
}

func (s *Store) PutFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	return s.put(f, "")
}

func (s *Store) put(r io.Reader, expect string) (string, int64, error) {
	tmp, err := os.CreateTemp(s.dir, "tmp-*")
	if err != nil {
		return "", 0, fmt.Errorf("create temp object: %w", err)
	}
	name := tmp.Name()
	fail := func(err error) (string, int64, error) {
		tmp.Close()
		os.Remove(name)
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), r)
	if err != nil {
		return fail(fmt.Errorf("write object: %w", err))
	}
	hash := hex.EncodeToString(h.Sum(nil))
	if expect != "" && hash != expect {
		return fail(fmt.Errorf("%w: want %s got %s", ErrHashMismatch, expect, hash))
	}
	if s.Has(hash) {
		tmp.Close()
		os.Remove(name)
		return hash, n, nil
	}
	if err := tmp.Sync(); err != nil {
		return fail(fmt.Errorf("sync object: %w", err))
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return "", 0, fmt.Errorf("close object: %w", err)
	}
	dst := s.Path(hash)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		os.Remove(name)
		return "", 0, fmt.Errorf("create object fanout dir: %w", err)
	}
	if err := os.Rename(name, dst); err != nil {
		os.Remove(name)
		if s.Has(hash) {
			return hash, n, nil
		}
		return "", 0, fmt.Errorf("store object %s: %w", hash, err)
	}
	return hash, n, nil
}

func (s *Store) Open(hash string) (*os.File, error) {
	if !ValidHash(hash) {
		return nil, ErrBadHash
	}
	f, err := os.Open(s.Path(hash))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, hash)
	}
	return f, err
}

func (s *Store) Read(hash string) ([]byte, error) {
	f, err := s.Open(hash)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func (s *Store) Remove(hash string) error {
	if !ValidHash(hash) {
		return ErrBadHash
	}
	err := os.Remove(s.Path(hash))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Store) List(fn func(hash string) error) error {
	fans, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, fan := range fans {
		if !fan.IsDir() || len(fan.Name()) != 2 {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(s.dir, fan.Name()))
		if err != nil {
			return err
		}
		for _, e := range entries {
			h := fan.Name() + e.Name()
			if e.IsDir() || !ValidHash(h) {
				continue
			}
			if err := fn(h); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) CleanTemp() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "tmp-") {
			os.Remove(filepath.Join(s.dir, e.Name()))
		}
	}
	return nil
}
