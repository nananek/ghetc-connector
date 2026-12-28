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

// GitHub is a GitHub REST API provider. It implements Provider.
type GitHub struct {
	*apiClient
}

func NewGitHub(cfg ClientConfig) (*GitHub, error) {
	cfg.Kind = "github"
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = "https://api.github.com"
	}
	c, err := newAPIClient(cfg)
	if err != nil {
		return nil, err
	}
	return &GitHub{apiClient: c}, nil
}

type ghUser struct {
	Login string `json:"login"`
}

type ghLabel struct {
	Name string `json:"name"`
}

type ghRepo struct {
	ID            int64     `json:"id"`
	FullName      string    `json:"full_name"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	Private       bool      `json:"private"`
	Fork          bool      `json:"fork"`
	DefaultBranch string    `json:"default_branch"`
	HTMLURL       string    `json:"html_url"`
	UpdatedAt     time.Time `json:"updated_at"`
	Owner         ghUser    `json:"owner"`
}

func mapGHRepo(provider string, r ghRepo) Repository {
	owner := r.Owner.Login
	if owner == "" {
		owner, _, _ = strings.Cut(r.FullName, "/")
	}
	return Repository{
		Provider:      provider,
		ID:            r.ID,
		FullName:      r.FullName,
		Owner:         owner,
		Name:          r.Name,
		Description:   r.Description,
		Private:       r.Private,
		Fork:          r.Fork,
		DefaultBranch: r.DefaultBranch,
		HTMLURL:       r.HTMLURL,
		UpdatedAt:     formatTime(r.UpdatedAt),
	}
}

func (g *GitHub) ListRepositories(ctx context.Context, opts ListOptions) ([]Repository, error) {
	page, limit := NormalizeList(opts)
	q := queryInt(page, limit, false)
	q.Set("affiliation", "owner,collaborator,organization_member")
	q.Set("sort", "updated")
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

func (g *GitHub) GetRepository(ctx context.Context, repo string) (Repository, error) {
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

type ghIssue struct {
	Number      int64     `json:"number"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	State       string    `json:"state"`
	User        ghUser    `json:"user"`
	Labels      []ghLabel `json:"labels"`
	Assignees   []ghUser  `json:"assignees"`
	Comments    int       `json:"comments"`
	PullRequest *struct{} `json:"pull_request"`
	HTMLURL     string    `json:"html_url"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func mapGHIssue(provider, repo string, r ghIssue) Issue {
	labels := make([]string, 0, len(r.Labels))
	for _, l := range r.Labels {
		labels = append(labels, l.Name)
	}
	assignees := make([]string, 0, len(r.Assignees))
	for _, a := range r.Assignees {
		assignees = append(assignees, a.Login)
	}
	return Issue{
		Provider:  provider,
		Repo:      repo,
		Number:    r.Number,
		Title:     r.Title,
		Body:      r.Body,
		State:     r.State,
		Author:    r.User.Login,
		Labels:    labels,
		Assignees: assignees,
		Comments:  r.Comments,
		IsPR:      r.PullRequest != nil,
		HTMLURL:   r.HTMLURL,
		CreatedAt: formatTime(r.CreatedAt),
		UpdatedAt: formatTime(r.UpdatedAt),
	}
}

func (g *GitHub) ListIssues(ctx context.Context, repo string, opts IssueListOptions) ([]Issue, error) {
	path, err := g.repoPath(repo, "issues")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts.ListOptions)
	q := queryInt(page, limit, false)
	q.Set("state", opts.State)
	if opts.Labels != "" {
		q.Set("labels", opts.Labels)
	}
	var raw []ghIssue
	if err := g.doJSON(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Issue, 0, len(raw))
	for _, r := range raw {
		if r.PullRequest != nil {
			continue
		}
		issue := mapGHIssue(g.Name(), repo, r)
		issue.Body = ""
		out = append(out, issue)
	}
	return out, nil
}

func (g *GitHub) GetIssue(ctx context.Context, repo string, number int64) (Issue, error) {
	path, err := g.repoPath(repo, "issues", strconv.FormatInt(number, 10))
	if err != nil {
		return Issue{}, err
	}
	var raw ghIssue
	if err := g.doJSON(ctx, http.MethodGet, path, nil, nil, &raw); err != nil {
		return Issue{}, err
	}
	return mapGHIssue(g.Name(), repo, raw), nil
}

type ghComment struct {
	ID        int64     `json:"id"`
	User      ghUser    `json:"user"`
	Body      string    `json:"body"`
	HTMLURL   string    `json:"html_url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func mapGHComment(r ghComment) Comment {
	return Comment{
		ID:        r.ID,
		Author:    r.User.Login,
		Body:      r.Body,
		HTMLURL:   r.HTMLURL,
		CreatedAt: formatTime(r.CreatedAt),
		UpdatedAt: formatTime(r.UpdatedAt),
	}
}

func (g *GitHub) ListIssueComments(ctx context.Context, repo string, number int64, opts ListOptions) ([]Comment, error) {
	path, err := g.repoPath(repo, "issues", strconv.FormatInt(number, 10), "comments")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts)
	q := queryInt(page, limit, false)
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

func (g *GitHub) CreateIssue(ctx context.Context, repo string, in IssueCreate) (Issue, error) {
	path, err := g.repoPath(repo, "issues")
	if err != nil {
		return Issue{}, err
	}
	body := map[string]any{"title": in.Title, "body": in.Body}
	if len(in.Labels) > 0 {
		body["labels"] = in.Labels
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

func (g *GitHub) UpdateIssue(ctx context.Context, repo string, number int64, in IssueUpdate) (Issue, error) {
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
		body["labels"] = *in.Labels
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

func (g *GitHub) AddIssueComment(ctx context.Context, repo string, number int64, bodyText string) (Comment, error) {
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

type ghRef struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo *struct {
		FullName string `json:"full_name"`
	} `json:"repo"`
}

type ghPull struct {
	Number    int64      `json:"number"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	State     string     `json:"state"`
	Draft     bool       `json:"draft"`
	Merged    bool       `json:"merged"`
	Mergeable *bool      `json:"mergeable"`
	User      ghUser     `json:"user"`
	Head      ghRef      `json:"head"`
	Base      ghRef      `json:"base"`
	Labels    []ghLabel  `json:"labels"`
	HTMLURL   string     `json:"html_url"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	MergedAt  *time.Time `json:"merged_at"`
}

func mapGHPull(provider, repo string, r ghPull) PullRequest {
	merged := r.Merged || r.MergedAt != nil
	head := r.Head.Ref
	if r.Head.Repo != nil && r.Head.Repo.FullName != "" && r.Head.Repo.FullName != repo {
		head = r.Head.Repo.FullName + ":" + head
	}
	labels := make([]string, 0, len(r.Labels))
	for _, l := range r.Labels {
		labels = append(labels, l.Name)
	}
	var mergedAt string
	if r.MergedAt != nil {
		mergedAt = formatTime(*r.MergedAt)
	}
	return PullRequest{
		Provider:  provider,
		Repo:      repo,
		Number:    r.Number,
		Title:     r.Title,
		Body:      r.Body,
		State:     r.State,
		Draft:     r.Draft,
		Merged:    merged,
		Mergeable: r.Mergeable,
		Author:    r.User.Login,
		Head:      head,
		HeadSHA:   r.Head.SHA,
		Base:      r.Base.Ref,
		Labels:    labels,
		HTMLURL:   r.HTMLURL,
		CreatedAt: formatTime(r.CreatedAt),
		UpdatedAt: formatTime(r.UpdatedAt),
		MergedAt:  mergedAt,
	}
}

func (g *GitHub) ListPullRequests(ctx context.Context, repo string, opts PullListOptions) ([]PullRequest, error) {
	path, err := g.repoPath(repo, "pulls")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts.ListOptions)
	q := queryInt(page, limit, false)
	q.Set("state", opts.State)
	q.Set("sort", "updated")
	q.Set("direction", "desc")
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

func (g *GitHub) GetPullRequest(ctx context.Context, repo string, number int64) (PullRequest, error) {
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

func (g *GitHub) ListPullRequestFiles(ctx context.Context, repo string, number int64, opts ListOptions) ([]PullRequestFile, error) {
	path, err := g.repoPath(repo, "pulls", strconv.FormatInt(number, 10), "files")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts)
	q := queryInt(page, limit, false)
	var raw []PullRequestFile
	if err := g.doJSON(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	for i := range raw {
		raw[i].Patch, _ = TruncateText(raw[i].Patch, 16*1024)
	}
	return raw, nil
}

func (g *GitHub) ListPullRequestReviews(ctx context.Context, repo string, number int64, opts ListOptions) ([]Review, error) {
	path, err := g.repoPath(repo, "pulls", strconv.FormatInt(number, 10), "reviews")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts)
	q := queryInt(page, limit, false)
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

func (g *GitHub) CreatePullRequest(ctx context.Context, repo string, in PullCreate) (PullRequest, error) {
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
	if in.Draft {
		body["draft"] = true
	}
	var raw ghPull
	if err := g.doJSON(ctx, http.MethodPost, path, nil, body, &raw); err != nil {
		return PullRequest{}, err
	}
	return mapGHPull(g.Name(), repo, raw), nil
}

func (g *GitHub) SubmitPullRequestReview(ctx context.Context, repo string, number int64, in ReviewCreate) (Review, error) {
	path, err := g.repoPath(repo, "pulls", strconv.FormatInt(number, 10), "reviews")
	if err != nil {
		return Review{}, err
	}
	event := map[string]string{"approve": "APPROVE", "request_changes": "REQUEST_CHANGES", "comment": "COMMENT"}[in.Event]
	if event == "" {
		return Review{}, fmt.Errorf("unsupported review event %q", in.Event)
	}
	body := map[string]any{"event": event, "body": in.Body}
	if in.CommitID != "" {
		body["commit_id"] = in.CommitID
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
	if err := g.doJSON(ctx, http.MethodPost, path, nil, body, &raw); err != nil {
		return Review{}, err
	}
	return Review{
		ID:          raw.ID,
		Author:      raw.User.Login,
		State:       raw.State,
		Body:        raw.Body,
		CommitID:    raw.CommitID,
		SubmittedAt: formatTime(raw.SubmittedAt),
		HTMLURL:     raw.HTMLURL,
	}, nil
}

func (g *GitHub) MergePullRequest(ctx context.Context, repo string, number int64, in MergeInput) (MergeResult, error) {
	path, err := g.repoPath(repo, "pulls", strconv.FormatInt(number, 10), "merge")
	if err != nil {
		return MergeResult{}, err
	}
	body := map[string]any{"merge_method": in.Method}
	if in.CommitTitle != "" {
		body["commit_title"] = in.CommitTitle
	}
	if in.CommitMessage != "" {
		body["commit_message"] = in.CommitMessage
	}
	var raw MergeResult
	if err := g.doJSON(ctx, http.MethodPut, path, nil, body, &raw); err != nil {
		return MergeResult{}, err
	}
	if !raw.Merged {
		return raw, fmt.Errorf("pull request was not merged: %s", raw.Message)
	}
	return raw, nil
}

type ghRelease struct {
	ID              int64     `json:"id"`
	TagName         string    `json:"tag_name"`
	TargetCommitish string    `json:"target_commitish"`
	Name            string    `json:"name"`
	Body            string    `json:"body"`
	Draft           bool      `json:"draft"`
	Prerelease      bool      `json:"prerelease"`
	HTMLURL         string    `json:"html_url"`
	URL             string    `json:"url"`
	UploadURL       string    `json:"upload_url"`
	CreatedAt       time.Time `json:"created_at"`
	PublishedAt     time.Time `json:"published_at"`
}

func mapGHRelease(provider, repo string, r ghRelease) Release {
	return Release{
		Provider:        provider,
		Repo:            repo,
		ID:              r.ID,
		TagName:         r.TagName,
		TargetCommitish: r.TargetCommitish,
		Name:            r.Name,
		Body:            r.Body,
		Draft:           r.Draft,
		Prerelease:      r.Prerelease,
		HTMLURL:         r.HTMLURL,
		URL:             r.URL,
		UploadURL:       r.UploadURL,
		CreatedAt:       formatTime(r.CreatedAt),
		PublishedAt:     formatTime(r.PublishedAt),
	}
}

func (g *GitHub) CreateRelease(ctx context.Context, repo string, in ReleaseCreate) (Release, error) {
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
	if in.GenerateReleaseNotes {
		body["generate_release_notes"] = true
	}
	var raw ghRelease
	if err := g.doJSON(ctx, http.MethodPost, path, nil, body, &raw); err != nil {
		return Release{}, err
	}
	return mapGHRelease(g.Name(), repo, raw), nil
}

func (g *GitHub) ListBranches(ctx context.Context, repo string, opts ListOptions) ([]Branch, error) {
	path, err := g.repoPath(repo, "branches")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts)
	q := queryInt(page, limit, false)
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

func (g *GitHub) GetFile(ctx context.Context, repo, filePath, ref string) (FileContent, error) {
	escaped, err := escapePathSegments(filePath)
	if err != nil {
		return FileContent{}, err
	}
	base, err := g.repoPath(repo)
	if err != nil {
		return FileContent{}, err
	}
	// escapePathSegments already percent-escapes each file path segment.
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

func (g *GitHub) ListCommits(ctx context.Context, repo string, opts CommitListOptions) ([]Commit, error) {
	path, err := g.repoPath(repo, "commits")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts.ListOptions)
	q := queryInt(page, limit, false)
	if opts.Ref != "" {
		q.Set("sha", opts.Ref)
	}
	if opts.Path != "" {
		q.Set("path", opts.Path)
	}
	var raw []struct {
		SHA     string `json:"sha"`
		HTMLURL string `json:"html_url"`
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
		out = append(out, Commit{
			SHA:     r.SHA,
			Message: msg,
			Author:  r.Commit.Author.Name,
			Date:    formatTime(r.Commit.Author.Date),
			HTMLURL: r.HTMLURL,
		})
	}
	return out, nil
}

// jsonString accepts a JSON string or number, because GitHub sometimes uses
// numeric workflow IDs where Gitea uses file-name strings.
type jsonString string

func (j *jsonString) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		*j = ""
		return nil
	}
	if data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*j = jsonString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(data, &n); err != nil {
		return err
	}
	*j = jsonString(n.String())
	return nil
}

type ghWorkflowRun struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	DisplayTitle string     `json:"display_title"`
	Event        string     `json:"event"`
	Status       string     `json:"status"`
	Conclusion   string     `json:"conclusion"`
	HeadBranch   string     `json:"head_branch"`
	HeadSHA      string     `json:"head_sha"`
	RunNumber    int64      `json:"run_number"`
	RunAttempt   int64      `json:"run_attempt"`
	WorkflowID   jsonString `json:"workflow_id"`
	Path         string     `json:"path"`
	HTMLURL      string     `json:"html_url"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	StartedAt    time.Time  `json:"started_at"`
	CompletedAt  time.Time  `json:"completed_at"`
}

func mapGHWorkflowRun(r ghWorkflowRun) WorkflowRun {
	name := r.Name
	if name == "" {
		name = r.Path
	}
	return WorkflowRun{
		ID:           r.ID,
		Name:         name,
		DisplayTitle: r.DisplayTitle,
		Event:        r.Event,
		Status:       r.Status,
		Conclusion:   r.Conclusion,
		Branch:       r.HeadBranch,
		HeadSHA:      r.HeadSHA,
		RunNumber:    r.RunNumber,
		RunAttempt:   r.RunAttempt,
		WorkflowID:   string(r.WorkflowID),
		HTMLURL:      r.HTMLURL,
		CreatedAt:    formatTime(r.CreatedAt),
		UpdatedAt:    formatTime(r.UpdatedAt),
		StartedAt:    formatTime(r.StartedAt),
		CompletedAt:  formatTime(r.CompletedAt),
	}
}

func (g *GitHub) ListWorkflowRuns(ctx context.Context, repo string, opts WorkflowRunListOptions) ([]WorkflowRun, error) {
	path, err := g.repoPath(repo, "actions", "runs")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts.ListOptions)
	q := queryInt(page, limit, false)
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

func (g *GitHub) GetWorkflowRun(ctx context.Context, repo string, runID int64) (WorkflowRun, error) {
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

type ghWorkflowJob struct {
	ID          int64     `json:"id"`
	RunID       int64     `json:"run_id"`
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
	HTMLURL     string    `json:"html_url"`
	Steps       []struct {
		Number     int    `json:"number"`
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	} `json:"steps"`
}

func mapJobs(raw []ghWorkflowJob) []WorkflowJob {
	out := make([]WorkflowJob, 0, len(raw))
	for _, r := range raw {
		job := WorkflowJob{
			ID:          r.ID,
			RunID:       r.RunID,
			Name:        r.Name,
			Status:      r.Status,
			Conclusion:  r.Conclusion,
			StartedAt:   formatTime(r.StartedAt),
			CompletedAt: formatTime(r.CompletedAt),
			HTMLURL:     r.HTMLURL,
		}
		for _, s := range r.Steps {
			job.Steps = append(job.Steps, WorkflowStep{Number: s.Number, Name: s.Name, Status: s.Status, Conclusion: s.Conclusion})
		}
		out = append(out, job)
	}
	return out
}

func (g *GitHub) ListWorkflowRunJobs(ctx context.Context, repo string, runID int64, opts ListOptions) ([]WorkflowJob, error) {
	path, err := g.repoPath(repo, "actions", "runs", strconv.FormatInt(runID, 10), "jobs")
	if err != nil {
		return nil, err
	}
	page, limit := NormalizeList(opts)
	q := queryInt(page, limit, false)
	var raw struct {
		Jobs []ghWorkflowJob `json:"jobs"`
	}
	if err := g.doJSON(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	return mapJobs(raw.Jobs), nil
}

func (g *GitHub) GetJobLogs(ctx context.Context, repo string, jobID int64) (string, error) {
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

func (g *GitHub) GetRunLogs(ctx context.Context, repo string, runID int64) ([]LogFile, error) {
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

func (g *GitHub) TriggerWorkflow(ctx context.Context, repo, workflowID, ref string, inputs map[string]string) (WorkflowDispatch, error) {
	path, err := g.repoPath(repo, "actions", "workflows", workflowID, "dispatches")
	if err != nil {
		return WorkflowDispatch{}, err
	}
	body := map[string]any{"ref": ref}
	if len(inputs) > 0 {
		body["inputs"] = inputs
	}
	if err := g.doJSON(ctx, http.MethodPost, path, nil, body, nil); err != nil {
		return WorkflowDispatch{}, err
	}
	return WorkflowDispatch{Accepted: true, Message: "workflow dispatch accepted"}, nil
}

func (g *GitHub) RerunWorkflowRun(ctx context.Context, repo string, runID int64, failedOnly bool) error {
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

func (g *GitHub) CancelWorkflowRun(ctx context.Context, repo string, runID int64) error {
	path, err := g.repoPath(repo, "actions", "runs", strconv.FormatInt(runID, 10), "cancel")
	if err != nil {
		return err
	}
	return g.doJSON(ctx, http.MethodPost, path, nil, nil, nil)
}
