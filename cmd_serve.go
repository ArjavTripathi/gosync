package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"fileshare/internal/cloud"
	"fileshare/internal/objstore"
	"fileshare/internal/reading"
)

func runServe(ctx context.Context, w io.Writer, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(w)
	addr := fs.String("addr", ":8080", "listen address")
	data := fs.String("data", "gosync-server", "directory for the server replica")
	token := fs.String("token", os.Getenv("GOSYNC_TOKEN"), "shared secret clients must send (default $GOSYNC_TOKEN)")
	policyName := fs.String("position-policy", "prompt", "how concurrent PDF reading positions resolve: prompt, lww or furthest")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	policy, err := reading.ParsePolicy(*policyName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*data, 0o755); err != nil {
		return err
	}
	log := newLogger(w, filepath.Join(*data, "logs"), false)
	store, err := cloud.OpenBoltStore(filepath.Join(*data, "meta.db"))
	if err != nil {
		return err
	}
	defer store.Close()
	blobs, err := objstore.New(filepath.Join(*data, "blobs"))
	if err != nil {
		return err
	}
	blobs.CleanTemp()
	svc := cloud.NewService(store, cloud.FSBlobs{S: blobs}, log)
	svc.SetPositionPolicy(policy)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           cloud.NewHandler(svc, *token),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	if *token == "" {
		log.Warn("serving without a token; anyone who can reach this address can read and write files")
	}
	log.Info("gosync server listening", "addr", *addr, "data", *data, "position_policy", policy)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}
