// Package web serves the authenticated administration UI for MCP tokens and
// the Web approval console.
package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/audit"
	"github.com/nananek/ghetc-connector/internal/mcptoken"
)

const (
	sessionCookieName  = "ghetc_session"
	loginCSRFCookie    = "ghetc_login_csrf"
	sessionTTL         = 12 * time.Hour
	loginCSRFTTL       = 10 * time.Minute
	maxFormBytes       = 64 << 10
	maxQuestionRunes   = approval.MaxQuestionRunes
	loginMaxFailures   = 5
	loginFailureWindow = 5 * time.Minute
)

// ApprovalAdmin is the subset of the approval queue used by the Web console.
type ApprovalAdmin interface {
	ListPending() []approval.Entry
	Decide(id string, decision approval.Decision, text, actorID string) error
}

type session struct {
	username   string
	csrf       string
	expires    time.Time
	flashToken string
	flashName  string
	flashMsg   string
	flashError string
}

// Service handles login, MCP token management, and approval decisions.
type Service struct {
	username     string
	passwordHash []byte
	tokens       *mcptoken.Store
	approvals    ApprovalAdmin
	audit        *audit.Logger
	logger       *slog.Logger

	mu       sync.Mutex
	sessions map[string]*session
	now      func() time.Time

	loginMu       sync.Mutex
	loginFailures map[string]*loginFailure
}

type loginFailure struct {
	count       int
	windowStart time.Time
}

func New(username, passwordHash string, tokens *mcptoken.Store, approvals ApprovalAdmin, auditLog *audit.Logger, logger *slog.Logger) (*Service, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, fmt.Errorf("web username is required")
	}
	if len(passwordHash) != 60 {
		return nil, fmt.Errorf("web password hash is invalid")
	}
	if _, err := bcrypt.Cost([]byte(passwordHash)); err != nil {
		return nil, fmt.Errorf("web password hash is invalid")
	}
	if tokens == nil {
		return nil, fmt.Errorf("token store is required")
	}
	if approvals == nil {
		return nil, fmt.Errorf("approval queue is required")
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discardWriter{}, nil))
	}
	return &Service{
		username:      username,
		passwordHash:  []byte(passwordHash),
		tokens:        tokens,
		approvals:     approvals,
		audit:         auditLog,
		logger:        logger,
		sessions:      make(map[string]*session),
		loginFailures: make(map[string]*loginFailure),
		now:           time.Now,
	}, nil
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

type basePage struct {
	Active       string
	CSRF         string
	Username     string
	PendingCount int
	Message      string
	Error        string
}

type loginPage struct {
	CSRFToken string
	Username  string
	Error     string
}

type tokenView struct {
	ID           string
	Name         string
	Prefix       string
	CreatedAt    string
	CreatedAtISO string
}

type tokenPage struct {
	basePage
	Tokens   []tokenView
	NewToken string
	NewName  string
}

type approvalView struct {
	ID            string
	ActionLabel   string
	ProviderLabel string
	Repository    string
	Fields        []approval.Field
	ReceivedAt    string
	ReceivedAtISO string
	ExpiresAt     string
	ExpiresAtISO  string
}

type approvalPage struct {
	basePage
	Approvals []approvalView
}

type flash struct {
	token string
	name  string
	msg   string
	err   string
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)

	switch r.URL.Path {
	case "/login":
		switch r.Method {
		case http.MethodGet:
			s.handleLoginPage(w, r, http.StatusOK, "", "")
		case http.MethodPost:
			s.handleLoginSubmit(w, r)
		default:
			methodNotAllowed(w, "GET, POST")
		}
	case "/":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		s.handleTokensPage(w, r)
	case "/tokens":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, "POST")
			return
		}
		s.handleIssueToken(w, r)
	case "/tokens/revoke":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, "POST")
			return
		}
		s.handleRevokeToken(w, r)
	case "/approvals":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		s.handleApprovalsPage(w, r)
	case "/approvals/decide":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, "POST")
			return
		}
		s.handleApprovalDecision(w, r)
	case "/logout":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, "POST")
			return
		}
		s.handleLogout(w, r)
	default:
		http.NotFound(w, r)
	}
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func (s *Service) handleLoginPage(w http.ResponseWriter, r *http.Request, status int, username, errMsg string) {
	if _, ok := s.sessionFromRequest(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	csrf, err := randomToken()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: loginCSRFCookie, Value: csrf, Path: "/", MaxAge: int(loginCSRFTTL.Seconds()),
		Expires: s.now().Add(loginCSRFTTL), HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := pageTemplates.ExecuteTemplate(w, "login", loginPage{CSRFToken: csrf, Username: username, Error: errMsg}); err != nil {
		s.logger.Error("render login page", "error", err)
	}
}

func (s *Service) handleLoginSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	username := strings.TrimSpace(r.PostFormValue("username"))
	password := r.PostFormValue("password")
	if !s.verifyLoginCSRF(r, r.PostFormValue("csrf_token")) {
		s.handleLoginPage(w, r, http.StatusBadRequest, username, "フォームの有効期限が切れました。もう一度入力してください。")
		return
	}
	if blocked, retryAfter := s.loginBlocked(r); blocked {
		secs := int((retryAfter + time.Second - 1) / time.Second)
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		s.handleLoginPage(w, r, http.StatusTooManyRequests, "", "ログイン試行が多すぎます。しばらく待ってから再度お試しください。")
		return
	}
	if len(username) > 100 || len(password) > 1024 {
		s.recordLoginFailure(r)
		s.handleLoginPage(w, r, http.StatusUnauthorized, username, "ユーザー名またはパスワードが正しくありません。")
		return
	}
	userOK := subtle.ConstantTimeCompare([]byte(username), []byte(s.username)) == 1
	passOK := bcrypt.CompareHashAndPassword(s.passwordHash, []byte(password)) == nil
	if !userOK || !passOK {
		s.recordLoginFailure(r)
		s.handleLoginPage(w, r, http.StatusUnauthorized, username, "ユーザー名またはパスワードが正しくありません。")
		return
	}
	s.clearLoginFailures(r)
	sessionID, err := randomToken()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	csrf, err := randomToken()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	now := s.now()
	s.mu.Lock()
	s.cleanupLocked(now)
	s.sessions[sessionID] = &session{username: s.username, csrf: csrf, expires: now.Add(sessionTTL)}
	s.mu.Unlock()
	clearCookie(w, loginCSRFCookie)
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: sessionID, Path: "/", MaxAge: int(sessionTTL.Seconds()),
		Expires: now.Add(sessionTTL), HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Service) verifyLoginCSRF(r *http.Request, submitted string) bool {
	c, err := r.Cookie(loginCSRFCookie)
	if err != nil || c.Value == "" || submitted == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(submitted)) == 1
}

func (s *Service) loginBlocked(r *http.Request) (bool, time.Duration) {
	key := clientKey(r)
	now := s.now()
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	rec := s.loginFailures[key]
	if rec == nil {
		return false, 0
	}
	until := rec.windowStart.Add(loginFailureWindow)
	if !now.Before(until) {
		delete(s.loginFailures, key)
		return false, 0
	}
	if rec.count >= loginMaxFailures {
		return true, until.Sub(now)
	}
	return false, 0
}

func (s *Service) recordLoginFailure(r *http.Request) {
	key := clientKey(r)
	now := s.now()
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	rec := s.loginFailures[key]
	if rec == nil || !now.Before(rec.windowStart.Add(loginFailureWindow)) {
		s.loginFailures[key] = &loginFailure{count: 1, windowStart: now}
		return
	}
	rec.count++
}

func (s *Service) clearLoginFailures(r *http.Request) {
	s.loginMu.Lock()
	delete(s.loginFailures, clientKey(r))
	s.loginMu.Unlock()
}

func clientKey(r *http.Request) string {
	addr := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(addr); err == nil && host != "" {
		return host
	}
	return addr
}

func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) {
	sessionID, _, ok := s.requireAuthCSRF(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	delete(s.sessions, sessionID)
	s.mu.Unlock()
	clearCookie(w, sessionCookieName)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Service) handleTokensPage(w http.ResponseWriter, r *http.Request) {
	sessionID, st, ok := s.requireAuth(w, r)
	if !ok {
		return
	}
	fl := s.takeFlash(sessionID)
	tokens := s.tokens.List()
	views := make([]tokenView, 0, len(tokens))
	for _, rec := range tokens {
		views = append(views, tokenView{
			ID: rec.ID, Name: rec.Name, Prefix: rec.Prefix,
			CreatedAt: formatTime(rec.CreatedAt), CreatedAtISO: rec.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	data := tokenPage{
		basePage: s.newBasePage("tokens", st, fl),
		Tokens:   views,
		NewToken: fl.token,
		NewName:  fl.name,
	}
	s.renderTemplate(w, "tokens", data)
}

func (s *Service) handleIssueToken(w http.ResponseWriter, r *http.Request) {
	sessionID, st, ok := s.requireAuthCSRF(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	token, rec, err := s.tokens.Issue(name)
	if err != nil {
		s.setFlash(sessionID, flash{err: "トークンを発行できませんでした。名前を確認してください。"})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.writeAuditRecord("token_issued", map[string]any{
		"id": rec.ID, "name": rec.Name, "prefix": rec.Prefix, "actor": "web:" + st.username,
	})
	s.setFlash(sessionID, flash{token: token, name: rec.Name})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Service) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	sessionID, st, ok := s.requireAuthCSRF(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PostFormValue("id"))
	if id == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	revoked, err := s.tokens.Revoke(id)
	if err != nil {
		s.logger.Error("revoke token", "error", err)
		s.setFlash(sessionID, flash{err: "トークンを失効できませんでした。"})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !revoked {
		s.setFlash(sessionID, flash{err: "対象のトークンは見つかりませんでした。"})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.writeAuditRecord("token_revoked", map[string]any{
		"id": id, "actor": "web:" + st.username,
	})
	s.setFlash(sessionID, flash{msg: "トークンを失効しました。"})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Service) handleApprovalsPage(w http.ResponseWriter, r *http.Request) {
	sessionID, st, ok := s.requireAuth(w, r)
	if !ok {
		return
	}
	fl := s.takeFlash(sessionID)
	entries := s.approvals.ListPending()
	views := make([]approvalView, 0, len(entries))
	for _, e := range entries {
		providerLabel := e.Request.ProviderLabel
		if providerLabel == "" {
			providerLabel = e.Request.Provider
		}
		views = append(views, approvalView{
			ID:            e.ID,
			ActionLabel:   e.Request.ActionLabel,
			ProviderLabel: providerLabel,
			Repository:    e.Request.Repository,
			Fields:        e.Request.Fields,
			ReceivedAt:    formatTime(e.ReceivedAt),
			ReceivedAtISO: e.ReceivedAt.UTC().Format(time.RFC3339),
			ExpiresAt:     formatTime(e.ExpiresAt),
			ExpiresAtISO:  e.ExpiresAt.UTC().Format(time.RFC3339),
		})
	}
	data := approvalPage{
		basePage:  s.newBasePage("approvals", st, fl),
		Approvals: views,
	}
	s.renderTemplate(w, "approvals", data)
}

func (s *Service) handleApprovalDecision(w http.ResponseWriter, r *http.Request) {
	sessionID, st, ok := s.requireAuthCSRF(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PostFormValue("id"))
	if id == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	text := r.PostFormValue("text")
	var decision approval.Decision
	switch r.PostFormValue("decision") {
	case "approve":
		decision = approval.DecisionApprove
	case "deny":
		decision = approval.DecisionDeny
	case "question":
		decision = approval.DecisionQuestion
		if len([]rune(text)) > maxQuestionRunes {
			s.setFlash(sessionID, flash{err: "質問の内容が長すぎます。"})
			http.Redirect(w, r, "/approvals", http.StatusSeeOther)
			return
		}
	default:
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	actor := "web:" + st.username
	err := s.approvals.Decide(id, decision, text, actor)
	switch {
	case err == nil:
		msg := "承認しました。"
		if decision == approval.DecisionDeny {
			msg = "拒否しました。"
		} else if decision == approval.DecisionQuestion {
			msg = "質問をエージェントに返しました。操作は実行されません。"
		}
		s.setFlash(sessionID, flash{msg: msg})
	case errors.Is(err, approval.ErrNotPending), errors.Is(err, approval.ErrClosed):
		s.setFlash(sessionID, flash{err: "この承認依頼はすでに終了しています。"})
	case errors.Is(err, approval.ErrInvalidText):
		s.setFlash(sessionID, flash{err: "質問の内容を入力してください(4000 文字以内)。"})
	default:
		s.logger.Error("web approval decision", "error", err)
		s.setFlash(sessionID, flash{err: "承認依頼を処理できませんでした。"})
	}
	http.Redirect(w, r, "/approvals", http.StatusSeeOther)
}

func (s *Service) newBasePage(active string, st *session, fl flash) basePage {
	return basePage{
		Active:       active,
		CSRF:         st.csrf,
		Username:     st.username,
		PendingCount: len(s.approvals.ListPending()),
		Message:      fl.msg,
		Error:        fl.err,
	}
}

func (s *Service) requireAuthCSRF(w http.ResponseWriter, r *http.Request) (string, *session, bool) {
	sessionID, st, ok := s.requireAuth(w, r)
	if !ok {
		return "", nil, false
	}
	if !s.verifyCSRF(w, r, st.csrf) {
		return "", nil, false
	}
	return sessionID, st, true
}

func (s *Service) requireAuth(w http.ResponseWriter, r *http.Request) (string, *session, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return "", nil, false
	}
	st, ok := s.lookupSession(c.Value)
	if !ok {
		clearCookie(w, sessionCookieName)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return "", nil, false
	}
	return c.Value, st, true
}

func (s *Service) verifyCSRF(w http.ResponseWriter, r *http.Request, expected string) bool {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	got := r.PostFormValue("csrf_token")
	if expected == "" || got == "" || subtle.ConstantTimeCompare([]byte(expected), []byte(got)) != 1 {
		http.Error(w, "invalid csrf token", http.StatusForbidden)
		return false
	}
	return true
}

func (s *Service) sessionFromRequest(r *http.Request) (*session, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return nil, false
	}
	return s.lookupSession(c.Value)
}

func (s *Service) lookupSession(id string) (*session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.cleanupLocked(now)
	st := s.sessions[id]
	if st == nil {
		return nil, false
	}
	cp := *st
	return &cp, true
}

func (s *Service) cleanupLocked(now time.Time) {
	for id, st := range s.sessions {
		if !now.Before(st.expires) {
			delete(s.sessions, id)
		}
	}
}

func (s *Service) setFlash(sessionID string, fl flash) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.sessions[sessionID]
	if st == nil {
		return
	}
	st.flashToken = fl.token
	st.flashName = fl.name
	st.flashMsg = fl.msg
	st.flashError = fl.err
}

func (s *Service) takeFlash(sessionID string) flash {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.sessions[sessionID]
	if st == nil {
		return flash{}
	}
	fl := flash{token: st.flashToken, name: st.flashName, msg: st.flashMsg, err: st.flashError}
	st.flashToken, st.flashName, st.flashMsg, st.flashError = "", "", "", ""
	return fl
}

func (s *Service) writeAudit(v any) {
	if s.audit == nil {
		return
	}
	if err := s.audit.Log(v); err != nil {
		s.logger.Error("write audit log", "error", err)
	}
}

func (s *Service) writeAuditRecord(event string, fields map[string]any) {
	rec := map[string]any{"type": event, "time": s.now().UTC().Format(time.RFC3339Nano)}
	for k, v := range fields {
		rec[k] = v
	}
	s.writeAudit(rec)
}

func (s *Service) renderTemplate(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pageTemplates.ExecuteTemplate(w, name, data); err != nil {
		s.logger.Error("render page", "template", name, "error", err)
	}
}

func randomToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func formatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04 UTC")
}
