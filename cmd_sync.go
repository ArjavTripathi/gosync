package main

import (
	"context"
	"fmt"
	"io"

	"fileshare/internal/daemon"
)

func runSync(ctx context.Context, w io.Writer, args []string) error {
	r, err := openRepo()
	if err != nil {
		return err
	}
	defer r.Close()
	remote, err := remoteFor(r)
	if err != nil {
		return err
	}
	log := quietLogger(w)
	sc := daemon.NewScanner(r, log)
	res, err := sc.Scan(ctx)
	if err != nil {
		return err
	}
	printScan(w, res)
	if _, err := r.Snapshot(); err != nil {
		return err
	}
	rep, err := daemon.NewAgent(r, sc, remote, log).Sync(ctx)
	for _, p := range rep.Pushed {
		fmt.Fprintf(w, "pushed   %s\n", p)
	}
	for _, p := range rep.Pulled {
		fmt.Fprintf(w, "pulled   %s\n", p)
	}
	for _, p := range rep.Removed {
		fmt.Fprintf(w, "removed  %s\n", p)
	}
	for _, p := range rep.Merged {
		fmt.Fprintf(w, "merged   %s\n", p)
	}
	for _, p := range rep.ConflictCopies {
		fmt.Fprintf(w, "conflict %s\n", p)
	}
	if err != nil {
		return err
	}
	head, err := r.Snapshot()
	if err != nil {
		return err
	}
	done, err := r.MarkSynced()
	if err != nil {
		return err
	}
	if done {
		fmt.Fprintf(w, "in sync at %s\n", short(head))
	} else {
		fmt.Fprintln(w, "some changes are still pending; run gosync sync again")
	}
	return nil
}
