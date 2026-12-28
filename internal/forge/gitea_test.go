package forge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestGiteaOperations(t *testing.T) {
	var createIssueBody map[string]any
	var reviewBody map[string]any
	var mergeBody map[string]any
	var releaseBody map[string]any
	srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		if got := r.Header.Get("Authorization"); got != "token tok" {
			t.Errorf("Authorization = %q", got)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /user/repos":
			if r.URL.Query().Get("limit") != "30" {
				t.Errorf("limit query = %q", r.URL.RawQuery)
			}
			writeJSON(w, 200, []map[string]any{
				{"id": 1, "full_name": "o/r", "name": "r", "owner": map[string]any{"login": "o"}, "default_branch": "main"},
			})
		case "GET /repos/o/r/labels":
			writeJSON(w, 200, []map[string]any{{"id": 10, "name": "bug"}, {"id": 20, "name": "enhancement"}})
		case "POST /repos/o/r/issues":
			_ = json.Unmarshal(body, &createIssueBody)
			writeJSON(w, 201, map[string]any{"number": 4, "title": "new", "state": "open"})
		case "GET /repos/o/r/pulls/3/reviews":
			writeJSON(w, 200, []map[string]any{{"id": 1, "user": map[string]any{"login": "bob"}, "state": "APPROVED", "body": "ok"}})
		case "POST /repos/o/r/pulls/3/reviews":
			_ = json.Unmarshal(body, &reviewBody)
			writeJSON(w, 200, map[string]any{"id": 2, "user": map[string]any{"login": "bot"}, "state": "APPROVED", "body": "lgtm"})
		case "POST /repos/o/r/pulls/3/merge":
			_ = json.Unmarshal(body, &mergeBody)
			w.WriteHeader(http.StatusOK)
		case "POST /repos/o/r/releases":
			_ = json.Unmarshal(body, &releaseBody)
			writeJSON(w, 201, map[string]any{
				"id": 8, "tag_name": "v2.0.0", "target_commitish": "release/2.0", "name": "Gitea release",
				"body": "notes", "draft": true, "prerelease": true, "html_url": "https://gitea/o/r/releases/tag/v2.0.0",
				"created_at": "2026-01-02T03:04:05Z", "published_at": "2026-01-02T03:05:06Z",
			})
		case "GET /repos/o/r/contents/README.md":
			writeJSON(w, 200, map[string]any{"name": "README.md", "path": "README.md", "size": 2, "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte("ok"))})
		case "GET /repos/o/r/actions/runs":
			if r.URL.Query().Get("limit") != "15" || r.URL.Query().Get("branch") != "main" {
				t.Errorf("runs query = %q", r.URL.RawQuery)
			}
			writeJSON(w, 200, map[string]any{"total_count": 1, "workflow_runs": []map[string]any{{"id": 7, "display_title": "fix", "event": "push", "status": "completed", "conclusion": "failure", "head_branch": "main", "path": ".gitea/workflows/ci.yml", "workflow_id": "ci.yml"}}})
		case "GET /repos/o/r/actions/runs/7/jobs":
			writeJSON(w, 200, map[string]any{"total_count": 1, "jobs": []map[string]any{{"id": 11, "name": "test", "status": "completed", "conclusion": "failure"}}})
		case "POST /repos/o/r/actions/workflows/ci.yml/dispatches":
			if r.URL.Query().Get("return_run_details") != "true" {
				t.Errorf("dispatch query = %q", r.URL.RawQuery)
			}
			writeJSON(w, 200, map[string]any{"workflow_run_id": 99, "html_url": "https://gitea/o/r/actions/runs/99"})
		case "GET /repos/o/r/actions/jobs/11/logs":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("gitea failure\n"))
		default:
			http.Error(w, `{"message":"unexpected route `+r.Method+" "+r.URL.Path+`"}`, 404)
		}
	})
	p, err := NewGitea(ClientConfig{Name: "gitea", BaseURL: srv.URL, Token: "tok", AllowedRepos: []string{"o/r"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	created, err := p.CreateIssue(ctx, "o/r", IssueCreate{Title: "new", Body: "body", Labels: []string{"ENHANCEMENT", "bug"}, Assignees: []string{"alice"}})
	if err != nil {
		t.Fatal(err)
	}
	if created.Number != 4 {
		t.Fatalf("created = %+v", created)
	}
	labels, ok := createIssueBody["labels"].([]any)
	if !ok || len(labels) != 2 || labels[0].(float64) != 20 || labels[1].(float64) != 10 {
		t.Fatalf("create issue labels = %#v", createIssueBody["labels"])
	}

	if _, err := p.CreatePullRequest(ctx, "o/r", PullCreate{Title: "x", Head: "feature", Base: "main", Draft: true}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("draft PR error = %v, want ErrUnsupported", err)
	}

	review, err := p.SubmitPullRequestReview(ctx, "o/r", 3, ReviewCreate{Event: "approve", Body: "lgtm"})
	if err != nil || review.State != "APPROVED" || reviewBody["event"] != "APPROVED" {
		t.Fatalf("review = %+v, body = %v, err = %v", review, reviewBody, err)
	}
	merged, err := p.MergePullRequest(ctx, "o/r", 3, MergeInput{Method: "squash", CommitTitle: "title"})
	if err != nil || !merged.Merged || mergeBody["do"] != "squash" || mergeBody["merge_title_field"] != "title" {
		t.Fatalf("merge = %+v, body = %v, err = %v", merged, mergeBody, err)
	}

	release, err := p.CreateRelease(ctx, "o/r", ReleaseCreate{
		TagName: "v2.0.0", TargetCommitish: "release/2.0", Name: "Gitea release", Body: "notes",
		Draft: true, Prerelease: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if release.ID != 8 || release.TagName != "v2.0.0" || release.TargetCommitish != "release/2.0" ||
		release.Name != "Gitea release" || !release.Draft || !release.Prerelease ||
		release.HTMLURL != "https://gitea/o/r/releases/tag/v2.0.0" {
		t.Fatalf("release = %+v", release)
	}
	if releaseBody["tag_name"] != "v2.0.0" || releaseBody["target_commitish"] != "release/2.0" ||
		releaseBody["name"] != "Gitea release" || releaseBody["body"] != "notes" ||
		releaseBody["draft"] != true || releaseBody["prerelease"] != true {
		t.Fatalf("release body = %v", releaseBody)
	}

	file, err := p.GetFile(ctx, "o/r", "README.md", "")
	if err != nil || file.Content != "ok" {
		t.Fatalf("file = %+v, err = %v", file, err)
	}

	runs, err := p.ListWorkflowRuns(ctx, "o/r", WorkflowRunListOptions{ListOptions: ListOptions{Limit: 15}, Branch: "main"})
	if err != nil || len(runs) != 1 || runs[0].ID != 7 || runs[0].WorkflowID != "ci.yml" || runs[0].Name != ".gitea/workflows/ci.yml" {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	jobs, err := p.ListWorkflowRunJobs(ctx, "o/r", 7, ListOptions{})
	if err != nil || len(jobs) != 1 || jobs[0].RunID != 7 || jobs[0].Conclusion != "failure" {
		t.Fatalf("jobs = %+v, err = %v", jobs, err)
	}
	logs, err := GetWorkflowRunLogs(ctx, p, "o/r", 7, 0)
	if err != nil || logs.Source != "failed_jobs" || !strings.Contains(logs.Text, "gitea failure") {
		t.Fatalf("logs = %+v, err = %v", logs, err)
	}
	dispatch, err := p.TriggerWorkflow(ctx, "o/r", "ci.yml", "main", nil)
	if err != nil || dispatch.RunID != 99 || dispatch.HTMLURL == "" {
		t.Fatalf("dispatch = %+v, err = %v", dispatch, err)
	}
}

func TestGiteaReleaseRejectsGenerateReleaseNotes(t *testing.T) {
	srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", 500)
	})
	p, err := NewGitea(ClientConfig{Name: "gitea", BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.CreateRelease(context.Background(), "o/r", ReleaseCreate{TagName: "v1", GenerateReleaseNotes: true})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("error = %v, want ErrUnsupported", err)
	}
}

func TestGiteaUnknownLabelFailsBeforeMutation(t *testing.T) {
	calls := 0
	srv := newCaptureServer(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		calls++
		if r.URL.Path == "/repos/o/r/labels" {
			writeJSON(w, 200, []map[string]any{{"id": 10, "name": "bug"}})
			return
		}
		t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", 500)
	})
	p, err := NewGitea(ClientConfig{Name: "gitea", BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.CreateIssue(context.Background(), "o/r", IssueCreate{Title: "x", Labels: []string{"missing"}})
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("error = %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (labels lookup only, no issue creation)", calls)
	}
}
