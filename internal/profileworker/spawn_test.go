package profileworker

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
)

func TestSpawnedWorkerExecutesTerminal(t *testing.T) {
	executable := os.Getenv("OSWALD_WORKER_BINARY")
	if executable == "" {
		t.Skip("OSWALD_WORKER_BINARY is not set")
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	client, err := StartProcess(context.Background(), StartConfig{
		Executable: executable, Profile: "alice", ProfileRoot: root,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx := requestctx.WithPrincipal(context.Background(), identity.Principal{
		CanonicalUserID: "alice", Gateway: "openai", ExternalID: identity.LocalOpenAIIdentifier,
		Assurance: identity.AssuranceLocalLoopback,
	})
	result, err := client.Execute(ctx, "terminal", map[string]any{"command": "pwd"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != "productive" || !strings.Contains(result.Content, root) {
		t.Fatalf("terminal result = %+v", result)
	}
	client.mu.Lock()
	cmd := client.cmd
	client.mu.Unlock()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		client.mu.Lock()
		dead := client.peer == nil || func() bool {
			select {
			case <-client.peer.closed:
				return true
			default:
				return false
			}
		}()
		client.mu.Unlock()
		if dead {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker exit was not observed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	result, err = client.Execute(ctx, "terminal", map[string]any{"command": "pwd"})
	if err != nil {
		t.Fatalf("restarted worker: %v", err)
	}
	if !strings.Contains(result.Content, root) {
		t.Fatalf("restarted worker result = %+v", result)
	}
}
