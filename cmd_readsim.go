package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"fileshare/internal/readsim"
)

func runReadSim(ctx context.Context, w io.Writer, args []string) error {
	def := readsim.DefaultConfig()
	fs := flag.NewFlagSet("readsim", flag.ContinueOnError)
	fs.SetOutput(w)
	trials := fs.Int("trials", def.Trials, "independent reading histories per setting")
	sessions := fs.Int("sessions", def.Sessions, "reading sessions per history")
	devices := fs.Int("devices", def.Devices, "devices the reader switches between")
	offline := fs.Float64("offline", def.Offline, "probability a session happens offline")
	back := fs.Float64("back", def.Back, "probability a session starts by re-reading earlier pages")
	quick := fs.Float64("quick", def.QuickSwitch, "probability the next session starts within 10 minutes")
	skews := fs.String("skew", "0,1m,10m,1h", "comma-separated maximum clock skews to compare")
	seed := fs.Uint64("seed", def.Seed, "random seed")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	fmt.Fprintf(w, "%d histories x %d sessions, %d devices, offline %.0f%%, re-read %.0f%%, quick switch %.0f%%\n",
		*trials, *sessions, *devices, *offline*100, *back*100, *quick*100)
	for _, s := range strings.Split(*skews, ",") {
		skew, err := time.ParseDuration(strings.TrimSpace(s))
		if err != nil {
			return fmt.Errorf("bad skew %q: %w", s, err)
		}
		cfg := readsim.Config{Trials: *trials, Sessions: *sessions, Devices: *devices, Offline: *offline, Back: *back, QuickSwitch: *quick, Skew: skew, Seed: *seed}
		results := readsim.Run(cfg)
		fmt.Fprintf(w, "\n### Clock skew up to ±%s\n\n", skew)
		fmt.Fprintln(w, "| Strategy | Wrong page on open | Avg pages off | Prompts / 100 sessions | Latest position lost |")
		fmt.Fprintln(w, "|---|---:|---:|---:|---:|")
		for _, r := range results {
			fmt.Fprintf(w, "| %s | %.1f%% | %.1f | %.1f | %.1f%% |\n", r.Strategy, r.WrongOpenRate(), r.AvgPagesOff(), r.PromptRate(), r.LostRate())
		}
		fmt.Fprintf(w, "\nWrong page on open counts only opens where the latest position could have been known: the device is online and the last session was online or on the same device. Under every strategy, %.1f%% of offline opens are wrong, and %.1f%% of all sessions open while the latest progress is stuck on another offline device.\n", results[0].OfflineWrongRate(), results[0].UnreachableRate())
	}
	return nil
}
