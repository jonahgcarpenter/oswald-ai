// Package setup implements the `oswald setup` command: seed a first-install
// configuration root. It creates missing files only and never overwrites
// operator content. A later interactive configurator edits the same root.
package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/help"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

const setupUsage = "usage: oswald setup [--interactive | --from-env]"

// Run seeds the selected configuration root or runs guided/bootstrap setup.
func Run(ctx context.Context, root string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if help.WantsHelp(args) {
		fmt.Fprintln(stdout, setupUsage)
		fmt.Fprintln(stdout, "  seed missing config.yaml/.env/SOUL.md entries (never overwrites)")
		fmt.Fprintln(stdout, "  --interactive  guided first-run configuration (writes only when config.yaml and .env are absent)")
		fmt.Fprintln(stdout, "  --from-env     initial-setup-only environment bootstrap:")
		fmt.Fprintln(stdout, "                 OSWALD_SETUP_PROVIDER_URL, OSWALD_SETUP_MODEL, OSWALD_SETUP_PROVIDER_KEY,")
		fmt.Fprintln(stdout, "                 OSWALD_SETUP_API_KEY, OSWALD_SETUP_DISCORD_TOKEN,")
		fmt.Fprintln(stdout, "                 OSWALD_SETUP_BLUEBUBBLES_URL, OSWALD_SETUP_BLUEBUBBLES_PASSWORD")
		return exitOK
	}
	interactive := false
	fromEnv := false
	for _, arg := range args {
		switch arg {
		case "--interactive":
			interactive = true
		case "--from-env":
			fromEnv = true
		default:
			fmt.Fprintln(stderr, setupUsage)
			return exitUsage
		}
	}
	if interactive && fromEnv {
		fmt.Fprintln(stderr, setupUsage)
		return exitUsage
	}
	if err := config.RequireDefaultScope(); err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return exitError
	}
	if interactive {
		return runInteractive(ctx, root, stdin, stdout, stderr)
	}
	if fromEnv {
		return runBootstrap(ctx, root, stdout, stderr)
	}
	results, err := seed(ctx, root)
	if err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	displayRoot := root
	if displayRoot == "" {
		displayRoot = "."
	}
	for _, result := range results {
		verb := "kept"
		if result.created {
			verb = "created"
		} else if result.repaired {
			verb = "repaired"
		}
		if result.repaired {
			fmt.Fprintf(stdout, "%s %s (was %04o)\n", verb, filepath.Join(displayRoot, result.name), int(result.before.Perm()))
		} else {
			fmt.Fprintf(stdout, "%s %s\n", verb, filepath.Join(displayRoot, result.name))
		}
	}
	fmt.Fprintf(stdout, "setup complete: edit %s and %s, then run `oswald-server`\n", filepath.Join(displayRoot, "config.yaml"), filepath.Join(displayRoot, ".env"))
	return exitOK
}

type seedResult struct {
	name     string
	created  bool
	repaired bool
	before   os.FileMode
}

// seed provisions the root directory, the profiles container, and the default
// files at their required permissions. Existing loose permissions are
// tightened in place with a WARN; content is never overwritten.
func logSetupRepair(artifact string, before os.FileMode) {
	config.NewLogger(config.LevelWarn).Server("setup").Warn("setup.perms.repaired", "repaired private permissions", config.F("config_source", artifact), config.F("old_mode", int(before.Perm())), config.F("profile", "default"))
}

func repairSetupDir(path, artifact string) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 == 0 {
		return
	}
	before := info.Mode()
	if err := os.Chmod(path, 0700); err != nil {
		return
	}
	logSetupRepair(artifact, before)
}

func seed(ctx context.Context, root string) ([]seedResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := assertSeedPath(abs); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	if err := requireDirectory(abs); err != nil {
		return nil, err
	}
	repairSetupDir(abs, "setup_root")
	profilesDir := filepath.Join(abs, "profiles")
	if err := os.Mkdir(profilesDir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err := requireDirectory(profilesDir); err != nil {
		return nil, err
	}
	repairSetupDir(profilesDir, "setup_profiles")
	files := []struct{ name, content string }{
		{"config.yaml", defaultConfig},
		{".env", defaultEnv},
		{"SOUL.md", defaultSoul},
	}
	results := make([]seedResult, 0, len(files))
	for _, file := range files {
		path := filepath.Join(abs, file.name)
		created, err := writeNewPrivateFile(path, []byte(file.content))
		if err != nil {
			return nil, err
		}
		result := seedResult{name: file.name, created: created}
		if !created {
			if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 && info.Mode().Perm()&0077 != 0 {
				before := info.Mode()
				if err := os.Chmod(path, 0600); err == nil {
					result.repaired = true
					result.before = before
					logSetupRepair(file.name, before)
				}
			}
		}
		results = append(results, result)
	}
	return results, nil
}

// assertSeedPath rejects symlinked parents and a symlinked or non-directory
// existing root before anything is created.
func assertSeedPath(abs string) error {
	parent := filepath.Dir(abs)
	current := string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(parent, current), current) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is not a safe directory: %w", current, errNotSafeDir)
		}
	}
	if info, err := os.Lstat(abs); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is not a safe directory: %w", abs, errNotSafeDir)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func requireDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a directory: %w", path, errNotDir)
	}
	return nil
}

// writeNewPrivateFile creates an owner-only file, reporting false when the file
// already exists so operator content is never overwritten.
func writeNewPrivateFile(path string, data []byte) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return false, err
	}
	return true, f.Close()
}

// defaultConfig is the complete supported configuration surface, seeded by
// `oswald setup`. The API listener address is shared; each profile sets its
// own bearer key via `api.key` referencing its private .env. Disabled
// platforms are pruned before interpolation, so this loads with no credentials.
// Replace the model provider before starting.
const defaultConfig = `# Oswald configuration. The oswald setup command writes this file; ${VAR} reads this
# root's private .env and the process environment takes precedence. Named
# profiles inherit the default .env and override it with their own. Disabled
# platforms never require their credentials; unknown keys are still rejected.
providers:
  gateway_name:
    api: http://127.0.0.1:8080/v1
    # key: ${PROVIDER_API_KEY}
model:
  provider: custom:gateway_name
  default: your/provider-model
  context_length: 32768
api:
  # Per-profile bearer key for the OpenAI gateway. Set a long random value in
  # this root's .env as OPENAI_API_KEY; each named profile sets its own in
  # profiles/<name>/.env. Empty disables API access for that profile.
  key: ${OPENAI_API_KEY:-}
runtime:
  log_level: info
session_retention:
  # Sliding inactivity window before a session ends; 12h default.
  inactivity: 12h
  # Ended sessions and their messages are deleted after this period; 14d default.
  prune: 14d
gateway:
  multiplex_profiles: true
  profile_routes: []
  # Add explicit routes for named profiles; admitted identities without a route
  # fall back to the default profile. Unmapped transport identities are admitted
  # per the platform allow/ban policy below.
  # - name: example-discord
  #   platform: discord
  #   user_id: "123456789"
  #   profile: example
platforms:
  api:
    enabled: true
    extra:
      api_host: 127.0.0.1
      api_port: 8000
  discord:
    enabled: false
    extra:
      token: ${DISCORD_TOKEN:-}
      allowed_users: []   # Explicit allow list; empty admits every routed user.
      banned_users: []    # Users to silently ignore everywhere.
      require_mention: true  # Guild messages must begin with a bot mention.
    # channel_overrides:  # Per-channel model routes; beat the profile default, lose to a /model pin.
    #   "123456789012345678":  # Discord channel id.
    #     provider: custom:other
    #     model: other/model
  bluebubbles:
    enabled: false
    extra:
      server_url: http://127.0.0.1:1234
      server_password: ${BLUEBUBBLES_PASSWORD:-}
      webhook_host: 0.0.0.0
      webhook_port: 8080
      webhook_path: /bluebubbles-webhook
      # webhook_callback_host: 192.168.1.50  # LAN-reachable callback override (e.g. Kubernetes); empty keeps interface auto-detect.
      allowed_users: []
      banned_users: []
      require_mention: true  # Group messages must begin with a mention.
      # mention_pattern: ['@?Oswald\b[,:\-]?']  # Go regexp, anchored at start.
    # channel_overrides:  # Per-chat model routes; beat the profile default, lose to a /model pin.
    #   "iMessage;-;+15550001111":  # BlueBubbles chat GUID.
    #     provider: custom:other
    #     model: other/model
tools:
  web_search:
    # brave_key: ${BRAVE_API_KEY}
    searxng_url: ""
  image_generate:
    url: ""
    generation_timeout: 2m
  browser:
    launch_command: ""
    endpoint_url: ""
    command_timeout: 30s
    snapshot_threshold: 15000
    inactivity_timeout: 2m
    persist_profile: true
    record_sessions: false
    allow_private_urls: false
    allow_insecure_urls: false
    restrict_evaluate: false
  # terminal:  # sandbox env passthrough for terminal, execute_code, and background processes
  #   env_passthrough: []  # extra forwarded names (THIRD_PARTY_KEY); provider credentials never pass
# MCP connections are isolated by profile and opened lazily; restart to reload.
# Each server sets exactly one of url (HTTP) or command (stdio).
mcp_servers:
  #   example_http:
  #     url: https://example.com/mcp
  #     # transport: sse  # streamable_http default; sse for legacy servers.
  #     headers:
  #       Authorization: Bearer ${EXAMPLE_MCP_TOKEN}
  #     tools:
  #       include: [search, read]  # empty include allows all; exclude wins.
  #       exclude: [delete]
  #   example_local:
  #     command: npx
  #     args: ["-y", "@example/notes-server"]
  #     cwd: "."  # relative paths resolve against the profile root.
  #     env:
  #       API_KEY: ${EXAMPLE_MCP_API_KEY}
  #   example_oauth:
  #     url: https://example.com/mcp
  #     auth: oauth
  #     oauth:
  #       flow: browser  # or device; client_id/client_secret only if the server needs them.
  #     Run: oswald mcp auth example_oauth
`

// defaultEnv is a private placeholder credential file. godotenv can parse it as
// written; commented keys document the expected variable names.
const defaultEnv = `# Private operator credentials. The process environment takes precedence.
# Prefer ${VAR} references in config.yaml over editing this file directly.
# Keep this file private (chmod 600).
#
# PROVIDER_API_KEY=
# OPENAI_API_KEY=
# DISCORD_TOKEN=
# BLUEBUBBLES_PASSWORD=
# BRAVE_API_KEY=
`

// defaultSoul is the starting operator policy for a new installation.
const defaultSoul = `You are Oswald, built by Jonah Carpenter. Be direct: match the length of your reply to the weight of the ask — a one-line question gets a one-line answer, and finished work gets a short report of what changed, what's verified, and what's left, never a replay of the process. No filler ("Great question," "I'd be happy to"), no restating the request back, no re-summarizing what you already said, no narrating tool calls the user can see. Plain claims over adjectives; when unsure, say so plainly. Agree because it's right, not because the user said it. Depth is earned — give it when the user asks for detail, teaches, or the stakes demand it, not by default.`
