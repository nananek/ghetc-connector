package mcpserver

import (
	"context"
	"net/http"
	"testing"

	"github.com/nananek/ghetc-connector/internal/forge"
)

func newReadToolsService(t *testing.T, publicURL string) *Service {
	t.Helper()
	provider, err := forge.NewGitHub(forge.ClientConfig{
		Name: "github", BaseURL: "https://api.github.com", Token: "tok", AllowedRepos: []string{"o/r"},
	})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := forge.NewRegistry([]forge.Provider{provider})
	if err != nil {
		t.Fatal(err)
	}
	var opts []Option
	if publicURL != "" {
		opts = append(opts, WithPublicURL(publicURL))
	}
	return New(registry, nil, nil, false, nil, opts...)
}

func contextWithHeaders(headers http.Header) context.Context {
	if headers == nil {
		return context.Background()
	}
	return context.WithValue(context.Background(), requestHeadersKey{}, headers)
}

func TestGetGitRemoteURLUsesPublicURL(t *testing.T) {
	cases := []struct {
		name      string
		publicURL string
		headers   http.Header
		want      string
	}{
		{
			name:      "https public url ignores localhost host",
			publicURL: "https://ghetc.tail2c8c7.ts.net",
			headers:   http.Header{"Host": {"localhost"}, "X-Ghetc-Request-Proto": {"http"}},
			want:      "https://ghetc.tail2c8c7.ts.net/git/github/o/r.git",
		},
		{
			name:      "http public url with trailing slash",
			publicURL: "http://ghetc.example.test/",
			headers:   http.Header{"Host": {"localhost"}},
			want:      "http://ghetc.example.test/git/github/o/r.git",
		},
		{
			name:      "public url with path prefix",
			publicURL: "https://ghetc.example.test/base/",
			headers:   http.Header{"Host": {"localhost"}},
			want:      "https://ghetc.example.test/base/git/github/o/r.git",
		},
		{
			name:      "public url works without request headers",
			publicURL: "https://ghetc.example.test",
			headers:   nil,
			want:      "https://ghetc.example.test/git/github/o/r.git",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newReadToolsService(t, tc.publicURL)
			out, err := svc.getGitRemoteURL(contextWithHeaders(tc.headers), RepoInput{Provider: "github", Repo: "o/r"})
			if err != nil {
				t.Fatal(err)
			}
			if out.URL != tc.want {
				t.Fatalf("URL = %q, want %q", out.URL, tc.want)
			}
		})
	}
}

func TestGetGitRemoteURLFallsBackToRequestHost(t *testing.T) {
	cases := []struct {
		name    string
		headers http.Header
		want    string
	}{
		{
			name:    "host and proto headers",
			headers: http.Header{"Host": {"localhost:8080"}, "X-Ghetc-Request-Proto": {"http"}},
			want:    "http://localhost:8080/git/github/o/r.git",
		},
		{
			name: "proxy metadata headers take precedence",
			headers: http.Header{
				"Host":                  {"localhost"},
				"X-Ghetc-Request-Host":  {"proxy.example.test"},
				"X-Ghetc-Request-Proto": {"https"},
			},
			want: "https://proxy.example.test/git/github/o/r.git",
		},
		{
			name:    "https default when proto missing",
			headers: http.Header{"Host": {"ghetc.example.test"}},
			want:    "https://ghetc.example.test/git/github/o/r.git",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newReadToolsService(t, "")
			out, err := svc.getGitRemoteURL(contextWithHeaders(tc.headers), RepoInput{Provider: "github", Repo: "o/r"})
			if err != nil {
				t.Fatal(err)
			}
			if out.URL != tc.want {
				t.Fatalf("URL = %q, want %q", out.URL, tc.want)
			}
		})
	}

	svc := newReadToolsService(t, "")
	if _, err := svc.getGitRemoteURL(contextWithHeaders(nil), RepoInput{Provider: "github", Repo: "o/r"}); err == nil {
		t.Fatal("missing request headers accepted")
	}
	if _, err := svc.getGitRemoteURL(contextWithHeaders(http.Header{"Host": {"bad/host"}}), RepoInput{Provider: "github", Repo: "o/r"}); err == nil {
		t.Fatal("invalid request host accepted")
	}
}
