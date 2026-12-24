// Package approval implements the single-use approval queue that gates every
// externally visible forge mutation.
package approval

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nananek/ghetc-connector/internal/audit"
)

const (
	MaxFieldsTotalUnits = 4500
	MaxFieldValueRunes  = 4500
	MaxFieldNameUnits   = 600
	// 18 dynamic fields plus two base fields and up to four continuation fields
	// still fit Discord's 25-field embed limit.
	MaxFields         = 18
	MaxFieldNameRunes = 80
	MaxQuestionRunes  = 4000
	MaxQuestionUnits  = 4000
)

func units(s string) int {
	n := 0
	for _, r := range s {
		if r < 0x10000 {
			n++
		} else {
			n += 2
		}
	}
	return n
}

var (
	ErrBusy           = errors.New("too many pending approval requests")
	ErrClosed         = errors.New("approval queue is closed")
	ErrNotPending     = errors.New("approval request is not pending")
	ErrInvalidRequest = errors.New("invalid approval request")
	ErrInvalidText    = errors.New("invalid approval text")
)

type Field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Request describes exactly what will be changed if approved.
type Request struct {
	Action        string  `json:"action"`
	ActionLabel   string  `json:"action_label"`
	Provider      string  `json:"provider"`
	ProviderLabel string  `json:"provider_label,omitempty"`
	Repository    string  `json:"repository"`
	Fields        []Field `json:"fields"`
}

// Entry is an immutable pending request stored in the queue.
type Entry struct {
	ID         string    `json:"id"`
	Request    Request   `json:"request"`
	ReceivedAt time.Time `json:"received_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type Kind string

const (
	KindApproved Kind = "approved"
	KindDenied   Kind = "denied"
	KindQuestion Kind = "question"
	KindTimeout  Kind = "timeout"
	KindCanceled Kind = "canceled"
)

type Decision int

const (
	DecisionApprove Decision = iota + 1
	DecisionDeny
	DecisionQuestion
)

type Resolution struct {
	Kind     Kind      `json:"kind"`
	Question string    `json:"question,omitempty"`
	ActorID  string    `json:"actor_id,omitempty"`
	At       time.Time `json:"at"`
}

func (r Resolution) StatusLabel() string {
	switch r.Kind {
	case KindApproved:
		return "承認済み"
	case KindDenied:
		return "拒否済み"
	case KindQuestion:
		return "質問済み"
	case KindTimeout:
		return "期限切れ"
	case KindCanceled:
		return "取り消し"
	default:
		return "解決済み"
	}
}

type Pending struct {
	ID        string
	ExpiresAt time.Time
	Outcome   <-chan Resolution
}

type Options struct {
	MaxPending      int
	ApprovalTimeout time.Duration
	Now             func() time.Time
	Audit           *audit.Logger
	OnNewPending    func(Entry)
	OnResolved      func(Entry, Resolution)
	OnAuditError    func(error)
}

type pendingItem struct {
	entry   Entry
	outcome chan Resolution
}

type Queue struct {
	mu      sync.Mutex
	opts    Options
	pending map[string]*pendingItem
	closed  bool
}

func New(opts Options) *Queue {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.MaxPending <= 0 {
		opts.MaxPending = 32
	}
	if opts.ApprovalTimeout <= 0 {
		opts.ApprovalTimeout = 600 * time.Second
	}
	return &Queue{opts: opts, pending: make(map[string]*pendingItem)}
}

func (q *Queue) now() time.Time { return q.opts.Now().UTC() }

func ValidateRequest(req Request) error {
	if err := validateToken("action", req.Action, 80); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	if strings.TrimSpace(req.ActionLabel) == "" || utf8.RuneCountInString(req.ActionLabel) > 100 {
		return fmt.Errorf("%w: action_label must be 1 to 100 characters", ErrInvalidRequest)
	}
	for _, r := range req.ActionLabel {
		if unicode.IsControl(r) {
			return fmt.Errorf("%w: action_label contains a control character", ErrInvalidRequest)
		}
	}
	if err := validateToken("provider", req.Provider, 32); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	if req.ProviderLabel != "" {
		if err := validateDisplayLabel("provider_label", req.ProviderLabel, 100); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidRequest, err)
		}
	}
	if err := validateToken("repository", req.Repository, 200); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	if len(req.Fields) == 0 || len(req.Fields) > MaxFields {
		return fmt.Errorf("%w: fields must contain 1 to %d entries", ErrInvalidRequest, MaxFields)
	}
	total := 0
	nameTotal := 0
	for i, f := range req.Fields {
		name := strings.TrimSpace(f.Name)
		if name == "" || utf8.RuneCountInString(name) > MaxFieldNameRunes {
			return fmt.Errorf("%w: field %d name must be 1 to %d characters", ErrInvalidRequest, i+1, MaxFieldNameRunes)
		}
		if err := validateNoControlExceptNewline("field name", name); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidRequest, err)
		}
		nameTotal += units(name)
		if strings.TrimSpace(f.Value) == "" {
			return fmt.Errorf("%w: field %q value is empty", ErrInvalidRequest, name)
		}
		n := units(f.Value)
		if n > MaxFieldValueRunes {
			return fmt.Errorf("%w: field %q value exceeds %d characters", ErrInvalidRequest, name, MaxFieldValueRunes)
		}
		total += n
	}
	if total > MaxFieldsTotalUnits {
		return fmt.Errorf("%w: total field text exceeds %d characters; shorten the content", ErrInvalidRequest, MaxFieldsTotalUnits)
	}
	if nameTotal > MaxFieldNameUnits {
		return fmt.Errorf("%w: total field name length exceeds %d characters", ErrInvalidRequest, MaxFieldNameUnits)
	}
	return nil
}

func validateToken(name, value string, max int) error {
	if value == "" || len(value) > max {
		return fmt.Errorf("%s must be 1 to %d characters", name, max)
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return fmt.Errorf("%s contains whitespace or control characters", name)
		}
	}
	return nil
}

func validateDisplayLabel(name, value string, max int) error {
	if strings.TrimSpace(value) == "" || utf8.RuneCountInString(value) > max {
		return fmt.Errorf("%s must be 1 to %d characters", name, max)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s contains a control character", name)
		}
	}
	return nil
}

func validateNoControlExceptNewline(name, value string) error {
	for _, r := range value {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return fmt.Errorf("%s contains a control character", name)
		}
	}
	return nil
}

func cloneRequest(req Request) Request {
	req.Fields = append([]Field(nil), req.Fields...)
	return req
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate request id: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func (q *Queue) Submit(req Request) (Pending, error) {
	req = cloneRequest(req)
	if err := ValidateRequest(req); err != nil {
		return Pending{}, err
	}
	id, err := newID()
	if err != nil {
		return Pending{}, err
	}
	now := q.now()

	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return Pending{}, ErrClosed
	}
	expired := q.expireLocked(now)
	if len(q.pending) >= q.opts.MaxPending {
		q.mu.Unlock()
		q.notifyResolved(expired)
		return Pending{}, ErrBusy
	}
	entry := Entry{ID: id, Request: req, ReceivedAt: now, ExpiresAt: now.Add(q.opts.ApprovalTimeout)}
	item := &pendingItem{entry: entry, outcome: make(chan Resolution, 1)}
	q.pending[id] = item
	q.mu.Unlock()

	q.notifyResolved(expired)
	q.log(map[string]any{
		"type": "approval_request", "time": now.Format(time.RFC3339Nano),
		"id": entry.ID, "action": req.Action, "provider": req.Provider, "repository": req.Repository,
		"fields": req.Fields, "expires_at": entry.ExpiresAt.Format(time.RFC3339Nano),
	})
	if q.opts.OnNewPending != nil {
		q.opts.OnNewPending(entry)
	}
	return Pending{ID: id, ExpiresAt: entry.ExpiresAt, Outcome: item.outcome}, nil
}

func (q *Queue) log(v any) {
	if q.opts.Audit == nil {
		return
	}
	if err := q.opts.Audit.Log(v); err != nil && q.opts.OnAuditError != nil {
		q.opts.OnAuditError(err)
	}
}

func (q *Queue) notifyResolved(events []resolvedEvent) {
	for _, ev := range events {
		if q.opts.OnResolved != nil {
			q.opts.OnResolved(ev.entry, ev.res)
		}
	}
}

type resolvedEvent struct {
	entry Entry
	res   Resolution
}

func (q *Queue) removeLocked(id string, res Resolution) (Entry, bool) {
	item, ok := q.pending[id]
	if !ok {
		return Entry{}, false
	}
	delete(q.pending, id)
	item.outcome <- res
	return item.entry, true
}

func (q *Queue) finish(entry Entry, res Resolution) {
	q.log(map[string]any{
		"type": "approval_resolved", "time": res.At.Format(time.RFC3339Nano),
		"id": entry.ID, "kind": res.Kind, "question": res.Question, "actor_id": res.ActorID,
	})
}

func (q *Queue) Decide(id string, decision Decision, text, actorID string) error {
	var kind Kind
	switch decision {
	case DecisionApprove:
		kind = KindApproved
	case DecisionDeny:
		kind = KindDenied
	case DecisionQuestion:
		kind = KindQuestion
		text = strings.TrimSpace(text)
		if text == "" || utf8.RuneCountInString(text) > MaxQuestionRunes || units(text) > MaxQuestionUnits || strings.ContainsRune(text, '\x00') {
			return fmt.Errorf("%w: question must be 1 to %d characters", ErrInvalidText, MaxQuestionRunes)
		}
	default:
		return fmt.Errorf("%w: unknown decision", ErrInvalidText)
	}
	if kind != KindQuestion && text != "" {
		return fmt.Errorf("%w: only a question may carry text", ErrInvalidText)
	}

	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return ErrClosed
	}
	res := Resolution{Kind: kind, Question: text, ActorID: actorID, At: q.now()}
	entry, ok := q.removeLocked(id, res)
	q.mu.Unlock()
	if !ok {
		return ErrNotPending
	}
	q.finish(entry, res)
	if q.opts.OnResolved != nil {
		q.opts.OnResolved(entry, res)
	}
	return nil
}

// Cancel resolves a pending request as canceled. It is safe to call for an
// already resolved request.
func (q *Queue) Cancel(id string) {
	q.mu.Lock()
	res := Resolution{Kind: KindCanceled, At: q.now()}
	entry, ok := q.removeLocked(id, res)
	q.mu.Unlock()
	if !ok {
		return
	}
	q.finish(entry, res)
	if q.opts.OnResolved != nil {
		q.opts.OnResolved(entry, res)
	}
}

// Expire resolves every request whose deadline has passed. Call it
// periodically and before submitting new work.
func (q *Queue) Expire() {
	q.notifyResolved(q.expireLocked(q.now()))
}

func (q *Queue) expireLocked(now time.Time) []resolvedEvent {
	var events []resolvedEvent
	for id, item := range q.pending {
		if now.Before(item.entry.ExpiresAt) {
			continue
		}
		delete(q.pending, id)
		res := Resolution{Kind: KindTimeout, At: now}
		item.outcome <- res
		events = append(events, resolvedEvent{entry: item.entry, res: res})
	}
	for _, ev := range events {
		q.finish(ev.entry, ev.res)
	}
	return events
}

// Shutdown closes the queue and cancels every pending request.
func (q *Queue) Shutdown() {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.closed = true
	now := q.now()
	var events []resolvedEvent
	for id, item := range q.pending {
		delete(q.pending, id)
		res := Resolution{Kind: KindCanceled, At: now}
		item.outcome <- res
		events = append(events, resolvedEvent{entry: item.entry, res: res})
	}
	q.mu.Unlock()
	for _, ev := range events {
		q.finish(ev.entry, ev.res)
	}
	if q.opts.OnResolved != nil {
		for _, ev := range events {
			q.opts.OnResolved(ev.entry, ev.res)
		}
	}
}

// Wait blocks until the request is resolved or ctx is canceled. On context
// cancellation the pending request is canceled and removed from the queue.
func (q *Queue) Wait(ctx context.Context, p Pending) Resolution {
	select {
	case res := <-p.Outcome:
		return res
	case <-ctx.Done():
		q.Cancel(p.ID)
		return <-p.Outcome
	}
}

// ListPending returns a snapshot of requests waiting for a human decision,
// ordered by submission time.
func (q *Queue) ListPending() []Entry {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Entry, 0, len(q.pending))
	for _, item := range q.pending {
		out = append(out, item.entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ReceivedAt.Equal(out[j].ReceivedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].ReceivedAt.Before(out[j].ReceivedAt)
	})
	return out
}

// PendingCount reports the number of requests waiting for a human decision.
func (q *Queue) PendingCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.pending)
}
