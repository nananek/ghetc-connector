package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/forge"
)

// appendIssueTarget adds the current title and link of an issue or pull
// request so an approver can identify the target from the approval card.
func appendIssueTarget(ctx context.Context, p forge.Provider, repo string, number int64, fields []approval.Field) ([]approval.Field, error) {
	issue, err := p.GetIssue(ctx, repo, number)
	if err == nil {
		label := "Issue"
		if issue.IsPR {
			label = "PR"
		}
		return append(fields,
			approval.Field{Name: label + " タイトル", Value: displayText(issue.Title)},
			approval.Field{Name: label + " リンク", Value: formatTargetLink(label, number, issue.HTMLURL)},
		), nil
	}
	pr, prErr := p.GetPullRequest(ctx, repo, number)
	if prErr != nil {
		return nil, err
	}
	return appendPullRequestTargetFields(fields, number, pr), nil
}

func appendPullRequestTarget(ctx context.Context, p forge.Provider, repo string, number int64, fields []approval.Field) ([]approval.Field, error) {
	pr, err := p.GetPullRequest(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	return appendPullRequestTargetFields(fields, number, pr), nil
}

func appendPullRequestTargetFields(fields []approval.Field, number int64, pr forge.PullRequest) []approval.Field {
	return append(fields,
		approval.Field{Name: "PR タイトル", Value: displayText(pr.Title)},
		approval.Field{Name: "PR リンク", Value: formatTargetLink("PR", number, pr.HTMLURL)},
	)
}

func formatTargetLink(label string, number int64, rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "（リンクなし）"
	}
	return fmt.Sprintf("[%s #%d](%s)", label, number, rawURL)
}
