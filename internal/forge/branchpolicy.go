package forge

import (
	"errors"
	"fmt"
	"strings"
)

// ErrDefaultBranchWrite is returned when a direct branch mutation targets the
// repository's default branch. Merge, tag, and release operations are normal
// operations and do not go through this check.
var ErrDefaultBranchWrite = errors.New("direct write to the default branch is not allowed")

// BranchOperation identifies a direct branch mutation.
type BranchOperation string

const (
	BranchPush      BranchOperation = "push"
	BranchDelete    BranchOperation = "delete"
	BranchForcePush BranchOperation = "force_push"
)

// ValidateDirectBranchWrite rejects direct push, delete, and force-push
// operations whose target is the repository's default branch. Callers must
// invoke this before creating an approval request so these operations are
// refused without showing a dialog.
func ValidateDirectBranchWrite(defaultBranch string, operation BranchOperation, targetRef string) error {
	if defaultBranch == "" {
		return nil
	}
	target := normalizeBranchRef(targetRef)
	base := normalizeBranchRef(defaultBranch)
	if target == "" || target != base {
		return nil
	}
	switch operation {
	case BranchPush, BranchDelete, BranchForcePush:
		return fmt.Errorf("%w: %s to %s", ErrDefaultBranchWrite, operation, defaultBranch)
	default:
		return fmt.Errorf("%w: unknown branch operation %q", ErrDefaultBranchWrite, operation)
	}
}

func normalizeBranchRef(ref string) string {
	ref = strings.TrimSpace(ref)
	ref = strings.TrimPrefix(ref, "refs/heads/")
	return ref
}
