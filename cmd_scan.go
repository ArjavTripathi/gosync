package main

import (
	"context"
	"fmt"
	"io"

	"fileshare/internal/daemon"
	"fileshare/internal/scan"
)

func runScan(ctx context.Context, w io.Writer, args []string) error {
	r, err := openRepo()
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
	printScan(w, res)
	fmt.Fprintf(w, "HEAD %s\n", head)
	return nil
}

func printScan(w io.Writer, res scan.Result) {
	for _, p := range res.Added {
		fmt.Fprintf(w, "A %s\n", p)
	}
	for _, p := range res.Modified {
		fmt.Fprintf(w, "M %s\n", p)
	}
	for _, p := range res.Deleted {
		fmt.Fprintf(w, "D %s\n", p)
	}
	for _, p := range res.Skipped {
		fmt.Fprintf(w, "! %s (cannot sync to every OS)\n", p)
	}
	if res.Changed() == 0 {
		fmt.Fprintln(w, "no local changes")
	}
}
