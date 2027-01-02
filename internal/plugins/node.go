package plugins

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
)

// Node dependency bounds. Sidecars install per profile under
// <profile>/plugins/<name>/code/node_modules and never touch the terminal PATH.
const (
	nodeInstallTimeout   = 5 * time.Minute
	maxNodeInstallOutput = 32 << 10
)

// NodeBinPath resolves the absolute plugin-local binary without executing it.
// The binary must already be installed under the profile code
// node_modules/.bin; the terminal PATH is never mutated. Callers invoke the
// returned absolute path explicitly.
func NodeBinPath(profileRoot, plugin, bin string) (string, error) {
	if !ValidPluginKey(plugin) {
		return "", errKeyInvalid
	}
	if strings.TrimSpace(profileRoot) == "" {
		return "", errHomeDown
	}
	return nodeBinPathIn(PluginCodeDir(profileRoot, plugin), bin)
}

// nodeBinPathIn resolves a binary inside an explicit plugin code directory:
// the profile code home for live installs, a staged temp dir for updates.
func nodeBinPathIn(dir, bin string) (string, error) {
	if strings.TrimSpace(bin) == "" || len(bin) > 64 || !npmBinRE.MatchString(bin) {
		return "", errBinaryInvalid
	}
	candidate := filepath.Join(dir, "node_modules", ".bin", bin)
	info, err := os.Lstat(candidate)
	if err != nil {
		return "", errBinaryMissing
	}
	if info.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			return "", errBinaryDown
		}
		if rel, err := filepath.Rel(dir, resolved); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", errBinaryEscape
		}
		candidate = resolved
	} else if !info.Mode().IsRegular() {
		return "", errBinaryDown
	}
	return candidate, nil
}

// InstallNodeDeps installs the manifest's pinned npm package into the profile
// code home. The explicit CLI invocation is the consent gate; versions are
// exact pins so two installs resolve identically. It never logs command
// output, only the plugin name and exit status.
func InstallNodeDeps(ctx context.Context, profileRoot string, manifest Manifest, log *config.Logger) error {
	if err := ValidateNodeDeps(&manifest); err != nil {
		return err
	}
	if strings.TrimSpace(manifest.NodePackage) == "" {
		return fmt.Errorf("plugin %q declares no node dependencies: %w", manifest.Name, errNodeDeps)
	}
	return InstallNodePackage(ctx, profileRoot, manifest.Name, DefaultNodeBin(manifest),
		manifest.NodePackage+"@"+manifest.NodeVersion, "", log)
}

// InstallNodePackage installs one exact npm pin into the plugin code directory:
// the profile code home when dir is "", a staged temp dir for updates. bin names
// the expected binary for post-install verification; empty skips it.
func InstallNodePackage(ctx context.Context, profileRoot, key, bin, spec, dir string, log *config.Logger) error {
	if !ValidPluginKey(key) {
		return errKeyInvalid
	}
	if strings.TrimSpace(spec) == "" {
		return errNodeSpec
	}
	isLive := dir == ""
	if isLive {
		if strings.TrimSpace(profileRoot) == "" {
			return errHomeDown
		}
		dir = PluginCodeDir(profileRoot, key)
	}
	unixLayout := layout.ActiveForProfileRoot(profileRoot)
	dirMode := os.FileMode(0700)
	if unixLayout {
		dirMode = 0755
	}
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("create plugin home: %w", err)
	}
	if unixLayout {
		if err := ownership.FixPathChainForAbsolute(dir); err != nil {
			return fmt.Errorf("create plugin home: %w", err)
		}
	} else {
		_ = os.Chmod(dir, 0700)
	}
	var cacheDir, tmpDir string
	var err error
	if isLive {
		cacheDir, tmpDir, err = prepareProfileNodeCache(profileRoot, key)
	} else {
		cacheDir, tmpDir, err = prepareNodeCache(dir)
	}
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, nodeInstallTimeout)
	defer cancel()
	activeLayout := layout.ActiveForProfileRoot(profileRoot)
	if activeLayout {
		if err := ownership.ChownTreeToProfile(profileRoot, dir); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(runCtx, "npm", "install", "--ignore-scripts", "--no-save", "--no-audit", "--no-fund", "--no-update-notifier", "--no-bin-links=false", spec)
	cmd.Dir = dir
	cmd.Env = npmEnv(cacheDir, tmpDir)
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	if err := ownership.SetProcessCredential(profileRoot, cmd.SysProcAttr); err != nil {
		return err
	}
	output, err := cmd.CombinedOutput()
	if activeLayout {
		_ = ownership.FixPathTreeForAbsolute(dir)
	}
	_ = output
	if err != nil {
		if log != nil {
			reason := "install_failed"
			if runCtx.Err() == context.DeadlineExceeded {
				reason = "install_timed_out"
			}
			log.Server("plugin.node").Warn("plugin.node.install_failed", "plugin node install failed", config.F("plugin", key), config.F("reason_code", reason), config.ErrorField(err))
		}
		if runCtx.Err() == context.DeadlineExceeded {
			return errNodeTimeout
		}
		return errNodeFailed
	}
	if log != nil {
		log.Server("plugin.node").Debug("plugin.node.installed", "installed plugin node dependencies", config.F("plugin", key))
	}
	// Verify the expected binary resolves inside the install directory.
	if bin != "" {
		if _, err := nodeBinPathIn(dir, bin); err != nil {
			return errBinaryMissing
		}
	}
	if isLive {
		if err := fixPluginTree(profileRoot, key); err != nil {
			return err
		}
		if err := RegenerateShims(profileRoot); err != nil && log != nil {
			log.Server("plugin.node").Warn("plugin.shim.regen_failed", "plugin shim regeneration failed", config.F("plugin", key), config.ErrorField(err))
		}
	}
	return nil
}

// InstallNodeLockfile installs a plugin's own pinned dependencies via npm ci
// into the plugin code directory: the profile code home when dir is "", a
// staged temp dir for updates. The directory must carry package.json with a
// lockfile.
func InstallNodeLockfile(ctx context.Context, profileRoot, key, dir string, log *config.Logger) error {
	if !ValidPluginKey(key) {
		return errKeyInvalid
	}
	isLive := dir == ""
	if isLive {
		if strings.TrimSpace(profileRoot) == "" {
			return errHomeDown
		}
		dir = PluginCodeDir(profileRoot, key)
	}
	if !hasLockfileSidecar(dir) {
		return fmt.Errorf("plugin %q carries no lockfile: %w", key, errNoLockfile)
	}
	var cacheDir, tmpDir string
	var err error
	if isLive {
		cacheDir, tmpDir, err = prepareProfileNodeCache(profileRoot, key)
	} else {
		cacheDir, tmpDir, err = prepareNodeCache(dir)
	}
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, nodeInstallTimeout)
	defer cancel()
	activeLayout := layout.ActiveForProfileRoot(profileRoot)
	if activeLayout {
		if err := ownership.ChownTreeToProfile(profileRoot, dir); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(runCtx, "npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund", "--no-update-notifier")
	cmd.Dir = dir
	cmd.Env = npmEnv(cacheDir, tmpDir)
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	if err := ownership.SetProcessCredential(profileRoot, cmd.SysProcAttr); err != nil {
		return err
	}
	output, err := cmd.CombinedOutput()
	if activeLayout {
		_ = ownership.FixPathTreeForAbsolute(dir)
	}
	_ = output
	if err != nil {
		if log != nil {
			reason := "install_failed"
			if runCtx.Err() == context.DeadlineExceeded {
				reason = "install_timed_out"
			}
			log.Server("plugin.node").Warn("plugin.node.install_failed", "plugin node install failed", config.F("plugin", key), config.F("reason_code", reason), config.ErrorField(err))
		}
		if runCtx.Err() == context.DeadlineExceeded {
			return errNodeTimeout
		}
		return errNodeFailed
	}
	if log != nil {
		log.Server("plugin.node").Debug("plugin.node.installed", "installed plugin node dependencies", config.F("plugin", key))
	}
	if key != "" && strings.TrimSpace(profileRoot) != "" && isLive {
		if err := fixPluginTree(profileRoot, key); err != nil {
			return err
		}
		if err := RegenerateShims(profileRoot); err != nil && log != nil {
			log.Server("plugin.node").Warn("plugin.shim.regen_failed", "plugin shim regeneration failed", config.F("plugin", key), config.ErrorField(err))
		}
	}
	return nil
}

// prepareProfileNodeCache creates the npm cache and temp dirs under the plugin
// data tree so build artifacts never pollute the immutable code copy.
func prepareProfileNodeCache(profileRoot, key string) (cacheDir, tmpDir string, err error) {
	base := filepath.Join(PluginDataDir(profileRoot, key), "cache", "node")
	cacheDir = filepath.Join(base, "npm")
	tmpDir = filepath.Join(base, "tmp")
	mode := os.FileMode(0700)
	if layout.ActiveForProfileRoot(profileRoot) {
		mode = 0755
	}
	for _, path := range []string{cacheDir, tmpDir} {
		if err := os.MkdirAll(path, mode); err != nil {
			return "", "", fmt.Errorf("create plugin cache: %w", err)
		}
		if layout.ActiveForProfileRoot(profileRoot) {
			if err := ownership.FixPathChainForAbsolute(path); err != nil {
				return "", "", fmt.Errorf("create plugin cache: %w", err)
			}
		}
	}
	return cacheDir, tmpDir, nil
}

// prepareNodeCache creates the npm cache and temp dirs under a staged dir for
// updates, where no profile data tree exists yet.
func prepareNodeCache(dir string) (cacheDir, tmpDir string, err error) {
	cacheDir = filepath.Join(dir, "cache", "npm")
	tmpDir = filepath.Join(dir, "cache", "tmp")
	for _, path := range []string{cacheDir, tmpDir} {
		if err := os.MkdirAll(path, 0700); err != nil {
			return "", "", fmt.Errorf("create plugin cache: %w", err)
		}
	}
	return cacheDir, tmpDir, nil
}

// npmEnv is the minimal non-interactive npm environment. No credentials pass
// through here; registry failures surface as plain install errors.
func npmEnv(cacheDir, tmpDir string) []string {
	return []string{
		"PATH=/usr/bin:/bin:/usr/local/bin",
		"LANG=C.UTF-8",
		"TMPDIR=" + tmpDir,
		"NPM_CONFIG_CACHE=" + cacheDir,
		"NPM_CONFIG_AUDIT=false",
		"NPM_CONFIG_FUND=false",
		"NPM_CONFIG_UPDATE_NOTIFIER=false",
	}
}
