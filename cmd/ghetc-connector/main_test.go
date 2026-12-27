package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/nananek/ghetc-connector/internal/config"
)

func runWithIO(t *testing.T, input string, fn func() error) (string, error) {
	t.Helper()
	dir := t.TempDir()
	inPath := filepath.Join(dir, "in")
	outPath := filepath.Join(dir, "out")
	if err := os.WriteFile(inPath, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(inPath)
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(outPath)
	if err != nil {
		_ = in.Close()
		t.Fatal(err)
	}
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = in, out
	defer func() {
		os.Stdin, os.Stdout = oldIn, oldOut
		_ = in.Close()
		_ = out.Close()
	}()
	runErr := fn()
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), runErr
}

func TestHashPasswordCommand(t *testing.T) {
	out, err := runWithIO(t, "correct horse battery staple\n", func() error {
		return runHashPassword(nil)
	})
	if err != nil {
		t.Fatalf("hash-password: %v", err)
	}
	hash := strings.TrimSpace(out)
	if !strings.HasPrefix(hash, "$2") {
		t.Fatalf("output is not a bcrypt hash: %q", out)
	}
	if strings.Contains(out, "correct horse") {
		t.Fatal("hash-password output contains plaintext password")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("correct horse battery staple")); err != nil {
		t.Fatalf("hash does not match input password: %v", err)
	}

	for _, tc := range []struct {
		name  string
		input string
		args  []string
	}{
		{"empty", "", nil},
		{"only newline", "\n", nil},
		{"multiline", "line1\nline2\n", nil},
		{"too long", strings.Repeat("a", 73) + "\n", nil},
		{"unexpected arg", "secret\n", []string{"extra"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := runWithIO(t, tc.input, func() error { return runHashPassword(tc.args) }); err == nil {
				t.Fatal("invalid input accepted")
			}
		})
	}
}

func TestHealthcheckCommand(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ok.Close()
	if err := runHealthcheck([]string{"--url", ok.URL + "/healthz"}); err != nil {
		t.Fatalf("healthy endpoint rejected: %v", err)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unhealthy", http.StatusServiceUnavailable)
	}))
	defer bad.Close()
	if err := runHealthcheck([]string{"--url", bad.URL + "/healthz"}); err == nil {
		t.Fatal("unhealthy endpoint accepted")
	}
	if err := runHealthcheck([]string{"--url", ok.URL + "/healthz", "extra"}); err == nil {
		t.Fatal("unexpected argument accepted")
	}
}

func TestVersionCommand(t *testing.T) {
	out, err := runWithIO(t, "", func() error { return run([]string{"version"}) })
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) == "" {
		t.Fatal("version printed nothing")
	}
}

func TestBuildProvidersPassesURLForGitRemote(t *testing.T) {
	cfg := &config.Config{Remote: map[string]config.ProviderConfig{
		"github": {
			Name: "GitHub", Type: "github", URL: "https://github.com", BaseURL: "https://api.github.com",
			Token: "gh-token", AllowedRepos: []string{"o/r"},
		},
		"gitea": {
			Name: "Gitea", Type: "gitea", URL: "https://gitea.example.test/api/v1", BaseURL: "https://gitea.example.test/api/v1",
			Token: "gt-token", AllowedRepos: []string{"o/r"},
		},
	}}
	providers, err := buildProviders(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"github": "https://github.com/o/r.git",
		"gitea":  "https://gitea.example.test/o/r.git",
	}
	for _, p := range providers {
		remote, err := p.GitRemote("o/r")
		if err != nil {
			t.Fatal(err)
		}
		if remote.URL != want[p.Name()] {
			t.Errorf("%s git URL = %q, want %q", p.Name(), remote.URL, want[p.Name()])
		}
	}
}
