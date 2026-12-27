package forge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestGitHubForkRepository(t *testing.T) {
	cases := []struct {
		name string
		in   ForkCreate
		want map[string]any
	}{
		{"no optional fields", ForkCreate{}, map[string]any{}},
		{"name only", ForkCreate{Name: "renamed"}, map[string]any{"name": "renamed"}},
		{"organization only", ForkCreate{Organization: "dest"}, map[string]any{"organization": "dest"}},
		{"name and organization", ForkCreate{Name: "renamed", Organization: "dest"}, map[string]any{"name": "renamed", "organization": "dest"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body map[string]any
			srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, raw []byte) {
				if r.Method != http.MethodPost || r.URL.Path != "/repos/o/r/forks" {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer tok" {
					t.Errorf("Authorization = %q", got)
				}
				if got := r.Header.Get("X-GitHub-Api-Version"); got != "2022-11-28" {
					t.Errorf("X-GitHub-Api-Version = %q", got)
				}
				if got := r.Header.Get("Content-Type"); got != "application/json" {
					t.Errorf("Content-Type = %q", got)
				}
				if got := r.Header.Get("User-Agent"); got != userAgent {
					t.Errorf("User-Agent = %q", got)
				}
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Errorf("decode body: %v", err)
				}
				writeJSON(w, http.StatusAccepted, map[string]any{
					"id": 42, "full_name": "dest/renamed", "name": "renamed", "owner": map[string]any{"login": "dest"},
					"private": true, "fork": true, "default_branch": "develop",
					"html_url": "https://github.com/dest/renamed", "updated_at": "2026-12-27T00:00:00Z",
				})
			})
			p, err := NewGitHub(ClientConfig{Name: "github", BaseURL: srv.URL, Token: "tok", AllowedRepos: []string{"o/r"}})
			if err != nil {
				t.Fatal(err)
			}
			repo, err := p.ForkRepository(context.Background(), "o/r", tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if len(body) != len(tc.want) {
				t.Fatalf("request body = %#v, want %#v", body, tc.want)
			}
			for k, v := range tc.want {
				if body[k] != v {
					t.Fatalf("request body %s = %v, want %v (body=%#v)", k, body[k], v, body)
				}
			}
			if repo.Provider != "github" || repo.ID != 42 || repo.FullName != "dest/renamed" || repo.Owner != "dest" ||
				repo.Name != "renamed" || !repo.Private || !repo.Fork || repo.DefaultBranch != "develop" ||
				repo.HTMLURL != "https://github.com/dest/renamed" || repo.UpdatedAt != "2026-12-27T00:00:00Z" {
				t.Fatalf("forked repository = %+v", repo)
			}
		})
	}
}

func TestGiteaForkRepository(t *testing.T) {
	var body map[string]any
	srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, raw []byte) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/o/r/forks" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "token tok" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		if got := r.Header.Get("User-Agent"); got != userAgent {
			t.Errorf("User-Agent = %q", got)
		}
		_ = json.Unmarshal(raw, &body)
		writeJSON(w, http.StatusAccepted, map[string]any{
			"id": 7, "full_name": "dest/fork", "name": "fork", "owner": map[string]any{"login": "dest"},
			"fork": true, "default_branch": "main", "html_url": "https://gitea.example/dest/fork",
		})
	})
	p, err := NewGitea(ClientConfig{Name: "gitea", BaseURL: srv.URL, Token: "tok", AllowedRepos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := p.ForkRepository(context.Background(), "o/r", ForkCreate{Name: "fork", Organization: "dest"})
	if err != nil {
		t.Fatal(err)
	}
	if body["name"] != "fork" || body["organization"] != "dest" || len(body) != 2 {
		t.Fatalf("request body = %#v", body)
	}
	if repo.Provider != "gitea" || repo.ID != 7 || repo.FullName != "dest/fork" || repo.Owner != "dest" ||
		repo.Name != "fork" || !repo.Fork || repo.DefaultBranch != "main" || repo.HTMLURL != "https://gitea.example/dest/fork" {
		t.Fatalf("forked repository = %+v", repo)
	}
}

func TestForkRepositoryErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		provider   string
		status     int
		payload    string
		wantStatus int
		wantMsg    string
		notFound   bool
	}{
		{"github 404", "github", http.StatusNotFound, `{"message":"Not Found"}`, 404, "Not Found", true},
		{"github 403", "github", http.StatusForbidden, `{"message":"Resource not accessible by personal access token"}`, 403, "Resource not accessible", false},
		{"github 422", "github", http.StatusUnprocessableEntity, `{"message":"Validation Failed","errors":[{"resource":"Repository","field":"name","code":"custom","message":"name already exists on this account"}]}`, 422, "name already exists on this account", false},
		{"gitea 422", "gitea", http.StatusUnprocessableEntity, `{"message":"repo name is invalid"}`, 422, "repo name is invalid", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, raw []byte) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.payload))
			})
			var p Provider
			var err error
			if tc.provider == "github" {
				p, err = NewGitHub(ClientConfig{Name: tc.provider, BaseURL: srv.URL, Token: "secret-token", AllowedRepos: []string{"o/r"}})
			} else {
				p, err = NewGitea(ClientConfig{Name: tc.provider, BaseURL: srv.URL, Token: "secret-token", AllowedRepos: []string{"o/r"}})
			}
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.ForkRepository(context.Background(), "o/r", ForkCreate{Name: "r"})
			if err == nil {
				t.Fatal("expected error")
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error %T %v is not *APIError", err, err)
			}
			if apiErr.Status != tc.wantStatus || apiErr.Method != http.MethodPost || apiErr.Path != "/repos/o/r/forks" {
				t.Fatalf("APIError = %+v", apiErr)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) || !strings.Contains(err.Error(), "HTTP 4") {
				t.Fatalf("error = %v, want message %q and status", err, tc.wantMsg)
			}
			if errors.Is(err, ErrNotFound) != tc.notFound {
				t.Fatalf("errors.Is(ErrNotFound) = %v, want %v", errors.Is(err, ErrNotFound), tc.notFound)
			}
			if strings.Contains(err.Error(), "secret-token") {
				t.Fatalf("error leaked token: %v", err)
			}
		})
	}
}

func TestForkRepositoryRejectsDisallowedSourceBeforeHTTP(t *testing.T) {
	srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, raw []byte) {
		t.Errorf("unexpected HTTP request %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", http.StatusInternalServerError)
	})
	p, err := NewGitHub(ClientConfig{Name: "github", BaseURL: srv.URL, Token: "tok", AllowedRepos: []string{"allowed/repo"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.ForkRepository(context.Background(), "o/r", ForkCreate{}); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("error = %v, want ErrNotAllowed", err)
	}
	srv.mu.Lock()
	requests := len(srv.requests)
	srv.mu.Unlock()
	if requests != 0 {
		t.Fatalf("HTTP requests = %d, want 0", requests)
	}
}

func requestCount(cs *captureServer) int {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return len(cs.requests)
}

func TestGetAuthenticatedUser(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider string
	}{
		{"github", "github"},
		{"gitea", "gitea"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, raw []byte) {
				if r.Method != http.MethodGet || r.URL.Path != "/user" {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				if tc.provider == "github" {
					if got := r.Header.Get("Authorization"); got != "Bearer tok" {
						t.Errorf("Authorization = %q", got)
					}
					if got := r.Header.Get("X-GitHub-Api-Version"); got != "2022-11-28" {
						t.Errorf("X-GitHub-Api-Version = %q", got)
					}
				} else if got := r.Header.Get("Authorization"); got != "token tok" {
					t.Errorf("Authorization = %q", got)
				}
				if got := r.Header.Get("User-Agent"); got != userAgent {
					t.Errorf("User-Agent = %q", got)
				}
				writeJSON(w, http.StatusOK, map[string]any{"login": "octocat"})
			})
			var p Provider
			var err error
			if tc.provider == "github" {
				p, err = NewGitHub(ClientConfig{Name: "github", BaseURL: srv.URL, Token: "tok"})
			} else {
				p, err = NewGitea(ClientConfig{Name: "gitea", BaseURL: srv.URL, Token: "tok"})
			}
			if err != nil {
				t.Fatal(err)
			}
			login, err := p.GetAuthenticatedUser(context.Background())
			if err != nil || login != "octocat" {
				t.Fatalf("GetAuthenticatedUser = %q, %v", login, err)
			}
		})
	}

	t.Run("missing login", func(t *testing.T) {
		srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, raw []byte) {
			writeJSON(w, http.StatusOK, map[string]any{"id": 1})
		})
		p, err := NewGitHub(ClientConfig{Name: "github", BaseURL: srv.URL, Token: "tok"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.GetAuthenticatedUser(context.Background()); err == nil || !strings.Contains(err.Error(), "did not include login") {
			t.Fatalf("error = %v, want missing login error", err)
		}
	})

	t.Run("error preserves APIError", func(t *testing.T) {
		srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, raw []byte) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"bad credentials"}`))
		})
		p, err := NewGitHub(ClientConfig{Name: "github", BaseURL: srv.URL, Token: "secret-token"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.GetAuthenticatedUser(context.Background())
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized || apiErr.Path != "/user" {
			t.Fatalf("error = %#v / %v, want APIError for GET /user", apiErr, err)
		}
		if strings.Contains(err.Error(), "secret-token") {
			t.Fatalf("error leaked token: %v", err)
		}
	})
}

func TestResolveForkDestination(t *testing.T) {
	noHTTP := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, raw []byte) {
		t.Errorf("unexpected HTTP request %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", http.StatusInternalServerError)
	})
	restrictedNoHTTP, err := NewGitHub(ClientConfig{Name: "github", BaseURL: noHTTP.URL, Token: "tok", AllowedRepos: []string{"o/r", "dest/r", "dest/new"}})
	if err != nil {
		t.Fatal(err)
	}
	unrestricted, err := NewGitHub(ClientConfig{Name: "github", BaseURL: noHTTP.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("explicit organization allowed without user lookup", func(t *testing.T) {
		dest, err := ResolveForkDestination(context.Background(), restrictedNoHTTP, "o/r", "new", "dest")
		if err != nil {
			t.Fatal(err)
		}
		if dest != (ForkDestination{Organization: "dest", Name: "new", FullName: "dest/new"}) {
			t.Fatalf("destination = %+v", dest)
		}
		if got := requestCount(noHTTP); got != 0 {
			t.Fatalf("HTTP requests = %d, want 0", got)
		}
	})

	t.Run("explicit organization disallowed", func(t *testing.T) {
		p, err := NewGitHub(ClientConfig{Name: "github", BaseURL: noHTTP.URL, Token: "tok", AllowedRepos: []string{"o/r"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ResolveForkDestination(context.Background(), p, "o/r", "other", "dest"); !errors.Is(err, ErrNotAllowed) {
			t.Fatalf("error = %v, want ErrNotAllowed", err)
		}
	})

	t.Run("omitted organization resolves authenticated user", func(t *testing.T) {
		userSrv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, raw []byte) {
			if r.Method != http.MethodGet || r.URL.Path != "/user" {
				t.Errorf("request = %s %s", r.Method, r.URL.Path)
			}
			writeJSON(w, http.StatusOK, map[string]any{"login": "me"})
		})
		p, err := NewGitHub(ClientConfig{Name: "github", BaseURL: userSrv.URL, Token: "tok", AllowedRepos: []string{"o/r", "me/new", "me/r"}})
		if err != nil {
			t.Fatal(err)
		}
		dest, err := ResolveForkDestination(context.Background(), p, "o/r", "new", "")
		if err != nil {
			t.Fatal(err)
		}
		if dest != (ForkDestination{Organization: "me", Name: "new", FullName: "me/new"}) {
			t.Fatalf("destination = %+v", dest)
		}
		dest, err = ResolveForkDestination(context.Background(), p, "o/r", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if dest != (ForkDestination{Organization: "me", Name: "r", FullName: "me/r"}) {
			t.Fatalf("default name destination = %+v", dest)
		}
		if got := requestCount(userSrv); got != 2 {
			t.Fatalf("GET /user calls = %d, want 2", got)
		}
	})

	t.Run("omitted organization disallowed after lookup", func(t *testing.T) {
		userSrv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, raw []byte) {
			writeJSON(w, http.StatusOK, map[string]any{"login": "me"})
		})
		p, err := NewGitHub(ClientConfig{Name: "github", BaseURL: userSrv.URL, Token: "tok", AllowedRepos: []string{"o/r"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ResolveForkDestination(context.Background(), p, "o/r", "new", ""); !errors.Is(err, ErrNotAllowed) {
			t.Fatalf("error = %v, want ErrNotAllowed", err)
		}
		if got := requestCount(userSrv); got != 1 {
			t.Fatalf("GET /user calls = %d, want 1", got)
		}
	})

	t.Run("authenticated user lookup failure", func(t *testing.T) {
		userSrv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, raw []byte) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"forbidden"}`))
		})
		p, err := NewGitHub(ClientConfig{Name: "github", BaseURL: userSrv.URL, Token: "secret-token", AllowedRepos: []string{"o/r"}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = ResolveForkDestination(context.Background(), p, "o/r", "new", "")
		if err == nil || !strings.Contains(err.Error(), "resolve authenticated user") || !strings.Contains(err.Error(), "forbidden") {
			t.Fatalf("error = %v", err)
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden || apiErr.Path != "/user" {
			t.Fatalf("error = %#v / %v, want wrapped APIError for GET /user", apiErr, err)
		}
		if strings.Contains(err.Error(), "secret-token") {
			t.Fatalf("error leaked token: %v", err)
		}
	})

	t.Run("unrestricted destination skips user lookup", func(t *testing.T) {
		dest, err := ResolveForkDestination(context.Background(), unrestricted, "o/r", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if dest != (ForkDestination{Name: "r"}) {
			t.Fatalf("destination = %+v", dest)
		}
		if got := requestCount(noHTTP); got != 0 {
			t.Fatalf("HTTP requests = %d, want 0", got)
		}
	})

	t.Run("invalid inputs and disallowed source", func(t *testing.T) {
		if _, err := ResolveForkDestination(context.Background(), unrestricted, "o/r", "bad name", ""); err == nil {
			t.Fatal("invalid name accepted")
		}
		if _, err := ResolveForkDestination(context.Background(), unrestricted, "o/r", "", "bad org"); err == nil {
			t.Fatal("invalid organization accepted")
		}
		if _, err := ResolveForkDestination(context.Background(), restrictedNoHTTP, "other/r", "", "dest"); !errors.Is(err, ErrNotAllowed) {
			t.Fatalf("disallowed source error = %v, want ErrNotAllowed", err)
		}
		if got := requestCount(noHTTP); got != 0 {
			t.Fatalf("HTTP requests = %d, want 0", got)
		}
	})
}
