package discord

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nananek/ghetc-connector/internal/approval"
)

type fakeAPI struct {
	mu        sync.Mutex
	created   []MessageRequest
	edits     []MessageEdit
	callbacks []InteractionResponse
	createCh  chan MessageRequest
	editCh    chan MessageEdit
	cbCh      chan InteractionResponse
	createErr error
}

func newFakeAPI() *fakeAPI {
	return &fakeAPI{
		createCh: make(chan MessageRequest, 10),
		editCh:   make(chan MessageEdit, 10),
		cbCh:     make(chan InteractionResponse, 20),
	}
}

func (f *fakeAPI) CreateMessage(ctx context.Context, channelID string, msg MessageRequest) (*Message, error) {
	if f.createErr != nil {
		return nil, f.createErr
	}
	f.mu.Lock()
	f.created = append(f.created, msg)
	f.mu.Unlock()
	f.createCh <- msg
	return &Message{ID: "m1", ChannelID: channelID}, nil
}

func (f *fakeAPI) EditMessage(ctx context.Context, channelID, messageID string, edit MessageEdit) (*Message, error) {
	f.mu.Lock()
	f.edits = append(f.edits, edit)
	f.mu.Unlock()
	f.editCh <- edit
	return &Message{ID: messageID, ChannelID: channelID}, nil
}

func (f *fakeAPI) InteractionCallback(ctx context.Context, interactionID, token string, resp InteractionResponse) error {
	f.mu.Lock()
	f.callbacks = append(f.callbacks, resp)
	f.mu.Unlock()
	f.cbCh <- resp
	return nil
}

type harness struct {
	t   *testing.T
	api *fakeAPI
	svc *Service
	q   *approval.Queue
}

func newHarness(t *testing.T, allowed ...string) *harness {
	t.Helper()
	api := newFakeAPI()
	svc := &Service{
		api:          api,
		channelID:    "chan",
		allowedUsers: map[string]struct{}{},
		states:       make(map[string]*requestState),
		logger:       log.New(io.Discard, "", 0),
	}
	for _, id := range allowed {
		svc.allowedUsers[id] = struct{}{}
	}
	q := approval.New(approval.Options{
		ApprovalTimeout: time.Minute,
		OnNewPending:    svc.OnPending,
		OnResolved:      svc.OnResolved,
	})
	svc.queue = q
	t.Cleanup(func() {
		q.Shutdown()
		svc.Close()
	})
	return &harness{t: t, api: api, svc: svc, q: q}
}

func (h *harness) submitAndCard() (approval.Pending, approval.Entry, MessageRequest) {
	h.t.Helper()
	p, err := h.q.Submit(approval.Request{
		Action: "issue.create", ActionLabel: "Issue を作成", Provider: "github", Repository: "o/r",
		Fields: []approval.Field{{Name: "タイトル", Value: "hello"}, {Name: "本文", Value: "line1\nline2"}},
	})
	if err != nil {
		h.t.Fatal(err)
	}
	select {
	case msg := <-h.api.createCh:
		entry := waitEntry(h.t, p.ID, h)
		return p, entry, msg
	case <-time.After(2 * time.Second):
		h.t.Fatal("approval card was not posted")
	}
	return approval.Pending{}, approval.Entry{}, MessageRequest{}
}

func waitEntry(t *testing.T, id string, h *harness) approval.Entry {
	t.Helper()
	h.svc.mu.Lock()
	st := h.svc.states[id]
	h.svc.mu.Unlock()
	if st == nil {
		t.Fatalf("no state for request %s", id)
	}
	return st.entry
}

func waitChannel[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fake Discord call")
		var zero T
		return zero
	}
}

func buttonInteraction(reqID, action, userID string) Interaction {
	return Interaction{
		ID: "inter-1", Type: InteractionTypeMessageComponent, Token: "tok", ChannelID: "chan",
		Member:  &InteractionMember{User: User{ID: userID}},
		Data:    InteractionData{CustomID: customID(action, reqID)},
		Message: &Message{ID: "m1"},
	}
}

func TestServiceApprovalCardAndApprove(t *testing.T) {
	h := newHarness(t, "u1")
	p, _, msg := h.submitAndCard()
	if len(msg.Embeds) != 1 {
		t.Fatalf("embeds = %d", len(msg.Embeds))
	}
	embed := msg.Embeds[0]
	if embed.Color != embedColorPending || embed.Title != "ghetc-connector 承認依頼" {
		t.Fatalf("embed = %+v", embed)
	}
	if len(msg.Components) != 1 || len(msg.Components[0].Components) != 3 {
		t.Fatalf("components = %+v", msg.Components)
	}
	labels := []string{}
	for _, c := range msg.Components[0].Components {
		labels = append(labels, c.Label)
	}
	if strings.Join(labels, ",") != "承認,拒否,質問" {
		t.Fatalf("button labels = %v", labels)
	}

	h.svc.handleInteraction(context.Background(), buttonInteraction(p.ID, "approve", "u1"))
	res := h.q.Wait(context.Background(), p)
	if res.Kind != approval.KindApproved || res.ActorID != "u1" {
		t.Fatalf("resolution = %+v", res)
	}
	edit := waitChannel(t, h.api.editCh)
	if len(edit.Components) != 0 || len(edit.Embeds) != 1 || edit.Embeds[0].Color != embedColorApproved {
		t.Fatalf("final edit = %+v", edit)
	}
	if edit.Embeds[0].Title != "承認依頼（承認済み）" {
		t.Fatalf("final title = %q", edit.Embeds[0].Title)
	}
	cb := waitChannel(t, h.api.cbCh)
	if cb.Type != ResponseDeferredUpdateMessage {
		t.Fatalf("callback type = %d", cb.Type)
	}
	if err := h.q.Decide(p.ID, approval.DecisionDeny, "", "u1"); !errors.Is(err, approval.ErrNotPending) {
		t.Fatalf("second decision error = %v", err)
	}
}

func TestServiceDenyAndUnauthorizedUser(t *testing.T) {
	h := newHarness(t, "u1")
	p, _, _ := h.submitAndCard()

	h.svc.handleInteraction(context.Background(), buttonInteraction(p.ID, "deny", "intruder"))
	cb := waitChannel(t, h.api.cbCh)
	data, ok := cb.Data.(InteractionMessageData)
	if !ok || cb.Type != ResponseChannelMessage || data.Flags != MessageFlagEphemeral || !strings.Contains(data.Content, "許可されていません") {
		t.Fatalf("unauthorized response = %+v", cb)
	}
	if h.q.PendingCount() != 1 {
		t.Fatal("unauthorized click changed queue")
	}

	h.svc.handleInteraction(context.Background(), buttonInteraction(p.ID, "deny", "u1"))
	res := h.q.Wait(context.Background(), p)
	if res.Kind != approval.KindDenied {
		t.Fatalf("resolution = %+v", res)
	}
	edit := waitChannel(t, h.api.editCh)
	if edit.Embeds[0].Color != embedColorDenied || edit.Embeds[0].Title != "承認依頼（拒否済み）" {
		t.Fatalf("final edit = %+v", edit.Embeds[0])
	}
}

func TestServiceQuestionModalFlow(t *testing.T) {
	h := newHarness(t, "u1")
	p, _, _ := h.submitAndCard()

	h.svc.handleInteraction(context.Background(), buttonInteraction(p.ID, "question", "u1"))
	cb := waitChannel(t, h.api.cbCh)
	if cb.Type != ResponseModal {
		t.Fatalf("question callback type = %d", cb.Type)
	}
	modal, ok := cb.Data.(ModalData)
	if !ok {
		t.Fatalf("question callback data = %T", cb.Data)
	}
	if modal.CustomID != customID("modal", p.ID) || modal.Title != "エージェントへの質問" {
		t.Fatalf("modal = %+v", modal)
	}
	if len(modal.Components) != 1 || len(modal.Components[0].Components) != 1 {
		t.Fatalf("modal components = %+v", modal.Components)
	}
	input := modal.Components[0].Components[0]
	if input.Type != ComponentTextInput || input.CustomID != "question" || input.Style != 2 || input.MaxLength != approval.MaxQuestionRunes {
		t.Fatalf("modal input = %+v", input)
	}

	// Empty modal submission must not resolve the request.
	empty := Interaction{
		ID: "inter-2", Type: InteractionTypeModalSubmit, Token: "tok", ChannelID: "chan",
		Member: &InteractionMember{User: User{ID: "u1"}},
		Data:   InteractionData{CustomID: customID("modal", p.ID), Components: []Component{{Type: ComponentActionRow, Components: []Component{{Type: ComponentTextInput, CustomID: "question", Value: "  "}}}}},
	}
	h.svc.handleInteraction(context.Background(), empty)
	cb = waitChannel(t, h.api.cbCh)
	if cb.Type != ResponseChannelMessage {
		t.Fatalf("empty modal callback = %+v", cb)
	}
	if h.q.PendingCount() != 1 {
		t.Fatal("empty modal resolved the request")
	}

	question := "本文に再現手順とテスト結果を追記してください。"
	modalSubmit := Interaction{
		ID: "inter-3", Type: InteractionTypeModalSubmit, Token: "tok", ChannelID: "chan",
		Member: &InteractionMember{User: User{ID: "u1"}},
		Data:   InteractionData{CustomID: customID("modal", p.ID), Components: []Component{{Type: ComponentActionRow, Components: []Component{{Type: ComponentTextInput, CustomID: "question", Value: question}}}}},
	}
	h.svc.handleInteraction(context.Background(), modalSubmit)
	res := h.q.Wait(context.Background(), p)
	if res.Kind != approval.KindQuestion || res.Question != question || res.ActorID != "u1" {
		t.Fatalf("resolution = %+v", res)
	}
	edit := waitChannel(t, h.api.editCh)
	if edit.Embeds[0].Color != embedColorQuestion || edit.Embeds[0].Title != "承認依頼（質問済み）" {
		t.Fatalf("final edit = %+v", edit.Embeds[0])
	}
	foundQuestion := false
	for _, f := range edit.Embeds[0].Fields {
		if f.Name == "質問" && strings.Contains(f.Value, "再現手順") {
			foundQuestion = true
		}
		if f.Name == "本文" {
			t.Fatal("resolved question card should prioritize the question over old body fields")
		}
	}
	if !foundQuestion {
		t.Fatalf("question not in final embed fields: %+v", edit.Embeds[0].Fields)
	}
	cb = waitChannel(t, h.api.cbCh)
	if cb.Type != ResponseDeferredUpdateMessage {
		t.Fatalf("modal submit callback = %+v", cb)
	}
}

func TestServicePublishFailureCancelsRequest(t *testing.T) {
	svc := &Service{
		api:       &fakeAPI{createErr: errors.New("discord down")},
		channelID: "chan", states: make(map[string]*requestState), logger: log.New(io.Discard, "", 0),
	}
	canceled := make(chan string, 1)
	q := approval.New(approval.Options{
		ApprovalTimeout: time.Minute,
		OnNewPending:    svc.OnPending,
		OnResolved:      svc.OnResolved,
	})
	svc.queue = q
	svc.onPublishFailed = func(id string) {
		canceled <- id
		q.Cancel(id)
	}
	defer func() { q.Shutdown(); svc.Close() }()
	p, err := q.Submit(approval.Request{Action: "issue.create", ActionLabel: "x", Provider: "github", Repository: "o/r", Fields: []approval.Field{{Name: "a", Value: "b"}}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-canceled:
		if id != p.ID {
			t.Fatalf("canceled id = %q, want %q", id, p.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("publish failure did not cancel")
	}
	if res := q.Wait(context.Background(), p); res.Kind != approval.KindCanceled {
		t.Fatalf("resolution = %+v", res)
	}
}

func TestModalTextValue(t *testing.T) {
	rows := []Component{{Type: ComponentActionRow, Components: []Component{{Type: ComponentTextInput, CustomID: "other", Value: "first"}, {Type: ComponentTextInput, CustomID: "question", Value: "wanted"}}}}
	got, ok := modalTextValue(rows)
	if !ok || got != "wanted" {
		t.Fatalf("modalTextValue = %q, %v", got, ok)
	}
	if _, ok := modalTextValue(nil); ok {
		t.Fatal("empty modal returned a value")
	}
}
