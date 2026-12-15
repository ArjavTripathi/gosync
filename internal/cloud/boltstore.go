package cloud

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"fileshare/internal/protocol"

	bolt "go.etcd.io/bbolt"
)

var (
	filesBkt = []byte("files")
	seqBkt   = []byte("seq")
)

type BoltStore struct {
	db *bolt.DB
}

func OpenBoltStore(path string) (*BoltStore, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: time.Second})
	if errors.Is(err, bolt.ErrTimeout) {
		return nil, fmt.Errorf("server database %s is locked by another process", path)
	}
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{filesBkt, seqBkt, positionsBkt} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &BoltStore{db: db}, nil
}

func (s *BoltStore) Close() error {
	return s.db.Close()
}

func seqKey(n uint64) []byte {
	k := make([]byte, 8)
	binary.BigEndian.PutUint64(k, n)
	return k
}

func (s *BoltStore) Get(_ context.Context, path string) (protocol.FileVersion, bool, error) {
	var fv protocol.FileVersion
	var ok bool
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(filesBkt).Get([]byte(path))
		if v == nil {
			return nil
		}
		ok = true
		return json.Unmarshal(v, &fv)
	})
	return fv, ok, err
}

func (s *BoltStore) Commit(_ context.Context, fv protocol.FileVersion, prevSeq uint64) (uint64, error) {
	err := s.db.Update(func(tx *bolt.Tx) error {
		files, seqs := tx.Bucket(filesBkt), tx.Bucket(seqBkt)
		var cur protocol.FileVersion
		if v := files.Get([]byte(fv.Path)); v != nil {
			if err := json.Unmarshal(v, &cur); err != nil {
				return err
			}
		}
		if cur.Seq != prevSeq {
			return ErrSeqMismatch
		}
		n, err := seqs.NextSequence()
		if err != nil {
			return err
		}
		if cur.Seq != 0 {
			if err := seqs.Delete(seqKey(cur.Seq)); err != nil {
				return err
			}
		}
		fv.Seq = n
		v, err := json.Marshal(fv)
		if err != nil {
			return err
		}
		if err := files.Put([]byte(fv.Path), v); err != nil {
			return err
		}
		return seqs.Put(seqKey(n), []byte(fv.Path))
	})
	if err != nil {
		return 0, err
	}
	return fv.Seq, nil
}

func (s *BoltStore) Since(_ context.Context, cursor uint64, limit int) ([]protocol.FileVersion, error) {
	var out []protocol.FileVersion
	err := s.db.View(func(tx *bolt.Tx) error {
		files := tx.Bucket(filesBkt)
		c := tx.Bucket(seqBkt).Cursor()
		for k, p := c.Seek(seqKey(cursor + 1)); k != nil; k, p = c.Next() {
			if limit > 0 && len(out) >= limit {
				break
			}
			var fv protocol.FileVersion
			if err := json.Unmarshal(files.Get(p), &fv); err != nil {
				return err
			}
			out = append(out, fv)
		}
		return nil
	})
	return out, err
}

func (s *BoltStore) Head(context.Context) (uint64, error) {
	var n uint64
	err := s.db.View(func(tx *bolt.Tx) error {
		n = tx.Bucket(seqBkt).Sequence()
		return nil
	})
	return n, err
}
