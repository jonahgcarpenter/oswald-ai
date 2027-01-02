// Command oswald-worker runs the profile-scoped tool executor. It is an
// internal child process of the orchestrator, communicates only over inherited
// stdin/stdout, and runs under the profile's Unix identity.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/jonahgcarpenter/oswald-ai/internal/profileworker"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/process"
)

func main() {
	fs := flag.NewFlagSet("oswald-worker", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	profileRoot := fs.String("profile-root", "", "profile root directory")
	profile := fs.String("profile", "", "profile name")
	if err := fs.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	if *profileRoot == "" || *profile == "" {
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	err := profileworker.Serve(ctx, *profileRoot, *profile, os.Stdin, os.Stdout)
	process.StopAll()
	if err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "oswald-worker failed")
		os.Exit(1)
	}
}
