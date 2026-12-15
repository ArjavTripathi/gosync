package main

import (
	"context"
	"fmt"
	"io"
	"os"			
	"os/signal"
	"syscall"
)

func main(){
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	command := os.Args[1]

	switch command {
	case "init":
		HandleInit()
	case "scan", "status", "sync", "run", "serve", "remote", "gc", "readsim":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err := commands[command](ctx, os.Stdout, os.Args[2:])
		stop()
		if err != nil {
			fmt.Fprintf(os.Stderr, "gosync %s: %v\n", command, err)
			os.Exit(1)
		}
	case "help", "-h", "--help":
		printUsage()
	default:
		fmt.Printf("Unknown command: %s\n\n", command)
		printUsage()
		os.Exit(1)
	}

}




var commands = map[string]func(context.Context, io.Writer, []string) error{
	"scan":   runScan,
	"status": runStatus,
	"sync":   runSync,
	"run":    runDaemon,
	"serve":  runServe,
	"remote": runRemote,
	"gc":     runGC,
	"readsim": runReadSim,
}

func printUsage() {
	print(`usage: gosync <command> [flags]

  init                       start tracking the current folder
  scan                       record local changes and print them
  status                     show replica, refs and unsynced changes
  remote <url> [-token T]    set the server this folder syncs through
  sync                       scan, then push and pull once
  run [-v]                   watch the folder and sync continuously
  serve [-addr :8080] [-data dir] [-token T] [-position-policy prompt|lww|furthest]
                             run the always-on server replica
  gc                         delete objects and trees nothing refers to
  readsim [-skew 0,1m,10m,1h] [-offline p] [-back p]
                             compare reading-position conflict policies
`)
}
