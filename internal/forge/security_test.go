package forge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestValidateRepoSecurity(t *testing.T) {
	for _, repo := range []string{
		"o/r", "owner/repo.name", "a-b_c/d-e_f", "Org/Repo",
	} {
		if err := ValidateRepo(repo); err != nil {
			t.Errorf("valid repo %q rejected: %v", repo, err)
		}
	}
	for _, repo := range []string{
		"", "o", "o/r/extra", "o/../r", "../r", "o/r x", "-o/r", "o/-r",
		"o/.", "o/..", "o/r\n", "o/r?x", "o/r#x", "o%2fr", "o/r\\x",
		strings.Repeat("a", 101) + "/r",
	} {
		if err := ValidateRepo(repo); err == nil {
			t.Errorf("unsafe repo %q accepted", repo)
		}
	}
}

func TestValidateProviderNameSecurity(t *testing.T) {
	for _, name := range []string{"github", "gitea-2", "my_provider", "a1"} {
		if err := ValidateProviderName(name); err != nil {
			t.Errorf("valid provider name %q rejected: %v", name, err)
		}
	}
	for _, name := range []string{"", "GitHub", "-github", "_github", "git hub", "git/hub", strings.Repeat("a", 33)} {
		if err := ValidateProviderName(name); err == nil {
			t.Errorf("unsafe provider name %q accepted", name)
		}
	}
}

func TestEscapePathSegments(t *testing.T) {
	got, err := escapePathSegments("/dir/a b.txt")
	if err != nil || got != "dir/a%20b.txt" {
		t.Fatalf("escapePathSegments = %q, %v", got, err)
	}
	for _, p := range []string{"", "/", ".", "..", "a/../b", "./a", "a/./b", "a//b", "a\x00b", "a\x7fb"} {
		if _, err := escapePathSegments(p); err == nil {
			t.Errorf("unsafe path %q accepted", p)
		}
	}
}

func TestFileTraversalRejectedBeforeHTTP(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, `{"message":"unexpected"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()

	gh, err := NewGitHub(ClientConfig{Name: "github", BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	gt, err := NewGitea(ClientConfig{Name: "gitea", BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]Provider{"github": gh, "gitea": gt} {
		for _, path := range []string{"../secret", "dir/../../secret", "/../secret", "./secret", "dir//secret", "bad\x00path"} {
			if _, err := p.GetFile(context.Background(), "o/r", path, "main"); err == nil {
				t.Errorf("%s GetFile(%q) succeeded", name, path)
			}
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("unsafe path reached forge API %d times", calls.Load())
	}
}

func TestClientAllowedReposCaseInsensitive(t *testing.T) {
	gt, err := NewGitea(ClientConfig{Name: "gitea", BaseURL: "https://gitea.example.test", Token: "tok", AllowedRepos: []string{"Owner/Repo"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := gt.CheckRepo("owner/repo"); err != nil {
		t.Fatalf("case-insensitive allowed repo rejected: %v", err)
	}
	if err := gt.CheckRepo("other/repo"); err == nil {
		t.Fatal("disallowed repo accepted")
	}
	if err := gt.CheckRepo("../repo"); err == nil {
		t.Fatal("invalid repo accepted")
	}
}

func TestTruncateAndTailUTF8(t *testing.T) {
	s := "aあb"
	if got, truncated := TruncateText(s, 4); got != "aあ" || !truncated {
		t.Fatalf("TruncateText = %q, %v", got, truncated)
	}
	if got, truncated := TruncateText(s, 100); got != s || truncated {
		t.Fatalf("TruncateText(short) = %q, %v", got, truncated)
	}
	if got, truncated := TailText(s, 4); got != "あb" || !truncated {
		t.Fatalf("TailText = %q, %v", got, truncated)
	}
	if got, truncated := TailText(s, 0); got != s || truncated {
		t.Fatalf("TailText(0) = %q, %v", got, truncated)
	}
}
