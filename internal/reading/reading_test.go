package reading

import (
	"testing"

	"fileshare/internal/hlc"
)

func ts(wall int64, node string) hlc.Timestamp { return hlc.Timestamp{Wall: wall, Node: node} }

func pos(page int, wall int64, node string) Position {
	return Position{Path: "book.pdf", Page: page, Pages: 300, Clock: ts(wall, node), Device: node}
}

func TestDecide(t *testing.T) {
	stored := pos(50, 1000, "phone")
	storedTS := stored.Clock
	staleBase := ts(500, "laptop")
	tests := []struct {
		name   string
		policy Policy
		cur    *Position
		upd    Update
		want   Outcome
	}{
		{"first position", PolicyPrompt, nil, Update{Position: pos(3, 10, "laptop")}, Accepted},
		{"retry", PolicyPrompt, &stored, Update{Position: stored}, Duplicate},
		{"ordered after seeing stored", PolicyPrompt, &stored, Update{Position: pos(40, 1100, "laptop"), Base: &storedTS}, Accepted},
		{"same device keeps reading", PolicyPrompt, &stored, Update{Position: pos(51, 1200, "phone")}, Accepted},
		{"concurrent prompts", PolicyPrompt, &stored, Update{Position: pos(80, 2000, "laptop"), Base: &staleBase}, Conflict},
		{"concurrent no base prompts", PolicyPrompt, &stored, Update{Position: pos(80, 2000, "laptop")}, Conflict},
		{"lww newer wins", PolicyLWW, &stored, Update{Position: pos(10, 2000, "laptop"), Base: &staleBase}, Accepted},
		{"lww older loses", PolicyLWW, &stored, Update{Position: pos(90, 900, "laptop"), Base: &staleBase}, Kept},
		{"furthest further wins", PolicyFurthest, &stored, Update{Position: pos(90, 900, "laptop"), Base: &staleBase}, Accepted},
		{"furthest behind loses", PolicyFurthest, &stored, Update{Position: pos(10, 2000, "laptop"), Base: &staleBase}, Kept},
		{"ordered move backwards always applies", PolicyFurthest, &stored, Update{Position: pos(5, 1100, "laptop"), Base: &storedTS}, Accepted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Decide(tt.policy, tt.cur, tt.upd); got != tt.want {
				t.Fatalf("Decide = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	good := Update{Position: pos(1, 10, "a")}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []Update{
		{Position: Position{Page: 0, Clock: ts(1, "a")}},
		{Position: Position{Page: 5, Pages: 3, Clock: ts(1, "a")}},
		{Position: Position{Page: 1, Offset: 1.5, Clock: ts(1, "a")}},
		{Position: Position{Page: 1}},
	}
	for i, u := range bad {
		if u.Validate() == nil {
			t.Errorf("case %d should be invalid", i)
		}
	}
}
