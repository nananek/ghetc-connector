package forge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/nananek/ghetc-connector/internal/httpclient"
)

const (
	maxJSONResponseBytes = 16 << 20
	maxRawResponseBytes  = 24 << 20
	userAgent            = "ghetc-connector/1.0"
)

type apiClient struct {
	name         string
	label        string
	kind         string
	baseURL      string
	gitBaseURL   string
	token        string
	httpClient   *http.Client
	allowedRepos map[string]struct{}
}

type ClientConfig struct {
	Name         string
	Label        string
	Kind         string
	URL          string // configured web URL used to derive git remote URLs
	BaseURL      string // API base URL
	Token        string
	AllowedRepos []string
	HTTPClient   *http.Client
}

func newAPIClient(cfg ClientConfig) (*apiClient, error) {
	if err := ValidateProviderName(cfg.Name); err != nil {
		return nil, fmt.Errorf("invalid provider name: %w", err)
	}
	if cfg.Kind != "github" && cfg.Kind != "gitea" {
		return nil, fmt.Errorf("provider %q: type must be github or gitea", cfg.Name)
	}
	u, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("provider %q: invalid base_url", cfg.Name)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("provider %q: base_url must use https or http", cfg.Name)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("provider %q: base_url must not contain userinfo, query, or fragment", cfg.Name)
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, fmt.Errorf("provider %q: token is empty", cfg.Name)
	}
	for _, r := range cfg.Token {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return nil, fmt.Errorf("provider %q: token contains whitespace or control characters", cfg.Name)
		}
	}
	allowed := make(map[string]struct{}, len(cfg.AllowedRepos))
	for _, repo := range cfg.AllowedRepos {
		repo = strings.TrimSpace(repo)
		if err := ValidateRepo(repo); err != nil {
			return nil, fmt.Errorf("provider %q: allowed_repos: %w", cfg.Name, err)
		}
		allowed[strings.ToLower(repo)] = struct{}{}
	}
	gitBase, err := deriveGitBaseURL(cfg.Kind, cfg.URL, cfg.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("provider %q: %w", cfg.Name, err)
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second, Transport: httpclient.Shared()}
	}
	return &apiClient{
		name:         cfg.Name,
		label:        cfg.Label,
		kind:         cfg.Kind,
		baseURL:      strings.TrimRight(u.String(), "/"),
		gitBaseURL:   gitBase,
		token:        cfg.Token,
		httpClient:   hc,
		allowedRepos: allowed,
	}, nil
}

func (c *apiClient) Name() string { return c.name }
func (c *apiClient) Label() string {
	if c.label != "" {
		return c.label
	}
	return c.name
}
func (c *apiClient) Type() string { return c.kind }

func (c *apiClient) CheckRepo(repo string) error {
	if err := ValidateRepo(repo); err != nil {
		return err
	}
	if len(c.allowedRepos) == 0 {
		return nil
	}
	if _, ok := c.allowedRepos[strings.ToLower(repo)]; !ok {
		return fmt.Errorf("%w: %s", ErrNotAllowed, repo)
	}
	return nil
}

func (c *apiClient) GitRemote(repo string) (GitRemote, error) {
	if err := c.CheckRepo(repo); err != nil {
		return GitRemote{}, err
	}
	owner, name, _ := strings.Cut(repo, "/")
	cloneURL := strings.TrimRight(c.gitBaseURL, "/") + "/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + ".git"
	var authHeader string
	switch c.kind {
	case "github":
		authHeader = "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+c.token))
	case "gitea":
		authHeader = "Basic " + base64.StdEncoding.EncodeToString([]byte(c.token+":"))
	}
	return GitRemote{URL: cloneURL, AuthHeader: authHeader}, nil
}

// deriveGitBaseURL converts the configured web URL into the base for git
// smart HTTP URLs. API base paths such as /api/v3 and /api/v1 are stripped, and
// api.github.com maps to github.com.
func deriveGitBaseURL(kind, configuredURL, apiBaseURL string) (string, error) {
	raw := strings.TrimSpace(configuredURL)
	if raw == "" {
		switch kind {
		case "github":
			raw = "https://github.com"
		case "gitea":
			raw = apiBaseURL
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("invalid git URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("git URL must not contain userinfo, query, or fragment")
	}
	switch kind {
	case "github":
		if strings.EqualFold(u.Host, "api.github.com") {
			u.Host = "github.com"
			u.Scheme = "https"
		}
		u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/api/v3")
	case "gitea":
		u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/api/v1")
	}
	u.RawPath = ""
	u.Path = strings.TrimRight(u.Path, "/")
	return strings.TrimRight(u.String(), "/"), nil
}

func (c *apiClient) repoAllowed(repo string) bool {
	if len(c.allowedRepos) == 0 {
		return true
	}
	_, ok := c.allowedRepos[strings.ToLower(repo)]
	return ok
}

func (c *apiClient) reposRestricted() bool { return len(c.allowedRepos) > 0 }

// GetAuthenticatedUser returns the login of the token's user from GET /user.
func (c *apiClient) GetAuthenticatedUser(ctx context.Context) (string, error) {
	var raw ghUser
	if err := c.doJSON(ctx, http.MethodGet, "/user", nil, nil, &raw); err != nil {
		return "", err
	}
	login := strings.TrimSpace(raw.Login)
	if login == "" {
		return "", fmt.Errorf("%s GET /user: response did not include login", c.name)
	}
	return login, nil
}

func (c *apiClient) repoPath(repo string, suffix ...string) (string, error) {
	if err := c.CheckRepo(repo); err != nil {
		return "", err
	}
	owner, name, _ := strings.Cut(repo, "/")
	parts := []string{"repos", owner, name}
	parts = append(parts, suffix...)
	return "/" + joinEscaped(parts...), nil
}

func joinEscaped(parts ...string) string {
	escaped := make([]string, len(parts))
	for i, p := range parts {
		escaped[i] = url.PathEscape(p)
	}
	return strings.Join(escaped, "/")
}

func escapePathSegments(p string) (string, error) {
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return "", fmt.Errorf("path is required")
	}
	parts := strings.Split(p, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("path contains an invalid segment")
		}
		for _, r := range part {
			if unicode.IsControl(r) {
				return "", fmt.Errorf("path contains a control character")
			}
		}
	}
	return joinEscaped(parts...), nil
}

func (c *apiClient) newRequest(ctx context.Context, method, path string, query url.Values, body any) (*http.Request, error) {
	raw := c.baseURL + path
	if len(query) > 0 {
		raw += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, raw, reader)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.kind == "github" {
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	} else {
		req.Header.Set("Authorization", "token "+c.token)
	}
	return req, nil
}

func (c *apiClient) do(ctx context.Context, method, path string, query url.Values, body any) ([]byte, http.Header, error) {
	req, err := c.newRequest(ctx, method, path, query, body)
	if err != nil {
		return nil, nil, err
	}
	resp, err := httpclient.DoWithRetry(c.httpClient, req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, nil, fmt.Errorf("%s %s %s: %w", c.name, method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONResponseBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("%s %s %s: read response: %w", c.name, method, path, err)
	}
	if len(data) > maxJSONResponseBytes {
		return nil, nil, fmt.Errorf("%s %s %s: response exceeds %d bytes", c.name, method, path, maxJSONResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.Header, c.apiError(method, path, resp.StatusCode, data)
	}
	return data, resp.Header, nil
}

func (c *apiClient) apiError(method, path string, status int, data []byte) error {
	var payload struct {
		Message string            `json:"message"`
		Error   string            `json:"error"`
		Errors  []json.RawMessage `json:"errors"`
	}
	_ = json.Unmarshal(data, &payload)
	msg := payload.Message
	if msg == "" {
		msg = payload.Error
	}
	details := errorDetails(payload.Errors)
	if details != "" {
		if msg == "" {
			msg = details
		} else {
			msg += ": " + details
		}
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	msg = sanitizeError(msg)
	return &APIError{Provider: c.name, Method: method, Path: path, Status: status, Message: msg}
}

func errorDetails(raws []json.RawMessage) string {
	parts := make([]string, 0, len(raws))
	for _, raw := range raws {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			if s = strings.TrimSpace(s); s != "" {
				parts = append(parts, s)
			}
			continue
		}
		var obj struct {
			Resource string `json:"resource"`
			Field    string `json:"field"`
			Code     string `json:"code"`
			Message  string `json:"message"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			continue
		}
		var pieces []string
		if obj.Message != "" {
			pieces = append(pieces, obj.Message)
		} else if obj.Code != "" {
			pieces = append(pieces, obj.Code)
		}
		if obj.Field != "" {
			pieces = append(pieces, "field "+obj.Field)
		}
		if obj.Resource != "" {
			pieces = append(pieces, "resource "+obj.Resource)
		}
		if len(pieces) > 0 {
			parts = append(parts, strings.Join(pieces, ", "))
		}
	}
	return strings.Join(parts, "; ")
}

func sanitizeError(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) {
			r = ' '
		}
		b.WriteRune(r)
		if b.Len() >= 500 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func (c *apiClient) doJSON(ctx context.Context, method, path string, query url.Values, body, out any) error {
	data, _, err := c.do(ctx, method, path, query, body)
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s %s %s: decode response: %w", c.name, method, path, err)
	}
	return nil
}

// doRaw downloads a non-JSON resource. Redirects are followed by the HTTP
// client; net/http drops Authorization when the redirect changes host.
func (c *apiClient) doRaw(ctx context.Context, path string, query url.Values) ([]byte, string, error) {
	req, err := c.newRequest(ctx, http.MethodGet, path, query, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "*/*")
	resp, err := httpclient.DoWithRetry(c.httpClient, req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, "", fmt.Errorf("%s GET %s: %w", c.name, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRawResponseBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("%s GET %s: read response: %w", c.name, path, err)
	}
	if len(data) > maxRawResponseBytes {
		return nil, "", fmt.Errorf("%s GET %s: response exceeds %d bytes", c.name, path, maxRawResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", c.apiError(http.MethodGet, path, resp.StatusCode, data)
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func apiTime(t time.Time) string { return formatTime(t) }

func queryInt(page, limit int, gitea bool) url.Values {
	q := url.Values{}
	q.Set("page", fmt.Sprint(page))
	if gitea {
		q.Set("limit", fmt.Sprint(limit))
	} else {
		q.Set("per_page", fmt.Sprint(limit))
	}
	return q
}
