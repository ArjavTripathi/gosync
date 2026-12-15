package reading

import (
	"fmt"

	"fileshare/internal/hlc"
)

type Position struct {
	Path   string        `json:"path"`
	Page   int           `json:"page"`
	Pages  int           `json:"pages"`
	Offset float64       `json:"offset"`
	Device string        `json:"device"`
	Clock  hlc.Timestamp `json:"hlc"`
}

type Update struct {
	Position
	Base *hlc.Timestamp `json:"base,omitempty"`
}

type Policy string

const (
	PolicyPrompt   Policy = "prompt"
	PolicyLWW      Policy = "lww"
	PolicyFurthest Policy = "furthest"
)

func ParsePolicy(s string) (Policy, error) {
	switch p := Policy(s); p {
	case PolicyPrompt, PolicyLWW, PolicyFurthest:
		return p, nil
	}
	return "", fmt.Errorf("unknown position policy %q (want prompt, lww or furthest)", s)
}

type Outcome string

const (
	Accepted  Outcome = "accepted"
	Duplicate Outcome = "duplicate"
	Kept      Outcome = "kept"
	Conflict  Outcome = "conflict"
)

func Ordered(cur Position, upd Update) bool {
	if upd.Base != nil && hlc.Compare(*upd.Base, cur.Clock) == 0 {
		return true
	}
	return upd.Clock.Node == cur.Clock.Node && hlc.Compare(upd.Clock, cur.Clock) > 0
}

func Further(a, b Position) bool {
	if a.Page != b.Page {
		return a.Page > b.Page
	}
	if a.Offset != b.Offset {
		return a.Offset > b.Offset
	}
	return hlc.Compare(a.Clock, b.Clock) > 0
}

func Decide(policy Policy, cur *Position, upd Update) Outcome {
	if cur == nil {
		return Accepted
	}
	if hlc.Compare(upd.Clock, cur.Clock) == 0 {
		return Duplicate
	}
	if Ordered(*cur, upd) {
		return Accepted
	}
	switch policy {
	case PolicyLWW:
		if hlc.Compare(upd.Clock, cur.Clock) > 0 {
			return Accepted
		}
		return Kept
	case PolicyFurthest:
		if Further(upd.Position, *cur) {
			return Accepted
		}
		return Kept
	default:
		return Conflict
	}
}

func (u Update) Validate() error {
	switch {
	case u.Page < 1:
		return fmt.Errorf("page must be at least 1")
	case u.Pages < 0 || (u.Pages > 0 && u.Page > u.Pages):
		return fmt.Errorf("page %d is outside a %d-page document", u.Page, u.Pages)
	case u.Offset < 0 || u.Offset > 1:
		return fmt.Errorf("offset must be between 0 and 1")
	case u.Clock.Node == "" || u.Clock.Wall <= 0:
		return fmt.Errorf("missing hybrid logical clock timestamp")
	case len(u.Device) > 64:
		return fmt.Errorf("device name too long")
	}
	return nil
}
