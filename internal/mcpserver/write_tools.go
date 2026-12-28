package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/forge"
)

const approvalNote = " Requires human approval in Discord or the Web approval console: the call blocks while an approval card is shown; if the approver asks a question or requests changes, nothing is executed and the tool returns the question so you can revise and call again."

func (s *Service) registerMutationTools(server *mcp.Server) {
	addMutation(server, "create_issue", "Create issue",
		"Create a new issue in a repository."+approvalNote, s.createIssue)
	addMutation(server, "update_issue", "Update issue",
		"Update an issue or pull request's title, body, state (open/closed), labels, or assignees. Only supplied fields are sent; an empty labels/assignees array clears them."+approvalNote, s.updateIssue)
	addMutation(server, "add_comment", "Add comment",
		"Post a comment on an issue or pull request."+approvalNote, s.addComment)
	addMutation(server, "create_pull_request", "Create pull request",
		"Open a new pull request from head into base."+approvalNote, s.createPullRequest)
	addMutation(server, "create_release", "Create release",
		"Create a release for a tag. If the tag does not exist, the provider creates it from target_commitish (or the default branch when omitted); existing tags are not moved and an existing release is not overwritten."+approvalNote, s.createRelease)
	addMutation(server, "submit_pull_request_review", "Submit pull request review",
		"Submit a pull request review: approve, request_changes, or comment."+approvalNote, s.submitPullRequestReview)
	addMutation(server, "merge_pull_request", "Merge pull request",
		"Merge a pull request using merge, squash, or rebase."+approvalNote, s.mergePullRequest)
	addMutation(server, "trigger_workflow", "Trigger workflow",
		"Trigger a workflow_dispatch run for a workflow on a ref, with optional inputs."+approvalNote, s.triggerWorkflow)
	addMutation(server, "rerun_workflow_run", "Rerun workflow run",
		"Rerun all jobs of a workflow run, or only its failed jobs."+approvalNote, s.rerunWorkflowRun)
	addMutation(server, "cancel_workflow_run", "Cancel workflow run",
		"Cancel an in-progress workflow run."+approvalNote, s.cancelWorkflowRun)
}

func (s *Service) createIssue(ctx context.Context, in CreateIssueInput) (IssueOutput, error) {
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return IssueOutput{}, err
	}
	title, err := normalizeTitle("title", in.Title)
	if err != nil {
		return IssueOutput{}, err
	}
	body, err := normalizeMultiline("body", in.Body, false, approval.MaxFieldValueRunes)
	if err != nil {
		return IssueOutput{}, err
	}
	labels, err := normalizeTextList("labels", in.Labels)
	if err != nil {
		return IssueOutput{}, err
	}
	assignees, err := normalizeTextList("assignees", in.Assignees)
	if err != nil {
		return IssueOutput{}, err
	}
	fields := []approval.Field{
		{Name: "タイトル", Value: title},
		{Name: "本文", Value: displayText(body)},
	}
	if len(labels) > 0 {
		fields = append(fields, approval.Field{Name: "ラベル", Value: strings.Join(labels, ", ")})
	}
	if len(assignees) > 0 {
		fields = append(fields, approval.Field{Name: "担当者", Value: strings.Join(assignees, ", ")})
	}
	return runApproved(ctx, s, mutationSpec{
		action: "issue.create", actionLabel: "Issue を作成", provider: in.Provider, repository: in.Repo, fields: fields,
	}, func(ctx context.Context) (IssueOutput, error) {
		issue, err := p.CreateIssue(ctx, in.Repo, forge.IssueCreate{Title: title, Body: body, Labels: labels, Assignees: assignees})
		if err != nil {
			return IssueOutput{}, err
		}
		return IssueOutput{Issue: issue}, nil
	})
}

func (s *Service) updateIssue(ctx context.Context, in UpdateIssueInput) (IssueOutput, error) {
	if err := validatePositiveID("number", in.Number); err != nil {
		return IssueOutput{}, err
	}
	if in.Title == nil && in.Body == nil && in.State == nil && in.Labels == nil && in.Assignees == nil {
		return IssueOutput{}, fmt.Errorf("at least one of title, body, state, labels, or assignees must be provided")
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return IssueOutput{}, err
	}
	update := forge.IssueUpdate{}
	fields := []approval.Field{{Name: "対象", Value: fmt.Sprintf("#%d", in.Number)}}
	fields, err = appendIssueTarget(ctx, p, in.Repo, in.Number, fields)
	if err != nil {
		return IssueOutput{}, err
	}
	if in.Title != nil {
		v, err := normalizeTitle("title", *in.Title)
		if err != nil {
			return IssueOutput{}, err
		}
		update.Title = &v
		fields = append(fields, approval.Field{Name: "タイトル", Value: v})
	}
	if in.Body != nil {
		v, err := normalizeMultiline("body", *in.Body, false, approval.MaxFieldValueRunes)
		if err != nil {
			return IssueOutput{}, err
		}
		update.Body = &v
		fields = append(fields, approval.Field{Name: "本文", Value: displayText(v)})
	}
	if in.State != nil {
		v := strings.ToLower(strings.TrimSpace(*in.State))
		if v != "open" && v != "closed" {
			return IssueOutput{}, fmt.Errorf("state must be open or closed")
		}
		update.State = &v
		fields = append(fields, approval.Field{Name: "状態", Value: v})
	}
	if in.Labels != nil {
		values, err := normalizeTextList("labels", *in.Labels)
		if err != nil {
			return IssueOutput{}, err
		}
		update.Labels = &values
		display := strings.Join(values, ", ")
		if display == "" {
			display = "（なし）"
		}
		fields = append(fields, approval.Field{Name: "ラベル", Value: display})
	}
	if in.Assignees != nil {
		values, err := normalizeTextList("assignees", *in.Assignees)
		if err != nil {
			return IssueOutput{}, err
		}
		update.Assignees = &values
		display := strings.Join(values, ", ")
		if display == "" {
			display = "（なし）"
		}
		fields = append(fields, approval.Field{Name: "担当者", Value: display})
	}
	return runApproved(ctx, s, mutationSpec{
		action: "issue.update", actionLabel: "Issue / PR を更新", provider: in.Provider, repository: in.Repo, fields: fields,
	}, func(ctx context.Context) (IssueOutput, error) {
		issue, err := p.UpdateIssue(ctx, in.Repo, in.Number, update)
		if err != nil {
			return IssueOutput{}, err
		}
		return IssueOutput{Issue: issue}, nil
	})
}

func (s *Service) addComment(ctx context.Context, in AddCommentInput) (CommentOutput, error) {
	if err := validatePositiveID("number", in.Number); err != nil {
		return CommentOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return CommentOutput{}, err
	}
	body, err := normalizeMultiline("body", in.Body, true, approval.MaxFieldValueRunes)
	if err != nil {
		return CommentOutput{}, err
	}
	fields := []approval.Field{{Name: "対象", Value: fmt.Sprintf("#%d", in.Number)}}
	fields, err = appendIssueTarget(ctx, p, in.Repo, in.Number, fields)
	if err != nil {
		return CommentOutput{}, err
	}
	fields = append(fields, approval.Field{Name: "本文", Value: body})
	return runApproved(ctx, s, mutationSpec{
		action: "comment.create", actionLabel: "コメントを投稿", provider: in.Provider, repository: in.Repo, fields: fields,
	}, func(ctx context.Context) (CommentOutput, error) {
		comment, err := p.AddIssueComment(ctx, in.Repo, in.Number, body)
		if err != nil {
			return CommentOutput{}, err
		}
		return CommentOutput{Comment: comment}, nil
	})
}

func (s *Service) createPullRequest(ctx context.Context, in CreatePullRequestInput) (PullRequestOutput, error) {
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return PullRequestOutput{}, err
	}
	if in.Draft {
		if p.Type() == "gitea" {
			return PullRequestOutput{}, fmt.Errorf("%w: Gitea does not support creating draft pull requests through the API", forge.ErrUnsupported)
		}
	}
	title, err := normalizeTitle("title", in.Title)
	if err != nil {
		return PullRequestOutput{}, err
	}
	body, err := normalizeMultiline("body", in.Body, false, approval.MaxFieldValueRunes)
	if err != nil {
		return PullRequestOutput{}, err
	}
	head, err := validateGitRef("head", in.Head, true)
	if err != nil {
		return PullRequestOutput{}, err
	}
	base, err := validateGitRef("base", in.Base, false)
	if err != nil {
		return PullRequestOutput{}, err
	}
	draftDisplay := "いいえ"
	if in.Draft {
		draftDisplay = "はい"
	}
	fields := []approval.Field{
		{Name: "タイトル", Value: title},
		{Name: "本文", Value: displayText(body)},
		{Name: "head（ソースブランチ）", Value: head},
		{Name: "base（ターゲットブランチ）", Value: base},
		{Name: "Draft", Value: draftDisplay},
	}
	return runApproved(ctx, s, mutationSpec{
		action: "pull_request.create", actionLabel: "Pull Request を作成", provider: in.Provider, repository: in.Repo, fields: fields,
	}, func(ctx context.Context) (PullRequestOutput, error) {
		pr, err := p.CreatePullRequest(ctx, in.Repo, forge.PullCreate{Title: title, Body: body, Head: head, Base: base, Draft: in.Draft})
		if err != nil {
			return PullRequestOutput{}, err
		}
		return PullRequestOutput{PullRequest: pr}, nil
	})
}

func (s *Service) createRelease(ctx context.Context, in CreateReleaseInput) (ReleaseOutput, error) {
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return ReleaseOutput{}, err
	}
	if in.GenerateReleaseNotes && p.Type() == "gitea" {
		return ReleaseOutput{}, fmt.Errorf("%w: Gitea does not support generating release notes through the API", forge.ErrUnsupported)
	}
	tag, err := validateGitRef("tag", in.Tag, false)
	if err != nil {
		return ReleaseOutput{}, err
	}
	var target string
	if strings.TrimSpace(in.TargetCommitish) != "" {
		target, err = validateGitRef("target_commitish", in.TargetCommitish, false)
		if err != nil {
			return ReleaseOutput{}, err
		}
	}
	var name string
	if strings.TrimSpace(in.Name) != "" {
		name, err = normalizeTitle("name", in.Name)
		if err != nil {
			return ReleaseOutput{}, err
		}
	}
	body, err := normalizeMultiline("body", in.Body, false, approval.MaxFieldValueRunes)
	if err != nil {
		return ReleaseOutput{}, err
	}
	targetDisplay := "（既定ブランチ）"
	if target != "" {
		targetDisplay = target
	}
	nameDisplay := "（未指定: タグ名）"
	if name != "" {
		nameDisplay = name
	}
	fields := []approval.Field{
		{Name: "タグ", Value: tag},
		{Name: "作成先 (target_commitish)", Value: targetDisplay},
		{Name: "リリース名", Value: nameDisplay},
		{Name: "Draft", Value: yesNo(in.Draft)},
		{Name: "Prerelease", Value: yesNo(in.Prerelease)},
	}
	if in.GenerateReleaseNotes {
		fields = append(fields, approval.Field{Name: "リリースノート", Value: "自動生成"})
	}
	fields = append(fields, approval.Field{Name: "本文", Value: displayText(body)})
	return runApproved(ctx, s, mutationSpec{
		action: "release.create", actionLabel: "Release を作成", provider: in.Provider, repository: in.Repo, fields: fields,
	}, func(ctx context.Context) (ReleaseOutput, error) {
		release, err := p.CreateRelease(ctx, in.Repo, forge.ReleaseCreate{
			TagName:              tag,
			TargetCommitish:      target,
			Name:                 name,
			Body:                 body,
			Draft:                in.Draft,
			Prerelease:           in.Prerelease,
			GenerateReleaseNotes: in.GenerateReleaseNotes,
		})
		if err != nil {
			return ReleaseOutput{}, err
		}
		return ReleaseOutput{Release: release}, nil
	})
}

func yesNo(v bool) string {
	if v {
		return "はい"
	}
	return "いいえ"
}

func (s *Service) submitPullRequestReview(ctx context.Context, in SubmitPullRequestReviewInput) (ReviewOutput, error) {
	if err := validatePositiveID("number", in.Number); err != nil {
		return ReviewOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return ReviewOutput{}, err
	}
	event := strings.ToLower(strings.TrimSpace(in.Event))
	eventLabel := map[string]string{"approve": "承認 (approve)", "request_changes": "変更を要求 (request_changes)", "comment": "コメント (comment)"}[event]
	if eventLabel == "" {
		return ReviewOutput{}, fmt.Errorf("event must be approve, request_changes, or comment")
	}
	body, err := normalizeMultiline("body", in.Body, event == "request_changes" || event == "comment", approval.MaxFieldValueRunes)
	if err != nil {
		return ReviewOutput{}, err
	}
	commitID, err := normalizeCommitID(in.CommitID)
	if err != nil {
		return ReviewOutput{}, err
	}
	fields := []approval.Field{{Name: "対象", Value: fmt.Sprintf("PR #%d", in.Number)}}
	fields, err = appendPullRequestTarget(ctx, p, in.Repo, in.Number, fields)
	if err != nil {
		return ReviewOutput{}, err
	}
	fields = append(fields,
		approval.Field{Name: "判定", Value: eventLabel},
		approval.Field{Name: "本文", Value: displayText(body)},
	)
	if commitID != "" {
		fields = append(fields, approval.Field{Name: "対象コミット", Value: commitID})
	}
	return runApproved(ctx, s, mutationSpec{
		action: "pull_request.review", actionLabel: "Pull Request をレビュー", provider: in.Provider, repository: in.Repo, fields: fields,
	}, func(ctx context.Context) (ReviewOutput, error) {
		review, err := p.SubmitPullRequestReview(ctx, in.Repo, in.Number, forge.ReviewCreate{Event: event, Body: body, CommitID: commitID})
		if err != nil {
			return ReviewOutput{}, err
		}
		return ReviewOutput{Review: review}, nil
	})
}

func (s *Service) mergePullRequest(ctx context.Context, in MergePullRequestInput) (MergeOutput, error) {
	if err := validatePositiveID("number", in.Number); err != nil {
		return MergeOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return MergeOutput{}, err
	}
	method := strings.ToLower(strings.TrimSpace(in.Method))
	if method == "" {
		method = "merge"
	}
	if method != "merge" && method != "squash" && method != "rebase" {
		return MergeOutput{}, fmt.Errorf("method must be merge, squash, or rebase")
	}
	var title string
	if strings.TrimSpace(in.CommitTitle) != "" {
		title, err = normalizeTitle("commit_title", in.CommitTitle)
		if err != nil {
			return MergeOutput{}, err
		}
	}
	message, err := normalizeMultiline("commit_message", in.CommitMessage, false, approval.MaxFieldValueRunes)
	if err != nil {
		return MergeOutput{}, err
	}
	fields := []approval.Field{{Name: "対象", Value: fmt.Sprintf("PR #%d", in.Number)}}
	fields, err = appendPullRequestTarget(ctx, p, in.Repo, in.Number, fields)
	if err != nil {
		return MergeOutput{}, err
	}
	fields = append(fields, approval.Field{Name: "マージ方法", Value: method})
	if title != "" {
		fields = append(fields, approval.Field{Name: "コミットタイトル", Value: title})
	}
	if message != "" {
		fields = append(fields, approval.Field{Name: "コミットメッセージ", Value: message})
	}
	return runApproved(ctx, s, mutationSpec{
		action: "pull_request.merge", actionLabel: "Pull Request をマージ", provider: in.Provider, repository: in.Repo, fields: fields,
	}, func(ctx context.Context) (MergeOutput, error) {
		result, err := p.MergePullRequest(ctx, in.Repo, in.Number, forge.MergeInput{Method: method, CommitTitle: title, CommitMessage: message})
		if err != nil {
			return MergeOutput{}, err
		}
		return MergeOutput{Result: result}, nil
	})
}

func (s *Service) triggerWorkflow(ctx context.Context, in TriggerWorkflowInput) (TriggerWorkflowOutput, error) {
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return TriggerWorkflowOutput{}, err
	}
	workflowID, err := normalizeWorkflowID(in.WorkflowID)
	if err != nil {
		return TriggerWorkflowOutput{}, err
	}
	ref, err := validateGitRef("ref", in.Ref, false)
	if err != nil {
		return TriggerWorkflowOutput{}, err
	}
	inputs, inputsDisplay, err := normalizeWorkflowInputs(in.Inputs)
	if err != nil {
		return TriggerWorkflowOutput{}, err
	}
	fields := []approval.Field{
		{Name: "ワークフロー", Value: workflowID},
		{Name: "ref", Value: ref},
	}
	if inputsDisplay != "" {
		fields = append(fields, approval.Field{Name: "入力", Value: inputsDisplay})
	}
	return runApproved(ctx, s, mutationSpec{
		action: "workflow.dispatch", actionLabel: "ワークフローを実行", provider: in.Provider, repository: in.Repo, fields: fields,
	}, func(ctx context.Context) (TriggerWorkflowOutput, error) {
		dispatch, err := p.TriggerWorkflow(ctx, in.Repo, workflowID, ref, inputs)
		if err != nil {
			return TriggerWorkflowOutput{}, err
		}
		return TriggerWorkflowOutput{Dispatch: dispatch}, nil
	})
}

func (s *Service) rerunWorkflowRun(ctx context.Context, in RerunWorkflowRunInput) (RerunWorkflowOutput, error) {
	if err := validatePositiveID("run_id", in.RunID); err != nil {
		return RerunWorkflowOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return RerunWorkflowOutput{}, err
	}
	scope := "すべてのジョブ"
	if in.FailedOnly {
		scope = "失敗したジョブのみ"
	}
	fields := []approval.Field{
		{Name: "対象", Value: fmt.Sprintf("run #%d", in.RunID)},
		{Name: "範囲", Value: scope},
	}
	return runApproved(ctx, s, mutationSpec{
		action: "workflow.rerun", actionLabel: "ワークフローを再実行", provider: in.Provider, repository: in.Repo, fields: fields,
	}, func(ctx context.Context) (RerunWorkflowOutput, error) {
		if err := p.RerunWorkflowRun(ctx, in.Repo, in.RunID, in.FailedOnly); err != nil {
			return RerunWorkflowOutput{}, err
		}
		return RerunWorkflowOutput{Accepted: true, RunID: in.RunID, FailedOnly: in.FailedOnly}, nil
	})
}

func (s *Service) cancelWorkflowRun(ctx context.Context, in RunIDInput) (CancelWorkflowOutput, error) {
	if err := validatePositiveID("run_id", in.RunID); err != nil {
		return CancelWorkflowOutput{}, err
	}
	p, err := s.providerRepo(in.Provider, in.Repo)
	if err != nil {
		return CancelWorkflowOutput{}, err
	}
	fields := []approval.Field{{Name: "対象", Value: fmt.Sprintf("run #%d", in.RunID)}}
	return runApproved(ctx, s, mutationSpec{
		action: "workflow.cancel", actionLabel: "ワークフローをキャンセル", provider: in.Provider, repository: in.Repo, fields: fields,
	}, func(ctx context.Context) (CancelWorkflowOutput, error) {
		if err := p.CancelWorkflowRun(ctx, in.Repo, in.RunID); err != nil {
			return CancelWorkflowOutput{}, err
		}
		return CancelWorkflowOutput{Accepted: true, RunID: in.RunID}, nil
	})
}
