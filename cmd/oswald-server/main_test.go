package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/app/startup"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

func TestNonInteractiveStartupOmitsBanner(t *testing.T) {
	if os.Getenv("OSWALD_STARTUP_TEST_HELPER") == "1" {
		if err := startup.Serve(context.Background(), config.OswaldHomeDir, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestNonInteractiveStartupOmitsBanner$")
	cmd.Dir = t.TempDir()
	root := filepath.Join(cmd.Dir, ".oswald")
	if err := os.MkdirAll(filepath.Join(root, "control"), 0700); err != nil {
		t.Fatal(err)
	}
	// A newer layout marker makes startup fail before any configuration or
	// storage work, independent of the test runner's Unix identity.
	if err := os.WriteFile(filepath.Join(root, "control", "layout-version"), []byte("999\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd.Env = []string{"OSWALD_STARTUP_TEST_HELPER=1"}
	if testing.CoverMode() != "" {
		cmd.Env = append(cmd.Env, "GOCOVERDIR="+t.TempDir())
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err == nil {
		t.Fatal("expected migration failure")
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected no banner on piped stdout: %q", stdout.String())
	}
	var event map[string]any
	failureCount := 0
	for _, line := range bytes.Split(bytes.TrimSpace(stderr.Bytes()), []byte("\n")) {
		event = nil
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatalf("stderr contains a non-JSON event: %q: %v", line, err)
		}
		if event["level"] == "error" {
			failureCount++
		}
	}
	details, _ := event["details"].(map[string]any)
	if failureCount != 1 || event["event"] != "app.migrations.failed" || details["msg"] != "installation migration failed" || strings.Contains(stderr.String(), "\x1b") {
		t.Fatalf("unexpected startup log: %q", stderr.String())
	}
}
