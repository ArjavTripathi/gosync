package main

import (
	"flag"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"

	"fileshare/internal/client"
	"fileshare/internal/repo"

	"gopkg.in/natefinch/lumberjack.v2"
)

func openRepo() (*repo.Repo, error) {
	root, err := repo.Find(".")
	if err != nil {
		return nil, err
	}
	return repo.Open(root)
}

func remoteFor(r *repo.Repo) (*client.Client, error) {
	if r.Config.Server == "" {
		return nil, fmt.Errorf("no server configured (run gosync remote <url>)")
	}
	return client.New(r.Config.Server, r.Config.Token), nil
}

func newLogger(stderr io.Writer, logDir string, verbose bool) *slog.Logger {
	level := slog.LevelInfo
	if verbose {
		level = slog.LevelDebug
	}
	opts := &slog.HandlerOptions{Level: level}
	handlers := []slog.Handler{slog.NewTextHandler(stderr, opts)}
	if logDir != "" {
		lj := &lumberjack.Logger{
			Filename:   filepath.Join(logDir, "gosync.log"),
			MaxSize:    10,
			MaxBackups: 3,
			MaxAge:     30,
		}
		handlers = append(handlers, slog.NewJSONHandler(lj, opts))
	}
	return slog.New(slog.NewMultiHandler(handlers...))
}

func quietLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn}))
}

func parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return positional, nil
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
}
