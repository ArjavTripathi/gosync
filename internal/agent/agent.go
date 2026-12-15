package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fileshare/internal/atomicfile"
	"fileshare/internal/merge"
	"fileshare/internal/pathnorm"
	"fileshare/internal/protocol"
	"fileshare/internal/scan"
	"fileshare/internal/state"
	"fileshare/internal/vclock"
)

const (
	pushBatch = 200
	pullBatch = 500
	maxRounds = 4
)

var (
	ErrRetryLater = errors.New("could not apply change now, will retry")
	errNameClash  = errors.New("name clash")
)

type Remote interface {
	Push(ctx context.Context, req protocol.PushRequest) (protocol.PushResponse, error)
	Pull(ctx context.Context, since uint64, limit int) (protocol.PullResponse, error)
	Missing(ctx context.Context, hashes []string) ([]string, error)
	Upload(ctx context.Context, hash string, r io.Reader, size int64) error
	Download(ctx context.Context, hash string) (io.ReadCloser, error)
}

type Agent struct {
	Scanner *scan.Scanner
	Remote  Remote
	Device  string
	Log     *slog.Logger
}

type Report struct {
	Pushed         []string
	Pulled         []string
	Removed        []string
	Merged         []string
	ConflictCopies []string
}

func (r Report) Empty() bool {
	return len(r.Pushed)+len(r.Pulled)+len(r.Removed)+len(r.Merged)+len(r.ConflictCopies) == 0
}

func (a *Agent) log() *slog.Logger {
	if a.Log != nil {
		return a.Log
	}
	return slog.New(slog.DiscardHandler)
}

func (a *Agent) st() *state.DB { return a.Scanner.State }

func (a *Agent) Sync(ctx context.Context) (Report, error) {
	var rep Report
	for round := 0; round < maxRounds; round++ {
		if err := a.push(ctx, &rep); err != nil {
			return rep, err
		}
		if err := a.pull(ctx, &rep); err != nil {
			return rep, err
		}
		pending, err := a.st().Pending()
		if err != nil {
			return rep, err
		}
		if len(pending) == 0 {
			return rep, nil
		}
	}
	return rep, nil
}

func toFV(r state.Record) protocol.FileVersion {
	return protocol.FileVersion{Path: r.Path, Hash: r.Hash, Size: r.Size, Version: r.Version, Deleted: r.Deleted}
}

func (a *Agent) push(ctx context.Context, rep *Report) error {
	pending, err := a.st().Pending()
	if err != nil || len(pending) == 0 {
		return err
	}
	for start := 0; start < len(pending); start += pushBatch {
		end := min(start+pushBatch, len(pending))
		if err := a.pushBatch(ctx, pending[start:end], rep); err != nil {
			return err
		}
	}
	return nil
}

func (a *Agent) pushBatch(ctx context.Context, batch []state.Record, rep *Report) error {
	var hashes []string
	seen := map[string]bool{}
	for _, r := range batch {
		if !r.Deleted && !seen[r.Hash] {
			seen[r.Hash] = true
			hashes = append(hashes, r.Hash)
		}
	}
	if len(hashes) > 0 {
		missing, err := a.Remote.Missing(ctx, hashes)
		if err != nil {
			return fmt.Errorf("check missing blobs: %w", err)
		}
		for _, h := range missing {
			if err := a.upload(ctx, h); err != nil {
				return err
			}
		}
	}
	req := protocol.PushRequest{Replica: a.Scanner.Replica}
	byPath := map[string]state.Record{}
	for _, r := range batch {
		req.Changes = append(req.Changes, toFV(r))
		byPath[r.Path] = r
	}
	resp, err := a.Remote.Push(ctx, req)
	if err != nil {
		return fmt.Errorf("push: %w", err)
	}
	for _, res := range resp.Results {
		rec, ok := byPath[res.Path]
		if !ok {
			continue
		}
		cur, _, err := a.st().Get(rec.Path)
		if err != nil {
			return err
		}
		if vclock.Compare(cur.Version, rec.Version) != vclock.Equal || cur.Hash != rec.Hash {
			continue
		}
		switch res.Status {
		case protocol.StatusAccepted, protocol.StatusDuplicate:
			cur.Pending = false
			cur.Base = cur.Hash
			if err := a.st().Put(cur); err != nil {
				return err
			}
			if res.Status == protocol.StatusAccepted {
				rep.Pushed = append(rep.Pushed, rec.Path)
			}
		case protocol.StatusStale:
			cur.Pending = false
			if err := a.st().Put(cur); err != nil {
				return err
			}
		case protocol.StatusConflict:
			if res.Current == nil {
				continue
			}
			if err := a.resolve(ctx, cur, *res.Current, rep); err != nil {
				return err
			}
		case protocol.StatusMissingBlob:
			a.log().Warn("server still missing blob, will retry", "path", rec.Path)
		case protocol.StatusInvalid:
			a.log().Warn("server rejected path, keeping it local only", "path", rec.Path, "err", res.Error)
			cur.Pending = false
			if err := a.st().Put(cur); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *Agent) upload(ctx context.Context, hash string) error {
	f, err := a.Scanner.Objects.Open(hash)
	if err != nil {
		return fmt.Errorf("open blob %s: %w", hash, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := a.Remote.Upload(ctx, hash, f, info.Size()); err != nil {
		return fmt.Errorf("upload blob %s: %w", hash, err)
	}
	return nil
}

func (a *Agent) pull(ctx context.Context, rep *Report) error {
	cursor, err := a.st().Cursor()
	if err != nil {
		return err
	}
	for {
		resp, err := a.Remote.Pull(ctx, cursor, pullBatch)
		if err != nil {
			return fmt.Errorf("pull: %w", err)
		}
		changes := append([]protocol.FileVersion(nil), resp.Changes...)
		sort.SliceStable(changes, func(i, j int) bool { return changes[i].Deleted && !changes[j].Deleted })
		var firstFail uint64
		var failErr error
		for _, fv := range changes {
			err := a.applyRemote(ctx, fv, rep)
			if err == nil {
				continue
			}
			if !errors.Is(err, ErrRetryLater) {
				return fmt.Errorf("apply %s: %w", fv.Path, err)
			}
			a.log().Warn("deferring remote change", "path", fv.Path, "err", err)
			if firstFail == 0 || fv.Seq < firstFail {
				firstFail, failErr = fv.Seq, fmt.Errorf("apply %s: %w", fv.Path, err)
			}
		}
		next := resp.Cursor
		if firstFail != 0 {
			next = firstFail - 1
		}
		if next != cursor {
			cursor = next
			if err := a.st().SetCursor(cursor); err != nil {
				return err
			}
		}
		if failErr != nil {
			return failErr
		}
		if !resp.More {
			return nil
		}
	}
}

func (a *Agent) safePath(p string) bool {
	if pathnorm.Validate(p) != nil || pathnorm.Ignored(p) {
		return false
	}
	first, _, _ := strings.Cut(p, "/")
	return first != a.Scanner.DirName
}

func (a *Agent) applyRemote(ctx context.Context, fv protocol.FileVersion, rep *Report) error {
	if !a.safePath(fv.Path) {
		a.log().Warn("ignoring unsafe remote path", "path", fv.Path)
		return nil
	}
	if fv.Version == nil {
		fv.Version = vclock.Vector{}
	}
	rec, known, err := a.Scanner.Refresh(fv.Path)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRetryLater, err)
	}
	if !known {
		rec = state.Record{Path: fv.Path, Version: vclock.Vector{}}
		if fv.Deleted {
			rec.Deleted = true
			rec.Version = fv.Version.Clone()
			return a.st().Put(rec)
		}
		return a.writeRemote(ctx, rec, fv, fv.Version, false, rep)
	}
	switch vclock.Compare(fv.Version, rec.Version) {
	case vclock.Equal:
		if rec.Pending && rec.Hash == fv.Hash && rec.Deleted == fv.Deleted {
			rec.Pending = false
			rec.Base = rec.Hash
			return a.st().Put(rec)
		}
		return nil
	case vclock.Before:
		return nil
	case vclock.After:
		if fv.Deleted {
			return a.removeLocal(rec, fv.Version, rep)
		}
		return a.writeRemote(ctx, rec, fv, fv.Version, false, rep)
	default:
		return a.resolve(ctx, rec, fv, rep)
	}
}

func (a *Agent) ensureBlob(ctx context.Context, hash string) error {
	if a.Scanner.Objects.Has(hash) {
		return nil
	}
	body, err := a.Remote.Download(ctx, hash)
	if err != nil {
		return fmt.Errorf("download %s: %w", hash, err)
	}
	defer body.Close()
	return a.Scanner.Objects.PutVerified(hash, body)
}

func exactEntry(full string) (bool, error) {
	entries, err := os.ReadDir(filepath.Dir(full))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	want := pathnorm.NFC(filepath.Base(full))
	for _, e := range entries {
		if pathnorm.NFC(e.Name()) == want {
			return true, nil
		}
	}
	return false, nil
}

func (a *Agent) materialize(rel, hash string) (fs.FileInfo, error) {
	full := a.Scanner.FullPath(rel)
	if info, err := os.Lstat(full); err == nil {
		if info.IsDir() {
			return nil, fmt.Errorf("%w: %s is a directory locally", errNameClash, rel)
		}
		exact, err := exactEntry(full)
		if err != nil {
			return nil, err
		}
		if !exact {
			return nil, fmt.Errorf("%w: a file differing only in letter case already occupies %s", errNameClash, rel)
		}
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return nil, err
	}
	src, err := a.Scanner.Objects.Open(hash)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	perm := os.FileMode(0o644)
	if info, err := os.Lstat(full); err == nil {
		perm = info.Mode().Perm()
	}
	if err := atomicfile.Write(full, src, perm, pathnorm.TempPrefix); err != nil {
		return nil, err
	}
	return os.Lstat(full)
}

func (a *Agent) writeRemote(ctx context.Context, rec state.Record, fv protocol.FileVersion, version vclock.Vector, pending bool, rep *Report) error {
	if err := a.ensureBlob(ctx, fv.Hash); err != nil {
		return err
	}
	info, err := a.materialize(fv.Path, fv.Hash)
	if errors.Is(err, errNameClash) {
		a.log().Error("cannot write remote file on this device", "path", fv.Path, "err", err)
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRetryLater, err)
	}
	rec.Path = fv.Path
	rec.Hash = fv.Hash
	rec.Size = info.Size()
	rec.MtimeNs = info.ModTime().UnixNano()
	rec.ScannedNs = time.Now().UnixNano()
	rec.Version = version.Clone()
	rec.Deleted = false
	rec.Pending = pending
	rec.Base = fv.Hash
	if err := a.st().Put(rec); err != nil {
		return err
	}
	rep.Pulled = append(rep.Pulled, fv.Path)
	a.log().Info("pulled", "path", fv.Path, "version", version.String())
	return nil
}

func (a *Agent) removeLocal(rec state.Record, version vclock.Vector, rep *Report) error {
	full := a.Scanner.FullPath(rec.Path)
	exact, err := exactEntry(full)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrRetryLater, err)
	}
	if exact {
		if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %v", ErrRetryLater, err)
		}
	}
	a.pruneEmptyDirs(filepath.Dir(full))
	rec.Deleted = true
	rec.Hash = ""
	rec.Size = 0
	rec.MtimeNs = 0
	rec.Version = version.Clone()
	rec.Pending = false
	rec.Base = ""
	if err := a.st().Put(rec); err != nil {
		return err
	}
	rep.Removed = append(rep.Removed, rec.Path)
	a.log().Info("removed", "path", rec.Path, "version", version.String())
	return nil
}

func (a *Agent) pruneEmptyDirs(dir string) {
	root := filepath.Clean(a.Scanner.Root)
	for dir != root && strings.HasPrefix(dir, root) {
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

func (a *Agent) resolve(ctx context.Context, rec state.Record, remote protocol.FileVersion, rep *Report) error {
	merged := vclock.Merge(rec.Version, remote.Version)
	switch {
	case rec.Deleted && remote.Deleted:
		rec.Version = merged
		rec.Pending = true
		return a.st().Put(rec)
	case rec.Deleted:
		a.log().Info("conflict: remote edit beats local delete", "path", rec.Path)
		return a.writeRemote(ctx, rec, remote, merged, true, rep)
	case remote.Deleted:
		a.log().Info("conflict: local edit beats remote delete", "path", rec.Path)
		rec.Version = merged
		rec.Pending = true
		return a.st().Put(rec)
	case rec.Hash == remote.Hash:
		rec.Version = merged
		rec.Pending = true
		rec.Base = rec.Hash
		return a.st().Put(rec)
	}
	if err := a.ensureBlob(ctx, remote.Hash); err != nil {
		return err
	}
	ok, err := a.tryMerge(rec, remote, merged, rep)
	if err != nil || ok {
		return err
	}
	return a.conflictCopy(ctx, rec, remote, merged, rep)
}

func (a *Agent) tryMerge(rec state.Record, remote protocol.FileVersion, merged vclock.Vector, rep *Report) (bool, error) {
	objs := a.Scanner.Objects
	if rec.Base == "" || !objs.Has(rec.Base) || rec.Size > merge.MaxBytes || remote.Size > merge.MaxBytes {
		return false, nil
	}
	base, err := objs.Read(rec.Base)
	if err != nil {
		return false, nil
	}
	ours, err := objs.Read(rec.Hash)
	if err != nil {
		return false, err
	}
	theirs, err := objs.Read(remote.Hash)
	if err != nil {
		return false, err
	}
	if !merge.IsText(base) || !merge.IsText(ours) || !merge.IsText(theirs) {
		return false, nil
	}
	out, ok := merge.Merge3(base, ours, theirs)
	if !ok {
		return false, nil
	}
	hash, err := objs.PutBytes(out)
	if err != nil {
		return false, err
	}
	info, err := a.materialize(rec.Path, hash)
	if err != nil {
		return false, err
	}
	rec.Hash = hash
	rec.Size = info.Size()
	rec.MtimeNs = info.ModTime().UnixNano()
	rec.ScannedNs = time.Now().UnixNano()
	rec.Version = merged
	rec.Pending = true
	rec.Base = remote.Hash
	if err := a.st().Put(rec); err != nil {
		return false, err
	}
	rep.Merged = append(rep.Merged, rec.Path)
	a.log().Info("three-way merged concurrent edits", "path", rec.Path)
	return true, nil
}

func ConflictName(rel, device string, now time.Time, n int) string {
	dir, file := path.Split(rel)
	ext := path.Ext(file)
	stem := strings.TrimSuffix(file, ext)
	if stem == "" {
		stem, ext = file, ""
	}
	tag := fmt.Sprintf(" (conflict %s %s)", device, now.Format("2006-01-02 150405"))
	if n > 1 {
		tag = fmt.Sprintf(" (conflict %s %s %d)", device, now.Format("2006-01-02 150405"), n)
	}
	return dir + stem + tag + ext
}

func (a *Agent) conflictCopy(ctx context.Context, rec state.Record, remote protocol.FileVersion, merged vclock.Vector, rep *Report) error {
	now := time.Now()
	var name string
	var copyRec state.Record
	for n := 1; ; n++ {
		name = ConflictName(rec.Path, a.Device, now, n)
		existing, known, err := a.st().Get(name)
		if err != nil {
			return err
		}
		if _, err := os.Lstat(a.Scanner.FullPath(name)); err == nil {
			continue
		}
		if known && !existing.Deleted {
			continue
		}
		copyRec = existing
		break
	}
	info, err := a.materialize(name, rec.Hash)
	if err != nil {
		return fmt.Errorf("write conflict copy: %w", err)
	}
	copyRec.Path = name
	copyRec.Hash = rec.Hash
	copyRec.Size = info.Size()
	copyRec.MtimeNs = info.ModTime().UnixNano()
	copyRec.ScannedNs = time.Now().UnixNano()
	copyRec.Version = copyRec.Version.Bump(a.Scanner.Replica)
	copyRec.Deleted = false
	copyRec.Pending = true
	copyRec.Base = ""
	if err := a.st().Put(copyRec); err != nil {
		return err
	}
	rep.ConflictCopies = append(rep.ConflictCopies, name)
	a.log().Warn("conflict: kept local version as a copy", "path", rec.Path, "copy", name)
	return a.writeRemote(ctx, rec, remote, merged, true, rep)
}
