package approval

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nananek/ghetc-connector/internal/audit"
)

func validRequest() Request {
	return Request{
		Action: "issue.create", ActionLabel: "Issue を作成", Provider: "github", Repository: "o/r",
		Fields: []Field{{Name: "タイトル", Value: "hello"}, {Name: "本文", Value: "world"}},
	}
}

func TestValidateRequest(t *testing.T) {
	if err := ValidateRequest(validRequest()); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	cases := []struct {
		name string
		mod  func(*Request)
	}{
		{"empty fields", func(r *Request) { r.Fields = nil }},
		{"empty field value", func(r *Request) { r.Fields[0].Value = "  " }},
		{"unknown whitespace action", func(r *Request) { r.Action = "issue create" }},
		{"too many fields", func(r *Request) {
			r.Fields = nil
			for i := 0; i < MaxFields+1; i++ {
				r.Fields = append(r.Fields, Field{Name: "f", Value: "v"})
			}
		}},
		{"total too large", func(r *Request) {
			r.Fields = []Field{{Name: "a", Value: strings.Repeat("x", 3000)}, {Name: "b", Value: strings.Repeat("x", 1501)}}
		}},
		{"astral chars count as two units", func(r *Request) {
			r.Fields = []Field{{Name: "a", Value: strings.Repeat("😀", 2251)}}
		}},
		{"name too long total", func(r *Request) {
			r.Fields = nil
			for i := 0; i < 10; i++ {
				r.Fields = append(r.Fields, Field{Name: strings.Repeat("名", 61), Value: "v"})
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := validRequest()
			tc.mod(&req)
			if err := ValidateRequest(req); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

type testQueue struct {
	q       *Queue
	mu      sync.Mutex
	pending []Entry
	res     []Resolution
	now     time.Time
}

func newTestQueue(t *testing.T, opts Options) *testQueue {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l, err := audit.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	tq := &testQueue{now: time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)}
	opts.Audit = l
	opts.Now = func() time.Time { return tq.now }
	baseNew, baseResolved := opts.OnNewPending, opts.OnResolved
	opts.OnNewPending = func(e Entry) {
		tq.mu.Lock()
		tq.pending = append(tq.pending, e)
		tq.mu.Unlock()
		if baseNew != nil {
			baseNew(e)
		}
	}
	opts.OnResolved = func(e Entry, r Resolution) {
		tq.mu.Lock()
		tq.res = append(tq.res, r)
		tq.mu.Unlock()
		if baseResolved != nil {
			baseResolved(e, r)
		}
	}
	tq.q = New(opts)
	t.Cleanup(func() { tq.q.Shutdown() })
	return tq
}

func (tq *testQueue) lastPending(t *testing.T) Entry {
	t.Helper()
	tq.mu.Lock()
	defer tq.mu.Unlock()
	if len(tq.pending) == 0 {
		t.Fatal("no pending entries recorded")
	}
	return tq.pending[len(tq.pending)-1]
}

func TestQueueDecisions(t *testing.T) {
	cases := []struct {
		name string
		act  func(*testQueue, string)
		want Kind
	}{
		{"allow", func(tq *testQueue, id string) {
			if err := tq.q.Decide(id, DecisionApprove, "", "user-1"); err != nil {
				t.Errorf("Decide: %v", err)
			}
		}, KindApproved},
		{"deny", func(tq *testQueue, id string) {
			if err := tq.q.Decide(id, DecisionDeny, "", "user-1"); err != nil {
				t.Errorf("Decide: %v", err)
			}
		}, KindDenied},
		{"question", func(tq *testQueue, id string) {
			if err := tq.q.Decide(id, DecisionQuestion, "  add a test plan  ", "user-1"); err != nil {
				t.Errorf("Decide: %v", err)
			}
		}, KindQuestion},
		{"timeout", func(tq *testQueue, id string) {
			tq.now = tq.now.Add(11 * time.Minute)
			tq.q.Expire()
		}, KindTimeout},
		{"cancel", func(tq *testQueue, id string) {
			tq.q.Cancel(id)
		}, KindCanceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tq := newTestQueue(t, Options{MaxPending: 2, ApprovalTimeout: 10 * time.Minute})
			p, err := tq.q.Submit(validRequest())
			if err != nil {
				t.Fatal(err)
			}
			entry := tq.lastPending(t)
			if entry.ID != p.ID {
				t.Fatalf("entry ID %q != pending ID %q", entry.ID, p.ID)
			}
			tc.act(tq, p.ID)
			res := tq.q.Wait(context.Background(), p)
			if res.Kind != tc.want {
				t.Fatalf("resolution kind = %q, want %q", res.Kind, tc.want)
			}
			if tc.want == KindQuestion && res.Question != "add a test plan" {
				t.Fatalf("question = %q", res.Question)
			}
			if tc.want == KindApproved && res.ActorID != "user-1" {
				t.Fatalf("actor = %q", res.ActorID)
			}
			if tq.q.PendingCount() != 0 {
				t.Fatalf("pending count = %d", tq.q.PendingCount())
			}
			// Second decision must not change anything.
			if err := tq.q.Decide(p.ID, DecisionDeny, "", "user-2"); err == nil {
				t.Fatal("second decision unexpectedly succeeded")
			}
			tq.mu.Lock()
			n := len(tq.res)
			tq.mu.Unlock()
			if n != 1 {
				t.Fatalf("OnResolved called %d times", n)
			}
		})
	}
}

func TestQueueValidationAndConcurrency(t *testing.T) {
	tq := newTestQueue(t, Options{MaxPending: 1, ApprovalTimeout: 10 * time.Minute})
	p1, err := tq.q.Submit(validRequest())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tq.q.Submit(validRequest()); !errors.Is(err, ErrBusy) {
		t.Fatalf("second submit error = %v, want ErrBusy", err)
	}
	if err := tq.q.Decide(p1.ID, DecisionDeny, "reason not allowed", "u"); !errors.Is(err, ErrInvalidText) {
		t.Fatalf("deny with text error = %v", err)
	}
	if err := tq.q.Decide(p1.ID, DecisionQuestion, strings.Repeat("x", MaxQuestionUnits+1), "u"); !errors.Is(err, ErrInvalidText) {
		t.Fatalf("long question error = %v", err)
	}
	if tq.q.PendingCount() != 1 {
		t.Fatal("invalid decisions must not remove the request")
	}

	// Race two decisions; exactly one must win.
	var wg sync.WaitGroup
	wins := make([]bool, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			d := DecisionApprove
			if i == 1 {
				d = DecisionDeny
			}
			wins[i] = tq.q.Decide(p1.ID, d, "", "u") == nil
		}(i)
	}
	wg.Wait()
	if wins[0] == wins[1] {
		t.Fatalf("wins = %v, want exactly one winner", wins)
	}
	_ = tq.q.Wait(context.Background(), p1)
}

func TestQueueWaitCancelAndShutdown(t *testing.T) {
	tq := newTestQueue(t, Options{ApprovalTimeout: 10 * time.Minute})
	p, err := tq.q.Submit(validRequest())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := tq.q.Wait(ctx, p)
	if res.Kind != KindCanceled {
		t.Fatalf("kind = %q, want canceled", res.Kind)
	}

	p2, err := tq.q.Submit(validRequest())
	if err != nil {
		t.Fatal(err)
	}
	tq.q.Shutdown()
	res = <-p2.Outcome
	if res.Kind != KindCanceled {
		t.Fatalf("shutdown kind = %q, want canceled", res.Kind)
	}
	if _, err := tq.q.Submit(validRequest()); !errors.Is(err, ErrClosed) {
		t.Fatalf("submit after shutdown error = %v", err)
	}
}

func TestQueueAuditLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")
	l, err := audit.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	q := New(Options{Audit: l})
	defer q.Shutdown()
	p, err := q.Submit(validRequest())
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Decide(p.ID, DecisionQuestion, "please add tests", "actor-9"); err != nil {
		t.Fatal(err)
	}
	_ = q.Wait(context.Background(), p)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"approval_request", "approval_resolved", "please add tests", "actor-9", p.ID} {
		if !strings.Contains(text, want) {
			t.Errorf("audit log missing %q", want)
		}
	}
}
