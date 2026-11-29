// plandillo-cli calls Plandillo board tools from a shell; see internal/cli.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"plandillo/internal/cli"
)

func main() {
	// SIGTERM too: a runner under launchd or systemd still reports its open launches before it exits.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv)
	stop()
	os.Exit(code)
}
