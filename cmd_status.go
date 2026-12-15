package main

import (
	"context"
	"fmt"
	"io"

	"fileshare/internal/daemon"
	"fileshare/internal/repo"
)

func runStatus(ctx context.Context, w io.Writer, args []string) error {
	r, err := openRepo()
	if err != nil {
		return err
	}
	defer r.Close()
	if _, err := daemon.NewScanner(r, quietLogger(w)).Scan(ctx); err != nil {
		return err
	}
	head, err := r.Snapshot()
	if err != nil {
		return err
	}
	synced, _ := r.ReadRef(repo.SYNCED)
	cursor, _ := r.State.Cursor()
	server := r.Config.Server
	if server == "" {
		server = "(none)"
	}
	fmt.Fprintf(w, "folder   %s\nreplica  %s (%s)\nserver   %s\nHEAD     %s\nSYNCED   %s\ncursor   %d\n", r.Root, r.Config.ReplicaID, r.Config.Device, server, short(head), short(synced), cursor)
	pending, err := r.State.Pending()
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		fmt.Fprintln(w, "\nup to date")
		return nil
	}
	fmt.Fprintf(w, "\n%d change(s) not yet confirmed by the server:\n", len(pending))
	for _, p := range pending {
		kind := "M"
		switch {
		case p.Deleted:
			kind = "D"
		case p.Base == "":
			kind = "A"
		}
		fmt.Fprintf(w, "  %s %s  %s\n", kind, p.Path, p.Version.String())
	}
	return nil
}
