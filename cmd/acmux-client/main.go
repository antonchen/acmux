// Command acmux-client synchronizes IP certificates on the local host.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"acmux/internal/client"
)

func main() {
	path := flag.String("config", "", "client configuration file (default $HOME/.acmux-client.yaml)")
	flag.Parse()
	command, name := flag.Arg(0), flag.Arg(1)
	if flag.NArg() > 2 || command == "issue" && name == "" || command == "status" && name != "" || command != "sync" && command != "issue" && command != "status" {
		fmt.Fprintln(os.Stderr, "usage: acmux-client [--config PATH] sync [name] | issue <name> | status")
		os.Exit(2)
	}
	if *path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		*path = filepath.Join(home, ".acmux-client.yaml")
	}
	cfg, err := client.Load(*path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err = cfg.Run(ctx, command, name)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
