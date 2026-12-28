package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/forge"
)

type releaseRecorder struct {
	mu       sync.Mutex
	requests int
	method   string
	path     string
	body     map[string]any
}

func (r *releaseRecorder) record(method, path string, body []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests++
	r.method = method
	r.path = path
	_ = json.Unmarshal(body, &r.body)
}

func (r *releaseRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests
}

func (r *releaseRecorder) snapshot() (string, string, map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.method, r.path, r.body
}

func newReleaseFakeForge(t *testing.T, status int, response map[string]any) (*httptest.Server, *releaseRecorder) {
	t.Helper()
	rec := &releaseRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.record(r.Method, r.URL.Path, body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func newReleaseService(t *testing.T, provider forge.Provider, queue *approval.Queue) *Service {
	t.Helper()
	registry, err := forge.NewRegistry([]forge.Provider{provider})
	if err != nil {
		t.Fatal(err)
	}
	return New(registry, queue, nil, true, log.New(io.Discard, "", 0))
}

func newGitHubReleaseProvider(t *testing.T, baseURL string) forge.Provider {
	t.Helper()
	p, err := forge.NewGitHub(forge.ClientConfig{
		Name: "github", BaseURL: baseURL, Token: "tok", AllowedRepos: []string{"o/r"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func newGiteaReleaseProvider(t *testing.T, baseURL string) forge.Provider {
	t.Helper()
	p, err := forge.NewGitea(forge.ClientConfig{
		Name: "gitea", BaseURL: baseURL, Token: "tok", AllowedRepos: []string{"o/r"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCreateReleaseRequiresApprovalAndExecutes(t *testing.T) {
	srv, rec := newReleaseFakeForge(t, http.StatusCreated, map[string]any{
		"id": 42, "tag_name": "v1.2.3", "target_commitish": "main", "name": "Release 1.2.3",
		"body": "notes", "draft": true, "prerelease": true,
		"html_url":   "https://github.com/o/r/releases/tag/v1.2.3",
		"created_at": "2026-01-02T03:04:05Z",
	})
	pendingCh := make(chan approval.Entry, 1)
	queue := approval.New(approval.Options{
		ApprovalTimeout: time.Minute,
		OnNewPending:    func(e approval.Entry) { pendingCh <- e },
	})
	defer queue.Shutdown()
	svc := newReleaseService(t, newGitHubReleaseProvider(t, srv.URL), queue)

	type result struct {
		out ReleaseOutput
		err error
	}
	resultCh := make(chan result, 1)
	go func() {
		out, err := svc.createRelease(context.Background(), CreateReleaseInput{
			Provider: "github", Repo: "o/r", Tag: "v1.2.3", TargetCommitish: "main",
			Name: "Release 1.2.3", Body: "notes", Draft: true, Prerelease: true, GenerateReleaseNotes: true,
		})
		resultCh <- result{out, err}
	}()

	var entry approval.Entry
	select {
	case entry = <-pendingCh:
	case <-time.After(2 * time.Second):
		t.Fatal("approval request was not created")
	}
	if rec.count() != 0 {
		t.Fatal("forge was called before approval")
	}
	if entry.Request.Action != "release.create" || entry.Request.ActionLabel != "Release を作成" ||
		entry.Request.Provider != "github" || entry.Request.Repository != "o/r" {
		t.Fatalf("approval request = %+v", entry.Request)
	}
	fields := map[string]string{}
	for _, f := range entry.Request.Fields {
		fields[f.Name] = f.Value
	}
	wantFields := map[string]string{
		"タグ":                     "v1.2.3",
		"作成先 (target_commitish)": "main",
		"リリース名":                  "Release 1.2.3",
		"Draft":                  "はい",
		"Prerelease":             "はい",
		"リリースノート":                "自動生成",
		"本文":                     "notes",
	}
	for name, want := range wantFields {
		if fields[name] != want {
			t.Fatalf("approval field %q = %q, want %q (all: %+v)", name, fields[name], want, entry.Request.Fields)
		}
	}
	if err := queue.Decide(entry.ID, approval.DecisionApprove, "", "approver"); err != nil {
		t.Fatal(err)
	}
	res := <-resultCh
	if res.err != nil {
		t.Fatal(res.err)
	}
	got := res.out.Release
	if got.ID != 42 || got.TagName != "v1.2.3" || got.Name != "Release 1.2.3" ||
		!got.Draft || !got.Prerelease || got.HTMLURL != "https://github.com/o/r/releases/tag/v1.2.3" ||
		got.CreatedAt != "2026-01-02T03:04:05Z" || got.Provider != "github" || got.Repo != "o/r" {
		t.Fatalf("release = %+v", got)
	}
	if rec.count() != 1 {
		t.Fatalf("forge requests = %d, want 1", rec.count())
	}
	method, path, body := rec.snapshot()
	if method != http.MethodPost || path != "/repos/o/r/releases" {
		t.Fatalf("forge request = %s %s", method, path)
	}
	if body["tag_name"] != "v1.2.3" || body["target_commitish"] != "main" ||
		body["name"] != "Release 1.2.3" || body["body"] != "notes" ||
		body["draft"] != true || body["prerelease"] != true || body["generate_release_notes"] != true {
		t.Fatalf("forge request body = %v", body)
	}
}

func TestCreateReleaseDoesNotRunWithoutApprovalDecision(t *testing.T) {
	cases := []struct {
		name     string
		decision approval.Decision
		text     string
		wantErr  string
	}{
		{name: "denied", decision: approval.DecisionDeny, wantErr: "approval was denied"},
		{name: "question", decision: approval.DecisionQuestion, text: "名前を変えてください", wantErr: "名前を変えてください"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := newReleaseFakeForge(t, http.StatusCreated, map[string]any{"id": 1})
			pendingCh := make(chan approval.Entry, 1)
			queue := approval.New(approval.Options{
				ApprovalTimeout: time.Minute,
				OnNewPending:    func(e approval.Entry) { pendingCh <- e },
			})
			defer queue.Shutdown()
			svc := newReleaseService(t, newGitHubReleaseProvider(t, srv.URL), queue)
			errCh := make(chan error, 1)
			go func() {
				_, err := svc.createRelease(context.Background(), CreateReleaseInput{Provider: "github", Repo: "o/r", Tag: "v1"})
				errCh <- err
			}()
			entry := <-pendingCh
			if err := queue.Decide(entry.ID, tc.decision, tc.text, "approver"); err != nil {
				t.Fatal(err)
			}
			err := <-errCh
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
			if rec.count() != 0 {
				t.Fatalf("forge requests = %d, want 0", rec.count())
			}
		})
	}

	t.Run("expired", func(t *testing.T) {
		srv, rec := newReleaseFakeForge(t, http.StatusCreated, map[string]any{"id": 1})
		var queue *approval.Queue
		queue = approval.New(approval.Options{
			ApprovalTimeout: 10 * time.Millisecond,
			OnNewPending: func(approval.Entry) {
				time.AfterFunc(30*time.Millisecond, queue.Expire)
			},
		})
		defer queue.Shutdown()
		svc := newReleaseService(t, newGitHubReleaseProvider(t, srv.URL), queue)
		_, err := svc.createRelease(context.Background(), CreateReleaseInput{Provider: "github", Repo: "o/r", Tag: "v1"})
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("error = %v, want timeout", err)
		}
		if rec.count() != 0 {
			t.Fatalf("forge requests = %d, want 0", rec.count())
		}
	})

	t.Run("approval disabled", func(t *testing.T) {
		srv, rec := newReleaseFakeForge(t, http.StatusCreated, map[string]any{"id": 1})
		registry, err := forge.NewRegistry([]forge.Provider{newGitHubReleaseProvider(t, srv.URL)})
		if err != nil {
			t.Fatal(err)
		}
		svc := New(registry, nil, nil, false, log.New(io.Discard, "", 0))
		if _, err := svc.createRelease(context.Background(), CreateReleaseInput{Provider: "github", Repo: "o/r", Tag: "v1"}); err == nil || !strings.Contains(err.Error(), "approval is not configured") {
			t.Fatalf("error = %v", err)
		}
		if rec.count() != 0 {
			t.Fatalf("forge requests = %d, want 0", rec.count())
		}
	})
}

func TestCreateReleaseValidation(t *testing.T) {
	srv, rec := newReleaseFakeForge(t, http.StatusCreated, map[string]any{"id": 1})
	var dialogs atomic.Int32
	queue := approval.New(approval.Options{
		ApprovalTimeout: time.Minute,
		OnNewPending:    func(approval.Entry) { dialogs.Add(1) },
	})
	defer queue.Shutdown()
	svc := newReleaseService(t, newGitHubReleaseProvider(t, srv.URL), queue)
	cases := []struct {
		name string
		in   CreateReleaseInput
		want string
	}{
		{"missing tag", CreateReleaseInput{Provider: "github", Repo: "o/r"}, "tag is required"},
		{"invalid tag", CreateReleaseInput{Provider: "github", Repo: "o/r", Tag: "bad tag"}, "tag contains whitespace"},
		{"invalid tag ref", CreateReleaseInput{Provider: "github", Repo: "o/r", Tag: "v1..2"}, "not a valid git ref"},
		{"invalid target", CreateReleaseInput{Provider: "github", Repo: "o/r", Tag: "v1", TargetCommitish: "bad target"}, "target_commitish contains whitespace"},
		{"invalid name", CreateReleaseInput{Provider: "github", Repo: "o/r", Tag: "v1", Name: "bad\nname"}, "name must be a single line"},
		{"body too long", CreateReleaseInput{Provider: "github", Repo: "o/r", Tag: "v1", Body: strings.Repeat("a", 4501)}, "body is too long"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.createRelease(context.Background(), tc.in)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want containing %q", err, tc.want)
			}
		})
	}
	if dialogs.Load() != 0 || queue.PendingCount() != 0 || rec.count() != 0 {
		t.Fatalf("invalid input reached approval/forge (dialogs=%d pending=%d requests=%d)", dialogs.Load(), queue.PendingCount(), rec.count())
	}
}

func TestCreateReleaseAllowedReposRejected(t *testing.T) {
	srv, rec := newReleaseFakeForge(t, http.StatusCreated, map[string]any{"id": 1})
	var dialogs atomic.Int32
	queue := approval.New(approval.Options{
		ApprovalTimeout: time.Minute,
		OnNewPending:    func(approval.Entry) { dialogs.Add(1) },
	})
	defer queue.Shutdown()
	svc := newReleaseService(t, newGitHubReleaseProvider(t, srv.URL), queue)
	_, err := svc.createRelease(context.Background(), CreateReleaseInput{Provider: "github", Repo: "other/repo", Tag: "v1"})
	if !errors.Is(err, forge.ErrNotAllowed) {
		t.Fatalf("error = %v, want ErrNotAllowed", err)
	}
	if dialogs.Load() != 0 || queue.PendingCount() != 0 || rec.count() != 0 {
		t.Fatalf("disallowed repo reached approval/forge (dialogs=%d pending=%d requests=%d)", dialogs.Load(), queue.PendingCount(), rec.count())
	}
}

func autoApproveQueue() *approval.Queue {
	var queue *approval.Queue
	queue = approval.New(approval.Options{
		ApprovalTimeout: time.Minute,
		OnNewPending: func(e approval.Entry) {
			go func() { _ = queue.Decide(e.ID, approval.DecisionApprove, "", "approver") }()
		},
	})
	return queue
}

func TestCreateReleaseForgeErrors(t *testing.T) {
	cases := []struct {
		status  int
		message string
	}{
		{http.StatusUnauthorized, "Bad credentials"},
		{http.StatusForbidden, "Resource not accessible by integration"},
		{http.StatusNotFound, "Not Found"},
		{http.StatusUnprocessableEntity, "Validation Failed"},
	}
	for _, tc := range cases {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			srv, rec := newReleaseFakeForge(t, tc.status, map[string]any{"message": tc.message})
			queue := autoApproveQueue()
			defer queue.Shutdown()
			svc := newReleaseService(t, newGitHubReleaseProvider(t, srv.URL), queue)
			_, err := svc.createRelease(context.Background(), CreateReleaseInput{Provider: "github", Repo: "o/r", Tag: "v1.0.0"})
			if err == nil {
				t.Fatal("createRelease succeeded")
			}
			var apiErr *forge.APIError
			if !errors.As(err, &apiErr) || apiErr.Status != tc.status || apiErr.Message != tc.message {
				t.Fatalf("error = %#v (%v)", err, err)
			}
			if !strings.Contains(err.Error(), tc.message) || !strings.Contains(err.Error(), "HTTP") {
				t.Fatalf("error string = %q", err.Error())
			}
			if tc.status == http.StatusNotFound && !errors.Is(err, forge.ErrNotFound) {
				t.Fatalf("404 does not wrap ErrNotFound: %v", err)
			}
			if rec.count() != 1 {
				t.Fatalf("forge requests = %d, want 1 (no duplicate creation)", rec.count())
			}
		})
	}
}

func TestCreateReleaseGitea(t *testing.T) {
	srv, rec := newReleaseFakeForge(t, http.StatusCreated, map[string]any{
		"id": 8, "tag_name": "v2.0.0", "target_commitish": "release/2.0", "name": "Gitea release",
		"body": "notes", "draft": false, "prerelease": true,
		"html_url": "https://gitea/o/r/releases/tag/v2.0.0",
	})
	queue := autoApproveQueue()
	defer queue.Shutdown()
	provider := newGiteaReleaseProvider(t, srv.URL)
	svc := newReleaseService(t, provider, queue)

	out, err := svc.createRelease(context.Background(), CreateReleaseInput{
		Provider: "gitea", Repo: "o/r", Tag: "v2.0.0", TargetCommitish: "release/2.0",
		Name: "Gitea release", Body: "notes", Prerelease: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := out.Release
	if got.ID != 8 || got.TagName != "v2.0.0" || got.Name != "Gitea release" || !got.Prerelease || got.HTMLURL == "" {
		t.Fatalf("release = %+v", got)
	}
	method, path, body := rec.snapshot()
	if method != http.MethodPost || path != "/repos/o/r/releases" {
		t.Fatalf("forge request = %s %s", method, path)
	}
	if body["tag_name"] != "v2.0.0" || body["target_commitish"] != "release/2.0" ||
		body["name"] != "Gitea release" || body["body"] != "notes" || body["prerelease"] != true {
		t.Fatalf("forge request body = %v", body)
	}
	if _, ok := body["generate_release_notes"]; ok {
		t.Fatalf("generate_release_notes unexpectedly sent to Gitea: %v", body)
	}

	var dialogs atomic.Int32
	queue2 := approval.New(approval.Options{
		ApprovalTimeout: time.Minute,
		OnNewPending:    func(approval.Entry) { dialogs.Add(1) },
	})
	defer queue2.Shutdown()
	svc2 := newReleaseService(t, provider, queue2)
	_, err = svc2.createRelease(context.Background(), CreateReleaseInput{
		Provider: "gitea", Repo: "o/r", Tag: "v2.0.0", GenerateReleaseNotes: true,
	})
	if !errors.Is(err, forge.ErrUnsupported) {
		t.Fatalf("error = %v, want ErrUnsupported", err)
	}
	if dialogs.Load() != 0 {
		t.Fatal("unsupported option still created an approval request")
	}
	if rec.count() != 1 {
		t.Fatalf("forge requests = %d, want 1", rec.count())
	}
}
