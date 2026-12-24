package discord

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nananek/ghetc-connector/internal/approval"
)

type fakeDiscordServer struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	created  chan MessageRequest
	edited   chan MessageEdit
	callback chan []byte
	ws       net.Conn
	wsReady  chan struct{}
	wsMu     sync.Mutex
}

func newFakeDiscordServer(t *testing.T) *fakeDiscordServer {
	t.Helper()
	f := &fakeDiscordServer{
		t:        t,
		created:  make(chan MessageRequest, 4),
		edited:   make(chan MessageEdit, 4),
		callback: make(chan []byte, 8),
		wsReady:  make(chan struct{}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v10/gateway", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bot bot-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		wsURL := "ws://" + r.Host + "/gateway"
		_ = json.NewEncoder(w).Encode(map[string]any{"url": wsURL})
	})
	mux.HandleFunc("/api/v10/channels/chan/messages", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode([]any{})
			return
		}
		if r.Header.Get("Authorization") != "Bot bot-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req MessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		f.created <- req
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Message{ID: "m1", ChannelID: "chan"})
	})
	mux.HandleFunc("/api/v10/channels/chan/messages/m1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Authorization") != "Bot bot-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var edit MessageEdit
		if err := json.NewDecoder(r.Body).Decode(&edit); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		f.edited <- edit
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Message{ID: "m1", ChannelID: "chan"})
	})
	mux.HandleFunc("/api/v10/interactions/", func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		f.callback <- data
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/gateway", f.serveWS)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeDiscordServer) serveWS(w http.ResponseWriter, r *http.Request) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	key := r.Header.Get("Sec-WebSocket-Key")
	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)
	if err := writeServerText(conn, map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 41250}}); err != nil {
		_ = conn.Close()
		return
	}
	// Wait for Identify before dispatching READY.
	frame, err := readClientFrame(rw.Reader)
	if err != nil {
		_ = conn.Close()
		return
	}
	var identify struct {
		Op int `json:"op"`
		D  struct {
			Token string `json:"token"`
		} `json:"d"`
	}
	if err := json.Unmarshal(frame, &identify); err != nil || identify.Op != 2 || identify.D.Token != "bot-token" {
		_ = conn.Close()
		return
	}
	if err := writeServerText(conn, map[string]any{
		"op": 0, "s": 1, "t": "READY",
		"d": map[string]any{"session_id": "sess-1", "resume_gateway_url": "ws://" + r.Host + "/gateway"},
	}); err != nil {
		_ = conn.Close()
		return
	}
	f.wsMu.Lock()
	f.ws = conn
	f.wsMu.Unlock()
	close(f.wsReady)

	for {
		frame, err := readClientFrame(rw.Reader)
		if err != nil {
			return
		}
		var env struct {
			Op int `json:"op"`
		}
		_ = json.Unmarshal(frame, &env)
		if env.Op == gatewayOpHeartbeat {
			_ = writeServerText(conn, map[string]any{"op": gatewayOpHeartbeatAck})
		}
		if env.Op == 8 {
			_ = conn.Close()
			return
		}
	}
}

func readClientFrame(r *bufio.Reader) ([]byte, error) {
	var head [2]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	opcode := head[0] & 0x0f
	masked := head[1]&0x80 != 0
	length := int64(head[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return nil, err
		}
		length = int64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return nil, err
		}
		length = int64(binary.BigEndian.Uint64(ext[:]))
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return nil, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	if opcode == 0x8 {
		return nil, io.EOF
	}
	if opcode == 0x9 || opcode == 0xA {
		return readClientFrame(r)
	}
	return payload, nil
}

func writeServerText(conn net.Conn, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	header := []byte{0x81}
	switch {
	case len(data) <= 125:
		header = append(header, byte(len(data)))
	case len(data) <= 65535:
		header = append(header, 126, byte(len(data)>>8), byte(len(data)))
	default:
		header = append(header, 127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(len(data)))
		header = append(header, ext[:]...)
	}
	_, err = conn.Write(append(header, data...))
	return err
}

func (f *fakeDiscordServer) sendEvent(t string, d any) {
	f.wsMu.Lock()
	conn := f.ws
	f.wsMu.Unlock()
	if conn == nil {
		f.t.Fatal("gateway not connected")
	}
	if err := writeServerText(conn, map[string]any{"op": 0, "s": 2, "t": t, "d": d}); err != nil {
		f.t.Fatalf("send gateway event: %v", err)
	}
}

func interactionPayload(typ int, customID, requestID string, components []map[string]any) map[string]any {
	data := map[string]any{"custom_id": customID}
	if typ == 5 {
		data = map[string]any{"custom_id": customID, "components": components}
	}
	return map[string]any{
		"id": "inter-1", "application_id": "app-1", "type": typ, "token": "itok",
		"channel_id": "chan",
		"member":     map[string]any{"user": map[string]any{"id": "u1"}},
		"data":       data,
		"message":    map[string]any{"id": "m1", "channel_id": "chan"},
	}
}

func waitCh[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for value")
		var zero T
		return zero
	}
}

// waitMessagePublished blocks until the service has stored the message ID
// returned by CreateMessage. Sending an interaction before that point races
// with publish and the request is rejected as foreign.
func waitMessagePublished(t *testing.T, svc *Service, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		svc.mu.Lock()
		st := svc.states[id]
		ready := st != nil && st.messageID != ""
		svc.mu.Unlock()
		if ready {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("message for request %s was not published", id)
		}
		time.Sleep(time.Millisecond)
	}
}

func callbackType(t *testing.T, raw []byte) int {
	t.Helper()
	var v struct {
		Type int `json:"type"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode callback %q: %v", raw, err)
	}
	return v.Type
}

func TestDiscordBotApprovalAndModalFlow(t *testing.T) {
	fake := newFakeDiscordServer(t)
	client, err := NewClient(fake.srv.URL, "bot-token")
	if err != nil {
		t.Fatal(err)
	}
	var svc *Service
	queue := approval.New(approval.Options{
		ApprovalTimeout: 10 * time.Second,
		OnNewPending:    func(e approval.Entry) { svc.OnPending(e) },
		OnResolved:      func(e approval.Entry, res approval.Resolution) { svc.OnResolved(e, res) },
	})
	defer queue.Shutdown()
	svc = NewService(client, "chan", queue, []string{"u1"}, nil, log.New(io.Discard, "", 0))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.Start(ctx)
	defer svc.Close()
	select {
	case <-fake.wsReady:
	case <-time.After(5 * time.Second):
		t.Fatal("gateway did not connect")
	}

	// Approve flow: the bot posts a card, receives INTERACTION_CREATE over the
	// Gateway, acknowledges it, and edits the card to the resolved state.
	approved, err := queue.Submit(approval.Request{
		Action: "issue.create", ActionLabel: "Issue を作成", Provider: "github", ProviderLabel: "GitHub", Repository: "o/r",
		Fields: []approval.Field{{Name: "タイトル", Value: "hello"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	created := waitCh(t, fake.created)
	waitMessagePublished(t, svc, approved.ID)
	if len(created.Embeds) != 1 || len(created.Components) != 1 || len(created.Components[0].Components) != 3 {
		t.Fatalf("created card = %+v", created)
	}
	labels := make([]string, 0, 3)
	for _, c := range created.Components[0].Components {
		labels = append(labels, c.Label)
	}
	if strings.Join(labels, ",") != "承認,拒否,質問" {
		t.Fatalf("button labels = %v", labels)
	}
	fake.sendEvent("INTERACTION_CREATE", interactionPayload(3, customID("approve", approved.ID), approved.ID, nil))
	res := queue.Wait(context.Background(), approved)
	if res.Kind != approval.KindApproved || res.ActorID != "u1" {
		t.Fatalf("approval resolution = %+v", res)
	}
	edit := waitCh(t, fake.edited)
	if len(edit.Components) != 0 || len(edit.Embeds) != 1 || edit.Embeds[0].Color != embedColorApproved {
		t.Fatalf("approved edit = %+v", edit)
	}
	if cb := waitCh(t, fake.callback); callbackType(t, cb) != ResponseDeferredUpdateMessage {
		t.Fatalf("approve callback = %s", cb)
	}

	// Question flow: button opens a modal (callback type 9), modal submit
	// returns the question text to the waiting tool and updates the card.
	question, err := queue.Submit(approval.Request{
		Action: "issue.update", ActionLabel: "Issue / PR を更新", Provider: "github", ProviderLabel: "GitHub", Repository: "o/r",
		Fields: []approval.Field{{Name: "タイトル", Value: "q"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = waitCh(t, fake.created)
	waitMessagePublished(t, svc, question.ID)
	fake.sendEvent("INTERACTION_CREATE", interactionPayload(3, customID("question", question.ID), question.ID, nil))
	if cb := waitCh(t, fake.callback); callbackType(t, cb) != ResponseModal {
		t.Fatalf("question callback = %s", cb)
	}
	modalSubmit := interactionPayload(5, customID("modal", question.ID), question.ID, []map[string]any{{
		"type": ComponentActionRow,
		"components": []map[string]any{{
			"type": ComponentTextInput, "custom_id": "question", "value": "再現手順を追記してください",
		}},
	}})
	fake.sendEvent("INTERACTION_CREATE", modalSubmit)
	res = queue.Wait(context.Background(), question)
	if res.Kind != approval.KindQuestion || res.Question != "再現手順を追記してください" || res.ActorID != "u1" {
		t.Fatalf("question resolution = %+v", res)
	}
	edit = waitCh(t, fake.edited)
	if edit.Embeds[0].Color != embedColorQuestion || !strings.Contains(edit.Embeds[0].Title, "質問済み") {
		t.Fatalf("question edit = %+v", edit.Embeds[0])
	}
	if cb := waitCh(t, fake.callback); callbackType(t, cb) != ResponseDeferredUpdateMessage {
		t.Fatalf("modal callback = %s", cb)
	}
}
