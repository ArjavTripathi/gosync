package cloud

import (
	"context"
	"errors"
	"io"
	"sort"
	"sync"

	"fileshare/internal/objstore"
	"fileshare/internal/protocol"
	"fileshare/internal/reading"
)

var ErrSeqMismatch = errors.New("record changed concurrently")

type Store interface {
	Get(ctx context.Context, path string) (protocol.FileVersion, bool, error)
	Commit(ctx context.Context, fv protocol.FileVersion, prevSeq uint64) (uint64, error)
	Since(ctx context.Context, cursor uint64, limit int) ([]protocol.FileVersion, error)
	Head(ctx context.Context) (uint64, error)
}

type BlobStore interface {
	Has(ctx context.Context, hash string) (bool, error)
	Put(ctx context.Context, hash string, r io.Reader) error
	Open(ctx context.Context, hash string) (io.ReadCloser, error)
}

type MemStore struct {
	mu        sync.Mutex
	files     map[string]protocol.FileVersion
	positions map[string]reading.Position
	seq       uint64
}

func NewMemStore() *MemStore {
	return &MemStore{files: map[string]protocol.FileVersion{}, positions: map[string]reading.Position{}}
}

func (m *MemStore) Get(_ context.Context, path string) (protocol.FileVersion, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fv, ok := m.files[path]
	return fv, ok, nil
}

func (m *MemStore) Commit(_ context.Context, fv protocol.FileVersion, prevSeq uint64) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur := m.files[fv.Path]; cur.Seq != prevSeq {
		return 0, ErrSeqMismatch
	}
	m.seq++
	fv.Seq = m.seq
	m.files[fv.Path] = fv
	return fv.Seq, nil
}

func (m *MemStore) Since(_ context.Context, cursor uint64, limit int) ([]protocol.FileVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []protocol.FileVersion
	for _, fv := range m.files {
		if fv.Seq > cursor {
			out = append(out, fv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemStore) Head(context.Context) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seq, nil
}

type FSBlobs struct {
	S *objstore.Store
}

func (b FSBlobs) Has(_ context.Context, hash string) (bool, error) {
	return b.S.Has(hash), nil
}

func (b FSBlobs) Put(_ context.Context, hash string, r io.Reader) error {
	return b.S.PutVerified(hash, r)
}

func (b FSBlobs) Open(_ context.Context, hash string) (io.ReadCloser, error) {
	return b.S.Open(hash)
}
