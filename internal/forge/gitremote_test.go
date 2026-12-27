package forge

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestGitRemoteURLAndAuthHeader(t *testing.T) {
	cases := []struct {
		name     string
		kind     string
		url      string
		baseURL  string
		wantURL  string
		wantUser string
		wantPass string
	}{
		{
			name: "github default", kind: "github", baseURL: "https://api.github.com",
			wantURL: "https://github.com/o/r.git", wantUser: "x-access-token", wantPass: "tok",
		},
		{
			name: "github web url", kind: "github", url: "https://github.com", baseURL: "https://api.github.com",
			wantURL: "https://github.com/o/r.git", wantUser: "x-access-token", wantPass: "tok",
		},
		{
			name: "github api host maps to website", kind: "github", url: "https://api.github.com/", baseURL: "https://api.github.com",
			wantURL: "https://github.com/o/r.git", wantUser: "x-access-token", wantPass: "tok",
		},
		{
			name: "github enterprise custom host", kind: "github", url: "https://ghe.example.test", baseURL: "https://ghe.example.test/api/v3",
			wantURL: "https://ghe.example.test/o/r.git", wantUser: "x-access-token", wantPass: "tok",
		},
		{
			name: "gitea root url", kind: "gitea", url: "https://gitea.example.test/", baseURL: "https://gitea.example.test/api/v1",
			wantURL: "https://gitea.example.test/o/r.git", wantUser: "tok", wantPass: "",
		},
		{
			name: "gitea api url strips api path", kind: "gitea", url: "https://gitea.example.test/api/v1", baseURL: "https://gitea.example.test/api/v1",
			wantURL: "https://gitea.example.test/o/r.git", wantUser: "tok", wantPass: "",
		},
		{
			name: "gitea custom host and path", kind: "gitea", url: "https://code.example.test/gitea/api/v1/", baseURL: "https://code.example.test/gitea/api/v1",
			wantURL: "https://code.example.test/gitea/o/r.git", wantUser: "tok", wantPass: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ClientConfig{Name: tc.kind, Kind: tc.kind, URL: tc.url, BaseURL: tc.baseURL, Token: "tok", AllowedRepos: []string{"o/r"}}
			var p Provider
			var err error
			if tc.kind == "github" {
				p, err = NewGitHub(cfg)
			} else {
				p, err = NewGitea(cfg)
			}
			if err != nil {
				t.Fatal(err)
			}
			remote, err := p.GitRemote("o/r")
			if err != nil {
				t.Fatal(err)
			}
			if remote.URL != tc.wantURL {
				t.Fatalf("URL = %q, want %q", remote.URL, tc.wantURL)
			}
			if strings.Contains(remote.URL, "tok") {
				t.Fatal("token leaked into URL")
			}
			prefix := "Basic "
			if !strings.HasPrefix(remote.AuthHeader, prefix) {
				t.Fatalf("AuthHeader is not Basic: %q", remote.AuthHeader)
			}
			decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(remote.AuthHeader, prefix))
			if err != nil {
				t.Fatal(err)
			}
			user, pass, ok := strings.Cut(string(decoded), ":")
			if !ok || user != tc.wantUser || pass != tc.wantPass {
				t.Fatalf("decoded auth = %q, want user=%q pass=%q", decoded, tc.wantUser, tc.wantPass)
			}
			if _, err := p.GitRemote("other/repo"); !errors.Is(err, ErrNotAllowed) {
				t.Fatalf("disallowed repo error = %v, want ErrNotAllowed", err)
			}
			if _, err := p.GitRemote("bad"); err == nil {
				t.Fatal("invalid repo accepted")
			}
		})
	}
}

func TestDeriveGitBaseURLRejectsUnsafeURLs(t *testing.T) {
	for _, tc := range []struct {
		kind string
		url  string
	}{
		{"github", "https://user@github.com"},
		{"github", "https://github.com?x=1"},
		{"github", "ssh://github.com/o/r"},
		{"github", "https://"},
		{"gitea", "ftp://gitea.example.test"},
	} {
		if _, err := deriveGitBaseURL(tc.kind, tc.url, "https://api.example.test"); err == nil {
			t.Errorf("deriveGitBaseURL(%q, %q) succeeded", tc.kind, tc.url)
		}
	}
}
