package gitproxy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/audit"
	"github.com/nananek/ghetc-connector/internal/forge"
)

type testTokens map[string]bool

func (t testTokens) Valid(token string) bool { return t[token] }

type capturedRequest struct {
	Method   string
	Path     string
	RawQuery string
	Header   http.Header
	Body     []byte
}

type captureServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []capturedRequest
	respond  func(w http.ResponseWriter, r *http.Request, body []byte)
}

func newCaptureServer(t *testing.T, respond func(w http.ResponseWriter, r *http.Request, body []byte)) *captureServer {
	t.Helper()
	cs := &captureServer{respond: respond}
	cs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		cs.mu.Lock()
		cs.requests = append(cs.requests, capturedRequest{
			Method: r.Method, Path: r.URL.Path, RawQuery: r.URL.RawQuery, Header: r.Header.Clone(), Body: body,
		})
		cs.mu.Unlock()
		cs.respond(w, r, body)
	}))
	t.Cleanup(cs.Close)
	return cs
}

func (cs *captureServer) snapshot() []capturedRequest {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	out := make([]capturedRequest, len(cs.requests))
	copy(out, cs.requests)
	return out
}

func (cs *captureServer) count() int {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return len(cs.requests)
}

func newTestRegistry(t *testing.T, kind, gitURL, apiURL, providerToken string, allowed []string) *forge.Registry {
	t.Helper()
	cfg := forge.ClientConfig{
		Name: kind, Kind: kind, URL: gitURL, BaseURL: apiURL, Token: providerToken, AllowedRepos: allowed,
	}
	var p forge.Provider
	var err error
	if kind == "github" {
		p, err = forge.NewGitHub(cfg)
	} else {
		p, err = forge.NewGitea(cfg)
	}
	if err != nil {
		t.Fatal(err)
	}
	registry, err := forge.NewRegistry([]forge.Provider{p})
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func TestParsePath(t *testing.T) {
	valid := []struct {
		path string
		want Endpoint
	}{
		{
			"/git/github/o/r.git/info/refs",
			Endpoint{Provider: "github", Owner: "o", Repo: "r", RepoPath: "o/r", Action: ActionInfoRefs},
		},
		{
			"/git/gitea/owner/repo.name.git/git-upload-pack",
			Endpoint{Provider: "gitea", Owner: "owner", Repo: "repo.name", RepoPath: "owner/repo.name", Action: ActionUploadPack},
		},
		{
			"/git/github/o/r.git/git-receive-pack",
			Endpoint{Provider: "github", Owner: "o", Repo: "r", RepoPath: "o/r", Action: ActionReceivePack},
		},
	}
	for _, tc := range valid {
		got, err := ParsePath(tc.path)
		if err != nil {
			t.Errorf("ParsePath(%q): %v", tc.path, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParsePath(%q) = %+v, want %+v", tc.path, got, tc.want)
		}
	}
	invalid := []string{
		"/git/github/o/r/info/refs",
		"/git/github/o/r.git",
		"/git/github/o/r.git/other",
		"/git/github/o/r.git/info/refs/extra",
		"/git/GitHub/o/r.git/info/refs",
		"/git/github/o/../r.git/info/refs",
		"/git/github/o/r.git//info/refs",
		"/other/github/o/r.git/info/refs",
		"/git/github/o/r.git.git/info/refs/extra",
	}
	for _, path := range invalid {
		if got, err := ParsePath(path); err == nil {
			t.Errorf("ParsePath(%q) accepted: %+v", path, got)
		}
	}
}

func TestGitProxyAuthenticationAndAllowedRepos(t *testing.T) {
	upstream := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
		_, _ = w.Write([]byte("ok"))
	})
	registry := newTestRegistry(t, "github", upstream.URL, upstream.URL, "provider-secret-token", []string{"o/r"})
	const clientToken = "client-mcp-token"
	handler := New(Config{Registry: registry, Tokens: testTokens{clientToken: true}})

	makeReq := func(auth string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "http://proxy/git/github/o/r.git/info/refs?service=git-upload-pack", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		return req
	}
	for _, auth := range []string{
		"",
		"Bearer wrong-token",
		"Basic " + base64.StdEncoding.EncodeToString([]byte("user:wrong-token")),
		"Basic not-base64",
		"Token " + clientToken,
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, makeReq(auth))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("auth %q status = %d, want 401", auth, rec.Code)
		}
		if !strings.Contains(rec.Header().Get("WWW-Authenticate"), "Basic") {
			t.Errorf("auth %q missing Basic challenge: %q", auth, rec.Header().Get("WWW-Authenticate"))
		}
	}
	if upstream.count() != 0 {
		t.Fatalf("unauthorized requests reached upstream: %d", upstream.count())
	}
	for _, auth := range []string{
		"Bearer " + clientToken,
		"Basic " + base64.StdEncoding.EncodeToString([]byte("any-user:"+clientToken)),
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, makeReq(auth))
		if rec.Code != http.StatusOK {
			t.Fatalf("valid auth %q status = %d body=%s", auth, rec.Code, rec.Body.String())
		}
	}
	if upstream.count() != 2 {
		t.Fatalf("authorized requests upstream count = %d, want 2", upstream.count())
	}

	authHeader := "Bearer " + clientToken
	cases := []struct {
		name string
		path string
		want int
	}{
		{"disallowed repo", "/git/github/other/repo.git/info/refs?service=git-upload-pack", http.StatusForbidden},
		{"unknown provider", "/git/missing/o/r.git/info/refs?service=git-upload-pack", http.StatusNotFound},
		{"bad repo path", "/git/github/o/../r.git/info/refs?service=git-upload-pack", http.StatusBadRequest},
		{"missing git suffix", "/git/github/o/r/info/refs?service=git-upload-pack", http.StatusBadRequest},
		{"unsupported service", "/git/github/o/r.git/info/refs?service=git-upload-archive", http.StatusBadRequest},
		{"wrong info/refs method", "/git/github/o/r.git/info/refs?service=git-upload-pack", http.StatusMethodNotAllowed},
	}
	for i, tc := range cases {
		method := http.MethodGet
		if tc.name == "wrong info/refs method" {
			method = http.MethodPost
		}
		req := httptest.NewRequest(method, "http://proxy"+tc.path, nil)
		req.Header.Set("Authorization", authHeader)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("case %d %s status = %d, want %d body=%s", i, tc.name, rec.Code, tc.want, rec.Body.String())
		}
	}
	if upstream.count() != 2 {
		t.Fatalf("rejected path requests reached upstream: %d", upstream.count())
	}
}

func TestGitProxyReadTransparency(t *testing.T) {
	const providerToken = "provider-secret-token"
	const clientToken = "client-secret-token"
	upstream := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/x-git-result")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Upstream", "yes")
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("post-response"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("get-response"))
	})
	registry := newTestRegistry(t, "github", upstream.URL, upstream.URL, providerToken, []string{"o/r"})
	handler := New(Config{Registry: registry, Tokens: testTokens{clientToken: true}})

	req := httptest.NewRequest(http.MethodGet, "http://proxy/git/github/o/r.git/info/refs?service=git-upload-pack&extra=1", nil)
	req.Header.Set("Authorization", "Bearer "+clientToken)
	req.Header.Set("Git-Protocol", "version=2")
	req.Header.Set("User-Agent", "git/2.47.0")
	req.Header.Set("X-Trace", "trace-1")
	req.Header.Set("Cookie", "session=secret")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "get-response" {
		t.Fatalf("GET response status=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Upstream") != "yes" || rec.Header().Get("Content-Type") != "application/x-git-result" {
		t.Fatalf("GET response headers = %v", rec.Header())
	}
	requests := upstream.snapshot()
	if len(requests) != 1 {
		t.Fatalf("upstream requests = %d", len(requests))
	}
	got := requests[0]
	if got.Method != http.MethodGet || got.Path != "/o/r.git/info/refs" || got.RawQuery != "service=git-upload-pack&extra=1" {
		t.Fatalf("upstream GET = %+v", got)
	}
	if got.Header.Get("Git-Protocol") != "version=2" || got.Header.Get("X-Trace") != "trace-1" || got.Header.Get("User-Agent") != "git/2.47.0" {
		t.Fatalf("upstream headers = %v", got.Header)
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+providerToken))
	if got.Header.Get("Authorization") != wantAuth {
		t.Fatalf("upstream Authorization = %q, want provider auth", got.Header.Get("Authorization"))
	}
	if strings.Contains(got.Header.Get("Authorization"), clientToken) || got.Header.Get("Cookie") != "" {
		t.Fatalf("client auth/cookie leaked upstream: %v", got.Header)
	}

	postBody := []byte("upload-pack-request-body")
	req = httptest.NewRequest(http.MethodPost, "http://proxy/git/github/o/r.git/git-upload-pack?foo=bar", bytes.NewReader(postBody))
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("user:"+clientToken)))
	req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	req.Header.Set("Git-Protocol", "version=2")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated || rec.Body.String() != "post-response" {
		t.Fatalf("POST response status=%d body=%q", rec.Code, rec.Body.String())
	}
	requests = upstream.snapshot()
	if len(requests) != 2 {
		t.Fatalf("upstream requests = %d", len(requests))
	}
	got = requests[1]
	if got.Method != http.MethodPost || got.Path != "/o/r.git/git-upload-pack" || got.RawQuery != "foo=bar" || string(got.Body) != string(postBody) {
		t.Fatalf("upstream POST = %+v", got)
	}
	if got.Header.Get("Content-Type") != "application/x-git-upload-pack-request" || got.Header.Get("Git-Protocol") != "version=2" {
		t.Fatalf("upstream POST headers = %v", got.Header)
	}
	if got.Header.Get("Authorization") != wantAuth {
		t.Fatalf("upstream POST Authorization = %q", got.Header.Get("Authorization"))
	}
}

func TestGitProxyGiteaUpstreamAuthFormat(t *testing.T) {
	const providerToken = "gitea-provider-token"
	const clientToken = "client-token"
	upstream := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		_, _ = w.Write([]byte("ok"))
	})
	registry := newTestRegistry(t, "gitea", upstream.URL+"/api/v1", upstream.URL, providerToken, []string{"o/r"})
	handler := New(Config{Registry: registry, Tokens: testTokens{clientToken: true}})
	req := httptest.NewRequest(http.MethodGet, "http://proxy/git/gitea/o/r.git/info/refs?service=git-upload-pack", nil)
	req.Header.Set("Authorization", "Bearer "+clientToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	got := upstream.snapshot()[0]
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(providerToken+":"))
	if got.Header.Get("Authorization") != want {
		t.Fatalf("gitea upstream Authorization = %q, want token-as-username Basic", got.Header.Get("Authorization"))
	}
}

type approvalFixture struct {
	handler       *Handler
	git           *captureServer
	api           *httptest.Server
	queue         *approval.Queue
	entries       chan approval.Entry
	auditPath     string
	auditLog      *audit.Logger
	clientToken   string
	providerToken string
}

func newApprovalFixture(t *testing.T, timeout time.Duration, maxBody int64) *approvalFixture {
	t.Helper()
	f := &approvalFixture{clientToken: "client-approval-token", providerToken: "provider-secret-token"}
	f.git = newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
		w.Header().Set("X-Upstream", "yes")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("upstream-response\n"))
	})
	f.api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "full_name": "o/r", "default_branch": "main"})
	}))
	t.Cleanup(f.api.Close)
	f.auditPath = filepath.Join(t.TempDir(), "audit.jsonl")
	var err error
	f.auditLog, err = audit.Open(f.auditPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.auditLog.Close() })
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	f.entries = make(chan approval.Entry, 4)
	f.queue = approval.New(approval.Options{
		ApprovalTimeout: timeout,
		Audit:           f.auditLog,
		OnNewPending:    func(e approval.Entry) { f.entries <- e },
	})
	t.Cleanup(f.queue.Shutdown)
	registry := newTestRegistry(t, "github", f.git.URL, f.api.URL, f.providerToken, []string{"o/r"})
	f.handler = New(Config{
		Registry:            registry,
		Tokens:              testTokens{f.clientToken: true},
		Queue:               f.queue,
		Audit:               f.auditLog,
		Logger:              slog.New(slog.NewTextHandler(io.Discard, nil)),
		MaxReceivePackBytes: maxBody,
	})
	return f
}

func receivePackBody(updates ...RefUpdate) []byte {
	var b strings.Builder
	for i, u := range updates {
		line := u.OldOID + " " + u.NewOID + " " + u.Ref
		if i == 0 {
			line += "\x00report-status side-band-64k\n"
		} else {
			line += "\n"
		}
		b.WriteString(pktLine(line))
	}
	b.WriteString("0000PACKDATA")
	return []byte(b.String())
}

func startReceivePack(h *Handler, token string, body []byte) (*httptest.ResponseRecorder, <-chan struct{}) {
	req := httptest.NewRequest(http.MethodPost, "http://proxy/git/github/o/r.git/git-receive-pack", bytes.NewReader(body))
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("user:"+token)))
	req.Header.Set("Content-Type", "application/x-git-receive-pack-request")
	req.Header.Set("Git-Protocol", "version=2")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(rec, req)
		close(done)
	}()
	return rec, done
}

func waitEntry(t *testing.T, ch <-chan approval.Entry) approval.Entry {
	t.Helper()
	select {
	case e := <-ch:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("approval request was not created")
		return approval.Entry{}
	}
}

func waitDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not finish")
	}
}

func TestGitProxyReceivePackApproveForwardsBody(t *testing.T) {
	f := newApprovalFixture(t, time.Minute, 0)
	update := RefUpdate{OldOID: strings.Repeat("a", 40), NewOID: strings.Repeat("b", 40), Ref: "refs/heads/feature"}
	body := receivePackBody(update)
	rec, done := startReceivePack(f.handler, f.clientToken, body)
	entry := waitEntry(t, f.entries)
	if entry.Request.Action != "git.push" || entry.Request.ActionLabel != "git push" {
		t.Fatalf("approval action = %+v", entry.Request)
	}
	if entry.Request.Provider != "github" || entry.Request.Repository != "o/r" {
		t.Fatalf("approval target = %+v", entry.Request)
	}
	foundRef := false
	for _, field := range entry.Request.Fields {
		if field.Name == "対象 ref" && strings.Contains(field.Value, "refs/heads/feature") {
			foundRef = true
		}
	}
	if !foundRef {
		t.Fatalf("approval fields = %+v", entry.Request.Fields)
	}
	if f.git.count() != 0 {
		t.Fatalf("upstream push reached before approval: %d", f.git.count())
	}
	if err := f.queue.Decide(entry.ID, approval.DecisionApprove, "", "approver"); err != nil {
		t.Fatal(err)
	}
	waitDone(t, done)
	if rec.Code != http.StatusOK || rec.Body.String() != "upstream-response\n" || rec.Header().Get("X-Upstream") != "yes" {
		t.Fatalf("response status=%d headers=%v body=%q", rec.Code, rec.Header(), rec.Body.String())
	}
	requests := f.git.snapshot()
	if len(requests) != 1 {
		t.Fatalf("upstream requests = %d", len(requests))
	}
	got := requests[0]
	if got.Method != http.MethodPost || got.Path != "/o/r.git/git-receive-pack" || !bytes.Equal(got.Body, body) {
		t.Fatalf("upstream request = %+v", got)
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+f.providerToken))
	if got.Header.Get("Authorization") != wantAuth || got.Header.Get("Git-Protocol") != "version=2" {
		t.Fatalf("upstream headers = %v", got.Header)
	}
	auditData, err := os.ReadFile(f.auditPath)
	if err != nil {
		t.Fatal(err)
	}
	auditText := string(auditData)
	for _, want := range []string{"approval_request", "approval_resolved", "action_result", `"ok":true`, "git.push", "refs/heads/feature"} {
		if !strings.Contains(auditText, want) {
			t.Errorf("audit log missing %q: %s", want, auditText)
		}
	}
	for _, secret := range []string{f.clientToken, f.providerToken} {
		if strings.Contains(auditText, secret) {
			t.Errorf("audit log leaked secret %q", secret)
		}
	}
}

func TestGitProxyReceivePackNonApprovalDoesNotForward(t *testing.T) {
	for _, tc := range []struct {
		name     string
		decision approval.Decision
		question string
		timeout  time.Duration
		cancel   bool
		wantCode int
		wantText string
	}{
		{name: "deny", decision: approval.DecisionDeny, wantCode: http.StatusForbidden, wantText: "denied"},
		{name: "question", decision: approval.DecisionQuestion, question: "確認してください", wantCode: http.StatusConflict, wantText: "確認してください"},
		{name: "timeout", timeout: 20 * time.Millisecond, wantCode: http.StatusRequestTimeout, wantText: "timed out"},
		{name: "cancel", cancel: true, wantCode: http.StatusServiceUnavailable, wantText: "canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			timeout := time.Minute
			if tc.timeout > 0 {
				timeout = tc.timeout
			}
			f := newApprovalFixture(t, timeout, 0)
			update := RefUpdate{OldOID: strings.Repeat("a", 40), NewOID: strings.Repeat("b", 40), Ref: "refs/heads/feature"}
			rec, done := startReceivePack(f.handler, f.clientToken, receivePackBody(update))
			entry := waitEntry(t, f.entries)
			switch {
			case tc.cancel:
				f.queue.Cancel(entry.ID)
			case tc.decision == approval.DecisionQuestion:
				if err := f.queue.Decide(entry.ID, tc.decision, tc.question, "approver"); err != nil {
					t.Fatal(err)
				}
			case tc.decision != 0:
				if err := f.queue.Decide(entry.ID, tc.decision, "", "approver"); err != nil {
					t.Fatal(err)
				}
			default:
				time.Sleep(timeout + 10*time.Millisecond)
				f.queue.Expire()
			}
			waitDone(t, done)
			if rec.Code != tc.wantCode || !strings.Contains(rec.Body.String(), tc.wantText) {
				t.Fatalf("response status=%d body=%q, want %d containing %q", rec.Code, rec.Body.String(), tc.wantCode, tc.wantText)
			}
			if f.git.count() != 0 {
				t.Fatalf("upstream reached after %s: %d", tc.name, f.git.count())
			}
		})
	}
}

func TestGitProxyReceivePackBodyLimit(t *testing.T) {
	f := newApprovalFixture(t, time.Minute, 64)
	for _, contentLength := range []int64{65, -1} {
		req := httptest.NewRequest(http.MethodPost, "http://proxy/git/github/o/r.git/git-receive-pack", strings.NewReader(strings.Repeat("x", 65)))
		req.ContentLength = contentLength
		req.Header.Set("Authorization", "Bearer "+f.clientToken)
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "exceeds") {
			t.Fatalf("contentLength=%d status=%d body=%q", contentLength, rec.Code, rec.Body.String())
		}
	}
	if f.git.count() != 0 || f.queue.PendingCount() != 0 || len(f.entries) != 0 {
		t.Fatalf("oversized body reached approval/upstream: git=%d pending=%d entries=%d", f.git.count(), f.queue.PendingCount(), len(f.entries))
	}
}

func TestGitProxyReceivePackBranchPolicy(t *testing.T) {
	f := newApprovalFixture(t, time.Minute, 0)
	oidA := strings.Repeat("a", 40)
	oidB := strings.Repeat("b", 40)
	zero := strings.Repeat("0", 40)

	blocked := []struct {
		name string
		body []byte
	}{
		{"default branch update", receivePackBody(RefUpdate{OldOID: oidA, NewOID: oidB, Ref: "refs/heads/main"})},
		{"default branch delete", receivePackBody(RefUpdate{OldOID: oidA, NewOID: zero, Ref: "refs/heads/main"})},
		{"mixed push includes default", receivePackBody(
			RefUpdate{OldOID: oidA, NewOID: oidB, Ref: "refs/heads/feature"},
			RefUpdate{OldOID: oidA, NewOID: oidB, Ref: "refs/heads/main"},
		)},
	}
	for _, tc := range blocked {
		t.Run(tc.name, func(t *testing.T) {
			rec, done := startReceivePack(f.handler, f.clientToken, tc.body)
			waitDone(t, done)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "main") {
				t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
			}
			if f.git.count() != 0 || len(f.entries) != 0 || f.queue.PendingCount() != 0 {
				t.Fatalf("blocked push created approval/upstream: git=%d entries=%d pending=%d", f.git.count(), len(f.entries), f.queue.PendingCount())
			}
		})
	}

	rec, done := startReceivePack(f.handler, f.clientToken, receivePackBody(RefUpdate{OldOID: oidA, NewOID: oidB, Ref: "refs/heads/feature"}))
	entry := waitEntry(t, f.entries)
	if err := f.queue.Decide(entry.ID, approval.DecisionDeny, "", "approver"); err != nil {
		t.Fatal(err)
	}
	waitDone(t, done)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("feature push status = %d", rec.Code)
	}
	if f.git.count() != 0 {
		t.Fatal("denied feature push reached upstream")
	}
}

func TestGitProxyReceivePackMalformedBody(t *testing.T) {
	f := newApprovalFixture(t, time.Minute, 0)
	req := httptest.NewRequest(http.MethodPost, "http://proxy/git/github/o/r.git/git-receive-pack", strings.NewReader("not-pkt-line"))
	req.Header.Set("Authorization", "Bearer "+f.clientToken)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%q", rec.Code, rec.Body.String())
	}
	if f.git.count() != 0 || len(f.entries) != 0 {
		t.Fatal("malformed body reached approval/upstream")
	}
}
