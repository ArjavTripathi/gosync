package scan

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"time"

	"fileshare/internal/objstore"
	"fileshare/internal/pathnorm"
	"fileshare/internal/state"
)

const RacyWindow = 2 * time.Second

type Scanner struct {
	Root    string
	DirName string
	Objects *objstore.Store
	State   *state.DB
	Replica string
	Log     *slog.Logger
	Now     func() time.Time
}

type Result struct {
	Added    []string
	Modified []string
	Deleted  []string
	Skipped  []string
}

func (r Result) Changed() int {
	return len(r.Added) + len(r.Modified) + len(r.Deleted)
}

func (s *Scanner) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Scanner) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.New(slog.DiscardHandler)
}

func (s *Scanner) FullPath(rel string) string {
	return filepath.Join(s.Root, pathnorm.ToOS(rel))
}

func (s *Scanner) Scan(ctx context.Context) (Result, error) {
	var res Result
	all, err := s.State.List()
	if err != nil {
		return res, err
	}
	recs := make(map[string]state.Record, len(all))
	for _, r := range all {
		recs[r.Path] = r
	}
	seen := map[string]bool{}
	folds := map[string]string{}
	var updates []state.Record
	now := s.now()

	err = filepath.WalkDir(s.Root, func(p string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			s.log().Warn("scan: cannot read", "path", p, "err", walkErr)
			if d != nil && d.IsDir() && p != s.Root {
				return fs.SkipDir
			}
			return nil
		}
		if p == s.Root {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == s.DirName || pathnorm.IgnoredName(name) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || pathnorm.IgnoredName(name) {
			return nil
		}
		relOS, err := filepath.Rel(s.Root, p)
		if err != nil {
			return nil
		}
		rel := pathnorm.Normalize(relOS)
		seen[rel] = true
		if err := pathnorm.Validate(rel); err != nil {
			s.log().Warn("scan: skipping file that cannot sync to every OS", "path", rel, "err", err)
			res.Skipped = append(res.Skipped, rel)
			return nil
		}
		fk := pathnorm.FoldKey(rel)
		if other, ok := folds[fk]; ok && other != rel {
			s.log().Warn("scan: case collision, skipping", "path", rel, "other", other)
			res.Skipped = append(res.Skipped, rel)
			return nil
		}
		folds[fk] = rel
		info, err := d.Info()
		if err != nil {
			delete(seen, rel)
			return nil
		}
		prev, known := recs[rel]
		rec, dirty, changed, err := s.check(rel, p, info, prev, known, now)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				delete(seen, rel)
				return nil
			}
			s.log().Warn("scan: cannot hash", "path", rel, "err", err)
			return nil
		}
		if dirty {
			updates = append(updates, rec)
		}
		if changed {
			if known && !prev.Deleted {
				res.Modified = append(res.Modified, rel)
			} else {
				res.Added = append(res.Added, rel)
			}
		}
		return nil
	})
	if err != nil {
		return res, fmt.Errorf("scan %s: %w", s.Root, err)
	}
	for p, rec := range recs {
		if seen[p] || rec.Deleted {
			continue
		}
		updates = append(updates, s.tombstone(rec))
		res.Deleted = append(res.Deleted, p)
	}
	if err := s.State.Put(updates...); err != nil {
		return res, err
	}
	sort.Strings(res.Added)
	sort.Strings(res.Modified)
	sort.Strings(res.Deleted)
	return res, nil
}

func (s *Scanner) Refresh(rel string) (state.Record, bool, error) {
	rec, known, err := s.State.Get(rel)
	if err != nil {
		return rec, known, err
	}
	full := s.FullPath(rel)
	info, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		if known && !rec.Deleted {
			rec = s.tombstone(rec)
			if err := s.State.Put(rec); err != nil {
				return rec, known, err
			}
		}
		return rec, known, nil
	}
	if err != nil {
		return rec, known, err
	}
	upd, dirty, _, err := s.check(rel, full, info, rec, known, s.now())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return rec, known, nil
		}
		return rec, known, err
	}
	if dirty {
		if err := s.State.Put(upd); err != nil {
			return upd, true, err
		}
	}
	return upd, true, nil
}

func racy(rec state.Record) bool {
	return rec.ScannedNs-rec.MtimeNs < RacyWindow.Nanoseconds()
}

func (s *Scanner) check(rel, full string, info fs.FileInfo, rec state.Record, known bool, now time.Time) (state.Record, bool, bool, error) {
	size := info.Size()
	mtime := info.ModTime().UnixNano()
	if known && !rec.Deleted && rec.Size == size && rec.MtimeNs == mtime && !racy(rec) {
		return rec, false, false, nil
	}
	hash, _, err := s.Objects.PutFile(full)
	if err != nil {
		return rec, false, false, err
	}
	rec.Path = rel
	changed := !known || rec.Deleted || rec.Hash != hash
	if changed {
		rec.Version = rec.Version.Bump(s.Replica)
		rec.Hash = hash
		rec.Deleted = false
		rec.Pending = true
	}
	rec.Size = size
	rec.MtimeNs = mtime
	rec.ScannedNs = now.UnixNano()
	return rec, true, changed, nil
}

func (s *Scanner) tombstone(rec state.Record) state.Record {
	rec.Deleted = true
	rec.Hash = ""
	rec.Size = 0
	rec.MtimeNs = 0
	rec.ScannedNs = s.now().UnixNano()
	rec.Version = rec.Version.Bump(s.Replica)
	rec.Pending = true
	return rec
}
