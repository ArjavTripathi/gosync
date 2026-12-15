package daemon

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"time"

	"fileshare/internal/agent"
	"fileshare/internal/client"
	"fileshare/internal/pathnorm"
	"fileshare/internal/repo"
	"fileshare/internal/scan"
	"fileshare/internal/watch"
)

type Daemon struct {
	Repo     *repo.Repo
	Client   *client.Client
	Log      *slog.Logger
	Rescan   time.Duration
	Debounce time.Duration
}

type Backoff struct {
	Min, Max time.Duration
	attempt  int
}

func (b *Backoff) Next() time.Duration {
	d := b.Min << min(b.attempt, 20)
	if d > b.Max || d <= 0 {
		d = b.Max
	}
	b.attempt++
	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
}

func (b *Backoff) Reset() {
	b.attempt = 0
}

func NewScanner(r *repo.Repo, log *slog.Logger) *scan.Scanner {
	return &scan.Scanner{
		Root:    r.Root,
		DirName: repo.DirName(),
		Objects: r.Objects,
		State:   r.State,
		Replica: r.Config.ReplicaID,
		Log:     log,
	}
}

func NewAgent(r *repo.Repo, sc *scan.Scanner, remote agent.Remote, log *slog.Logger) *agent.Agent {
	return &agent.Agent{Scanner: sc, Remote: remote, Device: r.Config.Device, Log: log}
}

func (d *Daemon) Run(ctx context.Context) error {
	log := d.Log
	sc := NewScanner(d.Repo, log)
	var ag *agent.Agent
	if d.Client != nil {
		ag = NewAgent(d.Repo, sc, d.Client, log)
	}

	w, err := watch.New(d.Repo.Root, repo.DirName(), d.Debounce, pathnorm.IgnoredName, log)
	if err != nil {
		return err
	}
	defer w.Close()
	go w.Run(ctx)

	remoteCh := make(chan struct{}, 1)
	if d.Client != nil {
		go d.subscribe(ctx, remoteCh)
	}

	retry := &Backoff{Min: time.Second, Max: 5 * time.Minute}
	var retryTimer *time.Timer
	var retryC <-chan time.Time

	cycle := func(reason string) {
		if err := d.cycle(ctx, sc, ag, reason); err != nil {
			if ctx.Err() != nil {
				return
			}
			wait := retry.Next()
			log.Warn("sync failed, will retry", "err", err, "in", wait.Round(time.Millisecond))
			if retryTimer != nil {
				retryTimer.Stop()
			}
			retryTimer = time.NewTimer(wait)
			retryC = retryTimer.C
			return
		}
		retry.Reset()
		if retryTimer != nil {
			retryTimer.Stop()
		}
		retryC = nil
	}

	log.Info("gosync running", "root", d.Repo.Root, "replica", d.Repo.Config.ReplicaID, "server", d.Repo.Config.Server)
	cycle("startup")
	ticker := time.NewTicker(d.Rescan)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Info("gosync stopping")
			return nil
		case <-w.Changes():
			cycle("local change")
		case <-remoteCh:
			cycle("remote change")
		case <-ticker.C:
			cycle("periodic rescan")
		case <-retryC:
			retryC = nil
			cycle("retry")
		}
	}
}

func (d *Daemon) cycle(ctx context.Context, sc *scan.Scanner, ag *agent.Agent, reason string) error {
	res, err := sc.Scan(ctx)
	if err != nil {
		return err
	}
	if res.Changed() > 0 {
		d.Log.Info("local changes", "reason", reason, "added", len(res.Added), "modified", len(res.Modified), "deleted", len(res.Deleted))
	}
	if _, err := d.Repo.Snapshot(); err != nil {
		return err
	}
	if ag == nil {
		return nil
	}
	rep, err := ag.Sync(ctx)
	if !rep.Empty() {
		d.Log.Info("synced", "reason", reason, "pushed", len(rep.Pushed), "pulled", len(rep.Pulled), "removed", len(rep.Removed), "merged", len(rep.Merged), "conflict_copies", len(rep.ConflictCopies))
		if _, serr := d.Repo.Snapshot(); serr != nil && err == nil {
			err = serr
		}
	}
	if err != nil {
		return err
	}
	_, err = d.Repo.MarkSynced()
	return err
}

func (d *Daemon) subscribe(ctx context.Context, out chan<- struct{}) {
	b := &Backoff{Min: time.Second, Max: 2 * time.Minute}
	notify := func() {
		select {
		case out <- struct{}{}:
		default:
		}
	}
	for {
		connected := time.Now()
		err := d.Client.Subscribe(ctx, func(uint64) {
			b.Reset()
			notify()
		})
		if ctx.Err() != nil {
			return
		}
		if time.Since(connected) > time.Minute {
			b.Reset()
		}
		wait := b.Next()
		d.Log.Debug("event stream disconnected", "err", err, "reconnect_in", wait.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
