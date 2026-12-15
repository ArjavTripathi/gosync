package vclock

import "testing"

func TestCompare(t *testing.T) {
	tests := []struct {
		name string
		a, b Vector
		want Order
	}{
		{"both empty", Vector{}, Vector{}, Equal},
		{"nil and zero", nil, Vector{"a": 0}, Equal},
		{"equal", Vector{"a": 1, "b": 2}, Vector{"a": 1, "b": 2}, Equal},
		{"before", Vector{"a": 1}, Vector{"a": 2}, Before},
		{"before missing key", Vector{"a": 1}, Vector{"a": 1, "b": 1}, Before},
		{"after", Vector{"a": 3, "b": 1}, Vector{"a": 2, "b": 1}, After},
		{"concurrent", Vector{"a": 2, "b": 1}, Vector{"a": 1, "b": 2}, Concurrent},
		{"concurrent disjoint", Vector{"a": 1}, Vector{"b": 1}, Concurrent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Compare(tt.a, tt.b); got != tt.want {
				t.Fatalf("Compare(%v, %v) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

func TestBumpAndMerge(t *testing.T) {
	a := Vector{"a": 1}
	b := a.Bump("a")
	if a["a"] != 1 || b["a"] != 2 {
		t.Fatalf("Bump mutated input or failed: a=%v b=%v", a, b)
	}
	m := Merge(Vector{"a": 3, "b": 1}, Vector{"a": 1, "c": 4})
	want := Vector{"a": 3, "b": 1, "c": 4}
	if Compare(m, want) != Equal {
		t.Fatalf("Merge = %v, want %v", m, want)
	}
	x, y := Vector{"a": 2}, Vector{"b": 1}
	if Compare(Merge(x, y), x) != After || Compare(Merge(x, y), y) != After {
		t.Fatal("merge of concurrent vectors must dominate both")
	}
}
