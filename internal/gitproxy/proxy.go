package gitproxy

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/audit"
	"github.com/nananek/ghetc-connector/internal/forge"
	"github.com/nananek/ghetc-connector/internal/httpclient"
)

const DefaultMaxReceivePackBytes int64 = 16 << 20

type TokenValidator interface {
	Valid(token string) bool
}

type Config struct {
	Registry            *forge.Registry
	Tokens              TokenValidator
	Queue               *approval.Queue
	Audit               *audit.Logger
	Logger              *slog.Logger
	Client              *http.Client
	MaxReceivePackBytes int64
}

type Handler struct {
	registry            *forge.Registry
	tokens              TokenValidator
	queue               *approval.Queue
	audit               *audit.Logger
	logger              *slog.Logger
	client              *http.Client
	maxReceivePackBytes int64
}

type discardHandler struct{}

func (discardHandler) Enabled(context.Context, slog.Level) bool  { return false }
func (discardHandler) Handle(context.Context, slog.Record) error { return nil }
func (d discardHandler) WithAttrs([]slog.Attr) slog.Handler      { return d }
func (d discardHandler) WithGroup(string) slog.Handler           { return d }

func New(cfg Config) *Handler {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(discardHandler{})
	}
	client := cfg.Client
	if client == nil {
		transport := httpclient.NewTransport()
		transport.DisableCompression = true
		client = &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	maxBytes := cfg.MaxReceivePackBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxReceivePackBytes
	}
	return &Handler{
		registry:            cfg.Registry,
		tokens:              cfg.Tokens,
		queue:               cfg.Queue,
		audit:               cfg.Audit,
		logger:              logger,
		client:              client,
		maxReceivePackBytes: maxBytes,
	}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !authenticateGit(r, h.tokens) {
		w.Header().Set("WWW-Authenticate", `Basic realm="ghetc-connector", charset="UTF-8"`)
		writeGitError(w, http.StatusUnauthorized, "unauthorized: provide a valid MCP token via Bearer or Basic auth")
		return
	}
	ep, err := ParsePath(r.URL.Path)
	if err != nil {
		writeGitError(w, http.StatusBadRequest, "invalid git proxy path")
		return
	}
	if h.registry == nil {
		writeGitError(w, http.StatusInternalServerError, "git proxy is not configured")
		return
	}
	provider, err := h.registry.Get(ep.Provider)
	if err != nil {
		writeGitError(w, http.StatusNotFound, "unknown provider")
		return
	}
	if err := provider.CheckRepo(ep.RepoPath); err != nil {
		if errors.Is(err, forge.ErrNotAllowed) {
			writeGitError(w, http.StatusForbidden, "repository is not allowed")
			return
		}
		writeGitError(w, http.StatusBadRequest, "invalid repository")
		return
	}
	switch ep.Action {
	case ActionInfoRefs:
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeGitError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		service := r.URL.Query().Get("service")
		if service != string(ActionUploadPack) && service != string(ActionReceivePack) {
			writeGitError(w, http.StatusBadRequest, "unsupported git service")
			return
		}
	case ActionUploadPack, ActionReceivePack:
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeGitError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
	}
	remote, err := provider.GitRemote(ep.RepoPath)
	if err != nil {
		h.logger.Warn("git proxy provider setup failed", "provider", ep.Provider, "repo", ep.RepoPath)
		writeGitError(w, http.StatusInternalServerError, "failed to prepare upstream repository")
		return
	}
	if ep.Action == ActionReceivePack {
		h.handleReceivePack(w, r, ep, provider, remote)
		return
	}
	h.relay(w, r, ep, remote, nil)
}

func authenticateGit(r *http.Request, tokens TokenValidator) bool {
	if tokens == nil {
		return false
	}
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if header == "" {
		return false
	}
	scheme, value, ok := strings.Cut(header, " ")
	if !ok {
		return false
	}
	value = strings.TrimSpace(value)
	switch {
	case strings.EqualFold(scheme, "Bearer"):
		return value != "" && tokens.Valid(value)
	case strings.EqualFold(scheme, "Basic"):
		raw, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return false
		}
		_, password, ok := strings.Cut(string(raw), ":")
		if !ok {
			return false
		}
		return password != "" && tokens.Valid(password)
	default:
		return false
	}
}

func writeGitError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, message+"\n")
}

func (h *Handler) relay(w http.ResponseWriter, r *http.Request, ep Endpoint, remote forge.GitRemote, approvedBody []byte) {
	target, err := upstreamURL(remote.URL, ep.Action, r.URL.RawQuery)
	if err != nil {
		writeGitError(w, http.StatusBadGateway, "invalid upstream repository URL")
		return
	}
	var body io.Reader
	contentLength := int64(0)
	if approvedBody != nil {
		body = bytes.NewReader(approvedBody)
		contentLength = int64(len(approvedBody))
	} else if r.Body != nil && r.Body != http.NoBody {
		body = r.Body
		contentLength = r.ContentLength
	}
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, target, body)
	if err != nil {
		writeGitError(w, http.StatusBadGateway, "failed to create upstream request")
		return
	}
	upReq.ContentLength = contentLength
	copyRequestHeaders(upReq.Header, r.Header)
	if remote.AuthHeader != "" {
		upReq.Header.Set("Authorization", remote.AuthHeader)
	}
	resp, err := h.client.Do(upReq)
	if err != nil {
		h.logger.Warn("git proxy upstream request failed", "provider", ep.Provider, "repo", ep.RepoPath, "method", r.Method, "action", string(ep.Action))
		writeGitError(w, http.StatusBadGateway, "upstream git request failed")
		return
	}
	defer resp.Body.Close()
	copyResponseHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (h *Handler) handleReceivePack(w http.ResponseWriter, r *http.Request, ep Endpoint, provider forge.Provider, remote forge.GitRemote) {
	if h.queue == nil {
		writeGitError(w, http.StatusServiceUnavailable, "git push approval is not configured")
		return
	}
	limit := h.maxReceivePackBytes
	if r.ContentLength > limit {
		writeGitError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("git push request body exceeds the limit of %d bytes", limit))
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		writeGitError(w, http.StatusBadRequest, "failed to read git push request body")
		return
	}
	if int64(len(body)) > limit {
		writeGitError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("git push request body exceeds the limit of %d bytes", limit))
		return
	}
	updates, err := ParseRefUpdates(body)
	if err != nil {
		writeGitError(w, http.StatusBadRequest, "invalid git-receive-pack request: "+err.Error())
		return
	}
	if err := checkBranchPolicy(r.Context(), provider, ep.RepoPath, updates); err != nil {
		if errors.Is(err, forge.ErrDefaultBranchWrite) {
			writeGitError(w, http.StatusForbidden, err.Error())
			return
		}
		h.logger.Warn("git proxy branch policy check failed", "provider", ep.Provider, "repo", ep.RepoPath)
		writeGitError(w, http.StatusBadGateway, "failed to verify repository default branch")
		return
	}
	req := approval.Request{
		Action:        "git.push",
		ActionLabel:   "git push",
		Provider:      ep.Provider,
		ProviderLabel: provider.Label(),
		Repository:    ep.RepoPath,
		Fields: []approval.Field{
			{Name: "対象 ref", Value: formatRefUpdates(updates)},
		},
	}
	if err := approval.ValidateRequest(req); err != nil {
		writeGitError(w, http.StatusBadRequest, "invalid push details for approval")
		return
	}
	pending, err := h.queue.Submit(req)
	if err != nil {
		switch {
		case errors.Is(err, approval.ErrBusy):
			writeGitError(w, http.StatusTooManyRequests, "too many approval requests are already pending; try again later")
		case errors.Is(err, approval.ErrClosed):
			writeGitError(w, http.StatusServiceUnavailable, "approval queue is closed; the server is shutting down")
		default:
			writeGitError(w, http.StatusServiceUnavailable, "failed to create approval request")
		}
		return
	}
	res := h.queue.Wait(r.Context(), pending)
	switch res.Kind {
	case approval.KindApproved:
		start := time.Now()
		h.forwardApprovedPush(w, r, ep, remote, body, pending.ID, start)
	case approval.KindDenied:
		writeGitError(w, http.StatusForbidden, "git push was denied by the approver; the push was not sent to the server")
	case approval.KindQuestion:
		writeGitError(w, http.StatusConflict, "the approver asked a question instead of approving; the push was not sent to the server:\n\n"+res.Question)
	case approval.KindTimeout:
		writeGitError(w, http.StatusRequestTimeout, "approval timed out before a decision; the push was not sent to the server")
	case approval.KindCanceled:
		writeGitError(w, http.StatusServiceUnavailable, "approval request was canceled before a decision; the push was not sent to the server")
	default:
		writeGitError(w, http.StatusServiceUnavailable, "approval request ended with an unknown state; the push was not sent to the server")
	}
}

func (h *Handler) forwardApprovedPush(w http.ResponseWriter, r *http.Request, ep Endpoint, remote forge.GitRemote, body []byte, id string, start time.Time) {
	target, err := upstreamURL(remote.URL, ep.Action, r.URL.RawQuery)
	if err != nil {
		h.auditActionResult(id, ep, false, start, "invalid upstream repository URL")
		writeGitError(w, http.StatusBadGateway, "invalid upstream repository URL")
		return
	}
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		h.auditActionResult(id, ep, false, start, "failed to create upstream request")
		writeGitError(w, http.StatusBadGateway, "failed to create upstream request")
		return
	}
	upReq.ContentLength = int64(len(body))
	copyRequestHeaders(upReq.Header, r.Header)
	if remote.AuthHeader != "" {
		upReq.Header.Set("Authorization", remote.AuthHeader)
	}
	resp, err := h.client.Do(upReq)
	if err != nil {
		h.logger.Warn("git proxy upstream push failed", "provider", ep.Provider, "repo", ep.RepoPath)
		h.auditActionResult(id, ep, false, start, "upstream git request failed")
		writeGitError(w, http.StatusBadGateway, "upstream git request failed")
		return
	}
	defer resp.Body.Close()
	copyResponseHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, copyErr := io.Copy(w, resp.Body)
	if copyErr != nil {
		h.auditActionResult(id, ep, false, start, "upstream response interrupted")
		return
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	h.auditActionResult(id, ep, true, start, "")
}

func (h *Handler) auditActionResult(id string, ep Endpoint, ok bool, start time.Time, errMsg string) {
	if h.audit == nil {
		return
	}
	rec := map[string]any{
		"type": "action_result", "time": time.Now().UTC().Format(time.RFC3339Nano),
		"ok": ok, "duration_ms": time.Since(start).Milliseconds(),
		"id": id, "action": "git.push", "provider": ep.Provider, "repository": ep.RepoPath,
	}
	if errMsg != "" {
		rec["error"] = errMsg
	}
	if err := h.audit.Log(rec); err != nil {
		h.logger.Warn("git proxy audit log failed")
	}
}

func checkBranchPolicy(ctx context.Context, provider forge.Provider, repo string, updates []RefUpdate) error {
	needsDefaultBranch := false
	for _, u := range updates {
		if strings.HasPrefix(u.Ref, "refs/heads/") {
			needsDefaultBranch = true
			break
		}
	}
	if !needsDefaultBranch {
		return nil
	}
	info, err := provider.GetRepository(ctx, repo)
	if err != nil {
		return fmt.Errorf("get repository default branch: %w", err)
	}
	for _, u := range updates {
		if !strings.HasPrefix(u.Ref, "refs/heads/") {
			continue
		}
		op := forge.BranchPush
		switch {
		case isZeroOID(u.NewOID):
			op = forge.BranchDelete
		case u.Force:
			op = forge.BranchForcePush
		}
		if err := forge.ValidateDirectBranchWrite(info.DefaultBranch, op, u.Ref); err != nil {
			return err
		}
	}
	return nil
}

func formatRefUpdates(updates []RefUpdate) string {
	lines := make([]string, 0, len(updates))
	for _, u := range updates {
		var line string
		switch {
		case isZeroOID(u.NewOID):
			line = fmt.Sprintf("%s (delete %s)", u.Ref, u.OldOID)
		case isZeroOID(u.OldOID):
			line = fmt.Sprintf("%s (create %s)", u.Ref, u.NewOID)
		default:
			line = fmt.Sprintf("%s (update %s..%s)", u.Ref, u.OldOID, u.NewOID)
		}
		if u.Force {
			line += " [force]"
		}
		lines = append(lines, line)
	}
	value := strings.Join(lines, "\n")
	if runes := []rune(value); len(runes) > 4000 {
		value = string(runes[:4000]) + "\n…"
	}
	return value
}

func upstreamURL(remoteURL string, action Action, rawQuery string) (string, error) {
	u, err := url.Parse(remoteURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("invalid upstream URL")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/" + string(action)
	u.RawPath = ""
	u.RawQuery = rawQuery
	return u.String(), nil
}

var proxyHopHeaders = map[string]bool{
	"connection":          true,
	"proxy-connection":    true,
	"keep-alive":          true,
	"proxy-authenticate":  true,
	"proxy-authorization": true,
	"te":                  true,
	"trailer":             true,
	"transfer-encoding":   true,
	"upgrade":             true,
}

func connectionTokens(header http.Header) map[string]bool {
	tokens := make(map[string]bool)
	for _, value := range header.Values("Connection") {
		for _, part := range strings.Split(value, ",") {
			if name := strings.ToLower(strings.TrimSpace(part)); name != "" {
				tokens[name] = true
			}
		}
	}
	return tokens
}

func copyRequestHeaders(dst, src http.Header) {
	connTokens := connectionTokens(src)
	for key, values := range src {
		lower := strings.ToLower(key)
		if lower == "authorization" || lower == "proxy-authorization" || lower == "cookie" || lower == "host" || lower == "content-length" || lower == "expect" {
			continue
		}
		if proxyHopHeaders[lower] || connTokens[lower] {
			continue
		}
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

func copyResponseHeaders(dst, src http.Header) {
	connTokens := connectionTokens(src)
	for key, values := range src {
		lower := strings.ToLower(key)
		if proxyHopHeaders[lower] || connTokens[lower] {
			continue
		}
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}
