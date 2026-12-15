package main

import (
	"context"
	"fmt"
	"io"
)

func runGC(ctx context.Context, w io.Writer, args []string) error {
	r, err := openRepo()
	if err != nil {
		return err
	}
	defer r.Close()
	res, err := r.GC()
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "removed %d unreferenced objects and %d trees\n", res.Objects, res.Trees)
	return nil
}
