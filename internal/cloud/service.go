package cloud

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"

	"fileshare/internal/objstore"
	"fileshare/internal/pathnorm"
	"fileshare/internal/protocol"
	"fileshare/internal/reading"
	"fileshare/internal/vclock"
)

const MaxPullLimit = 1000

type Service struct {
	store  Store
	blobs  BlobStore
	hub    *Hub
	log    *slog.Logger
	policy reading.Policy
}

func NewService(store Store, blobs BlobStore, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{store: store, blobs: blobs, hub: NewHub(), log: log, policy: reading.PolicyPrompt}
}

func (s *Service) Hub() *Hub { return s.hub }

func (s *Service) Push(ctx context.Context, req protocol.PushRequest) (protocol.PushResponse, error) {
	var resp protocol.PushResponse
	accepted := false
	for _, c := range req.Changes {
		r, err := s.apply(ctx, req.Replica, c)
		if err != nil {
			return resp, err
		}
		if r.Status == protocol.StatusAccepted {
			accepted = true
			s.log.Info("commit", "path", c.Path, "replica", req.Replica, "seq", r.Seq, "deleted", c.Deleted, "version", c.Version.String())
		}
		resp.Results = append(resp.Results, r)
	}
	if accepted {
		if head, err := s.store.Head(ctx); err == nil {
			s.hub.Publish(Event{Name: "head", Data: strconv.FormatUint(head, 10)})
		}
	}
	return resp, nil
}

func (s *Service) apply(ctx context.Context, replica string, c protocol.FileVersion) (protocol.PushResult, error) {
	res := protocol.PushResult{Path: c.Path}
	if err := pathnorm.Validate(c.Path); err != nil || pathnorm.Ignored(c.Path) || replica == "" {
		res.Status = protocol.StatusInvalid
		res.Error = fmt.Sprintf("invalid change for %q", c.Path)
		return res, nil
	}
	if !c.Deleted && !objstore.ValidHash(c.Hash) {
		res.Status = protocol.StatusInvalid
		res.Error = "bad hash"
		return res, nil
	}
	if c.Deleted {
		c.Hash, c.Size = "", 0
	}
	if c.Version == nil {
		c.Version = vclock.Vector{}
	}
	for attempt := 0; attempt < 8; attempt++ {
		cur, ok, err := s.store.Get(ctx, c.Path)
		if err != nil {
			return res, err
		}
		if ok {
			current := cur
			switch vclock.Compare(c.Version, cur.Version) {
			case vclock.Equal:
				if cur.Hash == c.Hash && cur.Deleted == c.Deleted {
					res.Status, res.Seq, res.Current = protocol.StatusDuplicate, cur.Seq, &current
				} else {
					res.Status, res.Current = protocol.StatusConflict, &current
				}
				return res, nil
			case vclock.Before:
				res.Status, res.Current = protocol.StatusStale, &current
				return res, nil
			case vclock.Concurrent:
				res.Status, res.Current = protocol.StatusConflict, &current
				return res, nil
			}
		}
		if !c.Deleted {
			has, err := s.blobs.Has(ctx, c.Hash)
			if err != nil {
				return res, err
			}
			if !has {
				res.Status = protocol.StatusMissingBlob
				return res, nil
			}
		}
		c.Origin = replica
		seq, err := s.store.Commit(ctx, c, cur.Seq)
		if errors.Is(err, ErrSeqMismatch) {
			continue
		}
		if err != nil {
			return res, err
		}
		res.Status, res.Seq = protocol.StatusAccepted, seq
		return res, nil
	}
	return res, fmt.Errorf("commit %s: too much contention", c.Path)
}

func (s *Service) Pull(ctx context.Context, cursor uint64, limit int) (protocol.PullResponse, error) {
	if limit <= 0 || limit > MaxPullLimit {
		limit = MaxPullLimit
	}
	changes, err := s.store.Since(ctx, cursor, limit+1)
	if err != nil {
		return protocol.PullResponse{}, err
	}
	resp := protocol.PullResponse{Cursor: cursor}
	if len(changes) > limit {
		changes = changes[:limit]
		resp.More = true
	}
	if len(changes) > 0 {
		resp.Cursor = changes[len(changes)-1].Seq
	}
	resp.Changes = changes
	if resp.Changes == nil {
		resp.Changes = []protocol.FileVersion{}
	}
	return resp, nil
}

func (s *Service) Missing(ctx context.Context, hashes []string) ([]string, error) {
	missing := []string{}
	for _, h := range hashes {
		if !objstore.ValidHash(h) {
			continue
		}
		ok, err := s.blobs.Has(ctx, h)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, h)
		}
	}
	return missing, nil
}

func (s *Service) Files(ctx context.Context) ([]protocol.FileVersion, error) {
	var out []protocol.FileVersion
	var cursor uint64
	for {
		batch, err := s.store.Since(ctx, cursor, MaxPullLimit)
		if err != nil {
			return nil, err
		}
		for _, fv := range batch {
			if !fv.Deleted {
				out = append(out, fv)
			}
		}
		if len(batch) < MaxPullLimit {
			return out, nil
		}
		cursor = batch[len(batch)-1].Seq
	}
}

type Event struct {
	Name string
	Data string
}

type Hub struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
}

func NewHub() *Hub {
	return &Hub{subs: map[chan Event]struct{}{}}
}

func (h *Hub) Subscribe() chan Event {
	ch := make(chan Event, 32)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *Hub) Unsubscribe(ch chan Event) {
	h.mu.Lock()
	delete(h.subs, ch)
	h.mu.Unlock()
}

func (h *Hub) Publish(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- ev:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
}
