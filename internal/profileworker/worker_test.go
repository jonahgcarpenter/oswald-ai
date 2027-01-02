package profileworker

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace"
)

func testWorkerClient(t *testing.T, root, profile string) *Client {
	t.Helper()
	serverConn, clientConn := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = ServeStream(ctx, root, profile, serverConn)
		close(done)
	}()
	client := &Client{root: root, parent: ctx}
	client.peer = newRPCPeer(clientConn, client.handle)
	t.Cleanup(func() {
		client.peer.close()
		cancel()
		<-done
	})
	raw, err := client.peer.call(0, context.Background(), methodInit, InitRequest{
		Profile: profile, ProfileRoot: root, ProtocolVersion: protocolVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	var handshake struct {
		Version int `json:"protocol_version"`
	}
	if err := json.Unmarshal(raw, &handshake); err != nil || handshake.Version != protocolVersion {
		t.Fatalf("handshake = %+v err=%v", handshake, err)
	}
	return client
}

func TestWorkerExecutesToolsOverLocalProtocol(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	client := testWorkerClient(t, root, "alice")
	ctx := requestctx.WithPrincipal(context.Background(), identity.Principal{
		CanonicalUserID: "alice", Gateway: "openai", ExternalID: identity.LocalOpenAIIdentifier,
		Assurance: identity.AssuranceLocalLoopback,
	})
	result, err := client.Execute(ctx, "terminal", map[string]any{"command": "pwd"})
	if err != nil {
		t.Fatalf("execute: code=%s %v", config.ErrorCode(err), err)
	}
	if result.Outcome != "productive" || !strings.Contains(result.Content, root) {
		t.Fatalf("terminal result = %+v", result)
	}
}

func TestWorkerRejectsUnknownTool(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	client := testWorkerClient(t, root, "alice")
	ctx := requestctx.WithPrincipal(context.Background(), identity.Principal{
		CanonicalUserID: "alice", Gateway: "openai", ExternalID: identity.LocalOpenAIIdentifier,
		Assurance: identity.AssuranceLocalLoopback,
	})
	if _, err := client.Execute(ctx, "memory", map[string]any{}); err == nil {
		t.Fatal("unknown tool accepted")
	}
}

func TestWorkspaceScratchInTempRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	ws := workspace.NewWorkspace(root, "alice")
	if _, err := ws.EnsureScratch(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerForwardsDangerousReviewToOrchestrator(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "wiped")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	client := testWorkerClient(t, root, "alice")
	ctx := requestctx.WithPrincipal(context.Background(), identity.Principal{
		CanonicalUserID: "alice", Gateway: "openai", ExternalID: identity.LocalOpenAIIdentifier,
		Assurance: identity.AssuranceLocalLoopback,
	})
	ctx = workspace.WithReviewer(ctx, workspace.StubReviewer{Verdict: workspace.VerdictApprove})
	result, err := client.Execute(ctx, "terminal", map[string]any{"command": "chmod -R 777 " + target, "timeout": float64(30)})
	if err != nil {
		t.Fatalf("reviewed terminal: %v", err)
	}
	if !strings.Contains(result.Content, "exit_code: 0") {
		t.Fatalf("reviewed terminal result = %+v", result)
	}
}
