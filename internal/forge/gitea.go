package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Gitea is a Gitea REST API provider. The configured base_url must include
// the API prefix, for example https://gitea.example.com/api/v1.
type Gitea struct {
	*apiClient
}

func NewGitea(cfg ClientConfig) (*Gitea, error) {
	cfg.Kind = "gitea"
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, fmt.Errorf("provider %q: base_url is required for gitea (for example https://host/api/v1)", cfg.Name)
	}
	c, err := newAPIClient(cfg)
	if err != nil {
		return nil, err
	}
	return &Gitea{apiClient: c}, nil
}

func (g *Gitea) ListRepositories(ctx context.Context, opts ListOptions) ([]Repository, error) {
	page, limit := NormalizeList(opts)
	q := queryInt(page, limit, true)
	var raw []ghRepo
	if err := g.doJSON(ctx, http.MethodGet, "/user/repos", q, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Repository, 0, len(raw))
	for _, r := range raw {
		if !g.repoAllowed(r.FullName) {
			continue
		}
		out = append(out, mapGHRepo(g.Name(), r))
	}
	return out, nil
}

func (g *Gitea) GetRepository(ctx context.Context, repo string) (Repository, error) {
	path, err := g.repoPath(repo)
	if err != nil {
		return Repository{}, err
	}
	var raw ghRepo
	if err := g.doJSON(ctx, http.MethodGet, path, nil, nil, &raw); err != nil {
		return Repository{}, err
	}
	return mapGHRepo(g.Name(), raw), nil
}

func (g *Gitea) ListIssues(ctx context.Context, repo string, opts IssueListOptions) ([]Issue, error) {
	path, err := g.repoPath(repo, "issues")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts.ListOptions)
	q := queryInt(page, limit, true)
	q.Set("state", opts.State)
	q.Set("type", "issues")
	if opts.Labels != "" {
		q.Set("labels", opts.Labels)
	}
	var raw []ghIssue
	if err := g.doJSON(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Issue, 0, len(raw))
	for _, r := range raw {
		issue := mapGHIssue(g.Name(), repo, r)
		if issue.IsPR {
			continue
		}
		issue.Body = ""
		out = append(out, issue)
	}
	return out, nil
}

func (g *Gitea) GetIssue(ctx context.Context, repo string, number int64) (Issue, error) {
	path, err := g.repoPath(repo, "issues", strconv.FormatInt(number, 10))
	if err != nil {
		return Issue{}, err
	}
	var raw ghIssue
	if err := g.doJSON(ctx, http.MethodGet, path, nil, nil, &raw); err != nil {
		return Issue{}, err
	}
	issue := mapGHIssue(g.Name(), repo, raw)
	if issue.IsPR {
		return Issue{}, fmt.Errorf("#%d is a pull request, not an issue", number)
	}
	return issue, nil
}

func (g *Gitea) ListIssueComments(ctx context.Context, repo string, number int64, opts ListOptions) ([]Comment, error) {
	path, err := g.repoPath(repo, "issues", strconv.FormatInt(number, 10), "comments")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts)
	q := queryInt(page, limit, true)
	var raw []ghComment
	if err := g.doJSON(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Comment, 0, len(raw))
	for _, r := range raw {
		out = append(out, mapGHComment(r))
	}
	return out, nil
}

func (g *Gitea) resolveLabelIDs(ctx context.Context, repo string, names []string) ([]int64, error) {
	ids := make([]int64, 0, len(names))
	if len(names) == 0 {
		return ids, nil
	}
	base, err := g.repoPath(repo, "labels")
	if err != nil {
		return nil, err
	}
	want := make(map[string]string, len(names))
	for _, n := range names {
		want[strings.ToLower(n)] = n
	}
	found := make(map[string]int64, len(names))
	for page := 1; page <= 10 && len(found) < len(want); page++ {
		q := queryInt(page, MaxPageSize, true)
		var labels []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		}
		if err := g.doJSON(ctx, http.MethodGet, base, q, nil, &labels); err != nil {
			return nil, err
		}
		for _, l := range labels {
			key := strings.ToLower(l.Name)
			if _, ok := want[key]; ok {
				found[key] = l.ID
			}
		}
		if len(labels) < MaxPageSize {
			break
		}
	}
	for _, n := range names {
		id, ok := found[strings.ToLower(n)]
		if !ok {
			return nil, fmt.Errorf("label %q was not found in %s", n, repo)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (g *Gitea) CreateIssue(ctx context.Context, repo string, in IssueCreate) (Issue, error) {
	path, err := g.repoPath(repo, "issues")
	if err != nil {
		return Issue{}, err
	}
	body := map[string]any{"title": in.Title, "body": in.Body}
	if len(in.Labels) > 0 {
		ids, err := g.resolveLabelIDs(ctx, repo, in.Labels)
		if err != nil {
			return Issue{}, err
		}
		body["labels"] = ids
	}
	if len(in.Assignees) > 0 {
		body["assignees"] = in.Assignees
	}
	var raw ghIssue
	if err := g.doJSON(ctx, http.MethodPost, path, nil, body, &raw); err != nil {
		return Issue{}, err
	}
	return mapGHIssue(g.Name(), repo, raw), nil
}

func (g *Gitea) UpdateIssue(ctx context.Context, repo string, number int64, in IssueUpdate) (Issue, error) {
	path, err := g.repoPath(repo, "issues", strconv.FormatInt(number, 10))
	if err != nil {
		return Issue{}, err
	}
	body := map[string]any{}
	if in.Title != nil {
		body["title"] = *in.Title
	}
	if in.Body != nil {
		body["body"] = *in.Body
	}
	if in.State != nil {
		body["state"] = *in.State
	}
	if in.Labels != nil {
		ids, err := g.resolveLabelIDs(ctx, repo, *in.Labels)
		if err != nil {
			return Issue{}, err
		}
		body["labels"] = ids
	}
	if in.Assignees != nil {
		body["assignees"] = *in.Assignees
	}
	var raw ghIssue
	if err := g.doJSON(ctx, http.MethodPatch, path, nil, body, &raw); err != nil {
		return Issue{}, err
	}
	return mapGHIssue(g.Name(), repo, raw), nil
}

func (g *Gitea) AddIssueComment(ctx context.Context, repo string, number int64, bodyText string) (Comment, error) {
	path, err := g.repoPath(repo, "issues", strconv.FormatInt(number, 10), "comments")
	if err != nil {
		return Comment{}, err
	}
	var raw ghComment
	if err := g.doJSON(ctx, http.MethodPost, path, nil, map[string]any{"body": bodyText}, &raw); err != nil {
		return Comment{}, err
	}
	return mapGHComment(raw), nil
}

func (g *Gitea) ListPullRequests(ctx context.Context, repo string, opts PullListOptions) ([]PullRequest, error) {
	path, err := g.repoPath(repo, "pulls")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts.ListOptions)
	q := queryInt(page, limit, true)
	q.Set("state", opts.State)
	var raw []ghPull
	if err := g.doJSON(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]PullRequest, 0, len(raw))
	for _, r := range raw {
		pr := mapGHPull(g.Name(), repo, r)
		pr.Body = ""
		out = append(out, pr)
	}
	return out, nil
}

func (g *Gitea) GetPullRequest(ctx context.Context, repo string, number int64) (PullRequest, error) {
	path, err := g.repoPath(repo, "pulls", strconv.FormatInt(number, 10))
	if err != nil {
		return PullRequest{}, err
	}
	var raw ghPull
	if err := g.doJSON(ctx, http.MethodGet, path, nil, nil, &raw); err != nil {
		return PullRequest{}, err
	}
	return mapGHPull(g.Name(), repo, raw), nil
}

func (g *Gitea) ListPullRequestFiles(ctx context.Context, repo string, number int64, opts ListOptions) ([]PullRequestFile, error) {
	path, err := g.repoPath(repo, "pulls", strconv.FormatInt(number, 10), "files")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts)
	q := queryInt(page, limit, true)
	var raw []PullRequestFile
	if err := g.doJSON(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	for i := range raw {
		raw[i].Patch, _ = TruncateText(raw[i].Patch, 16*1024)
	}
	return raw, nil
}

func (g *Gitea) ListPullRequestReviews(ctx context.Context, repo string, number int64, opts ListOptions) ([]Review, error) {
	path, err := g.repoPath(repo, "pulls", strconv.FormatInt(number, 10), "reviews")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts)
	q := queryInt(page, limit, true)
	var raw []struct {
		ID          int64     `json:"id"`
		User        ghUser    `json:"user"`
		State       string    `json:"state"`
		Body        string    `json:"body"`
		CommitID    string    `json:"commit_id"`
		SubmittedAt time.Time `json:"submitted_at"`
		HTMLURL     string    `json:"html_url"`
	}
	if err := g.doJSON(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Review, 0, len(raw))
	for _, r := range raw {
		out = append(out, Review{
			ID:          r.ID,
			Author:      r.User.Login,
			State:       r.State,
			Body:        r.Body,
			CommitID:    r.CommitID,
			SubmittedAt: formatTime(r.SubmittedAt),
			HTMLURL:     r.HTMLURL,
		})
	}
	return out, nil
}

func (g *Gitea) CreatePullRequest(ctx context.Context, repo string, in PullCreate) (PullRequest, error) {
	if in.Draft {
		return PullRequest{}, fmt.Errorf("%w: Gitea does not support creating draft pull requests through the API", ErrUnsupported)
	}
	path, err := g.repoPath(repo, "pulls")
	if err != nil {
		return PullRequest{}, err
	}
	body := map[string]any{
		"title": in.Title,
		"body":  in.Body,
		"head":  in.Head,
		"base":  in.Base,
	}
	var raw ghPull
	if err := g.doJSON(ctx, http.MethodPost, path, nil, body, &raw); err != nil {
		return PullRequest{}, err
	}
	return mapGHPull(g.Name(), repo, raw), nil
}

func giteaReviewEvent(event string) string {
	return map[string]string{
		"approve":         "APPROVED",
		"request_changes": "REQUEST_CHANGES",
		"comment":         "COMMENT",
	}[event]
}

func (g *Gitea) SubmitPullRequestReview(ctx context.Context, repo string, number int64, in ReviewCreate) (Review, error) {
	path, err := g.repoPath(repo, "pulls", strconv.FormatInt(number, 10), "reviews")
	if err != nil {
		return Review{}, err
	}
	event := giteaReviewEvent(in.Event)
	if event == "" {
		return Review{}, fmt.Errorf("unsupported review event %q", in.Event)
	}
	body := map[string]any{"event": event, "body": in.Body}
	if in.CommitID != "" {
		body["commit_id"] = in.CommitID
	}
	data, _, err := g.do(ctx, http.MethodPost, path, nil, body)
	if err != nil {
		return Review{}, err
	}
	var raw struct {
		ID          int64     `json:"id"`
		User        ghUser    `json:"user"`
		State       string    `json:"state"`
		Body        string    `json:"body"`
		CommitID    string    `json:"commit_id"`
		SubmittedAt time.Time `json:"submitted_at"`
		HTMLURL     string    `json:"html_url"`
	}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &raw); err != nil {
			return Review{}, fmt.Errorf("%s POST %s: decode response: %w", g.Name(), path, err)
		}
	}
	review := Review{
		ID:          raw.ID,
		Author:      raw.User.Login,
		State:       raw.State,
		Body:        raw.Body,
		CommitID:    raw.CommitID,
		SubmittedAt: formatTime(raw.SubmittedAt),
		HTMLURL:     raw.HTMLURL,
	}
	if review.State == "" {
		review.State = event
	}
	if review.Body == "" {
		review.Body = in.Body
	}
	if review.CommitID == "" {
		review.CommitID = in.CommitID
	}
	return review, nil
}

func (g *Gitea) MergePullRequest(ctx context.Context, repo string, number int64, in MergeInput) (MergeResult, error) {
	path, err := g.repoPath(repo, "pulls", strconv.FormatInt(number, 10), "merge")
	if err != nil {
		return MergeResult{}, err
	}
	body := map[string]any{"do": in.Method}
	if in.CommitTitle != "" {
		body["merge_title_field"] = in.CommitTitle
	}
	if in.CommitMessage != "" {
		body["merge_message_field"] = in.CommitMessage
	}
	data, _, err := g.do(ctx, http.MethodPost, path, nil, body)
	if err != nil {
		return MergeResult{}, err
	}
	result := MergeResult{Merged: true, Message: "merged"}
	if len(bytes.TrimSpace(data)) > 0 {
		var raw MergeResult
		if err := json.Unmarshal(data, &raw); err == nil && (raw.Merged || raw.SHA != "" || raw.Message != "") {
			if raw.Message != "" {
				result.Message = raw.Message
			}
			if raw.SHA != "" {
				result.SHA = raw.SHA
			}
			result.Merged = true
		}
	}
	return result, nil
}

func (g *Gitea) CreateRelease(ctx context.Context, repo string, in ReleaseCreate) (Release, error) {
	if in.GenerateReleaseNotes {
		return Release{}, fmt.Errorf("%w: Gitea does not support generating release notes through the API", ErrUnsupported)
	}
	path, err := g.repoPath(repo, "releases")
	if err != nil {
		return Release{}, err
	}
	body := map[string]any{"tag_name": in.TagName}
	if in.TargetCommitish != "" {
		body["target_commitish"] = in.TargetCommitish
	}
	if in.Name != "" {
		body["name"] = in.Name
	}
	if in.Body != "" {
		body["body"] = in.Body
	}
	if in.Draft {
		body["draft"] = true
	}
	if in.Prerelease {
		body["prerelease"] = true
	}
	var raw ghRelease
	if err := g.doJSON(ctx, http.MethodPost, path, nil, body, &raw); err != nil {
		return Release{}, err
	}
	return mapGHRelease(g.Name(), repo, raw), nil
}

func (g *Gitea) ListBranches(ctx context.Context, repo string, opts ListOptions) ([]Branch, error) {
	path, err := g.repoPath(repo, "branches")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts)
	q := queryInt(page, limit, true)
	var raw []struct {
		Name      string `json:"name"`
		Protected bool   `json:"protected"`
		Commit    struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := g.doJSON(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Branch, 0, len(raw))
	for _, r := range raw {
		out = append(out, Branch{Name: r.Name, CommitSHA: r.Commit.SHA, Protected: r.Protected})
	}
	return out, nil
}

func (g *Gitea) GetFile(ctx context.Context, repo, filePath, ref string) (FileContent, error) {
	escaped, err := escapePathSegments(filePath)
	if err != nil {
		return FileContent{}, err
	}
	base, err := g.repoPath(repo)
	if err != nil {
		return FileContent{}, err
	}
	path := base + "/contents/" + escaped
	q := url.Values{}
	if ref != "" {
		q.Set("ref", ref)
	}
	data, _, err := g.do(ctx, http.MethodGet, path, q, nil)
	if err != nil {
		return FileContent{}, err
	}
	fc, err := decodeFileContent(data, filePath)
	if err != nil {
		return FileContent{}, fmt.Errorf("%s GET %s: %w", g.Name(), path, err)
	}
	return fc, nil
}

func (g *Gitea) ListCommits(ctx context.Context, repo string, opts CommitListOptions) ([]Commit, error) {
	path, err := g.repoPath(repo, "commits")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts.ListOptions)
	q := queryInt(page, limit, true)
	if opts.Ref != "" {
		q.Set("sha", opts.Ref)
	}
	if opts.Path != "" {
		q.Set("path", opts.Path)
	}
	var raw []struct {
		SHA     string    `json:"sha"`
		HTMLURL string    `json:"html_url"`
		Created time.Time `json:"created"`
		Commit  struct {
			Message string `json:"message"`
			Author  struct {
				Name string    `json:"name"`
				Date time.Time `json:"date"`
			} `json:"author"`
		} `json:"commit"`
	}
	if err := g.doJSON(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Commit, 0, len(raw))
	for _, r := range raw {
		msg, _ := TruncateText(r.Commit.Message, 4000)
		date := r.Commit.Author.Date
		if date.IsZero() {
			date = r.Created
		}
		out = append(out, Commit{
			SHA:     r.SHA,
			Message: msg,
			Author:  r.Commit.Author.Name,
			Date:    formatTime(date),
			HTMLURL: r.HTMLURL,
		})
	}
	return out, nil
}

func (g *Gitea) ListWorkflowRuns(ctx context.Context, repo string, opts WorkflowRunListOptions) ([]WorkflowRun, error) {
	path, err := g.repoPath(repo, "actions", "runs")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts.ListOptions)
	q := queryInt(page, limit, true)
	if opts.Branch != "" {
		q.Set("branch", opts.Branch)
	}
	if opts.Event != "" {
		q.Set("event", opts.Event)
	}
	if opts.Status != "" {
		q.Set("status", opts.Status)
	}
	var raw struct {
		WorkflowRuns []ghWorkflowRun `json:"workflow_runs"`
	}
	if err := g.doJSON(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]WorkflowRun, 0, len(raw.WorkflowRuns))
	for _, r := range raw.WorkflowRuns {
		out = append(out, mapGHWorkflowRun(r))
	}
	return out, nil
}

func (g *Gitea) GetWorkflowRun(ctx context.Context, repo string, runID int64) (WorkflowRun, error) {
	path, err := g.repoPath(repo, "actions", "runs", strconv.FormatInt(runID, 10))
	if err != nil {
		return WorkflowRun{}, err
	}
	var raw ghWorkflowRun
	if err := g.doJSON(ctx, http.MethodGet, path, nil, nil, &raw); err != nil {
		return WorkflowRun{}, err
	}
	return mapGHWorkflowRun(raw), nil
}

func (g *Gitea) ListWorkflowRunJobs(ctx context.Context, repo string, runID int64, opts ListOptions) ([]WorkflowJob, error) {
	path, err := g.repoPath(repo, "actions", "runs", strconv.FormatInt(runID, 10), "jobs")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts)
	q := queryInt(page, limit, true)
	var raw struct {
		Jobs []ghWorkflowJob `json:"jobs"`
	}
	if err := g.doJSON(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	jobs := mapJobs(raw.Jobs)
	for i := range jobs {
		if jobs[i].RunID == 0 {
			jobs[i].RunID = runID
		}
	}
	return jobs, nil
}

func (g *Gitea) GetJobLogs(ctx context.Context, repo string, jobID int64) (string, error) {
	path, err := g.repoPath(repo, "actions", "jobs", strconv.FormatInt(jobID, 10), "logs")
	if err != nil {
		return "", err
	}
	data, ct, err := g.doRaw(ctx, path, nil)
	if err != nil {
		return "", err
	}
	if isZip(data, ct) {
		files, err := decodeLogArchive(data, ct)
		if err != nil {
			return "", err
		}
		return formatLogFiles(files), nil
	}
	return cleanLogText(string(data)), nil
}

func (g *Gitea) GetRunLogs(ctx context.Context, repo string, runID int64) ([]LogFile, error) {
	path, err := g.repoPath(repo, "actions", "runs", strconv.FormatInt(runID, 10), "logs")
	if err != nil {
		return nil, err
	}
	data, ct, err := g.doRaw(ctx, path, nil)
	if err != nil {
		return nil, err
	}
	return decodeLogArchive(data, ct)
}

func (g *Gitea) TriggerWorkflow(ctx context.Context, repo, workflowID, ref string, inputs map[string]string) (WorkflowDispatch, error) {
	path, err := g.repoPath(repo, "actions", "workflows", workflowID, "dispatches")
	if err != nil {
		return WorkflowDispatch{}, err
	}
	body := map[string]any{"ref": ref}
	if len(inputs) > 0 {
		body["inputs"] = inputs
	}
	q := url.Values{"return_run_details": []string{"true"}}
	data, _, err := g.do(ctx, http.MethodPost, path, q, body)
	if err != nil {
		return WorkflowDispatch{}, err
	}
	out := WorkflowDispatch{Accepted: true, Message: "workflow dispatch accepted"}
	if len(bytes.TrimSpace(data)) > 0 {
		var raw struct {
			WorkflowRunID int64  `json:"workflow_run_id"`
			HTMLURL       string `json:"html_url"`
		}
		if err := json.Unmarshal(data, &raw); err == nil {
			out.RunID = raw.WorkflowRunID
			out.HTMLURL = raw.HTMLURL
		}
	}
	return out, nil
}

func (g *Gitea) RerunWorkflowRun(ctx context.Context, repo string, runID int64, failedOnly bool) error {
	action := "rerun"
	if failedOnly {
		action = "rerun-failed-jobs"
	}
	path, err := g.repoPath(repo, "actions", "runs", strconv.FormatInt(runID, 10), action)
	if err != nil {
		return err
	}
	return g.doJSON(ctx, http.MethodPost, path, nil, nil, nil)
}

func (g *Gitea) CancelWorkflowRun(ctx context.Context, repo string, runID int64) error {
	path, err := g.repoPath(repo, "actions", "runs", strconv.FormatInt(runID, 10), "cancel")
	if err != nil {
		return err
	}
	return g.doJSON(ctx, http.MethodPost, path, nil, nil, nil)
}
