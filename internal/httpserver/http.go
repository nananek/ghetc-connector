// Package httpserver exposes the MCP Streamable HTTP endpoint and the
// authenticated Web console behind a minimal unauthenticated health endpoint.
package httpserver

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxRequestBodyBytes = 2 << 20

type TokenValidator interface {
	Valid(token string) bool
}

type Handler struct {
	mcp    *mcp.StreamableHTTPHandler
	tokens TokenValidator
	web    http.Handler
	logger *slog.Logger
}

// New builds the HTTP handler. The MCP endpoint uses issued bearer tokens and
// handles each request statelessly, which works through tailscale serve and
// container restarts. Other paths are delegated to the Web console.
func New(server *mcp.Server, tokens TokenValidator, web http.Handler, logger *slog.Logger, keepAlive time.Duration) http.Handler {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discard{}, nil))
	}
	if keepAlive <= 0 {
		keepAlive = 15 * time.Second
	}
	return &Handler{
		mcp: mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
			Stateless:           true,
			Logger:              logger,
			StreamKeepAlive:     keepAlive,
			MaxRequestBodyBytes: maxRequestBodyBytes,
		}),
		tokens: tokens,
		web:    web,
		logger: logger,
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	switch r.URL.Path {
	case "/healthz":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("ok\n"))
		}
	case "/mcp":
		if !h.authorized(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="ghetc-connector"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		h.mcp.ServeHTTP(w, r)
	default:
		if h.web == nil {
			http.NotFound(w, r)
			return
		}
		h.web.ServeHTTP(w, r)
	}
}

func (h *Handler) authorized(r *http.Request) bool {
	header := r.Header.Get("Authorization")
	scheme, value, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	value = strings.TrimSpace(value)
	if value == "" || h.tokens == nil {
		return false
	}
	return h.tokens.Valid(value)
}
