package agent

import (
	"context"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/registry"
)

func TestAgentDomainErrorsClassify(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, _ := newTestAgent(t, chat, nil, reg)
	a.SetWorkspace(t.TempDir())
	if _, _, err := a.resolveCWDAttachment(context.Background(), "/proc/self/environ"); config.ErrorCode(err) != "agent_attachment_denied" {
		t.Fatalf("protected path: got %q (%v)", config.ErrorCode(err), err)
	}
	if config.ErrorCode(ErrProviderUnknown) != "agent_provider_unknown" {
		t.Fatalf("provider unknown: got %q", config.ErrorCode(ErrProviderUnknown))
	}
	if config.ErrorCode(errNoToolsAvailable) != "agent_no_tools" || config.ErrorCode(errNamedToolMissing) != "agent_tool_missing" {
		t.Fatal("tool choice errors lost their codes")
	}
}
