package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/audit"
	"github.com/nananek/ghetc-connector/internal/mcptoken"
)

type testEnv struct {
	t       *testing.T
	svc     *Service
	store   *mcptoken.Store
	queue   *approval.Queue
	audit   string
	cookies map[string]string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	store, err := mcptoken.Open(filepath.Join(dir, "mcp_tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	queue := approval.New(approval.Options{ApprovalTimeout: time.Minute, MaxPending: 8})
	t.Cleanup(queue.Shutdown)
	auditPath := filepath.Join(dir, "audit.jsonl")
	auditLog, err := audit.Open(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = auditLog.Close() })
	hash, err := bcrypt.GenerateFromPassword([]byte("secret-pass"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New("admin", string(hash), store, queue, auditLog, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return &testEnv{t: t, svc: svc, store: store, queue: queue, audit: auditPath, cookies: map[string]string{}}
}

func (e *testEnv) request(method, path string, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for name, value := range e.cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	rec := httptest.NewRecorder()
	e.svc.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 || c.Value == "" {
			delete(e.cookies, c.Name)
		} else {
			e.cookies[c.Name] = c.Value
		}
	}
	return rec
}

var csrfRE = regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)
var tokenRE = regexp.MustCompile(`ghetc_[A-Za-z0-9_-]+`)

func extractCSRF(t *testing.T, body string) string {
	t.Helper()
	m := csrfRE.FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatalf("csrf token not found in body: %s", body)
	}
	return m[1]
}

func (e *testEnv) login() {
	e.t.Helper()
	rec := e.request(http.MethodGet, "/login", nil)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("GET /login = %d", rec.Code)
	}
	csrf := extractCSRF(e.t, rec.Body.String())
	rec = e.request(http.MethodPost, "/login", url.Values{
		"username": {"admin"}, "password": {"secret-pass"}, "csrf_token": {csrf},
	})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		e.t.Fatalf("POST /login = %d location=%q body=%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if e.cookies[sessionCookieName] == "" {
		e.t.Fatal("session cookie not set")
	}
}

func TestLoginRequiredAndCookieAttributes(t *testing.T) {
	e := newTestEnv(t)
	rec := e.request(http.MethodGet, "/", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("unauthenticated / = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = e.request(http.MethodGet, "/approvals", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("unauthenticated /approvals = %d %q", rec.Code, rec.Header().Get("Location"))
	}

	rec = e.request(http.MethodGet, "/login", nil)
	var loginCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == loginCSRFCookie {
			loginCookie = c
		}
	}
	if loginCookie == nil || !loginCookie.HttpOnly || !loginCookie.Secure || loginCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("login csrf cookie = %+v", loginCookie)
	}
	csrf := extractCSRF(t, rec.Body.String())

	// Wrong password is rejected.
	bad := url.Values{"username": {"admin"}, "password": {"wrong"}, "csrf_token": {csrf}}
	rec = e.request(http.MethodPost, "/login", bad)
	if rec.Code != http.StatusUnauthorized || e.cookies[sessionCookieName] != "" {
		t.Fatalf("wrong password = %d cookies=%v", rec.Code, e.cookies)
	}

	// Missing login CSRF is rejected.
	rec = e.request(http.MethodPost, "/login", url.Values{"username": {"admin"}, "password": {"secret-pass"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing login csrf = %d", rec.Code)
	}

	// Fresh login CSRF after failures, then successful login.
	rec = e.request(http.MethodGet, "/login", nil)
	csrf = extractCSRF(t, rec.Body.String())
	rec = e.request(http.MethodPost, "/login", url.Values{"username": {"admin"}, "password": {"secret-pass"}, "csrf_token": {csrf}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login = %d", rec.Code)
	}
	resp := rec.Result()
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookieName {
			if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
				t.Fatalf("session cookie attributes = %+v", c)
			}
		}
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("missing CSP header")
	}
	for name, want := range map[string]string{
		"Content-Security-Policy": "default-src 'none'",
		"X-Frame-Options":         "DENY",
		"Referrer-Policy":         "no-referrer",
		"Cache-Control":           "no-store",
		"X-Content-Type-Options":  "nosniff",
	} {
		if got := rec.Header().Get(name); !strings.Contains(got, want) {
			t.Errorf("header %s = %q, want containing %q", name, got, want)
		}
	}
}

func TestSessionExpires(t *testing.T) {
	e := newTestEnv(t)
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	e.svc.now = func() time.Time { return now }
	e.login()
	if rec := e.request(http.MethodGet, "/", nil); rec.Code != http.StatusOK {
		t.Fatalf("authenticated / = %d", rec.Code)
	}
	now = now.Add(sessionTTL + time.Second)
	rec := e.request(http.MethodGet, "/", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("expired session / = %d location=%q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestTokenIssueShownOnceAndRevoke(t *testing.T) {
	e := newTestEnv(t)
	e.login()

	rec := e.request(http.MethodGet, "/", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "MCP トークン") {
		t.Fatalf("tokens page = %d", rec.Code)
	}
	csrf := extractCSRF(t, rec.Body.String())

	// CSRF is required for issuance.
	rec = e.request(http.MethodPost, "/tokens", url.Values{"name": {"desktop"}})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("token issue without csrf = %d", rec.Code)
	}
	rec = e.request(http.MethodPost, "/tokens", url.Values{"name": {"desktop"}, "csrf_token": {"wrong"}})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("token issue with wrong csrf = %d", rec.Code)
	}
	if len(e.store.List()) != 0 {
		t.Fatal("token issued without valid csrf")
	}

	rec = e.request(http.MethodPost, "/tokens", url.Values{"name": {"desktop client"}, "csrf_token": {csrf}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("token issue = %d", rec.Code)
	}
	rec = e.request(http.MethodGet, "/", nil)
	body := rec.Body.String()
	m := tokenRE.FindString(body)
	if m == "" || !strings.HasPrefix(m, "ghetc_") {
		t.Fatalf("issued token not shown: %s", body)
	}
	if !e.store.Valid(m) {
		t.Fatal("shown token does not validate")
	}
	if strings.Contains(body, "desktop client") == false {
		t.Fatal("token name not shown")
	}
	// Second render must not show the token again.
	rec = e.request(http.MethodGet, "/", nil)
	if strings.Contains(rec.Body.String(), m) {
		t.Fatal("token was shown more than once")
	}
	// Token file must not contain the plaintext token.
	data, err := os.ReadFile(filepath.Join(filepath.Dir(e.audit), "mcp_tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), m) {
		t.Fatal("token file contains plaintext token")
	}

	// Issued token appears only as prefix on the page.
	if !strings.Contains(body, m[:12]) {
		t.Fatal("token prefix not listed")
	}

	rec = e.request(http.MethodGet, "/", nil)
	csrf = extractCSRF(t, rec.Body.String())
	recs := e.store.List()
	if len(recs) != 1 {
		t.Fatalf("records = %d", len(recs))
	}
	rec = e.request(http.MethodPost, "/tokens/revoke", url.Values{"id": {recs[0].ID}, "csrf_token": {csrf}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("revoke = %d", rec.Code)
	}
	if e.store.Valid(m) {
		t.Fatal("revoked token still valid")
	}
	auditData, err := os.ReadFile(e.audit)
	if err != nil {
		t.Fatal(err)
	}
	auditText := string(auditData)
	if !strings.Contains(auditText, "token_issued") || !strings.Contains(auditText, "token_revoked") {
		t.Fatalf("audit log missing token events: %s", auditText)
	}
	if strings.Contains(auditText, m) {
		t.Fatal("audit log contains plaintext token")
	}
}

func TestApprovalConsoleDecisions(t *testing.T) {
	e := newTestEnv(t)
	e.login()
	pending, err := e.queue.Submit(approval.Request{
		Action: "issue.create", ActionLabel: "Issue を作成",
		Provider: "github", ProviderLabel: "GitHub", Repository: "o/r",
		Fields: []approval.Field{{Name: "タイトル", Value: "<script>alert(1)</script>"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := e.request(http.MethodGet, "/approvals", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("approvals page = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Issue を作成") || !strings.Contains(body, "GitHub / o/r") {
		t.Fatalf("approval content missing: %s", body)
	}
	if strings.Contains(body, "<script>alert(1)</script>") || !strings.Contains(body, "&lt;script&gt;") {
		t.Fatalf("approval field not escaped: %s", body)
	}
	csrf := extractCSRF(t, body)

	// Decision without CSRF is rejected.
	rec = e.request(http.MethodPost, "/approvals/decide", url.Values{"id": {pending.ID}, "decision": {"approve"}})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("decision without csrf = %d", rec.Code)
	}
	if e.queue.PendingCount() != 1 {
		t.Fatal("decision without csrf changed queue")
	}

	// Empty question does not resolve the request.
	rec = e.request(http.MethodPost, "/approvals/decide", url.Values{
		"id": {pending.ID}, "decision": {"question"}, "text": {"  "}, "csrf_token": {csrf},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("empty question = %d", rec.Code)
	}
	if e.queue.PendingCount() != 1 {
		t.Fatal("empty question resolved request")
	}

	// Question resolves with text and the next page shows the error flash.
	rec = e.request(http.MethodPost, "/approvals/decide", url.Values{
		"id": {pending.ID}, "decision": {"question"}, "text": {"再現手順を追記してください"}, "csrf_token": {csrf},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("question = %d", rec.Code)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	res := e.queue.Wait(ctx, pending)
	if res.Kind != approval.KindQuestion || res.Question != "再現手順を追記してください" || res.ActorID != "web:admin" {
		t.Fatalf("question resolution = %+v", res)
	}

	// Approve and deny paths.
	for _, tc := range []struct {
		decision string
		kind     approval.Kind
	}{
		{"approve", approval.KindApproved},
		{"deny", approval.KindDenied},
	} {
		p, err := e.queue.Submit(approval.Request{
			Action: "issue.create", ActionLabel: "Issue を作成", Provider: "github", Repository: "o/r",
			Fields: []approval.Field{{Name: "タイトル", Value: "hello"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		rec = e.request(http.MethodPost, "/approvals/decide", url.Values{
			"id": {p.ID}, "decision": {tc.decision}, "csrf_token": {csrf},
		})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("%s = %d", tc.decision, rec.Code)
		}
		res := e.queue.Wait(context.Background(), p)
		if res.Kind != tc.kind || res.ActorID != "web:admin" {
			t.Fatalf("%s resolution = %+v", tc.decision, res)
		}
	}

	// Deciding an already resolved request reports a flash error.
	rec = e.request(http.MethodPost, "/approvals/decide", url.Values{
		"id": {pending.ID}, "decision": {"approve"}, "csrf_token": {csrf},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("stale decision = %d", rec.Code)
	}
	rec = e.request(http.MethodGet, "/approvals", nil)
	if !strings.Contains(rec.Body.String(), "すでに終了しています") {
		t.Fatalf("stale decision error not shown: %s", rec.Body.String())
	}
}

func TestLoginRateLimitAndWindowReset(t *testing.T) {
	e := newTestEnv(t)
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	e.svc.now = func() time.Time { return now }

	attempt := func(password string) *httptest.ResponseRecorder {
		rec := e.request(http.MethodGet, "/login", nil)
		csrf := extractCSRF(t, rec.Body.String())
		return e.request(http.MethodPost, "/login", url.Values{
			"username": {"admin"}, "password": {password}, "csrf_token": {csrf},
		})
	}
	for i := 0; i < loginMaxFailures; i++ {
		rec := attempt("wrong")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d status = %d, want 401", i+1, rec.Code)
		}
	}
	rec := attempt("wrong")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("blocked attempt = %d retry-after=%q", rec.Code, rec.Header().Get("Retry-After"))
	}
	rec = attempt("secret-pass")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("correct password during block = %d, want 429", rec.Code)
	}

	now = now.Add(loginFailureWindow + time.Second)
	rec = attempt("secret-pass")
	if rec.Code != http.StatusSeeOther || e.cookies[sessionCookieName] == "" {
		t.Fatalf("login after window = %d cookies=%v", rec.Code, e.cookies)
	}
}

func TestLogoutInvalidatesSession(t *testing.T) {
	e := newTestEnv(t)
	e.login()
	rec := e.request(http.MethodGet, "/", nil)
	csrf := extractCSRF(t, rec.Body.String())
	rec = e.request(http.MethodPost, "/logout", url.Values{"csrf_token": {csrf}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("logout = %d", rec.Code)
	}
	if e.cookies[sessionCookieName] != "" {
		t.Fatal("logout did not clear session cookie")
	}
	rec = e.request(http.MethodGet, "/", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("after logout = %d", rec.Code)
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	store, _ := mcptoken.Open(filepath.Join(t.TempDir(), "tokens.json"))
	q := approval.New(approval.Options{})
	defer q.Shutdown()
	if _, err := New("", "not-a-hash", store, q, nil, nil); err == nil {
		t.Fatal("invalid New config accepted")
	}
	if _, err := New("admin", "$2a$04$invalid", store, q, nil, nil); err == nil {
		t.Fatal("short invalid hash accepted")
	}
	if _, err := New("admin", mustHash(t), store, nil, nil, nil); err == nil {
		t.Fatal("nil queue accepted")
	}
}

func mustHash(t *testing.T) string {
	t.Helper()
	h, err := bcrypt.GenerateFromPassword([]byte("x"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(h)
}
