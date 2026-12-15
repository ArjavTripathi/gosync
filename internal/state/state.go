package state

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"fileshare/internal/vclock"

	bolt "go.etcd.io/bbolt"
)

var ErrLocked = errors.New("another gosync process is already using this folder")

var (
	filesBucket = []byte("files")
	metaBucket  = []byte("meta")
	cursorKey   = []byte("cursor")
)

type Record struct {
	Path      string        `json:"path"`
	Hash      string        `json:"hash,omitempty"`
	Size      int64         `json:"size"`
	MtimeNs   int64         `json:"mtime_ns"`
	ScannedNs int64         `json:"scanned_ns"`
	Version   vclock.Vector `json:"version"`
	Deleted   bool          `json:"deleted,omitempty"`
	Pending   bool          `json:"pending,omitempty"`
	Base      string        `json:"base,omitempty"`
}

type DB struct {
	db *bolt.DB
}

func Open(path string) (*DB, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: time.Second})
	if errors.Is(err, bolt.ErrTimeout) {
		return nil, ErrLocked
	}
	if err != nil {
		return nil, fmt.Errorf("open state %s: %w", path, err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{filesBucket, metaBucket} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("init state: %w", err)
	}
	return &DB{db: db}, nil
}

func (d *DB) Close() error {
	return d.db.Close()
}

func (d *DB) Get(path string) (Record, bool, error) {
	var rec Record
	var found bool
	err := d.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(filesBucket).Get([]byte(path))
		if v == nil {
			return nil
		}
		found = true
		return json.Unmarshal(v, &rec)
	})
	if err != nil {
		return Record{}, false, fmt.Errorf("get %s: %w", path, err)
	}
	return rec, found, nil
}

func (d *DB) Put(recs ...Record) error {
	if len(recs) == 0 {
		return nil
	}
	return d.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(filesBucket)
		for _, r := range recs {
			if r.Version == nil {
				r.Version = vclock.Vector{}
			}
			v, err := json.Marshal(r)
			if err != nil {
				return err
			}
			if err := b.Put([]byte(r.Path), v); err != nil {
				return fmt.Errorf("put %s: %w", r.Path, err)
			}
		}
		return nil
	})
}

func (d *DB) List() ([]Record, error) {
	var out []Record
	err := d.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(filesBucket).ForEach(func(_, v []byte) error {
			var r Record
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			out = append(out, r)
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("list state: %w", err)
	}
	return out, nil
}

func (d *DB) Pending() ([]Record, error) {
	all, err := d.List()
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, r := range all {
		if r.Pending {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (d *DB) Cursor() (uint64, error) {
	var c uint64
	err := d.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(metaBucket).Get(cursorKey)
		if len(v) == 8 {
			c = binary.BigEndian.Uint64(v)
		}
		return nil
	})
	return c, err
}

func (d *DB) SetCursor(c uint64) error {
	return d.db.Update(func(tx *bolt.Tx) error {
		v := make([]byte, 8)
		binary.BigEndian.PutUint64(v, c)
		return tx.Bucket(metaBucket).Put(cursorKey, v)
	})
}
