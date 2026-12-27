package gitproxy

import (
	"fmt"
	"strings"

	"github.com/nananek/ghetc-connector/internal/forge"
)

type Action string

const (
	ActionInfoRefs    Action = "info/refs"
	ActionUploadPack  Action = "git-upload-pack"
	ActionReceivePack Action = "git-receive-pack"
)

type Endpoint struct {
	Provider string
	Owner    string
	Repo     string
	RepoPath string
	Action   Action
}

// ParsePath parses /git/{provider}/{owner}/{repo}.git/{suffix}.
func ParsePath(path string) (Endpoint, error) {
	if !strings.HasPrefix(path, "/git/") {
		return Endpoint{}, fmt.Errorf("invalid git proxy path")
	}
	rest := strings.TrimPrefix(path, "/git/")
	parts := strings.Split(rest, "/")
	if len(parts) < 4 {
		return Endpoint{}, fmt.Errorf("invalid git proxy path")
	}
	provider, owner, repoGit := parts[0], parts[1], parts[2]
	if err := forge.ValidateProviderName(provider); err != nil {
		return Endpoint{}, fmt.Errorf("invalid provider")
	}
	if !strings.HasSuffix(repoGit, ".git") {
		return Endpoint{}, fmt.Errorf("repository path must end with .git")
	}
	repo := strings.TrimSuffix(repoGit, ".git")
	repoPath := owner + "/" + repo
	if err := forge.ValidateRepo(repoPath); err != nil {
		return Endpoint{}, err
	}
	action := Action(strings.Join(parts[3:], "/"))
	switch action {
	case ActionInfoRefs, ActionUploadPack, ActionReceivePack:
	default:
		return Endpoint{}, fmt.Errorf("unsupported git endpoint")
	}
	return Endpoint{Provider: provider, Owner: owner, Repo: repo, RepoPath: repoPath, Action: action}, nil
}
