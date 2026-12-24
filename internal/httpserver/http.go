// Package httpserver exposes the MCP Streamable HTTP endpoint behind bearer
// authentication and a minimal unauthenticated health endpoint.
package httpserver

import (
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxRequestBodyBytes = 2 << 20

type Handler struct {
	mcp    *mcp.StreamableHTTPHandler
	token  [32]byte
	logger *slog.Logger
}

// New builds the HTTP handler. The MCP endpoint ignores Mcp-Session-Id and
// handles each request statelessly, which works behind tailscale serve and
// through container restarts.
func New(server *mcp.Server, bearerToken string, logger *slog.Logger, keepAlive time.Duration) http.Handler {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(discard{}, nil))
	}
	if keepAlive <= 0 {
		keepAlive = 15 * time.Second
	}
	h := &Handler{
		mcp: mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
			Stateless:           true,
			Logger:              logger,
			StreamKeepAlive:     keepAlive,
			MaxRequestBodyBytes: maxRequestBodyBytes,
		}),
		token:  sha256.Sum256([]byte(bearerToken)),
		logger: logger,
	}
	return h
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
		http.NotFound(w, r)
	}
}

func (h *Handler) authorized(r *http.Request) bool {
	header := r.Header.Get("Authorization")
	scheme, value, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	got := sha256.Sum256([]byte(value))
	return subtle.ConstantTimeCompare(got[:], h.token[:]) == 1
}
