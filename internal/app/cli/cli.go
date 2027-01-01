// Package cli implements the oswald command-line interface. It owns argument
// dispatch, command groups, and exit-code mapping; the concrete binaries in
// cmd/ only call Run and translate its result into a process exit.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/api"
	cliconfig "github.com/jonahgcarpenter/oswald-ai/internal/app/cli/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/delegation"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/env"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/gateway"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/mcp"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/model"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/platforms"
	cliplugins "github.com/jonahgcarpenter/oswald-ai/internal/app/cli/plugins"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/profiles"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/providers"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/restart"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/retention"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/runtime"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/setup"
	cliskills "github.com/jonahgcarpenter/oswald-ai/internal/app/cli/skills"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/tools"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/cliipc"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Exit codes are the shared CLI convention. Run returns one; only main exits.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// Run parses global flags, dispatches one command, and returns an exit code.
// stdin/stdout/stderr are injected so command behavior is testable off-terminal.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("oswald", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { usage(stderr) }
	rootFlag := fs.String("root", "", "configuration root directory")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	root, err := config.ResolveGlobalRoot(*rootFlag)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return exitUsage
	}
	rest := fs.Args()
	if len(rest) == 0 {
		usage(stderr)
		return exitUsage
	}
	if home := os.Getenv(config.OswaldHomeEnv); home != "" {
		absRoot, absErr := filepath.Abs(root)
		if absErr == nil {
			if global, profile, ok := config.InferScopeFromHome(home); ok && filepath.Clean(global) == filepath.Clean(absRoot) && profile != "" && rest[0] != "help" {
				if handled, code, forwardErr := cliipc.Forward(ctx, absRoot, profile, rest, stdin, stdout, stderr); handled {
					if forwardErr != nil {
						fmt.Fprintf(stderr, "%v\n", forwardErr)
					}
					return code
				}
			}
		}
	}
	switch rest[0] {
	case "setup":
		return setup.Run(ctx, root, rest[1:], stdin, stdout, stderr)
	case "restart":
		return restart.Run(ctx, root, rest[1:], stdout, stderr)
	case "profile":
		return profiles.Run(ctx, root, rest[1:], stdin, stdout, stderr)
	case "mcp":
		return mcp.Run(ctx, root, rest[1:], stdin, stdout, stderr)
	case "providers":
		return providers.Run(ctx, root, rest[1:], stdout, stderr)
	case "model":
		return model.Run(ctx, root, rest[1:], stdout, stderr)
	case "delegation":
		return delegation.Run(ctx, root, rest[1:], stdout, stderr)
	case "api":
		return api.Run(ctx, root, rest[1:], stdout, stderr)
	case "platforms":
		return platforms.Run(ctx, root, rest[1:], stdout, stderr)
	case "gateway":
		return gateway.Run(ctx, root, rest[1:], stdout, stderr)
	case "tools":
		return tools.Run(ctx, root, rest[1:], stdout, stderr)
	case "plugins":
		return cliplugins.Run(ctx, root, rest[1:], stdout, stderr)
	case "skills":
		return cliskills.Run(ctx, root, rest[1:], stdout, stderr)
	case "runtime":
		return runtime.Run(ctx, root, rest[1:], stdout, stderr)
	case "retention":
		return retention.Run(ctx, root, rest[1:], stdout, stderr)
	case "config":
		return cliconfig.Run(ctx, root, rest[1:], stdout, stderr)
	case "env":
		return env.Run(ctx, root, rest[1:], stdin, stdout, stderr)
	case "help":
		usage(stdout)
		return exitOK
	default:
		fmt.Fprintf(stderr, "oswald: unknown command %q\n", rest[0])
		usage(stderr)
		return exitUsage
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `usage: oswald [--root DIR] <command> [arguments]

commands:
  setup [--interactive|--from-env]
                         seed or guided-configure a first-install root
  restart                restart the running oswald-server (same pod)
  profile create <name>  create a private operator profile
  profile delete <name>  delete an operator profile and its data
  profile migrate-perms  plan (or --apply) Unix profile ownership layout
  mcp auth <server>      authorize a profile MCP server with OAuth
  mcp list|add|edit|remove|test
                         manage profile MCP servers
  gateway show|set-multiplex|routes
                         manage profile routing
  platforms show|enable|disable|set|channel-overrides|tool-display
                         manage gateway platforms and Discord tool display
  runtime show|set         read and safely modify runtime configuration
  retention show|set|unset manage session inactivity and prune retention
  providers list|show|add|edit|unset|remove
                         manage LLM providers
  model show|list|set|edit|unset
                          manage model selection
  delegation show|set|edit|unset
                          manage subagent model routing
  tools show|set|unset      manage tool backends
  plugins list|info           manage profile plugins (presence means enabled)
  plugins install|update|remove
                          install from URL, refresh, or remove per-profile plugin code
  skills list|info|install|update|remove
                          manage per-profile skills
  api show|set-key|clear-key
                         manage the OpenAI gateway credential
  config show|get|validate   inspect configuration and validate files
  env show|set|unset     manage the private profile environment
`)
}
