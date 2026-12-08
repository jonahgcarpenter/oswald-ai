package workspace

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
)

func TestRunShellTimeoutIsDistinctFromExit124(t *testing.T) {
	dir := t.TempDir()
	scratch := t.TempDir()
	home := t.TempDir()

	_, code, err := runShell(context.Background(), "sleep 5", dir, scratch, home, 1)
	if code != 124 || !errors.Is(err, errShellTimeout) {
		t.Fatalf("timeout = code %d err %v, want 124 + errShellTimeout", code, err)
	}

	output, code, err := runShell(context.Background(), "exit 124", dir, scratch, home, 30)
	if err != nil || code != 124 {
		t.Fatalf("exit 124 = code %d err %v output %q, want 124 + nil error", code, err, output)
	}
}

func TestForegroundTimeoutIsUnproductive(t *testing.T) {
	dir := t.TempDir()
	scratch := t.TempDir()
	home := t.TempDir()

	res, err := executeTerminalCommand(context.Background(), nil, "req-timeout", "sleep 5", dir, scratch, home, 1, false, false, 0, "")
	if err != nil {
		t.Fatalf("timeout command returned error: %v", err)
	}
	if res.Outcome != governance.OutcomeUnproductive {
		t.Fatalf("timeout outcome = %q, want unproductive", res.Outcome)
	}
	if !strings.Contains(res.Content, "exit_code: 124") || !strings.Contains(res.Content, "timed out after 1s") {
		t.Fatalf("timeout content shape changed: %q", res.Content)
	}
}

func TestForegroundRealExit124StaysProductive(t *testing.T) {
	dir := t.TempDir()
	scratch := t.TempDir()
	home := t.TempDir()

	res, err := executeTerminalCommand(context.Background(), nil, "req-exit124", "exit 124", dir, scratch, home, 30, false, false, 0, "")
	if err != nil {
		t.Fatalf("exit 124 returned error: %v", err)
	}
	if res.Outcome != governance.OutcomeProductive {
		t.Fatalf("exit 124 outcome = %q, want productive", res.Outcome)
	}
}
