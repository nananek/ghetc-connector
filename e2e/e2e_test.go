package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/crypto/bcrypt"
)

const (
	testUser     = "admin"
	testPassword = "e2e-secret"
)

type fakeForge struct {
	mu       sync.Mutex
	posts    []map[string]any
	comments []map[string]any
	forks    []map[string]any
}

func (f *fakeForge) postCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.posts)
}

func (f *fakeForge) commentCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.comments)
}

func (f *fakeForge) forkCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.forks)
}

func newFakeForge(t *testing.T) (*httptest.Server, *fakeForge) {
	t.Helper()
	f := &fakeForge{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer forge-token" {
			http.Error(w, `{"message":"bad token"}`, http.StatusUnauthorized)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/api/v3")
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + path {
		case "GET /repos/o/r":
			_, _ = io.WriteString(w, `{"id":1,"full_name":"o/r","name":"r","owner":{"login":"o"},"default_branch":"main","html_url":"https://forge/o/r"}`)
		case "GET /repos/o/r/issues":
			_, _ = io.WriteString(w, `[{"number":1,"title":"existing issue","state":"open","user":{"login":"alice"},"html_url":"https://forge/o/r/issues/1"}]`)
		case "GET /repos/o/r/issues/1":
			_, _ = io.WriteString(w, `{"number":1,"title":"existing issue","state":"open","user":{"login":"alice"},"html_url":"https://forge/o/r/issues/1"}`)
		case "POST /repos/o/r/issues":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.posts = append(f.posts, body)
			f.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number": 10, "title": body["title"], "body": body["body"],
				"state": "open", "html_url": "https://forge/o/r/issues/10",
			})
		case "POST /repos/o/r/issues/1/comments":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.comments = append(f.comments, body)
			f.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 77, "body": "comment", "html_url": "https://forge/o/r/issues/1#issuecomment-77"})
		case "POST /repos/o/r/forks":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.forks = append(f.forks, body)
			f.mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 5, "full_name": "dest/forked", "name": "forked", "owner": map[string]any{"login": "dest"},
				"fork": true, "default_branch": "main", "html_url": "https://forge/dest/forked",
			})
		default:
			http.Error(w, fmt.Sprintf(`{"message":"unexpected %s %s"}`, r.Method, r.URL.Path), http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, f
}

var (
	builtBinary string
	buildDir    string
	buildErr    error
	buildOnce   sync.Once
)

func TestMain(m *testing.M) {
	code := m.Run()
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

func connectorBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		_, file, _, ok := runtime.Caller(0)
		if !ok {
			buildErr = fmt.Errorf("cannot locate e2e source file")
			return
		}
		repoRoot := filepath.Dir(filepath.Dir(file))
		buildDir, buildErr = os.MkdirTemp("", "ghetc-connector-e2e-*")
		if buildErr != nil {
			return
		}
		builtBinary = filepath.Join(buildDir, "ghetc-connector")
		cmd := exec.Command("go", "build", "-o", builtBinary, "./cmd/ghetc-connector")
		cmd.Dir = repoRoot
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("build connector: %w\n%s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return builtBinary
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

type runningTarget struct {
	baseURL   string
	transport http.RoundTripper
}

func startTarget(t *testing.T, forgeURL string, publicURLs ...string) *runningTarget {
	t.Helper()
	bin := connectorBinary(t)
	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	configDir := t.TempDir()
	stateDir := filepath.Join(configDir, "state")
	configPath := filepath.Join(configDir, "config.yml")
	publicURLLine := ""
	if len(publicURLs) > 0 && publicURLs[0] != "" {
		publicURLLine = fmt.Sprintf("public_url: %q\n", publicURLs[0])
	}
	config := fmt.Sprintf(`listen_addr: "127.0.0.1:%d"
%sstate_dir: %q
approval_timeout_sec: 120
max_pending: 8
web:
  username: %s
  password_hash: %q
remote:
  github:
    name: GitHub
    url: %q
    token: forge-token
    type: github
    allowed_repos:
      - o/r
      - dest/forked
`, port, publicURLLine, stateDir, testUser, string(hash), forgeURL+"/api/v3")
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	cmd := exec.Command(bin, "serve", "--config", configPath)
	cmd.Stdout = &logs
	cmd.Stderr = &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("connector logs:\n%s", logs.String())
		}
	})

	targetURL, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(targetURL)
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "backend starting", http.StatusBadGateway)
	}
	tlsProxy := httptest.NewTLSServer(proxy)
	t.Cleanup(tlsProxy.Close)
	transport := tlsProxy.Client().Transport

	healthClient := &http.Client{Transport: transport, Timeout: 2 * time.Second}
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := healthClient.Get(tlsProxy.URL + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("target did not become healthy; logs:\n%s", logs.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	return &runningTarget{baseURL: tlsProxy.URL, transport: transport}
}

var (
	csrfPattern  = regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)
	tokenPattern = regexp.MustCompile(`(ghetc_[A-Za-z0-9_-]{20,})`)
	idPattern    = regexp.MustCompile(`name="id" value="([^"]+)"`)
)

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func extract(t *testing.T, re *regexp.Regexp, body, what string) string {
	t.Helper()
	m := re.FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatalf("%s not found in body:\n%s", what, body)
	}
	return m[1]
}

func newClient(t *testing.T, target *runningTarget, jar http.CookieJar) *http.Client {
	t.Helper()
	client := &http.Client{Transport: target.transport, Jar: jar, Timeout: 15 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

func newNoRedirectClient(t *testing.T, target *runningTarget) *http.Client {
	t.Helper()
	client := newClient(t, target, nil)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client
}

func getPage(t *testing.T, client *http.Client, endpoint string) (*http.Response, string) {
	t.Helper()
	resp, err := client.Get(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	return resp, readBody(t, resp)
}

func postForm(t *testing.T, client *http.Client, endpoint string, values url.Values) (*http.Response, string) {
	t.Helper()
	resp, err := client.PostForm(endpoint, values)
	if err != nil {
		t.Fatal(err)
	}
	return resp, readBody(t, resp)
}

func loginWeb(t *testing.T, target *runningTarget) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := newClient(t, target, jar)
	_, loginPage := getPage(t, client, target.baseURL+"/login")
	csrf := extract(t, csrfPattern, loginPage, "login csrf")
	resp, body := postForm(t, client, target.baseURL+"/login", url.Values{
		"username": {testUser}, "password": {testPassword}, "csrf_token": {csrf},
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "MCP トークン") {
		t.Fatalf("login failed: status=%d body=%s", resp.StatusCode, body)
	}
	return client
}

func issueMCPToken(t *testing.T, client *http.Client, baseURL, name string) string {
	t.Helper()
	_, page := getPage(t, client, baseURL+"/")
	csrf := extract(t, csrfPattern, page, "token csrf")
	resp, body := postForm(t, client, baseURL+"/tokens", url.Values{"name": {name}, "csrf_token": {csrf}})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "新しいトークンを発行しました") {
		t.Fatalf("issue token failed: status=%d body=%s", resp.StatusCode, body)
	}
	return extract(t, tokenPattern, body, "issued token")
}

func connectMCP(t *testing.T, target *runningTarget, token string, hosts ...string) (*mcp.ClientSession, context.Context) {
	t.Helper()
	host := ""
	if len(hosts) > 0 {
		host = hosts[0]
	}
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		clone := r.Clone(r.Context())
		clone.Header.Set("Authorization", "Bearer "+token)
		if host != "" {
			clone.Host = host
		}
		return target.transport.RoundTrip(clone)
	})
	mcpHTTP := &http.Client{Transport: transport, Timeout: 30 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "e2e-client", Version: "1.0.0"}, nil)
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: target.baseURL + "/mcp", HTTPClient: mcpHTTP, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("connect MCP: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session, ctx
}

type toolResult struct {
	res *mcp.CallToolResult
	err error
}

func callToolText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res == nil {
		return ""
	}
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

func startToolCall(ctx context.Context, session *mcp.ClientSession, name string, args map[string]any) <-chan toolResult {
	ch := make(chan toolResult, 1)
	go func() {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		ch <- toolResult{res: res, err: err}
	}()
	return ch
}

func waitToolResult(t *testing.T, ch <-chan toolResult) toolResult {
	t.Helper()
	select {
	case res := <-ch:
		return res
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for MCP tool result")
		return toolResult{}
	}
}

func waitApproval(t *testing.T, client *http.Client, baseURL, wantText string) (id, csrf string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, body := getPage(t, client, baseURL+"/approvals")
		if strings.Contains(body, wantText) {
			return extract(t, idPattern, body, "approval id"), extract(t, csrfPattern, body, "approval csrf")
		}
		if time.Now().After(deadline) {
			t.Fatalf("approval for %q did not appear:\n%s", wantText, body)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func decideApproval(t *testing.T, client *http.Client, baseURL, id, csrf, decision, text string, wantFlash string) {
	t.Helper()
	values := url.Values{"csrf_token": {csrf}, "id": {id}, "decision": {decision}}
	if text != "" {
		values.Set("text", text)
	}
	resp, body := postForm(t, client, baseURL+"/approvals/decide", values)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, wantFlash) {
		t.Fatalf("decision %s: status=%d body=%s", decision, resp.StatusCode, body)
	}
}

func TestEndToEndWebMCPApprovalFlow(t *testing.T) {
	forge, rec := newFakeForge(t)
	target := startTarget(t, forge.URL)
	web := loginWeb(t, target)
	token := issueMCPToken(t, web, target.baseURL, "e2e-client")
	session, ctx := connectMCP(t, target, token)

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 26 {
		t.Fatalf("tool count = %d, want 26", len(tools.Tools))
	}

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "list_issues", Arguments: map[string]any{"provider": "github", "repo": "o/r"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || !strings.Contains(callToolText(t, res), "existing issue") {
		t.Fatalf("list_issues = %+v / %s", res, callToolText(t, res))
	}

	res, err = session.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_git_remote_url", Arguments: map[string]any{"provider": "github", "repo": "o/r"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("get_git_remote_url = %s", callToolText(t, res))
	}
	wantRemoteURL := target.baseURL + "/git/github/o/r.git"
	if text := callToolText(t, res); !strings.Contains(text, wantRemoteURL) {
		t.Fatalf("get_git_remote_url = %s, want %s", text, wantRemoteURL)
	}

	approvedCh := startToolCall(ctx, session, "create_issue", map[string]any{
		"provider": "github", "repo": "o/r",
		"title": "e2e issue", "body": "created by e2e", "labels": []string{"bug"},
	})
	id, csrf := waitApproval(t, web, target.baseURL, "e2e issue")
	decideApproval(t, web, target.baseURL, id, csrf, "approve", "", "承認")
	result := waitToolResult(t, approvedCh)
	if result.err != nil {
		t.Fatalf("approved create_issue RPC: %v", result.err)
	}
	if result.res.IsError || !strings.Contains(callToolText(t, result.res), "e2e issue") {
		t.Fatalf("approved create_issue = %+v / %s", result.res, callToolText(t, result.res))
	}
	if rec.postCount() != 1 {
		t.Fatalf("forge post count = %d, want 1", rec.postCount())
	}
	rec.mu.Lock()
	postBody := rec.posts[0]
	rec.mu.Unlock()
	if postBody["title"] != "e2e issue" || postBody["body"] != "created by e2e" {
		t.Fatalf("forge post body = %#v", postBody)
	}

	deniedCh := startToolCall(ctx, session, "add_comment", map[string]any{
		"provider": "github", "repo": "o/r", "number": 1, "body": "should not be posted",
	})
	id, csrf = waitApproval(t, web, target.baseURL, "コメントを投稿")
	_, approvalPage := getPage(t, web, target.baseURL+"/approvals")
	for _, want := range []string{"Issue タイトル", "existing issue", "Issue リンク", "https://forge/o/r/issues/1"} {
		if !strings.Contains(approvalPage, want) {
			t.Fatalf("approval card missing target context %q", want)
		}
	}
	decideApproval(t, web, target.baseURL, id, csrf, "deny", "", "拒否")
	result = waitToolResult(t, deniedCh)
	if result.err != nil {
		t.Fatalf("denied add_comment RPC: %v", result.err)
	}
	if !result.res.IsError || !strings.Contains(callToolText(t, result.res), "denied") {
		t.Fatalf("denied add_comment = %+v / %s", result.res, callToolText(t, result.res))
	}
	if rec.commentCount() != 0 {
		t.Fatalf("forge comment count = %d, want 0", rec.commentCount())
	}

	questionCh := startToolCall(ctx, session, "create_issue", map[string]any{
		"provider": "github", "repo": "o/r", "title": "question target", "body": "body",
	})
	id, csrf = waitApproval(t, web, target.baseURL, "question target")
	decideApproval(t, web, target.baseURL, id, csrf, "question", "再現手順を追記してください", "質問")
	result = waitToolResult(t, questionCh)
	if result.err != nil {
		t.Fatalf("question create_issue RPC: %v", result.err)
	}
	if !result.res.IsError || !strings.Contains(callToolText(t, result.res), "再現手順を追記してください") {
		t.Fatalf("question create_issue = %+v / %s", result.res, callToolText(t, result.res))
	}
	if rec.postCount() != 1 {
		t.Fatalf("forge post count after question = %d, want 1", rec.postCount())
	}

	// Fork repository: the approval card shows the source and destination, and
	// the forge is only called after approval.
	forkCh := startToolCall(ctx, session, "fork_repository", map[string]any{
		"provider": "github", "repo": "o/r", "name": "forked", "organization": "dest",
	})
	id, csrf = waitApproval(t, web, target.baseURL, "リポジトリをフォーク")
	_, forkPage := getPage(t, web, target.baseURL+"/approvals")
	for _, want := range []string{"フォーク元リポジトリ", "o/r", "フォーク先 organization", "dest", "フォーク先 name", "forked"} {
		if !strings.Contains(forkPage, want) {
			t.Fatalf("fork approval card missing %q", want)
		}
	}
	if rec.forkCount() != 0 {
		t.Fatalf("forge fork count before approval = %d, want 0", rec.forkCount())
	}
	decideApproval(t, web, target.baseURL, id, csrf, "approve", "", "承認")
	result = waitToolResult(t, forkCh)
	if result.err != nil {
		t.Fatalf("approved fork_repository RPC: %v", result.err)
	}
	if result.res.IsError || !strings.Contains(callToolText(t, result.res), "dest/forked") {
		t.Fatalf("approved fork_repository = %+v / %s", result.res, callToolText(t, result.res))
	}
	if rec.forkCount() != 1 {
		t.Fatalf("forge fork count = %d, want 1", rec.forkCount())
	}
	rec.mu.Lock()
	forkBody := rec.forks[0]
	rec.mu.Unlock()
	if len(forkBody) != 2 || forkBody["name"] != "forked" || forkBody["organization"] != "dest" {
		t.Fatalf("forge fork body = %#v", forkBody)
	}

	// Revoking the token must immediately stop MCP access.
	_, tokenList := getPage(t, web, target.baseURL+"/")
	revokeCSRF := extract(t, csrfPattern, tokenList, "revoke csrf")
	tokenID := extract(t, idPattern, tokenList, "token id")
	resp, _ := postForm(t, web, target.baseURL+"/tokens/revoke", url.Values{
		"csrf_token": {revokeCSRF}, "id": {tokenID},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke status = %d", resp.StatusCode)
	}
	noRedirect := newNoRedirectClient(t, target)
	req, err := http.NewRequest(http.MethodGet, target.baseURL+"/mcp", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token status = %d, want 401", resp.StatusCode)
	}
}

func TestEndToEndPublicURLGitRemote(t *testing.T) {
	forge, _ := newFakeForge(t)
	target := startTarget(t, forge.URL, "https://ghetc.example.com/")
	web := loginWeb(t, target)
	token := issueMCPToken(t, web, target.baseURL, "public-url-client")
	session, ctx := connectMCP(t, target, token, "localhost")

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_git_remote_url", Arguments: map[string]any{"provider": "github", "repo": "o/r"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("get_git_remote_url = %s", callToolText(t, res))
	}
	wantRemoteURL := "https://ghetc.example.com/git/github/o/r.git"
	if text := callToolText(t, res); !strings.Contains(text, wantRemoteURL) {
		t.Fatalf("get_git_remote_url = %s, want %s", text, wantRemoteURL)
	}
	if text := callToolText(t, res); strings.Contains(text, "localhost") {
		t.Fatalf("get_git_remote_url = %s, unexpected request host", text)
	}
}

func TestEndToEndSecurityBoundaries(t *testing.T) {
	forge, rec := newFakeForge(t)
	target := startTarget(t, forge.URL)

	noRedirect := newNoRedirectClient(t, target)

	// Unauthenticated Web and MCP endpoints are closed.
	for _, path := range []string{"/", "/approvals"} {
		resp, err := noRedirect.Get(target.baseURL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
			t.Fatalf("GET %s without session = %d location=%q", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	resp, err := noRedirect.Get(target.baseURL + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /mcp = %d, want 401", resp.StatusCode)
	}

	web := loginWeb(t, target)
	// CSRF token is required for state-changing requests.
	resp, _ = postForm(t, web, target.baseURL+"/tokens", url.Values{"name": {"no-csrf"}})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST /tokens without csrf = %d, want 403", resp.StatusCode)
	}
	resp, _ = postForm(t, web, target.baseURL+"/tokens", url.Values{"name": {"bad-csrf"}, "csrf_token": {"wrong"}})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST /tokens with wrong csrf = %d, want 403", resp.StatusCode)
	}

	// High-risk headers are present on Web responses.
	headers := map[string]string{
		"Content-Security-Policy": "default-src 'none'",
		"X-Frame-Options":         "DENY",
		"Referrer-Policy":         "no-referrer",
		"Cache-Control":           "no-store",
		"X-Content-Type-Options":  "nosniff",
	}
	loginResp, err := noRedirect.Get(target.baseURL + "/login")
	if err != nil {
		t.Fatal(err)
	}
	_ = loginResp.Body.Close()
	for name, want := range headers {
		if got := loginResp.Header.Get(name); !strings.Contains(got, want) {
			t.Errorf("header %s = %q, want containing %q", name, got, want)
		}
	}

	token := issueMCPToken(t, web, target.baseURL, "security-client")
	session, ctx := connectMCP(t, target, token)
	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "create_issue",
		Arguments: map[string]any{
			"provider": "github", "repo": "other/repo", "title": "not allowed",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("disallowed repository call succeeded")
	}
	if rec.postCount() != 0 {
		t.Fatalf("disallowed repository reached forge: posts=%d", rec.postCount())
	}
	_, approvals := getPage(t, web, target.baseURL+"/approvals")
	if strings.Contains(approvals, "not allowed") {
		t.Fatal("disallowed repository created an approval request")
	}
}

func TestEndToEndLoginRateLimit(t *testing.T) {
	forge, _ := newFakeForge(t)
	target := startTarget(t, forge.URL)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := newClient(t, target, jar)
	attempt := func(password string) *http.Response {
		_, page := getPage(t, client, target.baseURL+"/login")
		csrf := extract(t, csrfPattern, page, "login csrf")
		resp, _ := postForm(t, client, target.baseURL+"/login", url.Values{
			"username": {testUser}, "password": {password}, "csrf_token": {csrf},
		})
		return resp
	}
	for i := 0; i < 5; i++ {
		resp := attempt("wrong")
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("failure %d = %d, want 401", i+1, resp.StatusCode)
		}
	}
	resp := attempt("wrong")
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("blocked login = %d retry-after=%q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	resp = attempt(testPassword)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("login during block = %d, want 429", resp.StatusCode)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
