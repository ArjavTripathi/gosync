package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"fileshare/internal/hlc"
	"fileshare/internal/pathnorm"
	"fileshare/internal/reading"

	bolt "go.etcd.io/bbolt"
)

var ErrPositionsUnsupported = errors.New("this store does not keep reading positions")

type PositionStore interface {
	GetPosition(ctx context.Context, path string) (reading.Position, bool, error)
	ListPositions(ctx context.Context) ([]reading.Position, error)
	PutPosition(ctx context.Context, pos reading.Position, expect *hlc.Timestamp) error
}

type PositionResult struct {
	Status  reading.Outcome   `json:"status"`
	Current *reading.Position `json:"current,omitempty"`
}

type BadRequestError struct{ Err error }

func (e *BadRequestError) Error() string { return e.Err.Error() }
func (e *BadRequestError) Unwrap() error { return e.Err }

func (s *Service) SetPositionPolicy(p reading.Policy) {
	s.policy = p
}

func (s *Service) positions() (PositionStore, error) {
	ps, ok := s.store.(PositionStore)
	if !ok {
		return nil, ErrPositionsUnsupported
	}
	return ps, nil
}

func (s *Service) GetPosition(ctx context.Context, path string) (reading.Position, bool, error) {
	ps, err := s.positions()
	if err != nil {
		return reading.Position{}, false, err
	}
	return ps.GetPosition(ctx, path)
}

func (s *Service) ListPositions(ctx context.Context) ([]reading.Position, error) {
	ps, err := s.positions()
	if err != nil {
		return nil, err
	}
	return ps.ListPositions(ctx)
}

func (s *Service) UpdatePosition(ctx context.Context, upd reading.Update) (PositionResult, error) {
	ps, err := s.positions()
	if err != nil {
		return PositionResult{}, err
	}
	if err := pathnorm.Validate(upd.Path); err != nil {
		return PositionResult{}, &BadRequestError{err}
	}
	if err := upd.Validate(); err != nil {
		return PositionResult{}, &BadRequestError{err}
	}
	if err := hlc.CheckDrift(upd.Clock, time.Now(), time.Hour); err != nil {
		return PositionResult{}, &BadRequestError{err}
	}
	for attempt := 0; attempt < 8; attempt++ {
		cur, ok, err := ps.GetPosition(ctx, upd.Path)
		if err != nil {
			return PositionResult{}, err
		}
		var expect *hlc.Timestamp
		var curPos *reading.Position
		if ok {
			c := cur
			curPos, expect = &c, &c.Clock
		}
		outcome := reading.Decide(s.policy, curPos, upd)
		if outcome != reading.Accepted {
			return PositionResult{Status: outcome, Current: curPos}, nil
		}
		err = ps.PutPosition(ctx, upd.Position, expect)
		if errors.Is(err, ErrSeqMismatch) {
			continue
		}
		if err != nil {
			return PositionResult{}, err
		}
		pos := upd.Position
		s.log.Info("reading position", "path", pos.Path, "page", pos.Page, "device", pos.Device, "hlc", pos.Clock.String())
		if b, err := json.Marshal(pos); err == nil {
			s.hub.Publish(Event{Name: "position", Data: string(b)})
		}
		return PositionResult{Status: reading.Accepted, Current: &pos}, nil
	}
	return PositionResult{}, fmt.Errorf("update position %s: too much contention", upd.Path)
}

func (m *MemStore) GetPosition(_ context.Context, path string) (reading.Position, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.positions[path]
	return p, ok, nil
}

func (m *MemStore) ListPositions(context.Context) ([]reading.Position, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]reading.Position, 0, len(m.positions))
	for _, p := range m.positions {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (m *MemStore) PutPosition(_ context.Context, pos reading.Position, expect *hlc.Timestamp) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.positions[pos.Path]
	if ok != (expect != nil) || (ok && hlc.Compare(cur.Clock, *expect) != 0) {
		return ErrSeqMismatch
	}
	m.positions[pos.Path] = pos
	return nil
}

var positionsBkt = []byte("positions")

func (s *BoltStore) GetPosition(_ context.Context, path string) (reading.Position, bool, error) {
	var p reading.Position
	var ok bool
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(positionsBkt).Get([]byte(path))
		if v == nil {
			return nil
		}
		ok = true
		return json.Unmarshal(v, &p)
	})
	return p, ok, err
}

func (s *BoltStore) ListPositions(context.Context) ([]reading.Position, error) {
	var out []reading.Position
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(positionsBkt).ForEach(func(_, v []byte) error {
			var p reading.Position
			if err := json.Unmarshal(v, &p); err != nil {
				return err
			}
			out = append(out, p)
			return nil
		})
	})
	return out, err
}

func (s *BoltStore) PutPosition(_ context.Context, pos reading.Position, expect *hlc.Timestamp) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(positionsBkt)
		v := b.Get([]byte(pos.Path))
		if (v != nil) != (expect != nil) {
			return ErrSeqMismatch
		}
		if v != nil {
			var cur reading.Position
			if err := json.Unmarshal(v, &cur); err != nil {
				return err
			}
			if hlc.Compare(cur.Clock, *expect) != 0 {
				return ErrSeqMismatch
			}
		}
		nv, err := json.Marshal(pos)
		if err != nil {
			return err
		}
		return b.Put([]byte(pos.Path), nv)
	})
}
