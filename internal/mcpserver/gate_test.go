package mcpserver

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nananek/ghetc-connector/internal/approval"
	"github.com/nananek/ghetc-connector/internal/forge"
)

func TestDefaultBranchWriteRejectedBeforeApprovalDialog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":1,"full_name":"o/r","name":"r","default_branch":"main"}`))
	}))
	defer srv.Close()
	provider, err := forge.NewGitHub(forge.ClientConfig{
		Name: "github", BaseURL: srv.URL, Token: "tok", AllowedRepos: []string{"o/r"},
	})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := forge.NewRegistry([]forge.Provider{provider})
	if err != nil {
		t.Fatal(err)
	}
	var dialogs atomic.Int32
	queue := approval.New(approval.Options{
		ApprovalTimeout: time.Minute,
		OnNewPending:    func(approval.Entry) { dialogs.Add(1) },
	})
	defer queue.Shutdown()
	svc := New(registry, queue, nil, true, log.New(io.Discard, "", 0))
	var executed atomic.Bool
	for _, op := range []forge.BranchOperation{forge.BranchPush, forge.BranchDelete, forge.BranchForcePush} {
		dialogs.Store(0)
		_, err := runApproved[struct{}](context.Background(), svc, mutationSpec{
			action: "branch.write", actionLabel: "ブランチを更新", provider: "github", repository: "o/r",
			fields:      []approval.Field{{Name: "ブランチ", Value: "main"}},
			branchWrite: &branchWriteSpec{operation: op, ref: "refs/heads/main"},
		}, func(context.Context) (struct{}, error) {
			executed.Store(true)
			return struct{}{}, nil
		})
		if !errors.Is(err, forge.ErrDefaultBranchWrite) {
			t.Fatalf("%s error = %v, want ErrDefaultBranchWrite", op, err)
		}
		if executed.Load() {
			t.Fatalf("%s executed", op)
		}
		if dialogs.Load() != 0 || queue.PendingCount() != 0 {
			t.Fatalf("%s created an approval dialog (dialogs=%d pending=%d)", op, dialogs.Load(), queue.PendingCount())
		}
	}
}
