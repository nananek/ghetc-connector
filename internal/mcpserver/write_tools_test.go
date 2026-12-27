package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/audit"
	"github.com/nananek/ghetc-connector/internal/forge"
)

func TestForkRepositoryValidationBeforeApproval(t *testing.T) {
	var httpCalls atomic.Int32
	var userCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/user" {
			userCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"login":"me"}`))
			return
		}
		httpCalls.Add(1)
		http.Error(w, `{"message":"unexpected"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()
	provider, err := forge.NewGitHub(forge.ClientConfig{
		Name: "github", BaseURL: srv.URL, Token: "tok", AllowedRepos: []string{"o/r", "dest/r", "dest/new", "me/new"},
	})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := forge.NewRegistry([]forge.Provider{provider})
	if err != nil {
		t.Fatal(err)
	}
	var dialogs atomic.Int32
	queue := approval.New(approval.Options{
		ApprovalTimeout: time.Minute,
		OnNewPending:    func(approval.Entry) { dialogs.Add(1) },
	})
	defer queue.Shutdown()
	svc := New(registry, queue, nil, true, log.New(io.Discard, "", 0))

	cases := []struct {
		name      string
		in        ForkRepositoryInput
		wantMsg   string
		wantError error
	}{
		{"unknown provider", ForkRepositoryInput{Provider: "missing", Repo: "o/r"}, "unknown provider", nil},
		{"invalid repo", ForkRepositoryInput{Provider: "github", Repo: "bad"}, "repo must be in owner/name form", nil},
		{"disallowed source", ForkRepositoryInput{Provider: "github", Repo: "other/repo"}, "", forge.ErrNotAllowed},
		{"invalid name", ForkRepositoryInput{Provider: "github", Repo: "o/r", Name: "bad name", Organization: "dest"}, "name is invalid", nil},
		{"invalid name traversal", ForkRepositoryInput{Provider: "github", Repo: "o/r", Name: "..", Organization: "dest"}, "name is invalid", nil},
		{"invalid organization", ForkRepositoryInput{Provider: "github", Repo: "o/r", Name: "new", Organization: "bad org"}, "organization is invalid", nil},
		{"disallowed destination", ForkRepositoryInput{Provider: "github", Repo: "o/r", Name: "other", Organization: "dest"}, "", forge.ErrNotAllowed},
		{"disallowed personal destination", ForkRepositoryInput{Provider: "github", Repo: "o/r", Name: "other"}, "", forge.ErrNotAllowed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.forkRepository(context.Background(), tc.in)
			if err == nil {
				t.Fatal("invalid fork input accepted")
			}
			if tc.wantError != nil {
				if !errors.Is(err, tc.wantError) {
					t.Fatalf("error = %v, want %v", err, tc.wantError)
				}
			}
			if tc.wantMsg != "" && !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error = %v, want containing %q", err, tc.wantMsg)
			}
		})
	}
	if dialogs.Load() != 0 || queue.PendingCount() != 0 {
		t.Fatalf("invalid fork created approval request (dialogs=%d pending=%d)", dialogs.Load(), queue.PendingCount())
	}
	if httpCalls.Load() != 0 {
		t.Fatalf("invalid fork reached unexpected forge HTTP %d times", httpCalls.Load())
	}
	if userCalls.Load() != 1 {
		t.Fatalf("GET /user calls = %d, want 1", userCalls.Load())
	}
}

func TestForkRepositoryRejectedWhenAuthenticatedUserLookupFails(t *testing.T) {
	var forkPosts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/user" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"forbidden token scope"}`))
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/repos/o/r/forks" {
			forkPosts.Add(1)
		}
		http.Error(w, `{"message":"unexpected"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()
	provider, err := forge.NewGitHub(forge.ClientConfig{
		Name: "github", BaseURL: srv.URL, Token: "secret-token", AllowedRepos: []string{"o/r", "me/new"},
	})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := forge.NewRegistry([]forge.Provider{provider})
	if err != nil {
		t.Fatal(err)
	}
	var dialogs atomic.Int32
	queue := approval.New(approval.Options{
		ApprovalTimeout: time.Minute,
		OnNewPending:    func(approval.Entry) { dialogs.Add(1) },
	})
	defer queue.Shutdown()
	svc := New(registry, queue, nil, true, log.New(io.Discard, "", 0))
	_, err = svc.forkRepository(context.Background(), ForkRepositoryInput{
		Provider: "github", Repo: "o/r", Name: "new",
	})
	if err == nil || !strings.Contains(err.Error(), "resolve authenticated user") || !strings.Contains(err.Error(), "forbidden token scope") {
		t.Fatalf("error = %v", err)
	}
	var apiErr *forge.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden || apiErr.Path != "/user" {
		t.Fatalf("error = %#v / %v, want wrapped APIError for GET /user", apiErr, err)
	}
	if strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("error leaked token: %v", err)
	}
	if dialogs.Load() != 0 || queue.PendingCount() != 0 {
		t.Fatalf("lookup failure created approval request (dialogs=%d pending=%d)", dialogs.Load(), queue.PendingCount())
	}
	if forkPosts.Load() != 0 {
		t.Fatalf("lookup failure called fork API %d times", forkPosts.Load())
	}
}

func TestForkRepositoryPersonalWithAllowedRepos(t *testing.T) {
	var mu sync.Mutex
	var body map[string]any
	var userCalls, forkCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /user":
			mu.Lock()
			userCalls++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"login":"me"}`))
		case "POST /repos/o/r/forks":
			var captured map[string]any
			if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
				t.Errorf("decode fork body: %v", err)
			}
			mu.Lock()
			forkCalls++
			body = captured
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 6, "full_name": "me/new", "name": "new", "owner": map[string]any{"login": "me"},
				"fork": true, "default_branch": "main", "html_url": "https://forge/me/new",
			})
		default:
			t.Errorf("unexpected forge request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	provider, err := forge.NewGitHub(forge.ClientConfig{
		Name: "github", BaseURL: srv.URL, Token: "tok", AllowedRepos: []string{"o/r", "me/new"},
	})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := forge.NewRegistry([]forge.Provider{provider})
	if err != nil {
		t.Fatal(err)
	}
	var seen approval.Request
	var queue *approval.Queue
	queue = approval.New(approval.Options{
		ApprovalTimeout: time.Minute,
		OnNewPending: func(e approval.Entry) {
			seen = e.Request
			if err := queue.Decide(e.ID, approval.DecisionApprove, "", "tester"); err != nil {
				t.Errorf("auto approve: %v", err)
			}
		},
	})
	defer queue.Shutdown()
	svc := New(registry, queue, nil, true, log.New(io.Discard, "", 0))
	out, err := svc.forkRepository(context.Background(), ForkRepositoryInput{
		Provider: "github", Repo: "o/r", Name: "new",
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Repository.FullName != "me/new" || out.Repository.Provider != "github" {
		t.Fatalf("fork result = %+v", out.Repository)
	}
	mu.Lock()
	captured := body
	gotUserCalls := userCalls
	gotForkCalls := forkCalls
	mu.Unlock()
	if gotUserCalls != 1 || gotForkCalls != 1 {
		t.Fatalf("GET /user calls = %d, fork calls = %d, want 1 and 1", gotUserCalls, gotForkCalls)
	}
	if len(captured) != 1 || captured["name"] != "new" {
		t.Fatalf("personal fork body = %#v, want only name", captured)
	}
	fieldValues := map[string]string{}
	for _, f := range seen.Fields {
		fieldValues[f.Name] = f.Value
	}
	if fieldValues["フォーク先 organization"] != "me" || fieldValues["フォーク先 name"] != "new" {
		t.Fatalf("approval fields = %+v", seen.Fields)
	}
}

func TestForkRepositoryApprovalFlowAndAudit(t *testing.T) {
	var mu sync.Mutex
	forkPosts := 0
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/o/r/forks" {
			t.Errorf("unexpected forge request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer forge-secret-token" {
			t.Errorf("Authorization = %q", got)
			http.Error(w, `{"message":"bad token"}`, http.StatusUnauthorized)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode fork body: %v", err)
		}
		mu.Lock()
		forkPosts++
		lastBody = body
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 99, "full_name": "dest/new", "name": "new", "owner": map[string]any{"login": "dest"},
			"fork": true, "default_branch": "main", "html_url": "https://forge/dest/new",
		})
	}))
	defer srv.Close()

	provider, err := forge.NewGitHub(forge.ClientConfig{
		Name: "github", BaseURL: srv.URL, Token: "forge-secret-token", AllowedRepos: []string{"o/r", "dest/new"},
	})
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

	base := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	var now atomic.Int64
	now.Store(base.UnixNano())
	pendingCh := make(chan approval.Entry, 10)
	queue := approval.New(approval.Options{
		MaxPending:      8,
		ApprovalTimeout: time.Minute,
		Audit:           auditLog,
		Now:             func() time.Time { return time.Unix(0, now.Load()).UTC() },
		OnNewPending:    func(e approval.Entry) { pendingCh <- e },
	})
	defer queue.Shutdown()
	svc := New(registry, queue, auditLog, true, log.New(io.Discard, "", 0))

	type result struct {
		out ForkRepositoryOutput
		err error
	}
	start := func(ctx context.Context) <-chan result {
		ch := make(chan result, 1)
		go func() {
			out, err := svc.forkRepository(ctx, ForkRepositoryInput{
				Provider: "github", Repo: "o/r", Name: "new", Organization: "dest",
			})
			ch <- result{out: out, err: err}
		}()
		return ch
	}
	waitEntry := func() approval.Entry {
		t.Helper()
		select {
		case e := <-pendingCh:
			return e
		case <-time.After(2 * time.Second):
			t.Fatal("approval request was not created")
			return approval.Entry{}
		}
	}
	countPosts := func() int {
		mu.Lock()
		defer mu.Unlock()
		return forkPosts
	}

	// Approve: no write before the decision, exactly one write afterwards.
	beforePosts := countPosts()
	approvedCh := start(context.Background())
	entry := waitEntry()
	if got := countPosts(); got != beforePosts {
		t.Fatalf("forge write before approval: %d -> %d", beforePosts, got)
	}
	if entry.Request.Action != "repository.fork" || entry.Request.ActionLabel == "" ||
		entry.Request.Provider != "github" || entry.Request.Repository != "o/r" {
		t.Fatalf("approval request = %+v", entry.Request)
	}
	fieldValues := map[string]string{}
	for _, f := range entry.Request.Fields {
		fieldValues[f.Name] = f.Value
	}
	if fieldValues["フォーク元リポジトリ"] != "o/r" || fieldValues["フォーク先 organization"] != "dest" || fieldValues["フォーク先 name"] != "new" {
		t.Fatalf("approval fields = %+v", entry.Request.Fields)
	}
	if err := queue.Decide(entry.ID, approval.DecisionApprove, "", "approver-1"); err != nil {
		t.Fatal(err)
	}
	res := <-approvedCh
	if res.err != nil {
		t.Fatalf("approved fork failed: %v", res.err)
	}
	if res.out.Repository.Provider != "github" || res.out.Repository.FullName != "dest/new" ||
		res.out.Repository.HTMLURL != "https://forge/dest/new" || res.out.Repository.DefaultBranch != "main" {
		t.Fatalf("fork result = %+v", res.out.Repository)
	}
	if got := countPosts(); got != beforePosts+1 {
		t.Fatalf("forge POST count after approval = %d, want %d", got, beforePosts+1)
	}
	mu.Lock()
	body := lastBody
	mu.Unlock()
	if len(body) != 2 || body["name"] != "new" || body["organization"] != "dest" {
		t.Fatalf("fork request body = %#v", body)
	}

	// Deny: nothing is executed.
	beforePosts = countPosts()
	deniedCh := start(context.Background())
	entry = waitEntry()
	if err := queue.Decide(entry.ID, approval.DecisionDeny, "", "approver-1"); err != nil {
		t.Fatal(err)
	}
	res = <-deniedCh
	if res.err == nil || !strings.Contains(res.err.Error(), "denied") {
		t.Fatalf("denied fork error = %v", res.err)
	}
	if got := countPosts(); got != beforePosts {
		t.Fatalf("forge POST count after denial = %d, want %d", got, beforePosts)
	}

	// Question: nothing is executed and the question is returned.
	questionCh := start(context.Background())
	entry = waitEntry()
	if err := queue.Decide(entry.ID, approval.DecisionQuestion, "どの organization ですか", "approver-1"); err != nil {
		t.Fatal(err)
	}
	res = <-questionCh
	if res.err == nil || !strings.Contains(res.err.Error(), "NOT executed") || !strings.Contains(res.err.Error(), "どの organization ですか") {
		t.Fatalf("question fork error = %v", res.err)
	}
	if got := countPosts(); got != beforePosts {
		t.Fatalf("forge POST count after question = %d, want %d", got, beforePosts)
	}

	// Timeout: nothing is executed.
	timeoutCh := start(context.Background())
	entry = waitEntry()
	now.Store(now.Load() + int64(2*time.Minute))
	queue.Expire()
	res = <-timeoutCh
	if res.err == nil || !strings.Contains(res.err.Error(), "timed out") {
		t.Fatalf("timeout fork error = %v", res.err)
	}
	if got := countPosts(); got != beforePosts {
		t.Fatalf("forge POST count after timeout = %d, want %d", got, beforePosts)
	}

	// Cancel: nothing is executed.
	ctx, cancel := context.WithCancel(context.Background())
	cancelCh := start(ctx)
	entry = waitEntry()
	cancel()
	res = <-cancelCh
	if res.err == nil || !strings.Contains(res.err.Error(), "canceled") {
		t.Fatalf("canceled fork error = %v", res.err)
	}
	if got := countPosts(); got != beforePosts {
		t.Fatalf("forge POST count after cancel = %d, want %d", got, beforePosts)
	}

	data, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	auditText := string(data)
	for _, want := range []string{
		`"type":"approval_request"`, `"action":"repository.fork"`,
		`"type":"approval_resolved"`, `"kind":"approved"`, `"kind":"denied"`,
		`"kind":"question"`, `"kind":"timeout"`, `"kind":"canceled"`,
		`"type":"action_result"`, `"ok":true`,
		"フォーク元リポジトリ", "フォーク先 organization", "dest", "new",
	} {
		if !strings.Contains(auditText, want) {
			t.Errorf("audit log missing %q:\n%s", want, auditText)
		}
	}
	if strings.Count(auditText, `"type":"action_result"`) != 1 {
		t.Errorf("audit log action_result count = %d, want 1", strings.Count(auditText, `"type":"action_result"`))
	}
	if strings.Contains(auditText, "forge-secret-token") {
		t.Error("audit log leaked forge token")
	}
}

func TestForkRepositoryDefaultsWhenAllowedReposUnrestricted(t *testing.T) {
	var mu sync.Mutex
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var captured map[string]any
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			t.Errorf("decode fork body: %v", err)
		}
		mu.Lock()
		body = captured
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 5, "full_name": "me/r", "name": "r", "owner": map[string]any{"login": "me"},
			"fork": true, "default_branch": "main", "html_url": "https://forge/me/r",
		})
	}))
	defer srv.Close()

	provider, err := forge.NewGitHub(forge.ClientConfig{Name: "github", BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := forge.NewRegistry([]forge.Provider{provider})
	if err != nil {
		t.Fatal(err)
	}
	var seen approval.Request
	var queue *approval.Queue
	queue = approval.New(approval.Options{
		ApprovalTimeout: time.Minute,
		OnNewPending: func(e approval.Entry) {
			seen = e.Request
			if err := queue.Decide(e.ID, approval.DecisionApprove, "", "tester"); err != nil {
				t.Errorf("auto approve: %v", err)
			}
		},
	})
	defer queue.Shutdown()
	svc := New(registry, queue, nil, true, log.New(io.Discard, "", 0))
	out, err := svc.forkRepository(context.Background(), ForkRepositoryInput{
		Provider: "github", Repo: "o/r", Name: "  ", Organization: "  ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Repository.FullName != "me/r" || out.Repository.Provider != "github" {
		t.Fatalf("fork result = %+v", out.Repository)
	}
	mu.Lock()
	captured := body
	mu.Unlock()
	if len(captured) != 0 {
		t.Fatalf("empty optional fields sent body = %#v, want {}", captured)
	}
	fieldValues := map[string]string{}
	for _, f := range seen.Fields {
		fieldValues[f.Name] = f.Value
	}
	if fieldValues["フォーク先 organization"] != "認証ユーザー" || fieldValues["フォーク先 name"] != "r" {
		t.Fatalf("approval fields = %+v", seen.Fields)
	}
}
