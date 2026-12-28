package forge

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type capturedRequest struct {
	Method string
	Path   string
	Query  string
	Body   []byte
}

type captureServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []capturedRequest
	handler  func(w http.ResponseWriter, r *http.Request, body []byte)
}

func newCaptureServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte)) *captureServer {
	t.Helper()
	cs := &captureServer{handler: handler}
	cs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		cs.mu.Lock()
		cs.requests = append(cs.requests, capturedRequest{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Body: body})
		cs.mu.Unlock()
		cs.handler(w, r, body)
	}))
	t.Cleanup(cs.Close)
	return cs
}

func (cs *captureServer) last() capturedRequest {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if len(cs.requests) == 0 {
		return capturedRequest{}
	}
	return cs.requests[len(cs.requests)-1]
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func TestGitHubOperations(t *testing.T) {
	var createBody map[string]any
	var releaseBody map[string]any
	srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("X-GitHub-Api-Version"); got != "2022-11-28" {
			t.Errorf("X-GitHub-Api-Version = %q", got)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /user/repos":
			writeJSON(w, 200, []map[string]any{
				{"id": 1, "full_name": "o/r", "name": "r", "owner": map[string]any{"login": "o"}, "default_branch": "main", "html_url": "https://github.com/o/r"},
				{"id": 2, "full_name": "other/repo", "name": "repo", "owner": map[string]any{"login": "other"}, "default_branch": "main"},
			})
		case "GET /repos/o/r/issues":
			writeJSON(w, 200, []map[string]any{
				{"number": 1, "title": "issue", "body": "body", "state": "open", "user": map[string]any{"login": "alice"}, "labels": []map[string]any{{"name": "bug"}}, "comments": 2, "html_url": "u"},
				{"number": 2, "title": "pr", "state": "open", "pull_request": map[string]any{}, "user": map[string]any{"login": "bob"}},
			})
		case "POST /repos/o/r/issues":
			if err := json.Unmarshal(body, &createBody); err != nil {
				t.Errorf("decode create body: %v", err)
			}
			writeJSON(w, 201, map[string]any{"number": 5, "title": "new issue", "body": "details", "state": "open", "user": map[string]any{"login": "bot"}})
		case "GET /repos/o/r/contents/dir/a b.txt":
			if !strings.Contains(r.URL.EscapedPath(), "a%20b.txt") {
				t.Errorf("file path was not escaped: %s", r.URL.EscapedPath())
			}
			writeJSON(w, 200, map[string]any{"name": "a b.txt", "path": "dir/a b.txt", "size": 5, "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte("hello")) + "\n"})
		case "POST /repos/o/r/pulls/3/reviews":
			var payload map[string]any
			_ = json.Unmarshal(body, &payload)
			if payload["event"] != "REQUEST_CHANGES" {
				t.Errorf("github review event = %v", payload["event"])
			}
			writeJSON(w, 200, map[string]any{"id": 9, "user": map[string]any{"login": "bot"}, "state": "CHANGES_REQUESTED", "body": "fix"})
		case "PUT /repos/o/r/pulls/3/merge":
			var payload map[string]any
			_ = json.Unmarshal(body, &payload)
			if payload["merge_method"] != "squash" {
				t.Errorf("merge_method = %v", payload["merge_method"])
			}
			writeJSON(w, 200, map[string]any{"merged": true, "sha": "abc", "message": "Pull Request successfully merged"})
		case "POST /repos/o/r/releases":
			if err := json.Unmarshal(body, &releaseBody); err != nil {
				t.Errorf("decode release body: %v", err)
			}
			writeJSON(w, 201, map[string]any{
				"id": 42, "tag_name": "v1.2.3", "target_commitish": "main", "name": "Release 1.2.3",
				"body": "notes", "draft": true, "prerelease": true, "html_url": "https://github.com/o/r/releases/tag/v1.2.3",
				"url": "https://api.github.com/repos/o/r/releases/42", "upload_url": "https://uploads.github.com/repos/o/r/releases/42/assets{?name,label}",
				"created_at": "2026-01-02T03:04:05Z", "published_at": "2026-01-02T03:05:06Z",
			})
		case "POST /repos/o/r/actions/workflows/ci.yml/dispatches":
			var payload map[string]any
			_ = json.Unmarshal(body, &payload)
			if payload["ref"] != "main" {
				t.Errorf("dispatch ref = %v", payload["ref"])
			}
			w.WriteHeader(http.StatusNoContent)
		case "POST /repos/o/r/actions/runs/7/rerun-failed-jobs", "POST /repos/o/r/actions/runs/7/cancel":
			w.WriteHeader(http.StatusCreated)
		default:
			http.Error(w, `{"message":"unexpected route"}`, 404)
		}
	})
	p, err := NewGitHub(ClientConfig{Name: "github", BaseURL: srv.URL, Token: "tok", AllowedRepos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	repos, err := p.ListRepositories(ctx, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0].FullName != "o/r" {
		t.Fatalf("repos = %+v", repos)
	}
	if err := p.CheckRepo("other/repo"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("CheckRepo(other/repo) = %v", err)
	}
	if err := p.CheckRepo("bad"); err == nil {
		t.Fatal("invalid repo accepted")
	}

	issues, err := p.ListIssues(ctx, "o/r", IssueListOptions{State: "open"})
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 1 || issues[0].Number != 1 || issues[0].Body != "" || len(issues[0].Labels) != 1 {
		t.Fatalf("issues = %+v", issues)
	}

	created, err := p.CreateIssue(ctx, "o/r", IssueCreate{Title: "new issue", Body: "details", Labels: []string{"bug"}, Assignees: []string{"alice"}})
	if err != nil {
		t.Fatal(err)
	}
	if created.Number != 5 || createBody["title"] != "new issue" {
		t.Fatalf("created = %+v, body = %v", created, createBody)
	}

	file, err := p.GetFile(ctx, "o/r", "dir/a b.txt", "main")
	if err != nil {
		t.Fatal(err)
	}
	if file.Content != "hello" || file.Encoding != "utf-8" {
		t.Fatalf("file = %+v", file)
	}

	review, err := p.SubmitPullRequestReview(ctx, "o/r", 3, ReviewCreate{Event: "request_changes", Body: "fix"})
	if err != nil || review.ID != 9 {
		t.Fatalf("review = %+v, err = %v", review, err)
	}
	merged, err := p.MergePullRequest(ctx, "o/r", 3, MergeInput{Method: "squash"})
	if err != nil || !merged.Merged || merged.SHA != "abc" {
		t.Fatalf("merged = %+v, err = %v", merged, err)
	}
	release, err := p.CreateRelease(ctx, "o/r", ReleaseCreate{
		TagName: "v1.2.3", TargetCommitish: "main", Name: "Release 1.2.3", Body: "notes",
		Draft: true, Prerelease: true, GenerateReleaseNotes: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if release.ID != 42 || release.TagName != "v1.2.3" || release.Name != "Release 1.2.3" ||
		!release.Draft || !release.Prerelease || release.HTMLURL != "https://github.com/o/r/releases/tag/v1.2.3" ||
		release.CreatedAt != "2026-01-02T03:04:05Z" || release.PublishedAt != "2026-01-02T03:05:06Z" {
		t.Fatalf("release = %+v", release)
	}
	if releaseBody["tag_name"] != "v1.2.3" || releaseBody["target_commitish"] != "main" ||
		releaseBody["name"] != "Release 1.2.3" || releaseBody["body"] != "notes" ||
		releaseBody["draft"] != true || releaseBody["prerelease"] != true || releaseBody["generate_release_notes"] != true {
		t.Fatalf("release body = %v", releaseBody)
	}
	dispatch, err := p.TriggerWorkflow(ctx, "o/r", "ci.yml", "main", map[string]string{"env": "prod"})
	if err != nil || !dispatch.Accepted {
		t.Fatalf("dispatch = %+v, err = %v", dispatch, err)
	}
	if err := p.RerunWorkflowRun(ctx, "o/r", 7, true); err != nil {
		t.Fatal(err)
	}
	if err := p.CancelWorkflowRun(ctx, "o/r", 7); err != nil {
		t.Fatal(err)
	}
}

func TestGitHubCreateReleaseErrors(t *testing.T) {
	cases := []struct {
		status  int
		message string
	}{
		{401, "Bad credentials"},
		{403, "Resource not accessible by integration"},
		{404, "Not Found"},
		{422, "Validation Failed"},
	}
	for _, tc := range cases {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			var calls int
			srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
				calls++
				writeJSON(w, tc.status, map[string]any{"message": tc.message})
			})
			p, err := NewGitHub(ClientConfig{Name: "github", BaseURL: srv.URL, Token: "tok", AllowedRepos: []string{"o/r"}})
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.CreateRelease(context.Background(), "o/r", ReleaseCreate{TagName: "v1.0.0"})
			if err == nil {
				t.Fatal("CreateRelease succeeded")
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Status != tc.status || apiErr.Message != tc.message ||
				apiErr.Method != http.MethodPost || apiErr.Path != "/repos/o/r/releases" || apiErr.Provider != "github" {
				t.Fatalf("error = %#v (%v)", err, err)
			}
			want := "github POST /repos/o/r/releases: HTTP " + strconv.Itoa(tc.status) + ": " + tc.message
			if err.Error() != want {
				t.Fatalf("error string = %q, want %q", err.Error(), want)
			}
			if tc.status == 404 && !errors.Is(err, ErrNotFound) {
				t.Fatalf("404 error does not wrap ErrNotFound: %v", err)
			}
			if calls != 1 {
				t.Fatalf("calls = %d, want 1 (no duplicate creation)", calls)
			}
		})
	}
}

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGitHubWorkflowLogsPreferFailedJobs(t *testing.T) {
	archive := makeZip(t, map[string]string{"z.txt": "archive-z\n", "a.txt": "archive-a\n"})
	srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		switch r.URL.Path {
		case "/repos/o/r/actions/runs/7/jobs":
			writeJSON(w, 200, map[string]any{"jobs": []map[string]any{
				{"id": 11, "run_id": 7, "name": "test", "status": "completed", "conclusion": "failure"},
				{"id": 12, "run_id": 7, "name": "lint", "status": "completed", "conclusion": "success"},
			}})
		case "/repos/o/r/actions/jobs/11/logs":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("boom from test\n"))
		case "/repos/o/r/actions/runs/8/jobs":
			writeJSON(w, 200, map[string]any{"jobs": []any{}})
		case "/repos/o/r/actions/runs/8/logs":
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(archive)
		default:
			http.Error(w, "not found", 404)
		}
	})
	p, err := NewGitHub(ClientConfig{Name: "github", BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	logs, err := GetWorkflowRunLogs(ctx, p, "o/r", 7, 0)
	if err != nil {
		t.Fatal(err)
	}
	if logs.Source != "failed_jobs" || !strings.Contains(logs.Text, "boom from test") || strings.Contains(logs.Text, "lint") {
		t.Fatalf("logs = %+v", logs)
	}
	logs, err = GetWorkflowRunLogs(ctx, p, "o/r", 8, 0)
	if err != nil {
		t.Fatal(err)
	}
	if logs.Source != "run_archive" || !strings.Contains(logs.Text, "==> a.txt <==") || strings.Index(logs.Text, "a.txt") > strings.Index(logs.Text, "z.txt") {
		t.Fatalf("archive logs = %+v", logs)
	}
	logs, err = GetWorkflowRunLogs(ctx, p, "o/r", 7, 11)
	if err != nil || logs.Source != "job" || strings.TrimSpace(logs.Text) != "boom from test" {
		t.Fatalf("job logs = %+v, err = %v", logs, err)
	}
}

func TestGitHubErrorsDoNotLeakToken(t *testing.T) {
	srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		http.Error(w, `{"message":"bad credentials"}`, 401)
	})
	p, err := NewGitHub(ClientConfig{Name: "github", BaseURL: srv.URL, Token: "super-secret-token"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.GetRepository(context.Background(), "o/r")
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "super-secret-token") || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("unexpected error: %v", err)
	}
}
