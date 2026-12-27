package gitproxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nananek/ghetc-connector/internal/approval"
)

func requireGitAndBackend(t *testing.T) (string, string) {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git binary not found in PATH; skipping git smart HTTP integration test")
	}
	out, err := exec.Command(gitPath, "--exec-path").CombinedOutput()
	if err != nil {
		t.Fatalf("git --exec-path failed: %v\n%s", err, out)
	}
	backend := filepath.Join(strings.TrimSpace(string(out)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skipf("git-http-backend not found (%s); skipping git smart HTTP integration test", backend)
	}
	return gitPath, backend
}

func runGit(t *testing.T, gitPath, dir string, args ...string) (string, error) {
	t.Helper()
	base := []string{"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}
	cmd := exec.Command(gitPath, append(base, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func mustGit(t *testing.T, gitPath, dir string, args ...string) string {
	t.Helper()
	out, err := runGit(t, gitPath, dir, args...)
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

func newGitBackendServer(t *testing.T, backendPath, projectRoot string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cmd := exec.Command(backendPath)
		env := append(os.Environ(),
			"GIT_PROJECT_ROOT="+projectRoot,
			"GIT_HTTP_EXPORT_ALL=1",
			"REQUEST_METHOD="+r.Method,
			"PATH_INFO="+r.URL.Path,
			"QUERY_STRING="+r.URL.RawQuery,
			"CONTENT_TYPE="+r.Header.Get("Content-Type"),
			"REMOTE_ADDR=127.0.0.1",
			"SERVER_PROTOCOL=HTTP/1.1",
		)
		if r.ContentLength >= 0 {
			env = append(env, "CONTENT_LENGTH="+fmt.Sprint(r.ContentLength))
		}
		if gp := r.Header.Get("Git-Protocol"); gp != "" {
			env = append(env, "GIT_PROTOCOL="+gp, "HTTP_GIT_PROTOCOL="+gp)
		}
		cmd.Env = env
		cmd.Stdin = r.Body
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			http.Error(w, "git http-backend failed: "+err.Error()+" "+stderr.String(), http.StatusInternalServerError)
			return
		}
		data := stdout.Bytes()
		sep := []byte("\r\n\r\n")
		sepLen := len(sep)
		idx := bytes.Index(data, sep)
		if idx < 0 {
			sep = []byte("\n\n")
			sepLen = len(sep)
			idx = bytes.Index(data, sep)
		}
		if idx < 0 {
			http.Error(w, "invalid git http-backend response", http.StatusInternalServerError)
			return
		}
		headers := string(data[:idx])
		body := data[idx+sepLen:]
		status := http.StatusOK
		for _, line := range strings.Split(strings.ReplaceAll(headers, "\r\n", "\n"), "\n") {
			key, value, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			value = strings.TrimSpace(value)
			if strings.EqualFold(key, "Status") {
				code, _, _ := strings.Cut(value, " ")
				if _, err := fmt.Sscanf(code, "%d", &status); err != nil {
					status = http.StatusOK
				}
				continue
			}
			w.Header().Add(key, value)
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestGitBinaryCloneFetchPushThroughProxy(t *testing.T) {
	gitPath, backendPath := requireGitAndBackend(t)
	projectRoot := t.TempDir()
	bare := filepath.Join(projectRoot, "o", "r.git")
	if err := os.MkdirAll(filepath.Dir(bare), 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, gitPath, projectRoot, "init", "--bare", "-b", "main", bare)
	mustGit(t, gitPath, projectRoot, "--git-dir", bare, "config", "http.receivepack", "true")
	seed := t.TempDir()
	mustGit(t, gitPath, seed, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, gitPath, seed, "add", ".")
	mustGit(t, gitPath, seed, "commit", "-m", "initial")
	initialSHA := mustGit(t, gitPath, seed, "rev-parse", "HEAD")
	mustGit(t, gitPath, seed, "remote", "add", "origin", bare)
	mustGit(t, gitPath, seed, "push", "origin", "main")

	gitBackend := newGitBackendServer(t, backendPath, projectRoot)
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "full_name": "o/r", "default_branch": "main"})
	}))
	defer apiSrv.Close()

	const providerToken = "provider-secret-token"
	const clientToken = "mcp-client-token"
	var approvals atomic.Int32
	var queue *approval.Queue
	queue = approval.New(approval.Options{
		ApprovalTimeout: 30 * time.Second,
		OnNewPending: func(e approval.Entry) {
			approvals.Add(1)
			_ = queue.Decide(e.ID, approval.DecisionApprove, "", "test-approver")
		},
	})
	defer queue.Shutdown()
	registry := newTestRegistry(t, "github", gitBackend.URL, apiSrv.URL, providerToken, []string{"o/r"})
	handler := New(Config{
		Registry: registry,
		Tokens:   testTokens{clientToken: true},
		Queue:    queue,
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	proxySrv := httptest.NewServer(handler)
	defer proxySrv.Close()

	cloneURL, err := url.Parse(proxySrv.URL + "/git/github/o/r.git")
	if err != nil {
		t.Fatal(err)
	}
	cloneURL.User = url.UserPassword("git-user", clientToken)

	cloneParent := t.TempDir()
	work := filepath.Join(cloneParent, "work")
	if out, err := runGit(t, gitPath, cloneParent, "clone", cloneURL.String(), work); err != nil {
		t.Fatalf("git clone through proxy failed: %v\n%s", err, out)
	}
	if approvals.Load() != 0 {
		t.Fatalf("clone created %d approval requests", approvals.Load())
	}
	if got := mustGit(t, gitPath, work, "rev-parse", "HEAD"); got != initialSHA {
		t.Fatalf("cloned HEAD = %s, want %s", got, initialSHA)
	}

	mustGit(t, gitPath, work, "checkout", "-b", "feature")
	if err := os.WriteFile(filepath.Join(work, "feature.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, gitPath, work, "add", ".")
	mustGit(t, gitPath, work, "commit", "-m", "feature commit")
	featureSHA := mustGit(t, gitPath, work, "rev-parse", "HEAD")
	if out, err := runGit(t, gitPath, work, "push", "origin", "HEAD:refs/heads/feature"); err != nil {
		t.Fatalf("git push through proxy failed: %v\n%s", err, out)
	}
	if approvals.Load() != 1 {
		t.Fatalf("push approval count = %d, want 1", approvals.Load())
	}
	if got := mustGit(t, gitPath, projectRoot, "--git-dir", bare, "rev-parse", "refs/heads/feature"); got != featureSHA {
		t.Fatalf("pushed feature = %s, want %s", got, featureSHA)
	}

	if err := os.WriteFile(filepath.Join(seed, "second.txt"), []byte("second\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, gitPath, seed, "add", ".")
	mustGit(t, gitPath, seed, "commit", "-m", "second main commit")
	secondSHA := mustGit(t, gitPath, seed, "rev-parse", "HEAD")
	mustGit(t, gitPath, seed, "push", "origin", "main")
	if out, err := runGit(t, gitPath, work, "fetch", "origin"); err != nil {
		t.Fatalf("git fetch through proxy failed: %v\n%s", err, out)
	}
	if got := mustGit(t, gitPath, work, "rev-parse", "origin/main"); got != secondSHA {
		t.Fatalf("fetched origin/main = %s, want %s", got, secondSHA)
	}
	if approvals.Load() != 1 {
		t.Fatalf("fetch created approval requests: count=%d", approvals.Load())
	}
}
