package pathnorm

import "testing"

func TestNormalize(t *testing.T) {
	tests := []struct{ in, want string }{
		{"a/b.txt", "a/b.txt"},
		{"./a//b.txt", "a/b.txt"},
		{"café.txt", "café.txt"},
		{"dir\\file.txt", "dir/file.txt"},
		{".", ""},
	}
	for _, tt := range tests {
		if got := Normalize(tt.in); got != tt.want {
			t.Errorf("Normalize(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		in string
		ok bool
	}{
		{"notes/a.txt", true},
		{"café.pdf", true},
		{"", false},
		{"../x", false},
		{"/etc/passwd", false},
		{"a:b.txt", false},
		{"what?.txt", false},
		{"CON", false},
		{"dir/nul.txt", false},
		{"trailing.", false},
		{"space ", false},
		{"console.txt", true},
	}
	for _, tt := range tests {
		if err := Validate(tt.in); (err == nil) != tt.ok {
			t.Errorf("Validate(%q) err=%v, want ok=%v", tt.in, err, tt.ok)
		}
	}
}

func TestIgnored(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{".DS_Store", true},
		{"a/._foo", true},
		{"~$report.docx", true},
		{"Thumbs.db", true},
		{"desktop.ini", true},
		{".gosync-tmp-123", true},
		{"notes.swp", true},
		{"report.docx", false},
		{"dir/notes.md", false},
	}
	for _, tt := range tests {
		if got := Ignored(tt.in); got != tt.want {
			t.Errorf("Ignored(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}
