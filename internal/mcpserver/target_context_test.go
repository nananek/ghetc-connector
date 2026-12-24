package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/forge"
)

func TestTargetContextFields(t *testing.T) {
	if got := formatTargetLink("PR", 12, " https://forge/o/r/pull/12 "); got != "[PR #12](https://forge/o/r/pull/12)" {
		t.Fatalf("formatTargetLink = %q", got)
	}
	if got := formatTargetLink("Issue", 3, ""); got != "（リンクなし）" {
		t.Fatalf("formatTargetLink(empty) = %q", got)
	}

	fields := []approval.Field{{Name: "対象", Value: "PR #7"}}
	fields = appendPullRequestTargetFields(fields, 7, forge.PullRequest{
		Title: "fix login", HTMLURL: "https://forge/o/r/pull/7",
	})
	if len(fields) != 3 || fields[1].Name != "PR タイトル" || fields[1].Value != "fix login" ||
		fields[2].Name != "PR リンク" || fields[2].Value != "[PR #7](https://forge/o/r/pull/7)" {
		t.Fatalf("fields = %+v", fields)
	}
}

func TestAppendIssueTargetFetchesMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/o/r/issues/5":
			_, _ = w.Write([]byte(`{"number":5,"title":"bug report","state":"open","html_url":"https://forge/o/r/issues/5"}`))
		case "/repos/o/r/issues/6":
			_, _ = w.Write([]byte(`{"number":6,"title":"is a PR","state":"open","pull_request":{},"html_url":"https://forge/o/r/pull/6"}`))
		case "/repos/o/r/pulls/7":
			_, _ = w.Write([]byte(`{"number":7,"title":"real PR","state":"open","html_url":"https://forge/o/r/pull/7"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p, err := forge.NewGitHub(forge.ClientConfig{Name: "github", BaseURL: srv.URL, Token: "tok", AllowedRepos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	fields, err := appendIssueTarget(context.Background(), p, "o/r", 5, []approval.Field{{Name: "対象", Value: "#5"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != 3 || fields[1].Name != "Issue タイトル" || fields[1].Value != "bug report" ||
		!strings.Contains(fields[2].Value, "https://forge/o/r/issues/5") {
		t.Fatalf("issue fields = %+v", fields)
	}
	fields, err = appendIssueTarget(context.Background(), p, "o/r", 6, []approval.Field{{Name: "対象", Value: "#6"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != 3 || fields[1].Name != "PR タイトル" || fields[1].Value != "is a PR" ||
		fields[2].Name != "PR リンク" {
		t.Fatalf("PR-via-issue fields = %+v", fields)
	}
	fields, err = appendIssueTarget(context.Background(), p, "o/r", 7, []approval.Field{{Name: "対象", Value: "#7"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != 3 || fields[1].Name != "PR タイトル" || fields[1].Value != "real PR" {
		t.Fatalf("fallback PR fields = %+v", fields)
	}
	prFields, err := appendPullRequestTarget(context.Background(), p, "o/r", 7, []approval.Field{{Name: "対象", Value: "PR #7"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(prFields) != 3 || prFields[1].Name != "PR タイトル" || prFields[1].Value != "real PR" ||
		prFields[2].Name != "PR リンク" || prFields[2].Value != "[PR #7](https://forge/o/r/pull/7)" {
		t.Fatalf("pull request fields = %+v", prFields)
	}
	if _, err := appendIssueTarget(context.Background(), p, "o/r", 99, []approval.Field{{Name: "対象", Value: "#99"}}); err == nil {
		t.Fatal("missing issue accepted")
	}
}
