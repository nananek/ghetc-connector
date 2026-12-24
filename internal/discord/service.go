package discord

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/nananek/ghetc-connector/internal/approval"
)

const customIDPrefix = "ghetc:v1:"

// API is the subset of the Discord REST client used by the approval card
// service. It is an interface so tests can drive interactions without a
// network or gateway.
type API interface {
	CreateMessage(ctx context.Context, channelID string, msg MessageRequest) (*Message, error)
	EditMessage(ctx context.Context, channelID, messageID string, edit MessageEdit) (*Message, error)
	InteractionCallback(ctx context.Context, interactionID, token string, resp InteractionResponse) error
}

// Decider is the part of the approval queue the service calls when a user
// presses a button or submits a modal.
type Decider interface {
	Decide(id string, decision approval.Decision, text, actorID string) error
}

type requestState struct {
	entry       approval.Entry
	messageID   string
	resolved    bool
	resolution  approval.Resolution
	editStarted bool
}

// Service posts approval requests to one Discord channel and routes button
// and modal interactions back into the approval queue.
type Service struct {
	client          *Client
	api             API
	channelID       string
	queue           Decider
	allowedUsers    map[string]struct{}
	onPublishFailed func(string)
	logger          *log.Logger
	gateway         *Gateway

	mu     sync.Mutex
	states map[string]*requestState
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	closed bool
}

func NewService(client *Client, channelID string, queue Decider, allowedUserIDs []string, onPublishFailed func(string), logger *log.Logger) *Service {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	allowed := make(map[string]struct{}, len(allowedUserIDs))
	for _, id := range allowedUserIDs {
		allowed[id] = struct{}{}
	}
	s := &Service{
		client:          client,
		api:             client,
		channelID:       channelID,
		queue:           queue,
		allowedUsers:    allowed,
		onPublishFailed: onPublishFailed,
		logger:          logger,
		states:          make(map[string]*requestState),
	}
	if client != nil {
		s.api = client
	}
	return s
}

// Start begins receiving Gateway interactions in the background.
func (s *Service) Start(parent context.Context) {
	s.mu.Lock()
	if s.closed || s.client == nil {
		s.mu.Unlock()
		return
	}
	if s.cancel != nil {
		s.cancel()
	}
	ctx, cancel := context.WithCancel(parent)
	s.ctx = ctx
	s.cancel = cancel
	s.gateway = NewGateway(s.client, s.handleInteraction, s.logger)
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.gateway.Run(ctx)
	}()
}

// Close stops the Gateway loop and waits briefly for in-flight work.
func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

func (s *Service) logf(format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf(format, args...)
	}
}

func (s *Service) ensureContext() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ensureContextLocked()
}

func (s *Service) ensureContextLocked() context.Context {
	if s.ctx == nil && !s.closed {
		s.ctx, s.cancel = context.WithCancel(context.Background())
	}
	if s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

// OnPending posts a new approval request to the configured channel.
func (s *Service) OnPending(e approval.Entry) {
	if e.ID == "" || s.channelID == "" {
		return
	}
	st := &requestState{entry: e}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		if s.onPublishFailed != nil {
			s.onPublishFailed(e.ID)
		}
		return
	}
	s.states[e.ID] = st
	ctx := s.ensureContextLocked()
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		s.publish(ctx, e.ID, st)
	}()
}

func (s *Service) publish(ctx context.Context, id string, st *requestState) {
	req := MessageRequest{
		Embeds:     []Embed{buildEmbed(st.entry, nil)},
		Components: pendingComponents(id),
	}
	msg, err := s.api.CreateMessage(ctx, s.channelID, req)
	if err != nil {
		if ctx.Err() == nil {
			s.logf("post approval request %s: %v", shortID(id), err)
		}
		s.mu.Lock()
		if s.states[id] == st {
			delete(s.states, id)
		}
		s.mu.Unlock()
		if s.onPublishFailed != nil {
			s.onPublishFailed(id)
		}
		return
	}
	s.mu.Lock()
	st.messageID = msg.ID
	resolved := st.resolved && !st.editStarted
	var res approval.Resolution
	if resolved {
		st.editStarted = true
		res = st.resolution
	}
	s.mu.Unlock()
	if resolved {
		s.editFinal(ctx, id, st, res)
	}
}

// OnResolved updates the posted message after a request leaves the queue.
func (s *Service) OnResolved(e approval.Entry, res approval.Resolution) {
	s.mu.Lock()
	st := s.states[e.ID]
	if st == nil || st.resolved {
		s.mu.Unlock()
		return
	}
	st.resolved = true
	st.resolution = res
	messageID := st.messageID
	startEdit := messageID != "" && !st.editStarted
	if startEdit {
		st.editStarted = true
	}
	ctx := s.ensureContextLocked()
	s.mu.Unlock()

	if !startEdit {
		// The initial post is still in flight; publish will edit it once
		// the message ID is known.
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.editFinal(ctx, e.ID, st, res)
	}()
}

func (s *Service) editFinal(ctx context.Context, id string, st *requestState, res approval.Resolution) {
	edit := MessageEdit{
		Embeds:     []Embed{buildEmbed(st.entry, &res)},
		Components: []Component{},
	}
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if _, err = s.api.EditMessage(ctx, s.channelID, st.messageID, edit); err == nil {
			break
		}
		if ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
	if err != nil {
		if ctx.Err() == nil {
			s.logf("edit approval request %s: %v", shortID(id), err)
		}
		// Keep the resolved state so a late click still gets an answer.
		return
	}
	s.mu.Lock()
	if s.states[id] == st {
		delete(s.states, id)
	}
	s.mu.Unlock()
}

func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

func customID(action, id string) string {
	return customIDPrefix + action + ":" + id
}

func parseCustomID(value string) (action, id string, ok bool) {
	if len(value) > 100 || !strings.HasPrefix(value, customIDPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(value, customIDPrefix)
	parts := strings.SplitN(rest, ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

type interactionBinding int

const (
	bindingForeign interactionBinding = iota
	bindingResolved
	bindingPending
)

func (s *Service) bindInteraction(inter Interaction, id string) interactionBinding {
	s.mu.Lock()
	st := s.states[id]
	if st == nil {
		s.mu.Unlock()
		return bindingForeign
	}
	messageID, resolved := st.messageID, st.resolved
	s.mu.Unlock()

	if inter.ChannelID == "" || inter.ChannelID != s.channelID {
		return bindingForeign
	}
	switch inter.Type {
	case InteractionTypeMessageComponent:
		if messageID == "" || inter.Message == nil || inter.Message.ID != messageID {
			return bindingForeign
		}
	case InteractionTypeModalSubmit:
	default:
		return bindingForeign
	}
	if resolved {
		return bindingResolved
	}
	return bindingPending
}

func (s *Service) pendingEntry(id string) (approval.Entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states[id]
	if st == nil || st.resolved {
		return approval.Entry{}, false
	}
	return st.entry, true
}

func interactionUserID(inter Interaction) string {
	if inter.Member != nil && inter.Member.User.ID != "" {
		return inter.Member.User.ID
	}
	if inter.User != nil {
		return inter.User.ID
	}
	return ""
}

func (s *Service) userAllowed(inter Interaction) bool {
	if len(s.allowedUsers) == 0 {
		return true
	}
	_, ok := s.allowedUsers[interactionUserID(inter)]
	return ok
}

func (s *Service) handleInteraction(ctx context.Context, inter Interaction) {
	switch inter.Type {
	case InteractionTypePing:
		_ = s.respond(ctx, inter, ResponsePong, nil)
		return
	case InteractionTypeMessageComponent, InteractionTypeModalSubmit:
	default:
		return
	}
	if inter.ChannelID != s.channelID {
		return
	}
	if !s.userAllowed(inter) {
		s.respondEphemeral(ctx, inter, "この操作は許可されていません")
		return
	}
	action, id, ok := parseCustomID(inter.Data.CustomID)
	if !ok {
		s.respondEphemeral(ctx, inter, "不明な操作です")
		return
	}
	switch action {
	case "approve", "deny":
		if inter.Type != InteractionTypeMessageComponent {
			s.respondEphemeral(ctx, inter, "不明な操作です")
			return
		}
		decision := approval.DecisionApprove
		if action == "deny" {
			decision = approval.DecisionDeny
		}
		s.handleDecision(ctx, inter, id, decision)
	case "question":
		if inter.Type != InteractionTypeMessageComponent {
			s.respondEphemeral(ctx, inter, "不明な操作です")
			return
		}
		s.handleQuestionButton(ctx, inter, id)
	case "modal":
		if inter.Type != InteractionTypeModalSubmit {
			s.respondEphemeral(ctx, inter, "不明な操作です")
			return
		}
		s.handleModalSubmit(ctx, inter, id)
	default:
		s.respondEphemeral(ctx, inter, "不明な操作です")
	}
}

func (s *Service) handleDecision(ctx context.Context, inter Interaction, id string, decision approval.Decision) {
	switch s.bindInteraction(inter, id) {
	case bindingForeign:
		return
	case bindingResolved:
		s.respondEphemeral(ctx, inter, "この依頼はすでに終了しています")
		return
	}
	if err := s.queue.Decide(id, decision, "", interactionUserID(inter)); err != nil {
		if errors.Is(err, approval.ErrNotPending) || errors.Is(err, approval.ErrClosed) {
			s.respondEphemeral(ctx, inter, "この依頼はすでに終了しています")
			return
		}
		s.logf("decide %s: %v", shortID(id), err)
		s.respondEphemeral(ctx, inter, "この依頼を処理できませんでした")
		return
	}
	if err := s.respond(ctx, inter, ResponseDeferredUpdateMessage, nil); err != nil && ctx.Err() == nil {
		s.logf("ack interaction: %v", err)
	}
}

func (s *Service) handleQuestionButton(ctx context.Context, inter Interaction, id string) {
	switch s.bindInteraction(inter, id) {
	case bindingForeign:
		return
	case bindingResolved:
		s.respondEphemeral(ctx, inter, "この依頼はすでに終了しています")
		return
	}
	if _, ok := s.pendingEntry(id); !ok {
		s.respondEphemeral(ctx, inter, "この依頼はすでに終了しています")
		return
	}
	required := true
	modal := ModalData{
		CustomID: customID("modal", id),
		Title:    "エージェントへの質問",
		Components: []Component{{
			Type: ComponentActionRow,
			Components: []Component{{
				Type:      ComponentTextInput,
				CustomID:  "question",
				Label:     "修正・質問の内容",
				Style:     2, // paragraph
				Required:  &required,
				MaxLength: approval.MaxQuestionRunes,
			}},
		}},
	}
	if err := s.respond(ctx, inter, ResponseModal, modal); err != nil && ctx.Err() == nil {
		s.logf("open modal: %v", err)
	}
}

func (s *Service) handleModalSubmit(ctx context.Context, inter Interaction, id string) {
	switch s.bindInteraction(inter, id) {
	case bindingForeign:
		return
	case bindingResolved:
		s.respondEphemeral(ctx, inter, "この依頼はすでに終了しています")
		return
	}
	if _, ok := s.pendingEntry(id); !ok {
		s.respondEphemeral(ctx, inter, "この依頼はすでに終了しています")
		return
	}
	value, ok := modalTextValue(inter.Data.Components)
	value = strings.TrimSpace(value)
	if !ok || value == "" {
		s.respondEphemeral(ctx, inter, "質問内容を入力してください")
		return
	}
	if err := s.queue.Decide(id, approval.DecisionQuestion, value, interactionUserID(inter)); err != nil {
		if errors.Is(err, approval.ErrInvalidText) {
			s.respondEphemeral(ctx, inter, "質問内容が長すぎます")
			return
		}
		if errors.Is(err, approval.ErrNotPending) || errors.Is(err, approval.ErrClosed) {
			s.respondEphemeral(ctx, inter, "この依頼はすでに終了しています")
			return
		}
		s.logf("question %s: %v", shortID(id), err)
		s.respondEphemeral(ctx, inter, "質問を送信できませんでした")
		return
	}
	if err := s.respond(ctx, inter, ResponseDeferredUpdateMessage, nil); err != nil && ctx.Err() == nil {
		s.logf("ack modal submit: %v", err)
	}
}

func modalTextValue(rows []Component) (string, bool) {
	fallback := ""
	hasFallback := false
	for _, row := range rows {
		components := row.Components
		if row.Type == ComponentTextInput {
			components = []Component{row}
		}
		for _, c := range components {
			if c.Type != ComponentTextInput {
				continue
			}
			if c.CustomID == "question" {
				return c.Value, true
			}
			if c.Value != "" && !hasFallback {
				fallback = c.Value
				hasFallback = true
			}
		}
	}
	return fallback, hasFallback
}

func (s *Service) respond(ctx context.Context, inter Interaction, typ int, data any) error {
	return s.api.InteractionCallback(ctx, inter.ID, inter.Token, InteractionResponse{Type: typ, Data: data})
}

func (s *Service) respondEphemeral(ctx context.Context, inter Interaction, text string) {
	data := InteractionMessageData{Content: text, Components: []Component{}, Flags: MessageFlagEphemeral}
	if err := s.respond(ctx, inter, ResponseChannelMessage, data); err != nil && ctx.Err() == nil {
		s.logf("respond interaction %s: %v", shortID(inter.ID), err)
	}
}
