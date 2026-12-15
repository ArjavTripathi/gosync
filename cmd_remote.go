package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/url"
)

func runRemote(ctx context.Context, w io.Writer, args []string) error {
	fs := flag.NewFlagSet("remote", flag.ContinueOnError)
	fs.SetOutput(w)
	token := fs.String("token", "", "shared secret the server was started with")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	r, err := openRepo()
	if err != nil {
		return err
	}
	defer r.Close()
	if len(pos) == 0 {
		fmt.Fprintf(w, "server %s\n", r.Config.Server)
		return nil
	}
	u, err := url.Parse(pos[0])
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("server must be an http(s) URL, got %q", pos[0])
	}
	r.Config.Server = u.String()
	if *token != "" {
		r.Config.Token = *token
	}
	if err := r.SaveConfig(); err != nil {
		return err
	}
	fmt.Fprintf(w, "server set to %s\n", r.Config.Server)
	return nil
}
