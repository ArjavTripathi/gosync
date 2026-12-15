package main

import (
	"context"
	"flag"
	"io"
	"time"

	"fileshare/internal/client"
	"fileshare/internal/daemon"
)

func runDaemon(ctx context.Context, w io.Writer, args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(w)
	verbose := fs.Bool("v", false, "verbose logging")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	r, err := openRepo()
	if err != nil {
		return err
	}
	defer r.Close()
	var c *client.Client
	if r.Config.Server != "" {
		c = client.New(r.Config.Server, r.Config.Token)
	}
	d := &daemon.Daemon{
		Repo:     r,
		Client:   c,
		Log:      newLogger(w, r.LogDir(), *verbose),
		Rescan:   time.Duration(r.Config.RescanSeconds) * time.Second,
		Debounce: time.Duration(r.Config.DebounceMs) * time.Millisecond,
	}
	if c == nil {
		d.Log.Warn("no server configured; tracking local changes only")
	}
	return d.Run(ctx)
}
