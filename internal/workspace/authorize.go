package workspace

import (
	"context"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/approvals"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
)

// AuthorizationRequest describes one command that the normal pre-execution
// chain wants an interactive reviewer to decide. Profile execution workers
// forward this decision to the orchestrator, where the model reviewer and the
// pending /approve surface live; the command itself never runs there.
type AuthorizationRequest struct {
	Command    string
	Workdir    string
	Reason     string
	Timeout    int
	Background bool
	Persist    bool
	Heartbeat  int
	NotifyNote string
}

// Authorization is the decision returned to the profile worker. Allowed
// commands execute in the worker. A denied command returns Denial when the
// surface should produce a productive refusal, or an error when it is a hard
// denial.
type Authorization struct {
	Allowed bool
	Denial  *governance.Result
}

// DangerousAuthorizer decides commands that need model review or an operator
// approval. The local process implements it with WithReviewer and
// WithEscalationNotify; a profile worker implements it as an IPC callback to
// the orchestrator.
type DangerousAuthorizer interface {
	AuthorizeDangerous(ctx context.Context, principal identity.Principal, req AuthorizationRequest) (Authorization, error)
}

type dangerousAuthorizerKey struct{}

// WithDangerousAuthorizer installs the remote review path in a worker context.
func WithDangerousAuthorizer(ctx context.Context, authorizer DangerousAuthorizer) context.Context {
	return context.WithValue(ctx, dangerousAuthorizerKey{}, authorizer)
}

// DangerousAuthorizerFromContext extracts an installed remote authorizer.
func DangerousAuthorizerFromContext(ctx context.Context) DangerousAuthorizer {
	authorizer, _ := ctx.Value(dangerousAuthorizerKey{}).(DangerousAuthorizer)
	return authorizer
}

// AuthorizeDangerous runs the local review and approval decision without
// executing the command. It is the orchestrator side of a worker callback and
// keeps the operator interaction in the process that owns the transport.
func AuthorizeDangerous(ctx context.Context, principal identity.Principal, req AuthorizationRequest) (Authorization, error) {
	reviewer := ReviewerFromContext(ctx)
	if reviewer == nil {
		return Authorization{}, errReviewUnavailable
	}
	switch reviewer.Review(ctx, req.Command) {
	case VerdictApprove:
		return Authorization{Allowed: true}, nil
	case VerdictDeny:
		return Authorization{}, errReviewDenied
	default:
		if !isInteractiveGateway(principal.Gateway) {
			return Authorization{}, errReviewNoTransport
		}
		meta := requestctx.MetadataFromContext(ctx)
		session := meta.SessionID
		if session == "" {
			session = meta.RequestID
		}
		decide := make(chan approvals.Decision, 1)
		pending := approvals.Pending{
			RequestID: meta.RequestID, Profile: principal.CanonicalUserID, SessionKey: session,
			Command: req.Command, Workdir: req.Workdir,
			Timeout: req.Timeout, Background: req.Background, Persist: req.Persist,
			Decide: decide,
		}
		if !approvals.Request(pending) {
			return Authorization{}, errApprovalPending
		}
		if notify := EscalationNotifyFromContext(ctx); notify != nil {
			notify(EscalationNotice{Reason: req.Reason, Command: req.Command})
		}
		timer := time.NewTimer(approvals.ApprovalWindow)
		defer timer.Stop()
		select {
		case decision := <-decide:
			if decision == approvals.DecisionApproved {
				return Authorization{Allowed: true}, nil
			}
			result := deniedText(req.Reason, false)
			return Authorization{Denial: &governance.Result{Content: result, Outcome: governance.OutcomeProductive}}, nil
		case <-timer.C:
			if notify := EscalationNotifyFromContext(ctx); notify != nil {
				notify(EscalationNotice{Reason: req.Reason, Expired: true})
			}
			result := deniedText(req.Reason, true)
			return Authorization{Denial: &governance.Result{Content: result, Outcome: governance.OutcomeProductive}}, nil
		case <-ctx.Done():
			return Authorization{}, ctx.Err()
		}
	}
}
