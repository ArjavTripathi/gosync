package tree

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	"fileshare/internal/objstore"
)

const (
	TypeBlob = "blob"
	TypeTree = "tree"
)

type Entry struct {
	Type string
	Name string
	Hash string
}

type Tree struct {
	Entries []Entry
}

func (t Tree) Encode() []byte {
	entries := append([]Entry(nil), t.Entries...)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	var buf bytes.Buffer
	for _, e := range entries {
		buf.WriteString(e.Type)
		buf.WriteByte(' ')
		buf.WriteString(e.Hash)
		buf.WriteByte(' ')
		buf.WriteString(e.Name)
		buf.WriteByte(0)
	}
	return buf.Bytes()
}

func (t Tree) Hash() string {
	return objstore.HashBytes(t.Encode())
}

func Decode(b []byte) (Tree, error) {
	var t Tree
	for len(b) > 0 {
		i := bytes.IndexByte(b, 0)
		if i < 0 {
			return Tree{}, fmt.Errorf("tree: unterminated entry")
		}
		parts := strings.SplitN(string(b[:i]), " ", 3)
		if len(parts) != 3 || (parts[0] != TypeBlob && parts[0] != TypeTree) || !objstore.ValidHash(parts[1]) {
			return Tree{}, fmt.Errorf("tree: malformed entry %q", b[:i])
		}
		t.Entries = append(t.Entries, Entry{Type: parts[0], Hash: parts[1], Name: parts[2]})
		b = b[i+1:]
	}
	return t, nil
}

type node struct {
	blobs map[string]string
	dirs  map[string]*node
}

func newNode() *node {
	return &node{blobs: map[string]string{}, dirs: map[string]*node{}}
}

func Build(s *objstore.Store, files map[string]string) (string, error) {
	root := newNode()
	for p, h := range files {
		parts := strings.Split(p, "/")
		n := root
		for _, d := range parts[:len(parts)-1] {
			child, ok := n.dirs[d]
			if !ok {
				child = newNode()
				n.dirs[d] = child
			}
			n = child
		}
		n.blobs[parts[len(parts)-1]] = h
	}
	return write(s, root)
}

func write(s *objstore.Store, n *node) (string, error) {
	var t Tree
	for name, h := range n.blobs {
		t.Entries = append(t.Entries, Entry{Type: TypeBlob, Name: name, Hash: h})
	}
	for name, child := range n.dirs {
		h, err := write(s, child)
		if err != nil {
			return "", err
		}
		t.Entries = append(t.Entries, Entry{Type: TypeTree, Name: name, Hash: h})
	}
	h, err := s.PutBytes(t.Encode())
	if err != nil {
		return "", fmt.Errorf("write tree: %w", err)
	}
	return h, nil
}

func Read(s *objstore.Store, hash string) (Tree, error) {
	b, err := s.Read(hash)
	if err != nil {
		return Tree{}, err
	}
	return Decode(b)
}

func Walk(s *objstore.Store, root string, fn func(path string, e Entry) error) error {
	return walk(s, root, "", fn)
}

func walk(s *objstore.Store, hash, prefix string, fn func(string, Entry) error) error {
	t, err := Read(s, hash)
	if err != nil {
		return err
	}
	for _, e := range t.Entries {
		p := e.Name
		if prefix != "" {
			p = prefix + "/" + e.Name
		}
		if err := fn(p, e); err != nil {
			return err
		}
		if e.Type == TypeTree {
			if err := walk(s, e.Hash, p, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

func Flatten(s *objstore.Store, root string) (map[string]string, error) {
	out := map[string]string{}
	err := Walk(s, root, func(p string, e Entry) error {
		if e.Type == TypeBlob {
			out[p] = e.Hash
		}
		return nil
	})
	return out, err
}

type Change struct {
	Kind byte
	Path string
}

func Diff(old, cur map[string]string) []Change {
	var out []Change
	for p, h := range cur {
		if oh, ok := old[p]; !ok {
			out = append(out, Change{Kind: 'A', Path: p})
		} else if oh != h {
			out = append(out, Change{Kind: 'M', Path: p})
		}
	}
	for p := range old {
		if _, ok := cur[p]; !ok {
			out = append(out, Change{Kind: 'D', Path: p})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
