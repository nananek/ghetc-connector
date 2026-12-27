// Package mcpserver registers the MCP tools exposed by ghetc-connector. Read
// tools call the forge provider directly. Mutation tools go through the
// Discord approval queue before anything is sent to the forge.
package mcpserver

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/audit"
	"github.com/nananek/ghetc-connector/internal/forge"
)

const serverInstructions = `ghetc-connector exposes GitHub and Gitea operations.

Read-only tools (list/get) run immediately without approval.

Mutation tools (create/update/comment/review/merge/fork/workflow dispatch/rerun/cancel) require human approval. Each call blocks until the approver chooses approve, reject, or ask a question in Discord or the Web approval console. Nothing is sent to GitHub or Gitea before approval.

If the approver asks a question or gives rework instructions, the operation was NOT executed. Read the returned question, revise the arguments (or explain the change in the new request), and call the mutation tool again; that creates a new approval card. Never treat a question as approval. If approval is denied, timed out, or canceled, do not execute the operation by another route.`

type Service struct {
	registry        *forge.Registry
	queue           *approval.Queue
	audit           *audit.Logger
	approvalEnabled bool
	logger          *log.Logger
	publicURL       string
}

type Option func(*Service)

// WithPublicURL sets the externally reachable base URL used for git remote URLs.
func WithPublicURL(rawURL string) Option {
	return func(s *Service) {
		s.publicURL = strings.TrimRight(strings.TrimSpace(rawURL), "/")
	}
}

func New(registry *forge.Registry, queue *approval.Queue, auditLog *audit.Logger, approvalEnabled bool, logger *log.Logger, opts ...Option) *Service {
	if logger == nil {
		logger = log.New(discardWriter{}, "", 0)
	}
	s := &Service{
		registry:        registry,
		queue:           queue,
		audit:           auditLog,
		approvalEnabled: approvalEnabled,
		logger:          logger,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

// NewServer constructs an MCP server with all enabled tools registered.
func (s *Service) NewServer(version string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "ghetc-connector",
		Title:   "ghetc-connector",
		Version: version,
	}, &mcp.ServerOptions{Instructions: serverInstructions})
	s.registerReadTools(server)
	if s.approvalEnabled && s.queue != nil {
		s.registerMutationTools(server)
	}
	return server
}

func boolPtr(v bool) *bool { return &v }

func addRead[In, Out any](server *mcp.Server, name, title, description string, fn func(context.Context, In) (Out, error)) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        name,
		Title:       title,
		Description: description,
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:  true,
			OpenWorldHint: boolPtr(true),
		},
	}, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		out, err := fn(withRequestHeaders(ctx, req), in)
		return nil, out, err
	})
}

func addMutation[In, Out any](server *mcp.Server, name, title, description string, fn func(context.Context, In) (Out, error)) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        name,
		Title:       title,
		Description: description,
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    false,
			DestructiveHint: boolPtr(true),
			OpenWorldHint:   boolPtr(true),
		},
	}, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		out, err := fn(withRequestHeaders(ctx, req), in)
		return nil, out, err
	})
}

func (s *Service) providerRepo(providerName, repo string) (forge.Provider, error) {
	p, err := s.registry.Get(providerName)
	if err != nil {
		return nil, err
	}
	if err := p.CheckRepo(repo); err != nil {
		return nil, err
	}
	return p, nil
}

func validatePaging(page, limit int) error {
	if page < 0 {
		return fmt.Errorf("page must be 1 or greater")
	}
	if limit < 0 || limit > forge.MaxPageSize {
		return fmt.Errorf("limit must be between 1 and %d", forge.MaxPageSize)
	}
	return nil
}

func validatePositiveID(field string, v int64) error {
	if v <= 0 {
		return fmt.Errorf("%s must be a positive integer", field)
	}
	return nil
}

func normalizeState(state string) (string, error) {
	state = strings.ToLower(strings.TrimSpace(state))
	if state == "" {
		return "open", nil
	}
	switch state {
	case "open", "closed", "all":
		return state, nil
	default:
		return "", fmt.Errorf("state must be open, closed, or all")
	}
}

func cleanOptional(value string) string { return strings.TrimSpace(value) }
