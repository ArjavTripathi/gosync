package tree

import (
	"testing"

	"fileshare/internal/objstore"
)

func h(s string) string { return objstore.HashBytes([]byte(s)) }

func TestBuildDeterministicAndFlatten(t *testing.T) {
	s, err := objstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"a.txt":         h("a"),
		"docs/b.pdf":    h("b"),
		"docs/sub/c.md": h("c"),
		"Z.txt":         h("z"),
	}
	r1, err := Build(s, files)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := Build(s, map[string]string{"docs/sub/c.md": h("c"), "Z.txt": h("z"), "docs/b.pdf": h("b"), "a.txt": h("a")})
	if err != nil {
		t.Fatal(err)
	}
	if r1 != r2 {
		t.Fatalf("root hash depends on insertion order: %s vs %s", r1, r2)
	}
	flat, err := Flatten(s, r1)
	if err != nil {
		t.Fatal(err)
	}
	if len(flat) != len(files) {
		t.Fatalf("flatten returned %d files, want %d", len(flat), len(files))
	}
	for p, want := range files {
		if flat[p] != want {
			t.Errorf("%s: got %s want %s", p, flat[p], want)
		}
	}
	files["docs/sub/c.md"] = h("c2")
	r3, _ := Build(s, files)
	if r3 == r1 {
		t.Fatal("root hash did not change after nested edit")
	}
	tr, _ := Read(s, r1)
	if tr.Entries[0].Name != "Z.txt" || tr.Entries[1].Name != "a.txt" || tr.Entries[2].Name != "docs" {
		t.Fatalf("entries not sorted bytewise: %+v", tr.Entries)
	}
}

func TestDiff(t *testing.T) {
	old := map[string]string{"a": "1", "b": "2", "c": "3"}
	cur := map[string]string{"a": "1", "b": "9", "d": "4"}
	got := Diff(old, cur)
	want := []Change{{'M', "b"}, {'D', "c"}, {'A', "d"}}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}
