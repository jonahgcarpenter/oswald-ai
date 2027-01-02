package upgrade

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
)

func TestEnsureRefusesNewerInstallation(t *testing.T) {
	root := t.TempDir()
	control := filepath.Join(root, "control")
	if err := os.MkdirAll(control, 0700); err != nil {
		t.Fatal(err)
	}
	if err := layout.WriteMarker(root, CurrentVersion+1); err != nil {
		t.Fatal(err)
	}
	err := Ensure(context.Background(), root)
	if !errors.Is(err, errNewerInstall) || config.ErrorCode(err) != "upgrade_newer_installation" {
		t.Fatalf("Ensure error = %v code=%s", err, config.ErrorCode(err))
	}
}

func TestEnsureRefusesUnprivilegedMigration(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can perform migration")
	}
	root := t.TempDir()
	err := Ensure(context.Background(), root)
	if !errors.Is(err, errRootRequired) || config.ErrorCode(err) != "upgrade_root_required" {
		t.Fatalf("Ensure error = %v code=%s", err, config.ErrorCode(err))
	}
	if layout.VersionAt(root) != 0 {
		t.Fatal("failed migration advanced the version marker")
	}
	if _, statErr := os.Stat(filepath.Join(root, "control")); !os.IsNotExist(statErr) {
		t.Fatalf("failed unprivileged migration created control state: %v", statErr)
	}
}

func TestPendingMigrationsAreOrderedAndFiltered(t *testing.T) {
	pending := pendingMigrations(0)
	if len(pending) == 0 || pending[0].version != 1 {
		t.Fatalf("pending = %+v", pending)
	}
	for i := 1; i < len(pending); i++ {
		if pending[i-1].version >= pending[i].version {
			t.Fatalf("pending migrations are not ordered: %+v", pending)
		}
	}
	if got := pendingMigrations(CurrentVersion); len(got) != 0 {
		t.Fatalf("current version has pending migrations: %+v", got)
	}
}
