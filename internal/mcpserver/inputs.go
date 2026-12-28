package mcpserver

import "github.com/nananek/ghetc-connector/internal/forge"

type ListRepositoriesInput struct {
	Provider string `json:"provider,omitempty" jsonschema:"configured provider name; omit to query every provider"`
	Query    string `json:"query,omitempty" jsonschema:"case-insensitive substring filter on full repository name or description"`
	Page     int    `json:"page,omitempty" jsonschema:"page number, starting at 1"`
	Limit    int    `json:"limit,omitempty" jsonschema:"items per page, 1-100 (default 30)"`
}

type RepoInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name, for example github or gitea"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
}

type ListIssuesInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	State    string `json:"state,omitempty" jsonschema:"open, closed, or all (default open)"`
	Labels   string `json:"labels,omitempty" jsonschema:"comma-separated label names"`
	Page     int    `json:"page,omitempty" jsonschema:"page number, starting at 1"`
	Limit    int    `json:"limit,omitempty" jsonschema:"items per page, 1-100 (default 30)"`
}

type IssueNumberInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	Number   int64  `json:"number" jsonschema:"issue or pull request number"`
}

type ListCommentsInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	Number   int64  `json:"number" jsonschema:"issue or pull request number"`
	Page     int    `json:"page,omitempty" jsonschema:"page number, starting at 1"`
	Limit    int    `json:"limit,omitempty" jsonschema:"items per page, 1-100 (default 30)"`
}

type ListPullRequestsInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	State    string `json:"state,omitempty" jsonschema:"open, closed, or all (default open)"`
	Page     int    `json:"page,omitempty" jsonschema:"page number, starting at 1"`
	Limit    int    `json:"limit,omitempty" jsonschema:"items per page, 1-100 (default 30)"`
}

type ListPageInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	Page     int    `json:"page,omitempty" jsonschema:"page number, starting at 1"`
	Limit    int    `json:"limit,omitempty" jsonschema:"items per page, 1-100 (default 30)"`
}

type ListPullRequestFilesInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	Number   int64  `json:"number" jsonschema:"pull request number"`
	Page     int    `json:"page,omitempty" jsonschema:"page number, starting at 1"`
	Limit    int    `json:"limit,omitempty" jsonschema:"items per page, 1-100 (default 30)"`
}

type ListPullRequestReviewsInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	Number   int64  `json:"number" jsonschema:"pull request number"`
	Page     int    `json:"page,omitempty" jsonschema:"page number, starting at 1"`
	Limit    int    `json:"limit,omitempty" jsonschema:"items per page, 1-100 (default 30)"`
}

type GetFileInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	Path     string `json:"path" jsonschema:"file path relative to repository root"`
	Ref      string `json:"ref,omitempty" jsonschema:"branch, tag, or commit SHA (default branch when omitted)"`
}

type ListCommitsInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	Ref      string `json:"ref,omitempty" jsonschema:"branch, tag, or commit SHA"`
	Path     string `json:"path,omitempty" jsonschema:"only commits touching this file or directory"`
	Page     int    `json:"page,omitempty" jsonschema:"page number, starting at 1"`
	Limit    int    `json:"limit,omitempty" jsonschema:"items per page, 1-100 (default 30)"`
}

type ListWorkflowRunsInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	Branch   string `json:"branch,omitempty" jsonschema:"filter by head branch"`
	Event    string `json:"event,omitempty" jsonschema:"filter by trigger event, for example push or pull_request"`
	Status   string `json:"status,omitempty" jsonschema:"filter by status or conclusion, for example in_progress, failure, success"`
	Page     int    `json:"page,omitempty" jsonschema:"page number, starting at 1"`
	Limit    int    `json:"limit,omitempty" jsonschema:"items per page, 1-100 (default 30)"`
}

type RunIDInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	RunID    int64  `json:"run_id" jsonschema:"workflow run ID"`
}

type GetWorkflowRunLogsInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	RunID    int64  `json:"run_id" jsonschema:"workflow run ID"`
	JobID    int64  `json:"job_id,omitempty" jsonschema:"specific job ID; omit to fetch failed job logs (or the run archive if none failed)"`
}

type CreateIssueInput struct {
	Provider  string   `json:"provider" jsonschema:"configured provider name"`
	Repo      string   `json:"repo" jsonschema:"repository in owner/name form"`
	Title     string   `json:"title" jsonschema:"issue title"`
	Body      string   `json:"body,omitempty" jsonschema:"issue body in Markdown"`
	Labels    []string `json:"labels,omitempty" jsonschema:"label names (Gitea labels are resolved to IDs)"`
	Assignees []string `json:"assignees,omitempty" jsonschema:"assignee usernames"`
}

type UpdateIssueInput struct {
	Provider  string    `json:"provider" jsonschema:"configured provider name"`
	Repo      string    `json:"repo" jsonschema:"repository in owner/name form"`
	Number    int64     `json:"number" jsonschema:"issue or pull request number"`
	Title     *string   `json:"title,omitempty" jsonschema:"new title; omit to keep unchanged"`
	Body      *string   `json:"body,omitempty" jsonschema:"new body in Markdown; omit to keep unchanged"`
	State     *string   `json:"state,omitempty" jsonschema:"open or closed; omit to keep unchanged"`
	Labels    *[]string `json:"labels,omitempty" jsonschema:"replacement label names; empty array clears labels; omit to keep unchanged"`
	Assignees *[]string `json:"assignees,omitempty" jsonschema:"replacement assignee usernames; empty array clears assignees; omit to keep unchanged"`
}

type AddCommentInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	Number   int64  `json:"number" jsonschema:"issue or pull request number"`
	Body     string `json:"body" jsonschema:"comment body in Markdown"`
}

type CreatePullRequestInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	Title    string `json:"title" jsonschema:"pull request title"`
	Body     string `json:"body,omitempty" jsonschema:"pull request body in Markdown"`
	Head     string `json:"head" jsonschema:"source branch; use owner:branch for a fork when supported by the provider"`
	Base     string `json:"base" jsonschema:"target branch"`
	Draft    bool   `json:"draft,omitempty" jsonschema:"create as draft (GitHub only)"`
}

type CreateReleaseInput struct {
	Provider             string `json:"provider" jsonschema:"configured provider name"`
	Repo                 string `json:"repo" jsonschema:"repository in owner/name form"`
	Tag                  string `json:"tag" jsonschema:"tag name to release; created from target_commitish or the default branch if it does not exist yet"`
	TargetCommitish      string `json:"target_commitish,omitempty" jsonschema:"branch or commit SHA to create the tag from when the tag does not exist"`
	Name                 string `json:"name,omitempty" jsonschema:"release title (defaults to the tag name)"`
	Body                 string `json:"body,omitempty" jsonschema:"release notes in Markdown"`
	Draft                bool   `json:"draft,omitempty" jsonschema:"create as a draft release"`
	Prerelease           bool   `json:"prerelease,omitempty" jsonschema:"mark as a prerelease"`
	GenerateReleaseNotes bool   `json:"generate_release_notes,omitempty" jsonschema:"generate release notes automatically (GitHub only)"`
}

type SubmitPullRequestReviewInput struct {
	Provider string `json:"provider" jsonschema:"configured provider name"`
	Repo     string `json:"repo" jsonschema:"repository in owner/name form"`
	Number   int64  `json:"number" jsonschema:"pull request number"`
	Event    string `json:"event" jsonschema:"approve, request_changes, or comment"`
	Body     string `json:"body,omitempty" jsonschema:"review body; required for request_changes and comment"`
	CommitID string `json:"commit_id,omitempty" jsonschema:"specific commit SHA to review"`
}

type MergePullRequestInput struct {
	Provider      string `json:"provider" jsonschema:"configured provider name"`
	Repo          string `json:"repo" jsonschema:"repository in owner/name form"`
	Number        int64  `json:"number" jsonschema:"pull request number"`
	Method        string `json:"method,omitempty" jsonschema:"merge, squash, or rebase (default merge)"`
	CommitTitle   string `json:"commit_title,omitempty" jsonschema:"merge commit title"`
	CommitMessage string `json:"commit_message,omitempty" jsonschema:"merge commit message"`
}

type TriggerWorkflowInput struct {
	Provider   string            `json:"provider" jsonschema:"configured provider name"`
	Repo       string            `json:"repo" jsonschema:"repository in owner/name form"`
	WorkflowID string            `json:"workflow_id" jsonschema:"workflow file name (for example ci.yml) or GitHub numeric workflow ID"`
	Ref        string            `json:"ref" jsonschema:"git ref to run, for example main or refs/heads/main"`
	Inputs     map[string]string `json:"inputs,omitempty" jsonschema:"workflow_dispatch inputs"`
}

type RerunWorkflowRunInput struct {
	Provider   string `json:"provider" jsonschema:"configured provider name"`
	Repo       string `json:"repo" jsonschema:"repository in owner/name form"`
	RunID      int64  `json:"run_id" jsonschema:"workflow run ID"`
	FailedOnly bool   `json:"failed_only,omitempty" jsonschema:"rerun only failed jobs"`
}

// Read-only outputs.

type ListRepositoriesOutput struct {
	Repositories []forge.Repository `json:"repositories"`
}

type RepositoryOutput struct {
	Repository forge.Repository `json:"repository"`
}

type GitRemoteURLOutput struct {
	URL string `json:"url"`
}

type ListIssuesOutput struct {
	Issues []forge.Issue `json:"issues"`
}

type IssueOutput struct {
	Issue forge.Issue `json:"issue"`
}

type ListCommentsOutput struct {
	Comments []forge.Comment `json:"comments"`
}

type CommentOutput struct {
	Comment forge.Comment `json:"comment"`
}

type ListPullRequestsOutput struct {
	PullRequests []forge.PullRequest `json:"pull_requests"`
}

type PullRequestOutput struct {
	PullRequest forge.PullRequest `json:"pull_request"`
}

type ListPullRequestFilesOutput struct {
	Files []forge.PullRequestFile `json:"files"`
}

type ListReviewsOutput struct {
	Reviews []forge.Review `json:"reviews"`
}

type ReviewOutput struct {
	Review forge.Review `json:"review"`
}

type ReleaseOutput struct {
	Release forge.Release `json:"release"`
}

type ListBranchesOutput struct {
	Branches []forge.Branch `json:"branches"`
}

type FileOutput struct {
	File forge.FileContent `json:"file"`
}

type ListCommitsOutput struct {
	Commits []forge.Commit `json:"commits"`
}

type ListWorkflowRunsOutput struct {
	WorkflowRuns []forge.WorkflowRun `json:"workflow_runs"`
}

type WorkflowRunOutput struct {
	WorkflowRun forge.WorkflowRun   `json:"workflow_run"`
	Jobs        []forge.WorkflowJob `json:"jobs"`
}

type WorkflowLogsOutput struct {
	Logs forge.WorkflowLogs `json:"logs"`
}

type MergeOutput struct {
	Result forge.MergeResult `json:"result"`
}

type TriggerWorkflowOutput struct {
	Dispatch forge.WorkflowDispatch `json:"dispatch"`
}

type RerunWorkflowOutput struct {
	Accepted   bool  `json:"accepted"`
	RunID      int64 `json:"run_id"`
	FailedOnly bool  `json:"failed_only"`
}

type CancelWorkflowOutput struct {
	Accepted bool  `json:"accepted"`
	RunID    int64 `json:"run_id"`
}
