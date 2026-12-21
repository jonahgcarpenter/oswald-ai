package setup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joho/godotenv"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

const (
	setupProviderURLDefault     = "http://127.0.0.1:8080/v1"
	setupModelDefault           = "your/provider-model"
	setupProviderKeyEnv         = "PROVIDER_API_KEY"
	setupAPIKeyEnv              = "OPENAI_API_KEY"
	setupDiscordTokenEnv        = "DISCORD_TOKEN"
	setupBlueBubblesPasswordEnv = "BLUEBUBBLES_PASSWORD"

	envSetupProviderURL     = "OSWALD_SETUP_PROVIDER_URL"
	envSetupProviderKey     = "OSWALD_SETUP_PROVIDER_KEY"
	envSetupModel           = "OSWALD_SETUP_MODEL"
	envSetupAPIKey          = "OSWALD_SETUP_API_KEY"
	envSetupDiscordToken    = "OSWALD_SETUP_DISCORD_TOKEN"
	envSetupBlueBubblesURL  = "OSWALD_SETUP_BLUEBUBBLES_URL"
	envSetupBlueBubblesPass = "OSWALD_SETUP_BLUEBUBBLES_PASSWORD"
)

type setupInput struct {
	ProviderURL         string
	ProviderKey         string
	Model               string
	APIKey              string
	DiscordToken        string
	BlueBubblesURL      string
	BlueBubblesPassword string
}

func runInteractive(ctx context.Context, root string, stdin io.Reader, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	input, err := promptSetupInput(stdin, stdout)
	if err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	return applySetup(ctx, root, input, stdout, stderr)
}

func runBootstrap(ctx context.Context, root string, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	input, err := envSetupInput()
	if err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	return applySetup(ctx, root, input, stdout, stderr)
}

func promptSetupInput(stdin io.Reader, out io.Writer) (setupInput, error) {
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	reader := bufio.NewReader(stdin)
	input := setupInput{ProviderURL: setupProviderURLDefault, Model: setupModelDefault}
	var err error
	if input.ProviderURL, err = promptSetupValue(reader, out, "Provider API base URL", setupProviderURLDefault); err != nil {
		return setupInput{}, err
	}
	if input.ProviderKey, err = promptSetupValue(reader, out, "Provider API key (optional)", ""); err != nil {
		return setupInput{}, err
	}
	if input.Model, err = promptSetupValue(reader, out, "Default model", setupModelDefault); err != nil {
		return setupInput{}, err
	}
	if input.APIKey, err = promptSetupValue(reader, out, "OpenAI gateway API key (optional)", ""); err != nil {
		return setupInput{}, err
	}
	if input.DiscordToken, err = promptSetupValue(reader, out, "Discord bot token (optional)", ""); err != nil {
		return setupInput{}, err
	}
	if input.BlueBubblesURL, err = promptSetupValue(reader, out, "BlueBubbles server URL (optional)", ""); err != nil {
		return setupInput{}, err
	}
	if strings.TrimSpace(input.BlueBubblesURL) != "" {
		if input.BlueBubblesPassword, err = promptSetupValue(reader, out, "BlueBubbles server password", ""); err != nil {
			return setupInput{}, err
		}
	}
	return input, nil
}

func promptSetupValue(reader *bufio.Reader, out io.Writer, label, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(out, "%s [%s]: ", label, def)
	} else {
		fmt.Fprintf(out, "%s: ", label)
	}
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 && !errors.Is(err, io.EOF) {
		return "", err
	}
	value := strings.TrimSpace(strings.TrimRight(line, "\r\n"))
	if value == "" {
		return def, nil
	}
	return value, nil
}

func envSetupInput() (setupInput, error) {
	get := func(name string) string { return strings.TrimSpace(os.Getenv(name)) }
	input := setupInput{
		ProviderURL:         get(envSetupProviderURL),
		ProviderKey:         get(envSetupProviderKey),
		Model:               get(envSetupModel),
		APIKey:              get(envSetupAPIKey),
		DiscordToken:        get(envSetupDiscordToken),
		BlueBubblesURL:      get(envSetupBlueBubblesURL),
		BlueBubblesPassword: get(envSetupBlueBubblesPass),
	}
	if input.ProviderURL == "" || input.Model == "" {
		return setupInput{}, fmt.Errorf("initial-setup environment requires %s and %s: %w", envSetupProviderURL, envSetupModel, errInvalidBootstrap)
	}
	return input, nil
}

func validateSetupInput(input setupInput) error {
	for _, value := range []string{input.ProviderURL, input.ProviderKey, input.Model, input.APIKey, input.DiscordToken, input.BlueBubblesURL, input.BlueBubblesPassword} {
		if strings.ContainsAny(value, "\r\n\x00") {
			return errInvalidBootstrap
		}
	}
	if strings.TrimSpace(input.ProviderURL) == "" || strings.TrimSpace(input.Model) == "" {
		return errInvalidBootstrap
	}
	if strings.TrimSpace(input.BlueBubblesURL) != "" && strings.TrimSpace(input.BlueBubblesPassword) == "" {
		return fmt.Errorf("bluebubbles setup requires %s when %s is set: %w", envSetupBlueBubblesPass, envSetupBlueBubblesURL, errInvalidBootstrap)
	}
	if strings.TrimSpace(input.BlueBubblesURL) == "" && strings.TrimSpace(input.BlueBubblesPassword) != "" {
		return fmt.Errorf("bluebubbles setup requires %s when %s is set: %w", envSetupBlueBubblesURL, envSetupBlueBubblesPass, errInvalidBootstrap)
	}
	return nil
}

func applySetup(ctx context.Context, root string, input setupInput, stdout, stderr io.Writer) int {
	if err := ctx.Err(); err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	if err := validateSetupInput(input); err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	if err := assertSeedPath(abs); err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	if err := prepareSetupRoot(abs); err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	if err := ensureFreshSetupTarget(abs); err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	configBytes, envBytes, err := renderSetupFiles(input)
	if err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	if err := validateSetupCandidate(configBytes, envBytes); err != nil {
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	configPath := filepath.Join(abs, "config.yaml")
	envPath := filepath.Join(abs, ".env")
	soulPath := filepath.Join(abs, "SOUL.md")
	created := make([]string, 0, 3)
	cleanup := func() {
		for _, path := range created {
			_ = os.Remove(path)
		}
	}
	writeFresh := func(path string, data []byte) error {
		ok, err := writeNewPrivateFile(path, data)
		if err != nil {
			return err
		}
		if !ok {
			return errAlreadyConfigured
		}
		created = append(created, path)
		return nil
	}
	if err := writeFresh(configPath, configBytes); err != nil {
		cleanup()
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	if err := writeFresh(envPath, envBytes); err != nil {
		cleanup()
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	if _, err := writeNewPrivateFile(soulPath, []byte(defaultSoul)); err != nil {
		cleanup()
		fmt.Fprintf(stderr, "setup failed: %v\n", err)
		return exitError
	}
	displayRoot := root
	if displayRoot == "" {
		displayRoot = "."
	}
	for _, result := range []struct {
		name string
		path string
	}{{"config.yaml", configPath}, {".env", envPath}, {"SOUL.md", soulPath}} {
		fmt.Fprintf(stdout, "created %s\n", filepath.Join(displayRoot, result.name))
	}
	fmt.Fprintf(stdout, "setup complete: review %s and %s, then run `oswald-server`\n", filepath.Join(displayRoot, "config.yaml"), filepath.Join(displayRoot, ".env"))
	return exitOK
}

func prepareSetupRoot(abs string) error {
	if err := os.MkdirAll(abs, 0700); err != nil {
		return err
	}
	if err := requireDirectory(abs); err != nil {
		return err
	}
	repairSetupDir(abs, "setup_root")
	profilesDir := filepath.Join(abs, "profiles")
	if err := os.Mkdir(profilesDir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := requireDirectory(profilesDir); err != nil {
		return err
	}
	repairSetupDir(profilesDir, "setup_profiles")
	return nil
}

func ensureFreshSetupTarget(abs string) error {
	for _, name := range []string{"config.yaml", ".env"} {
		if _, err := os.Lstat(filepath.Join(abs, name)); err == nil {
			return errAlreadyConfigured
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func renderSetupFiles(input setupInput) ([]byte, []byte, error) {
	configText := defaultConfig
	configText = strings.Replace(configText, "api: http://127.0.0.1:8080/v1", "api: "+strconv.Quote(strings.TrimSpace(input.ProviderURL)), 1)
	if strings.TrimSpace(input.ProviderKey) != "" {
		configText = strings.Replace(configText, "# key: ${PROVIDER_API_KEY}", "key: ${PROVIDER_API_KEY}", 1)
	}
	configText = strings.Replace(configText, "default: your/provider-model", "default: "+strconv.Quote(strings.TrimSpace(input.Model)), 1)
	if strings.TrimSpace(input.APIKey) != "" {
		configText = strings.Replace(configText, "key: ${OPENAI_API_KEY:-}", "key: ${OPENAI_API_KEY}", 1)
	}
	if strings.TrimSpace(input.DiscordToken) != "" {
		configText = strings.Replace(configText, "  discord:\n    enabled: false", "  discord:\n    enabled: true", 1)
	}
	if strings.TrimSpace(input.BlueBubblesURL) != "" {
		configText = strings.Replace(configText, "  bluebubbles:\n    enabled: false", "  bluebubbles:\n    enabled: true", 1)
		configText = strings.Replace(configText, "      server_url: http://127.0.0.1:1234", "      server_url: "+strconv.Quote(strings.TrimSpace(input.BlueBubblesURL)), 1)
	}
	values := map[string]string{}
	if strings.TrimSpace(input.ProviderKey) != "" {
		values[setupProviderKeyEnv] = strings.TrimSpace(input.ProviderKey)
	}
	if strings.TrimSpace(input.APIKey) != "" {
		values[setupAPIKeyEnv] = strings.TrimSpace(input.APIKey)
	}
	if strings.TrimSpace(input.DiscordToken) != "" {
		values[setupDiscordTokenEnv] = strings.TrimSpace(input.DiscordToken)
	}
	if strings.TrimSpace(input.BlueBubblesPassword) != "" {
		values[setupBlueBubblesPasswordEnv] = strings.TrimSpace(input.BlueBubblesPassword)
	}
	envText := "# Private operator credentials. The process environment takes precedence.\n# Keep this file private (chmod 600).\n"
	if len(values) > 0 {
		encoded, err := godotenv.Marshal(values)
		if err != nil {
			return nil, nil, err
		}
		if !strings.HasSuffix(encoded, "\n") {
			encoded += "\n"
		}
		envText += encoded
	}
	return []byte(configText), []byte(envText), nil
}

func validateSetupCandidate(configBytes, envBytes []byte) error {
	dir, err := os.MkdirTemp("", "oswald-setup-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0700); err != nil {
		return err
	}
	if err := os.Mkdir(filepath.Join(dir, "profiles"), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), configBytes, 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), envBytes, 0600); err != nil {
		return err
	}
	if _, err := config.LoadProfiles(dir); err != nil {
		return err
	}
	return nil
}
