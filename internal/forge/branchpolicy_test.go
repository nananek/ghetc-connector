package forge

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateDirectBranchWrite(t *testing.T) {
	cases := []struct {
		name      string
		defaultBr string
		op        BranchOperation
		target    string
		wantErr   bool
	}{
		{"push default", "main", BranchPush, "main", true},
		{"push refs heads default", "main", BranchPush, "refs/heads/main", true},
		{"delete default", "main", BranchDelete, "main", true},
		{"force push default", "main", BranchForcePush, "main", true},
		{"delete refs heads default", "refs/heads/main", BranchDelete, "main", true},
		{"push feature branch", "main", BranchPush, "feature/x", false},
		{"force push feature branch", "main", BranchForcePush, "feature/x", false},
		{"tag is not a branch", "main", BranchPush, "refs/tags/main", false},
		{"unknown operation on default", "main", BranchOperation("unknown"), "main", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateDirectBranchWrite(tc.defaultBr, tc.op, tc.target)
			if tc.wantErr {
				if err == nil || !errors.Is(err, ErrDefaultBranchWrite) {
					t.Fatalf("error = %v, want ErrDefaultBranchWrite", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestValidateDirectBranchWriteEmptyDefaultBranch(t *testing.T) {
	if err := ValidateDirectBranchWrite("", BranchForcePush, "main"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidateDirectBranchWriteErrorText(t *testing.T) {
	err := ValidateDirectBranchWrite("main", BranchForcePush, "refs/heads/main")
	if err == nil || !strings.Contains(err.Error(), "force_push") || !strings.Contains(err.Error(), "main") {
		t.Fatalf("error = %v", err)
	}
}
