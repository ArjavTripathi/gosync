package main

import (
	"context"
	"fmt"
	"io"

	"fileshare/internal/daemon"
	"fileshare/internal/repo"
)

func initRepo(ctx context.Context, w io.Writer) error {
	if err := repo.Init("."); err != nil {
		return err
	}
	r, err := repo.Open(".")
	if err != nil {
		return err
	}
	defer r.Close()
	res, err := daemon.NewScanner(r, quietLogger(w)).Scan(ctx)
	if err != nil {
		return err
	}
	head, err := r.Snapshot()
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Initialized gosync folder %s\nreplica %s (%s), %d files tracked, HEAD %s\n", r.Root, r.Config.ReplicaID, r.Config.Device, len(res.Added), short(head))
	return nil
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	if h == "" {
		return "(none)"
	}
	return h
}
