package hlc

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

var ErrDrift = errors.New("timestamp is too far ahead of this clock")

type Timestamp struct {
	Wall    int64  `json:"wall"`
	Logical uint32 `json:"logical"`
	Node    string `json:"node"`
}

func (t Timestamp) IsZero() bool {
	return t.Wall == 0 && t.Logical == 0 && t.Node == ""
}

func (t Timestamp) String() string {
	return fmt.Sprintf("%d.%d@%s", t.Wall, t.Logical, t.Node)
}

func Compare(a, b Timestamp) int {
	switch {
	case a.Wall != b.Wall:
		if a.Wall < b.Wall {
			return -1
		}
		return 1
	case a.Logical != b.Logical:
		if a.Logical < b.Logical {
			return -1
		}
		return 1
	case a.Node != b.Node:
		if a.Node < b.Node {
			return -1
		}
		return 1
	}
	return 0
}

type Clock struct {
	mu       sync.Mutex
	node     string
	wall     int64
	logical  uint32
	now      func() time.Time
	MaxDrift time.Duration
}

func NewClock(node string, now func() time.Time) *Clock {
	if now == nil {
		now = time.Now
	}
	return &Clock{node: node, now: now, MaxDrift: time.Hour}
}

func (c *Clock) physical() int64 {
	return c.now().UnixMilli()
}

func (c *Clock) Now() Timestamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	pt := c.physical()
	if pt > c.wall {
		c.wall, c.logical = pt, 0
	} else {
		c.logical++
	}
	return Timestamp{Wall: c.wall, Logical: c.logical, Node: c.node}
}

func (c *Clock) Update(r Timestamp) (Timestamp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	pt := c.physical()
	if c.MaxDrift > 0 && r.Wall-pt > c.MaxDrift.Milliseconds() {
		return Timestamp{}, fmt.Errorf("%w: %s is %s ahead", ErrDrift, r, time.Duration(r.Wall-pt)*time.Millisecond)
	}
	wall := max(c.wall, r.Wall, pt)
	switch {
	case wall == c.wall && wall == r.Wall:
		c.logical = max(c.logical, r.Logical) + 1
	case wall == c.wall:
		c.logical++
	case wall == r.Wall:
		c.logical = r.Logical + 1
	default:
		c.logical = 0
	}
	c.wall = wall
	return Timestamp{Wall: c.wall, Logical: c.logical, Node: c.node}, nil
}

func CheckDrift(t Timestamp, now time.Time, maxDrift time.Duration) error {
	if t.Wall-now.UnixMilli() > maxDrift.Milliseconds() {
		return fmt.Errorf("%w: %s", ErrDrift, t)
	}
	return nil
}
