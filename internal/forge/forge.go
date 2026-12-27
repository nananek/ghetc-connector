// Package forge contains the GitHub and Gitea API clients behind one
// provider-neutral interface used by the MCP tools.
package forge

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	DefaultPageSize = 30
	MaxPageSize     = 100
	MaxTextBytes    = 256 * 1024
	MaxLogBytes     = 512 * 1024
)

// Provider is one configured GitHub or Gitea instance.
type Provider interface {
	Name() string
	Label() string
	Type() string
	CheckRepo(repo string) error
	GitRemote(repo string) (GitRemote, error)
	GetAuthenticatedUser(ctx context.Context) (string, error)

	ListRepositories(ctx context.Context, opts ListOptions) ([]Repository, error)
	GetRepository(ctx context.Context, repo string) (Repository, error)
	ForkRepository(ctx context.Context, repo string, in ForkCreate) (Repository, error)

	ListIssues(ctx context.Context, repo string, opts IssueListOptions) ([]Issue, error)
	GetIssue(ctx context.Context, repo string, number int64) (Issue, error)
	ListIssueComments(ctx context.Context, repo string, number int64, opts ListOptions) ([]Comment, error)
	CreateIssue(ctx context.Context, repo string, in IssueCreate) (Issue, error)
	UpdateIssue(ctx context.Context, repo string, number int64, in IssueUpdate) (Issue, error)
	AddIssueComment(ctx context.Context, repo string, number int64, body string) (Comment, error)

	ListPullRequests(ctx context.Context, repo string, opts PullListOptions) ([]PullRequest, error)
	GetPullRequest(ctx context.Context, repo string, number int64) (PullRequest, error)
	ListPullRequestFiles(ctx context.Context, repo string, number int64, opts ListOptions) ([]PullRequestFile, error)
	ListPullRequestReviews(ctx context.Context, repo string, number int64, opts ListOptions) ([]Review, error)
	CreatePullRequest(ctx context.Context, repo string, in PullCreate) (PullRequest, error)
	SubmitPullRequestReview(ctx context.Context, repo string, number int64, in ReviewCreate) (Review, error)
	MergePullRequest(ctx context.Context, repo string, number int64, in MergeInput) (MergeResult, error)

	ListBranches(ctx context.Context, repo string, opts ListOptions) ([]Branch, error)
	GetFile(ctx context.Context, repo, path, ref string) (FileContent, error)
	ListCommits(ctx context.Context, repo string, opts CommitListOptions) ([]Commit, error)

	ListWorkflowRuns(ctx context.Context, repo string, opts WorkflowRunListOptions) ([]WorkflowRun, error)
	GetWorkflowRun(ctx context.Context, repo string, runID int64) (WorkflowRun, error)
	ListWorkflowRunJobs(ctx context.Context, repo string, runID int64, opts ListOptions) ([]WorkflowJob, error)
	GetJobLogs(ctx context.Context, repo string, jobID int64) (string, error)
	GetRunLogs(ctx context.Context, repo string, runID int64) ([]LogFile, error)
	TriggerWorkflow(ctx context.Context, repo, workflowID, ref string, inputs map[string]string) (WorkflowDispatch, error)
	RerunWorkflowRun(ctx context.Context, repo string, runID int64, failedOnly bool) error
	CancelWorkflowRun(ctx context.Context, repo string, runID int64) error
}

// GitRemote is the upstream repository URL and the server-side Authorization
// header for git smart HTTP requests. AuthHeader contains credentials and
// must never be logged or returned to clients.
type GitRemote struct {
	URL        string
	AuthHeader string
}

type ListOptions struct {
	Page  int `json:"page,omitempty"`
	Limit int `json:"limit,omitempty"`
}

type IssueListOptions struct {
	ListOptions
	State  string `json:"state,omitempty"`
	Labels string `json:"labels,omitempty"`
}

type PullListOptions struct {
	ListOptions
	State string `json:"state,omitempty"`
}

type CommitListOptions struct {
	ListOptions
	Ref  string `json:"ref,omitempty"`
	Path string `json:"path,omitempty"`
}

type WorkflowRunListOptions struct {
	ListOptions
	Branch string `json:"branch,omitempty"`
	Event  string `json:"event,omitempty"`
	Status string `json:"status,omitempty"`
}

type Repository struct {
	Provider      string `json:"provider"`
	ID            int64  `json:"id"`
	FullName      string `json:"full_name"`
	Owner         string `json:"owner"`
	Name          string `json:"name"`
	Description   string `json:"description,omitempty"`
	Private       bool   `json:"private"`
	Fork          bool   `json:"fork,omitempty"`
	DefaultBranch string `json:"default_branch"`
	HTMLURL       string `json:"html_url"`
	UpdatedAt     string `json:"updated_at,omitempty"`
}

type Issue struct {
	Provider  string   `json:"provider"`
	Repo      string   `json:"repo"`
	Number    int64    `json:"number"`
	Title     string   `json:"title"`
	Body      string   `json:"body,omitempty"`
	State     string   `json:"state"`
	Author    string   `json:"author,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Assignees []string `json:"assignees,omitempty"`
	Comments  int      `json:"comments"`
	IsPR      bool     `json:"is_pull_request,omitempty"`
	HTMLURL   string   `json:"html_url"`
	CreatedAt string   `json:"created_at,omitempty"`
	UpdatedAt string   `json:"updated_at,omitempty"`
}

type Comment struct {
	ID        int64  `json:"id"`
	Author    string `json:"author,omitempty"`
	Body      string `json:"body"`
	HTMLURL   string `json:"html_url,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

type IssueCreate struct {
	Title     string
	Body      string
	Labels    []string
	Assignees []string
}

type IssueUpdate struct {
	Title     *string
	Body      *string
	State     *string
	Labels    *[]string
	Assignees *[]string
}

type PullRequest struct {
	Provider  string   `json:"provider"`
	Repo      string   `json:"repo"`
	Number    int64    `json:"number"`
	Title     string   `json:"title"`
	Body      string   `json:"body,omitempty"`
	State     string   `json:"state"`
	Draft     bool     `json:"draft"`
	Merged    bool     `json:"merged"`
	Mergeable *bool    `json:"mergeable,omitempty"`
	Author    string   `json:"author,omitempty"`
	Head      string   `json:"head"`
	HeadSHA   string   `json:"head_sha,omitempty"`
	Base      string   `json:"base"`
	Labels    []string `json:"labels,omitempty"`
	HTMLURL   string   `json:"html_url"`
	CreatedAt string   `json:"created_at,omitempty"`
	UpdatedAt string   `json:"updated_at,omitempty"`
	MergedAt  string   `json:"merged_at,omitempty"`
}

type PullRequestFile struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename,omitempty"`
	Status           string `json:"status"`
	Additions        int    `json:"additions"`
	Deletions        int    `json:"deletions"`
	Changes          int    `json:"changes"`
	Patch            string `json:"patch,omitempty"`
}

type Review struct {
	ID          int64  `json:"id"`
	Author      string `json:"author,omitempty"`
	State       string `json:"state"`
	Body        string `json:"body,omitempty"`
	CommitID    string `json:"commit_id,omitempty"`
	SubmittedAt string `json:"submitted_at,omitempty"`
	HTMLURL     string `json:"html_url,omitempty"`
}

type PullCreate struct {
	Title string
	Body  string
	Head  string
	Base  string
	Draft bool
}

// ForkCreate is the optional destination for ForkRepository. Empty fields are
// omitted from the request body so the provider applies its defaults.
type ForkCreate struct {
	Name         string
	Organization string
}

type ReviewCreate struct {
	Event    string // approve, request_changes, comment
	Body     string
	CommitID string
}

type MergeInput struct {
	Method        string // merge, squash, rebase
	CommitTitle   string
	CommitMessage string
}

type MergeResult struct {
	Merged  bool   `json:"merged"`
	Message string `json:"message,omitempty"`
	SHA     string `json:"sha,omitempty"`
}

type Branch struct {
	Name      string `json:"name"`
	CommitSHA string `json:"commit_sha,omitempty"`
	Protected bool   `json:"protected"`
}

type FileContent struct {
	Path      string `json:"path"`
	Name      string `json:"name,omitempty"`
	SHA       string `json:"sha,omitempty"`
	Size      int64  `json:"size"`
	Encoding  string `json:"encoding,omitempty"`
	Content   string `json:"content"`
	HTMLURL   string `json:"html_url,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type Commit struct {
	SHA     string `json:"sha"`
	Message string `json:"message"`
	Author  string `json:"author,omitempty"`
	Date    string `json:"date,omitempty"`
	HTMLURL string `json:"html_url,omitempty"`
}

type WorkflowRun struct {
	ID           int64  `json:"id"`
	Name         string `json:"name,omitempty"`
	DisplayTitle string `json:"display_title,omitempty"`
	Event        string `json:"event,omitempty"`
	Status       string `json:"status,omitempty"`
	Conclusion   string `json:"conclusion,omitempty"`
	Branch       string `json:"branch,omitempty"`
	HeadSHA      string `json:"head_sha,omitempty"`
	RunNumber    int64  `json:"run_number,omitempty"`
	RunAttempt   int64  `json:"run_attempt,omitempty"`
	WorkflowID   string `json:"workflow_id,omitempty"`
	HTMLURL      string `json:"html_url,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
	StartedAt    string `json:"started_at,omitempty"`
	CompletedAt  string `json:"completed_at,omitempty"`
}

type WorkflowJob struct {
	ID          int64          `json:"id"`
	RunID       int64          `json:"run_id"`
	Name        string         `json:"name"`
	Status      string         `json:"status,omitempty"`
	Conclusion  string         `json:"conclusion,omitempty"`
	StartedAt   string         `json:"started_at,omitempty"`
	CompletedAt string         `json:"completed_at,omitempty"`
	HTMLURL     string         `json:"html_url,omitempty"`
	Steps       []WorkflowStep `json:"steps,omitempty"`
}

type WorkflowStep struct {
	Number     int    `json:"number"`
	Name       string `json:"name"`
	Status     string `json:"status,omitempty"`
	Conclusion string `json:"conclusion,omitempty"`
}

type LogFile struct {
	Name    string
	Content string
}

type WorkflowDispatch struct {
	Accepted bool   `json:"accepted"`
	Message  string `json:"message,omitempty"`
	RunID    int64  `json:"run_id,omitempty"`
	HTMLURL  string `json:"html_url,omitempty"`
}

type WorkflowRunDetail struct {
	WorkflowRun
	Jobs []WorkflowJob `json:"jobs"`
}

type WorkflowLogs struct {
	RunID     int64  `json:"run_id"`
	JobID     int64  `json:"job_id,omitempty"`
	Source    string `json:"source"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
	Note      string `json:"note,omitempty"`
}

var (
	ErrNotAllowed  = errors.New("repository is not allowed by connector configuration")
	ErrNotFound    = errors.New("not found")
	ErrUnsupported = errors.New("not supported by this provider")
)

// APIError is a non-2xx response from a forge API. It never contains tokens.
type APIError struct {
	Provider string
	Method   string
	Path     string
	Status   int
	Message  string
}

func (e *APIError) Error() string {
	msg := strings.TrimSpace(e.Message)
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	if msg == "" {
		msg = "request failed"
	}
	return fmt.Sprintf("%s %s %s: HTTP %d: %s", e.Provider, e.Method, e.Path, e.Status, msg)
}

func (e *APIError) Unwrap() error {
	if e.Status == 404 || e.Status == 410 {
		return ErrNotFound
	}
	return nil
}

// Registry holds configured providers by name.
type Registry struct {
	providers map[string]Provider
	order     []string
}

func NewRegistry(providers []Provider) (*Registry, error) {
	r := &Registry{providers: make(map[string]Provider, len(providers))}
	for _, p := range providers {
		if p == nil {
			continue
		}
		name := p.Name()
		if name == "" {
			return nil, fmt.Errorf("provider name is required")
		}
		if _, ok := r.providers[name]; ok {
			return nil, fmt.Errorf("duplicate provider %q", name)
		}
		r.providers[name] = p
		r.order = append(r.order, name)
	}
	sort.Strings(r.order)
	return r, nil
}

func (r *Registry) Get(name string) (Provider, error) {
	p, ok := r.providers[name]
	if !ok {
		return nil, fmt.Errorf("unknown provider %q (configured: %s)", name, strings.Join(r.order, ", "))
	}
	return p, nil
}

func (r *Registry) Names() []string {
	return append([]string(nil), r.order...)
}

func (r *Registry) Providers() []Provider {
	out := make([]Provider, 0, len(r.order))
	for _, n := range r.order {
		out = append(out, r.providers[n])
	}
	return out
}

// NormalizeList applies defaults and bounds for pagination.
func NormalizeList(o ListOptions) (page, limit int) {
	page = o.Page
	if page < 1 {
		page = 1
	}
	limit = o.Limit
	if limit <= 0 {
		limit = DefaultPageSize
	}
	if limit > MaxPageSize {
		limit = MaxPageSize
	}
	return page, limit
}

// ValidateRepo checks the owner/name form accepted by the API clients.
func ValidateRepo(repo string) error {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return fmt.Errorf("repo must be in owner/name form")
	}
	if err := validateSegment(owner); err != nil {
		return fmt.Errorf("invalid repo owner: %w", err)
	}
	if err := validateSegment(name); err != nil {
		return fmt.Errorf("invalid repo name: %w", err)
	}
	return nil
}

// ValidateRepoName checks a repository name accepted by the API clients.
func ValidateRepoName(name string) error {
	if err := validateSegment(name); err != nil {
		return fmt.Errorf("invalid repository name: %w", err)
	}
	return nil
}

// ValidateOwnerName checks an owner, organization, or user name accepted by
// the API clients.
func ValidateOwnerName(name string) error {
	if err := validateSegment(name); err != nil {
		return fmt.Errorf("invalid owner name: %w", err)
	}
	return nil
}

// ForkDestination is the resolved destination of a fork for allowlist checks
// and approval display. Organization is empty when the provider has no
// allowed_repos restriction and organization was omitted, because the
// authenticated user is not queried in that case.
type ForkDestination struct {
	Organization string
	Name         string
	FullName     string
}

// ResolveForkDestination resolves and validates the fork destination before
// an approval request is created. The source must always be allowed. When
// allowed_repos is configured, the destination must also be on the allowlist;
// if organization is omitted, the authenticated user's login is fetched from
// the provider API to build the destination full_name.
func ResolveForkDestination(ctx context.Context, p Provider, repo, name, organization string) (ForkDestination, error) {
	if err := p.CheckRepo(repo); err != nil {
		return ForkDestination{}, err
	}
	_, sourceName, _ := strings.Cut(repo, "/")
	targetName := name
	if targetName == "" {
		targetName = sourceName
	}
	if err := ValidateRepoName(targetName); err != nil {
		return ForkDestination{}, err
	}
	if organization != "" {
		if err := ValidateOwnerName(organization); err != nil {
			return ForkDestination{}, err
		}
		dest := ForkDestination{
			Organization: organization,
			Name:         targetName,
			FullName:     organization + "/" + targetName,
		}
		if err := p.CheckRepo(dest.FullName); err != nil {
			return ForkDestination{}, err
		}
		return dest, nil
	}
	if restricted, ok := p.(interface{ reposRestricted() bool }); ok && restricted.reposRestricted() {
		login, err := p.GetAuthenticatedUser(ctx)
		if err != nil {
			return ForkDestination{}, fmt.Errorf("resolve authenticated user for fork destination: %w", err)
		}
		login = strings.TrimSpace(login)
		if err := ValidateOwnerName(login); err != nil {
			return ForkDestination{}, fmt.Errorf("invalid authenticated user login for fork destination: %w", err)
		}
		dest := ForkDestination{
			Organization: login,
			Name:         targetName,
			FullName:     login + "/" + targetName,
		}
		if err := p.CheckRepo(dest.FullName); err != nil {
			return ForkDestination{}, err
		}
		return dest, nil
	}
	return ForkDestination{Name: targetName}, nil
}

func validateSegment(s string) error {
	if len(s) > 100 {
		return fmt.Errorf("segment too long")
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.':
		default:
			return fmt.Errorf("contains unsupported character %q", r)
		}
	}
	if s == "." || s == ".." || strings.HasPrefix(s, "-") {
		return fmt.Errorf("invalid segment")
	}
	return nil
}

func ValidateProviderName(name string) error {
	if name == "" || len(name) > 32 {
		return fmt.Errorf("provider name must be 1 to 32 characters")
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '-' || r == '_':
			if i == 0 {
				return fmt.Errorf("provider name must start with a letter or digit")
			}
		default:
			return fmt.Errorf("provider name contains unsupported character %q", r)
		}
	}
	return nil
}

func TruncateText(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xc0) == 0x80 {
		cut--
	}
	return s[:cut], true
}

func TailText(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := len(s) - maxBytes
	for cut < len(s) && (s[cut]&0xc0) == 0x80 {
		cut++
	}
	return s[cut:], true
}
