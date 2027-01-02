// Command oswald-host is the root supervisor for one Oswald installation. It
// migrates the layout, starts the service-UID orchestrator, supervises profile
// workers, and serves privileged CLI mediation.
package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/jonahgcarpenter/oswald-ai/internal/app/host"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

func main() {
	fs := flag.NewFlagSet("oswald-host", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		_, _ = io.WriteString(os.Stderr, "usage: oswald-host [--root DIR]\n")
	}
	root := fs.String("root", config.OswaldHomeDir, "configuration root directory")
	if err := fs.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := host.Run(ctx, *root); err != nil {
		config.NewLogger(config.LevelInfo).Server("host").Error("host.failed", "host supervisor failed", config.ErrorField(err))
		os.Exit(1)
	}
}
