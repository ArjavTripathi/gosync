package hlc

import (
	"errors"
	"testing"
	"time"
)

type fakeTime struct{ t time.Time }

func (f *fakeTime) now() time.Time { return f.t }

func TestNowIsMonotonicWhenWallClockStalls(t *testing.T) {
	ft := &fakeTime{t: time.UnixMilli(1000)}
	c := NewClock("a", ft.now)
	a := c.Now()
	b := c.Now()
	ft.t = time.UnixMilli(900)
	d := c.Now()
	if !(Compare(a, b) < 0 && Compare(b, d) < 0) {
		t.Fatalf("not monotonic: %v %v %v", a, b, d)
	}
	if d.Wall != 1000 || d.Logical != 2 {
		t.Fatalf("clock went backwards with wall time: %v", d)
	}
}

func TestUpdateOrdersAfterSkewedRemote(t *testing.T) {
	tests := []struct {
		name      string
		localMs   int64
		remote    Timestamp
		wantWall  int64
		wantLogic uint32
	}{
		{"remote ahead by 5 minutes", 1_000_000, Timestamp{Wall: 1_300_000, Logical: 3, Node: "b"}, 1_300_000, 4},
		{"remote behind", 2_000_000, Timestamp{Wall: 1_000_000, Logical: 9, Node: "b"}, 2_000_000, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ft := &fakeTime{t: time.UnixMilli(tt.localMs)}
			c := NewClock("a", ft.now)
			got, err := c.Update(tt.remote)
			if err != nil {
				t.Fatal(err)
			}
			if got.Wall != tt.wantWall || got.Logical != tt.wantLogic {
				t.Fatalf("got %v", got)
			}
			if next := c.Now(); Compare(next, tt.remote) <= 0 {
				t.Fatalf("event after receive %v is not after remote %v", next, tt.remote)
			}
		})
	}
}

func TestUpdateRejectsWildDrift(t *testing.T) {
	ft := &fakeTime{t: time.UnixMilli(0)}
	c := NewClock("a", ft.now)
	_, err := c.Update(Timestamp{Wall: (2 * time.Hour).Milliseconds(), Node: "b"})
	if !errors.Is(err, ErrDrift) {
		t.Fatalf("expected drift error, got %v", err)
	}
}
