package httpserver_test

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/audit"
	"github.com/nananek/ghetc-connector/internal/forge"
	"github.com/nananek/ghetc-connector/internal/httpserver"
	"github.com/nananek/ghetc-connector/internal/mcpserver"
	"github.com/nananek/ghetc-connector/internal/mcptoken"
)

type authTransport struct {
	token string
	host  string
	base  http.RoundTripper
}

func (a authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	if a.token != "" {
		clone.Header.Set("Authorization", "Bearer "+a.token)
	}
	if a.host != "" {
		clone.Host = a.host
	}
	base := a.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

type forgeRecorder struct {
	mu       sync.Mutex
	posts    int
	comments int
	lastBody map[string]any
}

func (f *forgeRecorder) postCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.posts
}

func (f *forgeRecorder) commentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.comments
}

func newFakeForge(t *testing.T) (*httptest.Server, *forgeRecorder) {
	t.Helper()
	rec := &forgeRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer forge-secret-token" {
			t.Errorf("forge auth header = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/o/r/issues":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"number": 1, "title": "existing issue", "state": "open", "user": map[string]any{"login": "alice"}, "html_url": "https://forge/o/r/issues/1"}})
		case "GET /repos/o/r/issues/1":
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 1, "title": "existing issue", "state": "open", "user": map[string]any{"login": "alice"}, "html_url": "https://forge/o/r/issues/1"})
		case "POST /repos/o/r/issues":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			rec.mu.Lock()
			rec.posts++
			rec.lastBody = body
			rec.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 10, "title": body["title"], "body": body["body"], "state": "open", "html_url": "https://forge/o/r/issues/10"})
		case "POST /repos/o/r/issues/1/comments":
			rec.mu.Lock()
			rec.comments++
			rec.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 77, "body": "comment", "html_url": "https://forge/o/r/issues/1#comment-77"})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "unexpected route " + r.Method + " " + r.URL.Path})
		}
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

type approvalDriver struct {
	mu       sync.Mutex
	mode     approval.Decision
	question string
	seen     []approval.Request
}

func (d *approvalDriver) set(decision approval.Decision) {
	d.mu.Lock()
	d.mode = decision
	d.mu.Unlock()
}

func (d *approvalDriver) get() (approval.Decision, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.mode, d.question
}

func toolText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	if b.Len() == 0 && res.StructuredContent != nil {
		data, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	return b.String()
}

func TestMCPHTTPApprovalIntegration(t *testing.T) {
	forgeSrv, rec := newFakeForge(t)
	provider, err := forge.NewGitHub(forge.ClientConfig{Name: "github", BaseURL: forgeSrv.URL, Token: "forge-secret-token", AllowedRepos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := forge.NewRegistry([]forge.Provider{provider})
	if err != nil {
		t.Fatal(err)
	}

	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	auditLog, err := audit.Open(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	defer auditLog.Close()

	driver := &approvalDriver{mode: approval.DecisionApprove, question: "本文にテスト手順を追加してください"}
	pendingCh := make(chan approval.Entry, 10)
	stopDriver := make(chan struct{})
	queue := approval.New(approval.Options{
		MaxPending:      8,
		ApprovalTimeout: 20 * time.Second,
		Audit:           auditLog,
		OnNewPending: func(e approval.Entry) {
			pendingCh <- e
		},
	})
	defer queue.Shutdown()
	go func() {
		for {
			select {
			case <-stopDriver:
				return
			case e := <-pendingCh:
				driver.mu.Lock()
				driver.seen = append(driver.seen, e.Request)
				decision := driver.mode
				question := driver.question
				driver.mu.Unlock()
				if decision == approval.DecisionQuestion {
					_ = queue.Decide(e.ID, decision, question, "approver-1")
				} else {
					_ = queue.Decide(e.ID, decision, "", "approver-1")
				}
			}
		}
	}()
	defer close(stopDriver)

	svc := mcpserver.New(registry, queue, auditLog, true, log.New(io.Discard, "", 0))
	mcpServer := svc.NewServer("test")
	tokenStore, err := mcptoken.Open(filepath.Join(t.TempDir(), "mcp_tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	testBearer, _, err := tokenStore.Issue("integration test")
	if err != nil {
		t.Fatal(err)
	}
	handler := httpserver.New(mcpServer, tokenStore, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Second)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	// HTTP authentication checks before opening an MCP session.
	unauthResp, err := http.Get(ts.URL + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /mcp status = %d", unauthResp.StatusCode)
	}
	badReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader("{}"))
	badReq.Header.Set("Authorization", "Bearer wrong")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong bearer /mcp status = %d", badResp.StatusCode)
	}
	healthResp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d", healthResp.StatusCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	httpClient := &http.Client{Transport: authTransport{token: testBearer}}
	transport := &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: httpClient, DisableStandaloneSSE: true}
	client := mcp.NewClient(&mcp.Implementation{Name: "integration-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()

	toolsRes, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(toolsRes.Tools) != 26 {
		names := make([]string, 0, len(toolsRes.Tools))
		for _, tool := range toolsRes.Tools {
			names = append(names, tool.Name)
		}
		t.Fatalf("tool count = %d, want 26: %v", len(toolsRes.Tools), names)
	}
	readTools := 0
	for _, tool := range toolsRes.Tools {
		if tool.Annotations == nil {
			t.Fatalf("tool %s has no annotations", tool.Name)
		}
		if tool.Annotations.ReadOnlyHint {
			readTools++
		}
	}
	if readTools != 16 {
		t.Fatalf("read-only tools = %d, want 16", readTools)
	}

	// Read-only call: no approval request is created.
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list_issues", Arguments: map[string]any{"provider": "github", "repo": "o/r"}})
	if err != nil {
		t.Fatalf("list_issues: %v", err)
	}
	if res.IsError {
		t.Fatalf("list_issues error: %s", toolText(t, res))
	}
	if text := toolText(t, res); !strings.Contains(text, "existing issue") {
		t.Fatalf("list_issues result = %s", text)
	}
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "get_git_remote_url", Arguments: map[string]any{"provider": "github", "repo": "o/r"}})
	if err != nil {
		t.Fatalf("get_git_remote_url: %v", err)
	}
	if res.IsError {
		t.Fatalf("get_git_remote_url error: %s", toolText(t, res))
	}
	wantRemote := "https://" + strings.TrimPrefix(ts.URL, "http://") + "/git/github/o/r.git"
	if text := toolText(t, res); !strings.Contains(text, wantRemote) {
		t.Fatalf("get_git_remote_url result = %s, want %s", text, wantRemote)
	}
	if len(pendingCh) != 0 || queue.PendingCount() != 0 {
		t.Fatal("read-only tool created an approval request")
	}

	// Approved mutation executes exactly once after approval, with the exact arguments shown on the card.
	driver.set(approval.DecisionApprove)
	createArgs := map[string]any{"provider": "github", "repo": "o/r", "title": "new issue", "body": "details", "labels": []string{"bug"}}
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "create_issue", Arguments: createArgs})
	if err != nil {
		t.Fatalf("create_issue (approved): %v", err)
	}
	if res.IsError {
		t.Fatalf("approved create_issue failed: %s", toolText(t, res))
	}
	if text := toolText(t, res); !strings.Contains(text, "new issue") || !strings.Contains(text, "10") {
		t.Fatalf("create_issue result = %s", text)
	}
	if rec.postCount() != 1 {
		t.Fatalf("forge POST count = %d, want 1", rec.postCount())
	}
	driver.mu.Lock()
	seen := append([]approval.Request(nil), driver.seen...)
	driver.mu.Unlock()
	if len(seen) != 1 || seen[0].Action != "issue.create" || seen[0].Provider != "github" || seen[0].Repository != "o/r" {
		t.Fatalf("seen approval requests = %+v", seen)
	}
	var sawTitle, sawBody, sawLabels bool
	for _, f := range seen[0].Fields {
		switch f.Name {
		case "タイトル":
			sawTitle = f.Value == "new issue"
		case "本文":
			sawBody = f.Value == "details"
		case "ラベル":
			sawLabels = f.Value == "bug"
		}
	}
	if !sawTitle || !sawBody || !sawLabels {
		t.Fatalf("approval card fields = %+v", seen[0].Fields)
	}

	// Question: nothing executes, and the agent receives the rework instruction.
	driver.set(approval.DecisionQuestion)
	postsBefore := rec.postCount()
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "create_issue", Arguments: createArgs})
	if err != nil {
		t.Fatalf("create_issue (question) RPC error: %v", err)
	}
	if !res.IsError {
		t.Fatal("question must be returned as a tool error")
	}
	if text := toolText(t, res); !strings.Contains(text, "テスト手順") || !strings.Contains(text, "NOT executed") {
		t.Fatalf("question result = %s", text)
	}
	if rec.postCount() != postsBefore {
		t.Fatal("forge was mutated after a question")
	}

	// Revising and calling again creates a new approval request; after approval it executes.
	driver.set(approval.DecisionApprove)
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "create_issue", Arguments: map[string]any{"provider": "github", "repo": "o/r", "title": "new issue", "body": "details + test steps"}})
	if err != nil {
		t.Fatalf("create_issue (revised): %v", err)
	}
	if res.IsError {
		t.Fatalf("revised create_issue failed: %s", toolText(t, res))
	}
	if rec.postCount() != postsBefore+1 {
		t.Fatalf("revised call POST count = %d, want %d", rec.postCount(), postsBefore+1)
	}

	// Denial: nothing executes.
	driver.set(approval.DecisionDeny)
	postsBefore = rec.postCount()
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "add_comment", Arguments: map[string]any{"provider": "github", "repo": "o/r", "number": 1, "body": "hello"}})
	if err != nil {
		t.Fatalf("add_comment (denied) RPC error: %v", err)
	}
	if !res.IsError || !strings.Contains(toolText(t, res), "denied") {
		t.Fatalf("deny result = %+v / %s", res, toolText(t, res))
	}
	if rec.commentCount() != 0 {
		t.Fatal("forge was mutated after denial")
	}

	// Disallowed repository is rejected before any approval card is created.
	pendingBefore := len(pendingCh)
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "create_issue", Arguments: map[string]any{"provider": "github", "repo": "other/repo", "title": "x"}})
	if err != nil {
		t.Fatalf("disallowed repo RPC error: %v", err)
	}
	if !res.IsError {
		t.Fatal("disallowed repo call succeeded")
	}
	if len(pendingCh) != pendingBefore {
		t.Fatal("disallowed repo created an approval request")
	}

	data, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	auditText := string(data)
	for _, want := range []string{"approval_request", "approval_resolved", "action_result", `"ok":true`, "テスト手順"} {
		if !strings.Contains(auditText, want) {
			t.Errorf("audit log missing %q", want)
		}
	}
	for _, secret := range []string{"forge-secret-token", testBearer} {
		if strings.Contains(auditText, secret) {
			t.Errorf("audit log leaked secret %q", secret)
		}
	}
}

func TestMCPHTTPGetGitRemoteURLUsesPublicURL(t *testing.T) {
	provider, err := forge.NewGitHub(forge.ClientConfig{Name: "github", BaseURL: "https://api.github.com", Token: "tok", AllowedRepos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := forge.NewRegistry([]forge.Provider{provider})
	if err != nil {
		t.Fatal(err)
	}
	svc := mcpserver.New(registry, nil, nil, false, log.New(io.Discard, "", 0), mcpserver.WithPublicURL("https://ghetc.example.com/"))
	server := svc.NewServer("test")
	tokenStore, err := mcptoken.Open(filepath.Join(t.TempDir(), "mcp_tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	testBearer, _, err := tokenStore.Issue("integration test")
	if err != nil {
		t.Fatal(err)
	}
	handler := httpserver.New(server, tokenStore, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Second)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	httpClient := &http.Client{Transport: authTransport{token: testBearer, host: "localhost"}}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: httpClient, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_git_remote_url", Arguments: map[string]any{"provider": "github", "repo": "o/r"}})
	if err != nil {
		t.Fatalf("get_git_remote_url: %v", err)
	}
	if res.IsError {
		t.Fatalf("get_git_remote_url error: %s", toolText(t, res))
	}
	want := "https://ghetc.example.com/git/github/o/r.git"
	if text := toolText(t, res); !strings.Contains(text, want) {
		t.Fatalf("get_git_remote_url result = %s, want %s", text, want)
	}
	if text := toolText(t, res); strings.Contains(text, "localhost") {
		t.Fatalf("get_git_remote_url result leaked request host: %s", text)
	}
}

func TestMCPToolsOmittedWhenApprovalDisabled(t *testing.T) {
	provider, err := forge.NewGitHub(forge.ClientConfig{Name: "github", BaseURL: "https://api.github.com", Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	registry, _ := forge.NewRegistry([]forge.Provider{provider})
	svc := mcpserver.New(registry, nil, nil, false, log.New(io.Discard, "", 0))
	server := svc.NewServer("test")
	tokenStore, err := mcptoken.Open(filepath.Join(t.TempDir(), "mcp_tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	testBearer, _, err := tokenStore.Issue("integration test")
	if err != nil {
		t.Fatal(err)
	}
	handler := httpserver.New(server, tokenStore, nil, nil, time.Second)
	ts := httptest.NewServer(handler)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: &http.Client{Transport: authTransport{token: testBearer}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	res, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 16 {
		t.Fatalf("tool count without approval = %d, want 16", len(res.Tools))
	}
	for _, tool := range res.Tools {
		switch tool.Name {
		case "create_issue", "add_comment", "merge_pull_request", "create_release":
			t.Fatalf("mutation tool %s registered without approval", tool.Name)
		}
	}
}
