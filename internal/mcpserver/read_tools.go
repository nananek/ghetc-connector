package mcpserver

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nananek/ghetc-connector/internal/forge"
)

func cleanQueryValue(name, value string, max int) (string, error) {
	value = strings.TrimSpace(value)
	if len(value) > max {
		return "", fmt.Errorf("%s exceeds %d characters", name, max)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("%s contains a control character", name)
		}
	}
	return value, nil
}

func filterRepos(repos []forge.Repository, query string) []forge.Repository {
	out := make([]forge.Repository, 0, len(repos))
	q := strings.ToLower(strings.TrimSpace(query))
	for _, r := range repos {
		if q == "" || strings.Contains(strings.ToLower(r.FullName), q) || strings.Contains(strings.ToLower(r.Description), q) {
			out = append(out, r)
		}
	}
	return out
}

func (s *Service) registerReadTools(server *mcp.Server) {
	addRead(server, "list_repositories", "List repositories",
		"Read-only; no approval required. List repositories accessible to the configured token, optionally filtered by substring. When provider is omitted, all configured providers are queried with the same page and limit.",
		s.listRepositories)
	addRead(server, "get_repository", "Get repository",
		"Read-only; no approval required. Get metadata for one repository.", s.getRepository)
	addRead(server, "get_git_remote_url", "Get git remote URL",
		"Read-only; no approval required. Return the Git smart HTTP proxy URL for a repository. Uses the configured public_url when set, otherwise derives the URL from the current request host. Authenticate with the MCP Bearer token or Basic auth using the MCP token as the password.", s.getGitRemoteURL)
	addRead(server, "list_issues", "List issues",
		"Read-only; no approval required. List issues in a repository, excluding pull requests. Filter by open/closed/all state and comma-separated label names.", s.listIssues)
	addRead(server, "get_issue", "Get issue",
		"Read-only; no approval required. Get one issue including its body, labels, assignees, and comment count.", s.getIssue)
	addRead(server, "list_issue_comments", "List issue comments",
		"Read-only; no approval required. List comments on an issue or pull request (newest page from the forge API).", s.listIssueComments)
	addRead(server, "list_pull_requests", "List pull requests",
		"Read-only; no approval required. List pull requests in a repository, optionally filtered by open/closed/all state. List items omit bodies; use get_pull_request for the body.", s.listPullRequests)
	addRead(server, "get_pull_request", "Get pull request",
		"Read-only; no approval required. Get one pull request including body, branches, mergeability, and merged state.", s.getPullRequest)
	addRead(server, "list_pull_request_files", "List pull request files",
		"Read-only; no approval required. List changed files and unified diff patches for a pull request (patches are capped at 16 KiB per file).", s.listPullRequestFiles)
	addRead(server, "list_pull_request_reviews", "List pull request reviews",
		"Read-only; no approval required. List submitted reviews for a pull request.", s.listPullRequestReviews)
	addRead(server, "list_branches", "List branches",
		"Read-only; no approval required. List branches and their head commit SHAs.", s.listBranches)
	addRead(server, "get_file", "Get file",
		"Read-only; no approval required. Read a UTF-8 text file from a repository at an optional ref. Files larger than 256 KiB or binary files are rejected.", s.getFile)
	addRead(server, "list_commits", "List commits",
		"Read-only; no approval required. List commits on a ref, optionally limited to commits touching a path.", s.listCommits)
	addRead(server, "list_workflow_runs", "List workflow runs",
		"Read-only; no approval required. List GitHub Actions or Gitea Actions workflow runs, optionally filtered by branch, event, and status/conclusion.", s.listWorkflowRuns)
	addRead(server, "get_workflow_run", "Get workflow run",
		"Read-only; no approval required. Get one workflow run together with its jobs and steps, to diagnose failures and status.", s.getWorkflowRun)
	addRead(server, "get_workflow_run_logs", "Get workflow run logs",
		"Read-only; no approval required. Fetch logs for a specific job, or for a run: when job_id is omitted, logs from failed jobs are returned first (up to 5), falling back to the run archive. Output is capped at the last 512 KiB.", s.getWorkflowRunLogs)
}

func (s *Service) listRepositories(ctx context.Context, in ListRepositoriesInput) (ListRepositoriesOutput, error) {
	if err := validatePaging(in.Page, in.Limit); err != nil {
		return ListRepositoriesOutput{}, err
	}
	opts := forge.ListOptions{Page: in.Page, Limit: in.Limit}
	providers := s.registry.Providers()
	if strings.TrimSpace(in.Provider) != "" {
		p, err := s.registry.Get(in.Provider)
		if err != nil {
			return ListRepositoriesOutput{}, err
		}
		providers = []forge.Provider{p}
	}
	out := ListRepositoriesOutput{Repositories: []forge.Repository{}}
	for _, p := range providers {
		repos, err := p.ListRepositories(ctx, opts)
		if err != nil {
			return ListRepositoriesOutput{}, err
		}
		out.Repositories = append(out.Repositories, filterRepos(repos, in.Query)...)
	}
	return out, nil
}

func (s *Service) getRepository(ctx context.Context, in RepoInput) (RepositoryOutput, error) {
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return RepositoryOutput{}, err
	}
	repo, err := p.GetRepository(ctx, in.Repo)
	if err != nil {
		return RepositoryOutput{}, err
	}
	return RepositoryOutput{Repository: repo}, nil
}

func (s *Service) getGitRemoteURL(ctx context.Context, in RepoInput) (GitRemoteURLOutput, error) {
	if _, err := s.providerRepo(in.Provider, in.Repo); err != nil {
		return GitRemoteURLOutput{}, err
	}
	base := s.publicURL
	if base == "" {
		headers := requestHeaders(ctx)
		if headers == nil {
			return GitRemoteURLOutput{}, fmt.Errorf("request host is unavailable")
		}
		host := strings.TrimSpace(headers.Get("X-Ghetc-Request-Host"))
		if host == "" {
			host = strings.TrimSpace(headers.Get("Host"))
		}
		if host == "" || strings.ContainsAny(host, "/\\@?# \t\r\n") {
			return GitRemoteURLOutput{}, fmt.Errorf("request host is unavailable")
		}
		proto := strings.ToLower(strings.TrimSpace(headers.Get("X-Ghetc-Request-Proto")))
		if proto != "http" && proto != "https" {
			proto = "https"
		}
		if _, err := url.Parse(proto + "://" + host); err != nil {
			return GitRemoteURLOutput{}, fmt.Errorf("invalid request host")
		}
		base = proto + "://" + host
	}
	owner, name, _ := strings.Cut(in.Repo, "/")
	remoteURL := base + "/git/" + url.PathEscape(in.Provider) + "/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + ".git"
	return GitRemoteURLOutput{URL: remoteURL}, nil
}

func (s *Service) listIssues(ctx context.Context, in ListIssuesInput) (ListIssuesOutput, error) {
	if err := validatePaging(in.Page, in.Limit); err != nil {
		return ListIssuesOutput{}, err
	}
	state, err := normalizeState(in.State)
	if err != nil {
		return ListIssuesOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return ListIssuesOutput{}, err
	}
	labels, err := cleanQueryValue("labels", in.Labels, 500)
	if err != nil {
		return ListIssuesOutput{}, err
	}
	issues, err := p.ListIssues(ctx, in.Repo, forge.IssueListOptions{
		ListOptions: forge.ListOptions{Page: in.Page, Limit: in.Limit},
		State:       state,
		Labels:      labels,
	})
	if err != nil {
		return ListIssuesOutput{}, err
	}
	if issues == nil {
		issues = []forge.Issue{}
	}
	return ListIssuesOutput{Issues: issues}, nil
}

func (s *Service) getIssue(ctx context.Context, in IssueNumberInput) (IssueOutput, error) {
	if err := validatePositiveID("number", in.Number); err != nil {
		return IssueOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return IssueOutput{}, err
	}
	issue, err := p.GetIssue(ctx, in.Repo, in.Number)
	if err != nil {
		return IssueOutput{}, err
	}
	return IssueOutput{Issue: issue}, nil
}

func (s *Service) listIssueComments(ctx context.Context, in ListCommentsInput) (ListCommentsOutput, error) {
	if err := validatePaging(in.Page, in.Limit); err != nil {
		return ListCommentsOutput{}, err
	}
	if err := validatePositiveID("number", in.Number); err != nil {
		return ListCommentsOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return ListCommentsOutput{}, err
	}
	comments, err := p.ListIssueComments(ctx, in.Repo, in.Number, forge.ListOptions{Page: in.Page, Limit: in.Limit})
	if err != nil {
		return ListCommentsOutput{}, err
	}
	if comments == nil {
		comments = []forge.Comment{}
	}
	return ListCommentsOutput{Comments: comments}, nil
}

func (s *Service) listPullRequests(ctx context.Context, in ListPullRequestsInput) (ListPullRequestsOutput, error) {
	if err := validatePaging(in.Page, in.Limit); err != nil {
		return ListPullRequestsOutput{}, err
	}
	state, err := normalizeState(in.State)
	if err != nil {
		return ListPullRequestsOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return ListPullRequestsOutput{}, err
	}
	prs, err := p.ListPullRequests(ctx, in.Repo, forge.PullListOptions{
		ListOptions: forge.ListOptions{Page: in.Page, Limit: in.Limit},
		State:       state,
	})
	if err != nil {
		return ListPullRequestsOutput{}, err
	}
	if prs == nil {
		prs = []forge.PullRequest{}
	}
	return ListPullRequestsOutput{PullRequests: prs}, nil
}

func (s *Service) getPullRequest(ctx context.Context, in IssueNumberInput) (PullRequestOutput, error) {
	if err := validatePositiveID("number", in.Number); err != nil {
		return PullRequestOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return PullRequestOutput{}, err
	}
	pr, err := p.GetPullRequest(ctx, in.Repo, in.Number)
	if err != nil {
		return PullRequestOutput{}, err
	}
	return PullRequestOutput{PullRequest: pr}, nil
}

func (s *Service) listPullRequestFiles(ctx context.Context, in ListPullRequestFilesInput) (ListPullRequestFilesOutput, error) {
	if err := validatePaging(in.Page, in.Limit); err != nil {
		return ListPullRequestFilesOutput{}, err
	}
	if err := validatePositiveID("number", in.Number); err != nil {
		return ListPullRequestFilesOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return ListPullRequestFilesOutput{}, err
	}
	files, err := p.ListPullRequestFiles(ctx, in.Repo, in.Number, forge.ListOptions{Page: in.Page, Limit: in.Limit})
	if err != nil {
		return ListPullRequestFilesOutput{}, err
	}
	if files == nil {
		files = []forge.PullRequestFile{}
	}
	return ListPullRequestFilesOutput{Files: files}, nil
}

func (s *Service) listPullRequestReviews(ctx context.Context, in ListPullRequestReviewsInput) (ListReviewsOutput, error) {
	if err := validatePaging(in.Page, in.Limit); err != nil {
		return ListReviewsOutput{}, err
	}
	if err := validatePositiveID("number", in.Number); err != nil {
		return ListReviewsOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return ListReviewsOutput{}, err
	}
	reviews, err := p.ListPullRequestReviews(ctx, in.Repo, in.Number, forge.ListOptions{Page: in.Page, Limit: in.Limit})
	if err != nil {
		return ListReviewsOutput{}, err
	}
	if reviews == nil {
		reviews = []forge.Review{}
	}
	return ListReviewsOutput{Reviews: reviews}, nil
}

func (s *Service) listBranches(ctx context.Context, in ListPageInput) (ListBranchesOutput, error) {
	if err := validatePaging(in.Page, in.Limit); err != nil {
		return ListBranchesOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return ListBranchesOutput{}, err
	}
	branches, err := p.ListBranches(ctx, in.Repo, forge.ListOptions{Page: in.Page, Limit: in.Limit})
	if err != nil {
		return ListBranchesOutput{}, err
	}
	if branches == nil {
		branches = []forge.Branch{}
	}
	return ListBranchesOutput{Branches: branches}, nil
}

func (s *Service) getFile(ctx context.Context, in GetFileInput) (FileOutput, error) {
	ref, err := cleanQueryValue("ref", in.Ref, 255)
	if err != nil {
		return FileOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return FileOutput{}, err
	}
	file, err := p.GetFile(ctx, in.Repo, in.Path, ref)
	if err != nil {
		return FileOutput{}, err
	}
	return FileOutput{File: file}, nil
}

func (s *Service) listCommits(ctx context.Context, in ListCommitsInput) (ListCommitsOutput, error) {
	if err := validatePaging(in.Page, in.Limit); err != nil {
		return ListCommitsOutput{}, err
	}
	ref, err := cleanQueryValue("ref", in.Ref, 255)
	if err != nil {
		return ListCommitsOutput{}, err
	}
	path, err := cleanQueryValue("path", in.Path, 1024)
	if err != nil {
		return ListCommitsOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return ListCommitsOutput{}, err
	}
	commits, err := p.ListCommits(ctx, in.Repo, forge.CommitListOptions{
		ListOptions: forge.ListOptions{Page: in.Page, Limit: in.Limit},
		Ref:         ref,
		Path:        path,
	})
	if err != nil {
		return ListCommitsOutput{}, err
	}
	if commits == nil {
		commits = []forge.Commit{}
	}
	return ListCommitsOutput{Commits: commits}, nil
}

func (s *Service) listWorkflowRuns(ctx context.Context, in ListWorkflowRunsInput) (ListWorkflowRunsOutput, error) {
	if err := validatePaging(in.Page, in.Limit); err != nil {
		return ListWorkflowRunsOutput{}, err
	}
	branch, err := cleanQueryValue("branch", in.Branch, 255)
	if err != nil {
		return ListWorkflowRunsOutput{}, err
	}
	event, err := cleanQueryValue("event", in.Event, 100)
	if err != nil {
		return ListWorkflowRunsOutput{}, err
	}
	status, err := cleanQueryValue("status", in.Status, 100)
	if err != nil {
		return ListWorkflowRunsOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return ListWorkflowRunsOutput{}, err
	}
	runs, err := p.ListWorkflowRuns(ctx, in.Repo, forge.WorkflowRunListOptions{
		ListOptions: forge.ListOptions{Page: in.Page, Limit: in.Limit},
		Branch:      branch,
		Event:       event,
		Status:      status,
	})
	if err != nil {
		return ListWorkflowRunsOutput{}, err
	}
	if runs == nil {
		runs = []forge.WorkflowRun{}
	}
	return ListWorkflowRunsOutput{WorkflowRuns: runs}, nil
}

func (s *Service) getWorkflowRun(ctx context.Context, in RunIDInput) (WorkflowRunOutput, error) {
	if err := validatePositiveID("run_id", in.RunID); err != nil {
		return WorkflowRunOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return WorkflowRunOutput{}, err
	}
	run, err := p.GetWorkflowRun(ctx, in.Repo, in.RunID)
	if err != nil {
		return WorkflowRunOutput{}, err
	}
	jobs, err := p.ListWorkflowRunJobs(ctx, in.Repo, in.RunID, forge.ListOptions{Limit: forge.MaxPageSize})
	if err != nil {
		return WorkflowRunOutput{}, err
	}
	if jobs == nil {
		jobs = []forge.WorkflowJob{}
	}
	return WorkflowRunOutput{WorkflowRun: run, Jobs: jobs}, nil
}

func (s *Service) getWorkflowRunLogs(ctx context.Context, in GetWorkflowRunLogsInput) (WorkflowLogsOutput, error) {
	if err := validatePositiveID("run_id", in.RunID); err != nil {
		return WorkflowLogsOutput{}, err
	}
	if in.JobID < 0 {
		return WorkflowLogsOutput{}, fmt.Errorf("job_id must be a positive integer when provided")
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return WorkflowLogsOutput{}, err
	}
	logs, err := forge.GetWorkflowRunLogs(ctx, p, in.Repo, in.RunID, in.JobID)
	if err != nil {
		return WorkflowLogsOutput{}, err
	}
	return WorkflowLogsOutput{Logs: logs}, nil
}
