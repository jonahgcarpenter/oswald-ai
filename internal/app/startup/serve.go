package startup

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/upgrade"
)

// Serve loads one configuration root and runs the service until the context is
// cancelled or startup fails. It logs classified diagnostics itself and returns
// the cause after cleanup; it never calls os.Exit. The terminal banner is only
// rendered when stdout is a terminal *os.File.
//
// `oswald restart` signals the local oswald-server process with SIGTERM.
// The first SIGTERM drains instead of exiting: cron tickers stop, the broker
// stops admission (new prompts get a retry notice), and in-flight turns run
// to a bounded grace timeout before the supervisor restarts the service in
// place. SIGINT, a second signal, or `oswald restart --force` (SIGKILL) skip
// the drain and exit immediately.
// Load-bearing changes (context windows, listeners, credentials, profiles,
// plugins, and remaining sections) never restart automatically: mutating CLI
// commands print "run `oswald restart` to apply" and non-hot watcher hits only
// log `config.reload.restart_required` as an advisory. Hot changes — the
// runtime log level, gateway admission policy, and live model routing — apply
// without a restart.
func Serve(ctx context.Context, root string, stdout io.Writer) error {
	var migrationErr error
	if os.Geteuid() == 0 {
		migrationErr = upgrade.Ensure(ctx, root)
	} else {
		migrationErr = upgrade.VerifyService(root)
	}
	if migrationErr != nil {
		logFailure(config.NewLogger(config.LevelInfo).Server("app"), "app.migrations.failed", "installation migration failed", migrationErr)
		return migrationErr
	}
	cfg, err := config.LoadProfiles(root)
	if file, ok := stdout.(*os.File); ok {
		PrintBanner(file)
	}
	if err != nil {
		logFailure(config.NewLogger(config.LevelInfo).Server("app"), "app.config.invalid", "invalid runtime configuration", err)
		return err
	}
	rootLog := config.NewLogger(cfg.LogLevel)
	log := rootLog.Server("app")
	log.Debug("app.config.loaded", "loaded runtime configuration", config.F("log_level", cfg.LogLevel.String()))
	err = Run(ctx, cfg, rootLog, stdout)
	if err != nil {
		var startupErr *Error
		if errors.As(err, &startupErr) {
			logFailure(log, startupErr.Event, startupErr.Message, startupErr.Cause)
		} else {
			logFailure(log, "app.start.failed", "application startup failed", err)
		}
		return err
	}
	return nil
}

// logFailure logs a fixed event with safe configuration diagnostics: the
// classification code, schema path, artifact label, and referenced variable
// name, never any configuration value.
func logFailure(log *config.Logger, event, message string, err error) {
	fields := []config.Field{config.ErrorField(err)}
	if configErr, ok := config.AsConfigError(err); ok {
		fields = append(fields, configErr.LogFields()...)
	}
	log.Error(event, message, fields...)
}
