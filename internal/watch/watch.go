package watch

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
)

type Watcher struct {
	fw       *fsnotify.Watcher
	root     string
	skipDir  string
	debounce time.Duration
	ignore   func(name string) bool
	log      *slog.Logger
	out      chan struct{}
}

func New(root, skipDir string, debounce time.Duration, ignore func(string) bool, log *slog.Logger) (*Watcher, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	w := &Watcher{fw: fw, root: filepath.Clean(root), skipDir: skipDir, debounce: debounce, ignore: ignore, log: log, out: make(chan struct{}, 1)}
	w.addTree(w.root)
	return w, nil
}

func (w *Watcher) Changes() <-chan struct{} {
	return w.out
}

func (w *Watcher) Close() error {
	return w.fw.Close()
}

func (w *Watcher) skip(name string) bool {
	return name == w.skipDir || (w.ignore != nil && w.ignore(name))
}

func (w *Watcher) addTree(dir string) {
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if p != w.root && w.skip(d.Name()) {
			return fs.SkipDir
		}
		if err := w.fw.Add(p); err != nil {
			w.log.Warn("watch: cannot watch directory, relying on periodic rescan", "dir", p, "err", err)
		}
		return nil
	})
}

func (w *Watcher) inSkipped(p string) bool {
	rel, err := filepath.Rel(w.root, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		return true
	}
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == w.skipDir {
			return true
		}
	}
	return w.ignore != nil && w.ignore(filepath.Base(p))
}

func (w *Watcher) signal() {
	select {
	case w.out <- struct{}{}:
	default:
	}
}

func (w *Watcher) Run(ctx context.Context) error {
	var timer *time.Timer
	var fire <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return nil
		case ev, ok := <-w.fw.Events:
			if !ok {
				return nil
			}
			if w.inSkipped(ev.Name) {
				continue
			}
			if ev.Has(fsnotify.Create) {
				if info, err := os.Lstat(ev.Name); err == nil && info.IsDir() {
					w.addTree(ev.Name)
				}
			}
			if timer == nil {
				timer = time.NewTimer(w.debounce)
			} else {
				timer.Reset(w.debounce)
			}
			fire = timer.C
		case <-fire:
			fire = nil
			w.signal()
		case err, ok := <-w.fw.Errors:
			if !ok {
				return nil
			}
			w.log.Warn("watch: error, forcing rescan", "err", err)
			w.signal()
		}
	}
}
