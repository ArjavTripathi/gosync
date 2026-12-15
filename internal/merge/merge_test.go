package merge

import "testing"

func TestMerge3(t *testing.T) {
	tests := []struct {
		name               string
		base, ours, theirs string
		want               string
		ok                 bool
	}{
		{"disjoint edits", "a\nb\nc\nd\n", "A\nb\nc\nd\n", "a\nb\nc\nD\n", "A\nb\nc\nD\n", true},
		{"only ours", "a\nb\n", "a\nB\n", "a\nb\n", "a\nB\n", true},
		{"only theirs", "a\nb\n", "a\nb\n", "a\nb\nc\n", "a\nb\nc\n", true},
		{"same edit both sides", "a\nb\n", "a\nX\n", "a\nX\n", "a\nX\n", true},
		{"insert both ends", "m\n", "top\nm\n", "m\nbottom\n", "top\nm\nbottom\n", true},
		{"overlapping edit", "a\nb\nc\n", "a\nX\nc\n", "a\nY\nc\n", "", false},
		{"delete vs edit", "a\nb\nc\n", "a\nc\n", "a\nB\nc\n", "", false},
		{"no trailing newline", "a\nm\nb", "A\nm\nb", "a\nm\nB", "A\nm\nB", true},
		{"adjacent edits conflict", "a\nb\n", "A\nb\n", "a\nB\n", "", false},
		{"crlf preserved", "a\r\nb\r\nc\r\n", "A\r\nb\r\nc\r\n", "a\nb\nC\n", "A\r\nb\r\nC\r\n", true},
		{"empty base", "", "x\n", "y\n", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Merge3([]byte(tt.base), []byte(tt.ours), []byte(tt.theirs))
			if ok != tt.ok {
				t.Fatalf("ok = %v, want %v (got %q)", ok, tt.ok, got)
			}
			if ok && string(got) != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIsText(t *testing.T) {
	if !IsText([]byte("hello\nworld")) {
		t.Fatal("plain text not detected")
	}
	if IsText([]byte("%PDF-1.7\x00\x01")) {
		t.Fatal("binary detected as text")
	}
	if IsText([]byte{0xff, 0xfe, 0x41}) {
		t.Fatal("invalid utf8 detected as text")
	}
}
