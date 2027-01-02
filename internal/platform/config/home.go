package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// OswaldHomeEnv carries the calling profile's root into operator CLI
// subprocesses (terminal, background processes, code execution, cron
// scripts). It names the profile root itself: the global root for the
// default profile, <global>/profiles/<name>/ for named profiles. Bare
// `oswald config|env ...` invocations resolve their scope from it so the
// agent's edits land on the chatting profile instead of silently defaulting.
const OswaldHomeEnv = "OSWALD_HOME"

// InferScopeFromHome derives the global configuration root and owning
// profile from an OSWALD_HOME value. Anything that is not an existing
// directory is ignored (ok=false) so a stray environment never redirects
// operator commands.
func InferScopeFromHome(home string) (globalRoot, profile string, ok bool) {
	trimmed := strings.TrimSpace(home)
	if trimmed == "" {
		return "", "", false
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", "", false
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return "", "", false
	}
	abs = filepath.Clean(abs)
	if filepath.Base(filepath.Dir(abs)) == "profiles" {
		name := filepath.Base(abs)
		global := filepath.Dir(filepath.Dir(abs))
		if ValidProfileName(name) {
			return global, name, true
		}
		if name == "default" {
			// The marker is protected root-only so a profile process cannot
			// read it; the path shape itself identifies the global root.
			if info, statErr := os.Stat(global); statErr == nil && info.IsDir() {
				return global, name, true
			}
		}
	}
	return abs, "default", true
}

// namedProfileHome reports whether home is a profile directory under
// <global>/profiles/<name>, as opposed to the legacy global/default root.
func namedProfileHome(home string) bool {
	trimmed := strings.TrimSpace(home)
	if trimmed == "" {
		return false
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return false
	}
	abs = filepath.Clean(abs)
	return filepath.Base(filepath.Dir(abs)) == "profiles" && (ValidProfileName(filepath.Base(abs)) || filepath.Base(abs) == "default")
}

// ResolveGlobalRoot resolves the configuration root for an operator CLI
// invocation. An explicit --root flag wins; otherwise a valid OSWALD_HOME
// scopes to its global root; otherwise the compiled default applies. An
// explicit flag contradicting a valid OSWALD_HOME fails closed so an agent
// cannot silently retarget another install.
func ResolveGlobalRoot(flagRoot string) (string, error) {
	if strings.TrimSpace(flagRoot) != "" {
		abs, err := filepath.Abs(flagRoot)
		if err != nil {
			return "", errManagedRootInvalid
		}
		if global, _, ok := InferScopeFromHome(os.Getenv(OswaldHomeEnv)); ok {
			if filepath.Clean(abs) != filepath.Clean(global) {
				return "", errManagedHomeRoot
			}
		}
		return flagRoot, nil
	}
	if global, _, ok := InferScopeFromHome(os.Getenv(OswaldHomeEnv)); ok {
		return global, nil
	}
	return OswaldHomeDir, nil
}

// ResolveReadProfile resolves the operator profile for read-only CLI
// invocations (`show`, `get`, `list`, `validate`, `test`). Reads stay fenced
// to the calling scope exactly like mutations: an explicit flag contradicting
// a valid named OSWALD_HOME fails closed so an agent cannot read another
// profile's files. Malformed names fail here; unknown names fail closed
// downstream when the profile file is located.
func ResolveReadProfile(flagProfile string) (string, error) {
	if strings.TrimSpace(flagProfile) != "" {
		name := strings.TrimSpace(flagProfile)
		if name != "default" && !ValidProfileName(name) {
			return "", fmt.Errorf("invalid profile name %q: %w", flagProfile, errManagedProfileName)
		}
		if home := os.Getenv(OswaldHomeEnv); namedProfileHome(home) {
			if _, inferred, ok := InferScopeFromHome(home); ok && name != inferred {
				return "", fmt.Errorf("oswald: --profile %q does not match current profile %q: %w", name, inferred, errManagedProfileScope)
			}
		} else if _, inferred, ok := InferScopeFromHome(home); ok {
			if inferred != "default" && name != inferred {
				return "", fmt.Errorf("oswald: --profile %q does not match current profile %q: %w", name, inferred, errManagedProfileScope)
			}
		}
		return name, nil
	}
	if _, inferred, ok := InferScopeFromHome(os.Getenv(OswaldHomeEnv)); ok {
		return inferred, nil
	}
	return "default", nil
}

// RequireDefaultScope permits mutations of global configuration (the
// gateway, platforms, and runtime sections) and profile lifecycle
// operations. A valid OSWALD_HOME outside the default profile denies them:
// a named profile's agent must not reshape shared state. A local operator
// invocation without OSWALD_HOME is unaffected.
func RequireDefaultScope() error {
	home := os.Getenv(OswaldHomeEnv)
	if namedProfileHome(home) {
		_, inferred, _ := InferScopeFromHome(home)
		return fmt.Errorf("oswald: global configuration can only be changed from the operator/global scope (current profile %q): %w", inferred, errManagedGlobalScope)
	}
	if _, inferred, ok := InferScopeFromHome(home); ok {
		if inferred != "default" {
			return fmt.Errorf("oswald: global configuration can only be changed from the default profile scope (current profile %q): %w", inferred, errManagedGlobalScope)
		}
	}
	return nil
}

// ResolveProfile resolves the operator profile for an `oswald config|env`
// invocation. An explicit --profile flag wins; otherwise a valid
// OSWALD_HOME supplies the chatting profile; otherwise default applies. An
// explicit flag contradicting a valid OSWALD_HOME fails closed so an agent
// cannot silently edit another profile's files.
func ResolveProfile(flagProfile string) (string, error) {
	if strings.TrimSpace(flagProfile) != "" {
		name := strings.TrimSpace(flagProfile)
		if name != "default" && !ValidProfileName(name) {
			return "", fmt.Errorf("invalid profile name %q: %w", flagProfile, errManagedProfileName)
		}
		if _, inferred, ok := InferScopeFromHome(os.Getenv(OswaldHomeEnv)); ok {
			if name != inferred {
				return "", fmt.Errorf("oswald: --profile %q does not match current profile %q: %w", name, inferred, errManagedProfileScope)
			}
		}
		return name, nil
	}
	if _, inferred, ok := InferScopeFromHome(os.Getenv(OswaldHomeEnv)); ok {
		return inferred, nil
	}
	return "default", nil
}
