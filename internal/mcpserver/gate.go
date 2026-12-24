package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/forge"
)

type mutationSpec struct {
	action      string
	actionLabel string
	provider    string
	repository  string
	fields      []approval.Field
	branchWrite *branchWriteSpec
}

type branchWriteSpec struct {
	operation forge.BranchOperation
	ref       string
}

// runApproved submits one approval request, waits for a human decision, and
// executes the operation only when the decision is approval. A question is a
// rejection for execution purposes; the agent must submit a new request.
func runApproved[Out any](ctx context.Context, s *Service, spec mutationSpec, exec func(context.Context) (Out, error)) (Out, error) {
	var zero Out
	if !s.approvalEnabled || s.queue == nil {
		return zero, fmt.Errorf("mutation tools are disabled because approval is not configured")
	}
	providerLabel := spec.provider
	if s.registry != nil {
		if p, err := s.registry.Get(spec.provider); err == nil {
			providerLabel = p.Label()
		}
	}
	req := approval.Request{
		Action:        spec.action,
		ActionLabel:   spec.actionLabel,
		Provider:      spec.provider,
		ProviderLabel: providerLabel,
		Repository:    spec.repository,
		Fields:        append([]approval.Field(nil), spec.fields...),
	}
	if err := approval.ValidateRequest(req); err != nil {
		return zero, err
	}
	if spec.branchWrite != nil {
		p, err := s.providerRepo(spec.provider, spec.repository)
		if err != nil {
			return zero, err
		}
		repo, err := p.GetRepository(ctx, spec.repository)
		if err != nil {
			return zero, err
		}
		if err := forge.ValidateDirectBranchWrite(repo.DefaultBranch, spec.branchWrite.operation, spec.branchWrite.ref); err != nil {
			return zero, err
		}
	}
	pending, err := s.queue.Submit(req)
	if err != nil {
		switch {
		case errors.Is(err, approval.ErrBusy):
			return zero, fmt.Errorf("too many approval requests are already pending; try again later")
		case errors.Is(err, approval.ErrClosed):
			return zero, fmt.Errorf("approval queue is closed; the server is shutting down")
		default:
			return zero, err
		}
	}
	res := s.queue.Wait(ctx, pending)
	base := map[string]any{
		"id": pending.ID, "action": spec.action, "provider": spec.provider, "repository": spec.repository,
	}
	switch res.Kind {
	case approval.KindApproved:
		start := time.Now()
		out, execErr := exec(ctx)
		rec := map[string]any{
			"type": "action_result", "time": time.Now().UTC().Format(time.RFC3339Nano),
			"ok": execErr == nil, "duration_ms": time.Since(start).Milliseconds(),
		}
		for k, v := range base {
			rec[k] = v
		}
		if execErr != nil {
			rec["error"] = execErr.Error()
		}
		s.writeAudit(rec)
		return out, execErr
	case approval.KindDenied:
		return zero, fmt.Errorf("approval was denied by the approver; the operation was not executed")
	case approval.KindQuestion:
		return zero, fmt.Errorf("the approver asked a question instead of approving; the operation was NOT executed. Revise the request and call this tool again with the requested changes:\n\n%s", res.Question)
	case approval.KindTimeout:
		return zero, fmt.Errorf("approval timed out before a decision; the operation was not executed")
	case approval.KindCanceled:
		return zero, fmt.Errorf("approval request was canceled before a decision; the operation was not executed")
	default:
		return zero, fmt.Errorf("approval request ended with an unknown state; the operation was not executed")
	}
}

func (s *Service) writeAudit(v any) {
	if s.audit == nil {
		return
	}
	if err := s.audit.Log(v); err != nil {
		s.logger.Printf("audit log: %v", err)
	}
}
