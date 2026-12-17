// Command unevict finds Kubernetes containers evicted for, or close to, their ephemeral-storage limits; see internal/cli
// for the commands.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/quenchworks/unevict/src/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Execute(ctx)
	stop()
	os.Exit(code)
}
