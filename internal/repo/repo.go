package repo

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"fileshare/internal/atomicfile"
	"fileshare/internal/config"
	"fileshare/internal/objstore"
	"fileshare/internal/state"
	"fileshare/internal/tree"
)

var ErrNotRepo = errors.New("not a gosync folder (run gosync init first)")

const (
	HEAD   = "HEAD"
	SYNCED = "SYNCED"
)

func DirName() string {
	if v := os.Getenv("FOLDERNAME"); v != "" {
		return v
	}
	return ".gosync"
}

type Repo struct {
	Root    string
	Dir     string
	Config  config.Config
	Objects *objstore.Store
	Trees   *objstore.Store
	State   *state.DB
}

func metaDir(root string) string {
	return filepath.Join(root, DirName())
}

func Init(root string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	dir := metaDir(root)
	for _, d := range []string{dir, filepath.Join(dir, "objects"), filepath.Join(dir, "trees"), filepath.Join(dir, "logs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", d, err)
		}
	}
	cfgPath := filepath.Join(dir, "config")
	if _, err := os.Stat(cfgPath); errors.Is(err, fs.ErrNotExist) {
		if err := config.Save(cfgPath, config.New()); err != nil {
			return err
		}
	}
	return nil
}

func Find(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		if info, err := os.Stat(metaDir(dir)); err == nil && info.IsDir() {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ErrNotRepo
		}
		dir = parent
	}
}

func Open(root string) (*Repo, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	dir := metaDir(root)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil, ErrNotRepo
	}
	cfg, err := config.Load(filepath.Join(dir, "config"))
	if err != nil {
		return nil, err
	}
	objects, err := objstore.New(filepath.Join(dir, "objects"))
	if err != nil {
		return nil, err
	}
	trees, err := objstore.New(filepath.Join(dir, "trees"))
	if err != nil {
		return nil, err
	}
	st, err := state.Open(filepath.Join(dir, "state"))
	if err != nil {
		return nil, err
	}
	objects.CleanTemp()
	trees.CleanTemp()
	return &Repo{Root: root, Dir: dir, Config: cfg, Objects: objects, Trees: trees, State: st}, nil
}

func (r *Repo) Close() error {
	return r.State.Close()
}

func (r *Repo) SaveConfig() error {
	return config.Save(filepath.Join(r.Dir, "config"), r.Config)
}

func (r *Repo) LogDir() string {
	return filepath.Join(r.Dir, "logs")
}

func (r *Repo) ReadRef(name string) (string, error) {
	b, err := os.ReadFile(filepath.Join(r.Dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func (r *Repo) WriteRef(name, hash string) error {
	return atomicfile.WriteBytes(filepath.Join(r.Dir, name), []byte(hash+"\n"), 0o644)
}

func (r *Repo) Files() (map[string]string, error) {
	recs, err := r.State.List()
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, rec := range recs {
		if !rec.Deleted && rec.Hash != "" {
			files[rec.Path] = rec.Hash
		}
	}
	return files, nil
}

func (r *Repo) Snapshot() (string, error) {
	files, err := r.Files()
	if err != nil {
		return "", err
	}
	root, err := tree.Build(r.Trees, files)
	if err != nil {
		return "", err
	}
	if err := r.WriteRef(HEAD, root); err != nil {
		return "", err
	}
	return root, nil
}

func (r *Repo) MarkSynced() (bool, error) {
	pending, err := r.State.Pending()
	if err != nil || len(pending) > 0 {
		return false, err
	}
	head, err := r.ReadRef(HEAD)
	if err != nil || head == "" {
		return false, err
	}
	return true, r.WriteRef(SYNCED, head)
}

type GCResult struct {
	Objects int
	Trees   int
}

func (r *Repo) GC() (GCResult, error) {
	var res GCResult
	keepObj := map[string]bool{}
	keepTree := map[string]bool{}
	recs, err := r.State.List()
	if err != nil {
		return res, err
	}
	for _, rec := range recs {
		if rec.Hash != "" {
			keepObj[rec.Hash] = true
		}
		if rec.Base != "" {
			keepObj[rec.Base] = true
		}
	}
	for _, ref := range []string{HEAD, SYNCED} {
		root, err := r.ReadRef(ref)
		if err != nil {
			return res, err
		}
		if root == "" || !r.Trees.Has(root) {
			continue
		}
		keepTree[root] = true
		err = tree.Walk(r.Trees, root, func(_ string, e tree.Entry) error {
			if e.Type == tree.TypeTree {
				keepTree[e.Hash] = true
			} else {
				keepObj[e.Hash] = true
			}
			return nil
		})
		if err != nil {
			return res, err
		}
	}
	err = r.Objects.List(func(h string) error {
		if !keepObj[h] {
			res.Objects++
			return r.Objects.Remove(h)
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	err = r.Trees.List(func(h string) error {
		if !keepTree[h] {
			res.Trees++
			return r.Trees.Remove(h)
		}
		return nil
	})
	return res, err
}
