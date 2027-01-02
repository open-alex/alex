package hub

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

type mockFeishuCall struct {
	Method string
	Path   string
	Query  string
	Body   string
	Known  bool   // sent before under this number, so it does not show again
	App    string // whose message it is
}

type mockFeishuOpenAPI struct {
	srv    *httptest.Server
	mu     sync.Mutex
	calls  []mockFeishuCall
	msgSeq int64
	rxSeq  int64

	cardSeq int64
	cards   map[string]any // what each CardKit card says now

	cardKitCreateCode int
	imageFail         bool
	createFail        bool
	refuseText        string // cards that say this are turned down for their content
	loseAnswers       bool   // takes messages in, then the connection breaks
	botInfoFail       bool
	byID              map[string]map[string]any // single messages that can be looked up
	replyErrByMsgID   map[string]int
	cardUpdateCode    int // what changing a CardKit card gets instead of success
	replyFail429Once  map[string]bool
	reply429Fired     map[string]bool
	sentByUUID        map[string]string
	onSendInteractive func(msgID string)
	cardSeqs          []int
	elementSeqs       []int
	listMessagesItems []map[string]any
	keeps             func() time.Time // if set, the replies are in that list, sent at this time
	topicRoot         string           // all in a topic, which begins with this message
	noList            bool             // it may not read the chat
	inbox             []string         // new messages that arrived, whether or not Alex knows
	groups            []map[string]any // what the bot sees under im/v1/chats
	createFailures    int              // refuse this many direct messages first
	resources         map[string]mockResource
	resourceStatus    int           // answer to downloading an attachment
	picture           []byte        // or the picture there is
	slow              string        // paths that end like this are answered only after a while
	until             chan struct{} // or, if it is set, once it is closed
	uploaded          []mockUpload  // pictures and files it took in, but for the spinner
	uploadCode        int           // what taking one in gets instead of success
}

type mockUpload struct{ Key, Kind, Name, Data string }

// takesIn reads a picture or a file that is uploaded, the way the real one does.
func (m *mockFeishuOpenAPI) takesIn(r *http.Request, raw []byte) (key string, code int) {
	form := &http.Request{Method: r.Method, Header: r.Header, Body: io.NopCloser(bytes.NewReader(raw))}
	if form.ParseMultipartForm(64<<20) != nil {
		return "", 234001
	}
	defer func() { _ = form.MultipartForm.RemoveAll() }()
	up, most := mockUpload{Kind: form.FormValue("image_type"), Name: form.FormValue("file_name")}, 10<<20
	field := "image"
	if strings.HasSuffix(r.URL.Path, "/files") {
		field, up.Kind, most = "file", form.FormValue("file_type"), 30<<20
	}
	f, _, err := form.FormFile(field)
	if err != nil || up.Kind == "" {
		return "", 234001
	}
	data, _ := io.ReadAll(f)
	up.Data = string(data)
	spinner, _ := feishu.GenerateSpinnerGIF()
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case bytes.Equal(data, spinner) && m.imageFail:
		return "", 99991672
	case bytes.Equal(data, spinner):
		return "img_spinner_key", 0
	case m.uploadCode != 0:
		return "", m.uploadCode
	case len(data) == 0:
		return "", 234010
	case len(data) > most:
		return "", 234006
	case field == "image" && !strings.HasPrefix(http.DetectContentType(data), "image/"):
		return "", 234011
	}
	up.Key = fmt.Sprintf("%s_v3_%d", map[string]string{"image": "img", "file": "file"}[field], len(m.uploaded)+1)
	m.uploaded = append(m.uploaded, up)
	return up.Key, 0
}

// uploads has it answer them with a code from now on.
func (m *mockFeishuOpenAPI) uploads(code int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.uploadCode = code
}

func (m *mockFeishuOpenAPI) took() []mockUpload {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.uploaded)
}

var (
	mockCodeRe  = regexp.MustCompile("(?s)```.*?```|`[^`]*`")
	mockImageRe = regexp.MustCompile(`!\[[^\]]*\]\(([^)]*)\)`)
)

// refuses mimics Feishu, which turns down a whole card for one picture it does not host.
func (m *mockFeishuOpenAPI) refuses(body string) bool {
	m.mu.Lock()
	word := m.refuseText
	m.mu.Unlock()
	var req struct {
		Content, Data string
		Card          struct{ Data string }
	}
	_ = json.Unmarshal([]byte(body), &req)
	var texts func(v any) bool
	texts = func(v any) bool {
		switch v := v.(type) {
		case map[string]any:
			for key, inner := range v {
				if text, ok := inner.(string); ok && key == "content" && v["tag"] == "markdown" {
					for _, img := range mockImageRe.FindAllStringSubmatch(mockCodeRe.ReplaceAllString(text, ""), -1) {
						if !strings.HasPrefix(img[1], "img_") || strings.Contains(img[1], ".") {
							return true
						}
					}
				}
				if texts(inner) {
					return true
				}
			}
		case []any:
			return slices.ContainsFunc(v, texts)
		case string:
			return word != "" && strings.Contains(v, word)
		}
		return false
	}
	var card any
	_ = json.Unmarshal([]byte(cmp.Or(req.Content, req.Data, req.Card.Data)), &card)
	return texts(card)
}

// cardIn is the card that a request makes or replaces one with.
func cardIn(body []byte) (card any) {
	var req struct {
		Data string
		Card struct{ Data string }
	}
	_ = json.Unmarshal(body, &req)
	_ = json.Unmarshal([]byte(cmp.Or(req.Data, req.Card.Data)), &card)
	return card
}

// rewrite gives one element of a card another text.
func rewrite(card any, element, text string) {
	switch v := card.(type) {
	case []any:
		for _, item := range v {
			rewrite(item, element, text)
		}
	case map[string]any:
		if v["element_id"] == element {
			v["content"] = text
		}
		for _, item := range v {
			rewrite(item, element, text)
		}
	}
}

func newMockFeishuOpenAPI(t *testing.T) *mockFeishuOpenAPI {
	t.Helper()
	m := &mockFeishuOpenAPI{
		replyErrByMsgID:  make(map[string]int),
		replyFail429Once: make(map[string]bool),
		reply429Fired:    make(map[string]bool),
		sentByUUID:       make(map[string]string),
		cards:            make(map[string]any),
	}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodyStr := string(raw)
		m.mu.Lock()
		m.calls = append(m.calls, mockFeishuCall{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Body:   bodyStr,
			App:    strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer t_"),
		})
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/reactions") {
			m.rxSeq++ // counted along with the calls, see mark
		}
		reaction, call := m.rxSeq, len(m.calls)-1
		resource, hasResource := m.resources[r.URL.Path]
		slow, until := m.slow != "" && strings.HasSuffix(r.URL.Path, m.slow), m.until
		m.mu.Unlock()
		if slow && until != nil {
			<-until
		} else if slow {
			time.Sleep(200 * time.Millisecond)
		}

		w.Header().Set("Content-Type", "application/json")
		if isMsg := strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages") || strings.HasPrefix(r.URL.Path, "/open-apis/cardkit/v1/cards"); isMsg && m.refuses(bodyStr) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":230099,"msg":"Failed to create card content, ext=ErrCode: 200570; ErrMsg: create card failed"}`))
			return
		}
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			var in struct {
				App string `json:"app_id"`
			}
			_ = json.Unmarshal(raw, &in)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok", "tenant_access_token": "t_" + in.App, "expire": 7200})

		case r.URL.Path == "/open-apis/bot/v3/info" && m.botInfoFail:
			w.WriteHeader(http.StatusBadGateway)

		case r.URL.Path == "/open-apis/bot/v3/info":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","bot":{"app_name":"Alex Mock","open_id":"ou_bot_1"}}`))

		case r.URL.Path == "/open-apis/im/v1/images" || r.URL.Path == "/open-apis/im/v1/files":
			key, code := m.takesIn(r, raw)
			_, _ = fmt.Fprintf(w, `{"code":%d,"msg":"","data":{"%s_key":%q}}`, code, strings.TrimSuffix(path.Base(r.URL.Path), "s"), key)

		case r.URL.Path == "/open-apis/cardkit/v1/cards" && r.Method == http.MethodPost:
			if m.cardKitCreateCode != 0 {
				_, _ = fmt.Fprintf(w, `{"code":%d,"msg":"cardkit disabled"}`, m.cardKitCreateCode)
				return
			}
			id := fmt.Sprintf("card_ck_%d", atomic.AddInt64(&m.cardSeq, 1))
			m.mu.Lock()
			m.cards[id] = cardIn(raw)
			m.mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"code":0,"msg":"ok","data":{"card_id":%q}}`, id)

		case strings.HasPrefix(r.URL.Path, "/open-apis/cardkit/v1/cards/") && strings.Contains(r.URL.Path, "/elements/") && strings.HasSuffix(r.URL.Path, "/content"):
			var req struct {
				Sequence int    `json:"sequence"`
				Content  string `json:"content"`
			}
			_ = json.Unmarshal(raw, &req)
			card, element, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/open-apis/cardkit/v1/cards/"), "/elements/")
			m.mu.Lock()
			m.elementSeqs = append(m.elementSeqs, req.Sequence)
			rewrite(m.cards[card], strings.TrimSuffix(element, "/content"), req.Content)
			m.mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))

		case strings.HasPrefix(r.URL.Path, "/open-apis/cardkit/v1/cards/") && r.Method == http.MethodPut:
			var req struct {
				Sequence int `json:"sequence"`
			}
			_ = json.Unmarshal(raw, &req)
			m.mu.Lock()
			m.cardSeqs = append(m.cardSeqs, req.Sequence)
			code := m.cardUpdateCode
			if code == 0 {
				m.cards[path.Base(r.URL.Path)] = cardIn(raw)
			}
			m.mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"code":%d,"msg":"","data":{}}`, code)

		case r.URL.Path == "/open-apis/im/v1/messages" && r.Method == http.MethodGet && m.noList:
			_, _ = w.Write([]byte(`{"code":230027,"msg":"Lack of necessary permissions"}`))

		case r.URL.Path == "/open-apis/im/v1/messages" && r.Method == http.MethodGet:
			m.mu.Lock()
			items := append([]map[string]any(nil), m.listMessagesItems...)
			m.mu.Unlock()
			respBytes, _ := json.Marshal(map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"items": items}})
			_, _ = w.Write(respBytes)

		case r.Method == http.MethodGet && m.lookUp(path.Base(r.URL.Path)) != nil:
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"items": []any{m.lookUp(path.Base(r.URL.Path))}}})

		case strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/") && strings.HasSuffix(r.URL.Path, "/reply"):
			parts := strings.Split(r.URL.Path, "/")
			targetID := parts[len(parts)-2]
			var reqBody struct {
				UUID string `json:"uuid"`
			}
			_ = json.Unmarshal(raw, &reqBody)
			if len(reqBody.UUID) > 50 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, `{"code":99992402,"msg":"uuid length %d exceeds 50"}`, len(reqBody.UUID))
				return
			}
			m.mu.Lock()
			fail429 := m.replyFail429Once[targetID] && !m.reply429Fired[targetID]
			if fail429 {
				m.reply429Fired[targetID] = true
			}
			code := m.replyErrByMsgID[targetID]
			hook := m.onSendInteractive
			existingID := ""
			if reqBody.UUID != "" && code == 0 && !fail429 {
				existingID = m.sentByUUID[reqBody.UUID]
			}
			if call < len(m.calls) && m.calls[call].Body == bodyStr { // a test may have cleared them since
				m.calls[call].Known = existingID != ""
			}
			m.mu.Unlock()
			if fail429 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"code":99991400,"msg":"rate limited"}`))
				return
			}
			if code != 0 {
				_, _ = fmt.Fprintf(w, `{"code":%d,"msg":"rejected"}`, code)
				return
			}
			if existingID != "" {
				// Simulate Feishu 1-hour uuid idempotency returning the old message_id.
				_, _ = fmt.Fprintf(w, `{"code":0,"msg":"ok","data":{"message_id":%q}}`, existingID)
				return
			}
			id := fmt.Sprintf("om_srv_%d", atomic.AddInt64(&m.msgSeq, 1))
			if reqBody.UUID != "" {
				m.mu.Lock()
				m.sentByUUID[reqBody.UUID] = id
				m.mu.Unlock()
			}
			m.keep(id, targetID)
			if hook != nil && strings.Contains(bodyStr, `"interactive"`) {
				hook(id)
			}
			_, _ = fmt.Fprintf(w, `{"code":0,"msg":"ok","data":{"message_id":%q}}`, id)

		case hasResource:
			w.Header().Set("Content-Type", resource.contentType)
			_, _ = w.Write(resource.body)

		case strings.Contains(r.URL.Path, "/resources/") && m.resourceStatus != 0:
			w.Header().Set("Content-Type", "image/png")
			w.WriteHeader(m.resourceStatus)
			_, _ = io.WriteString(w, "\x89PNG "+r.URL.Path)

		case strings.Contains(r.URL.Path, "/resources/") && m.picture != nil:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(m.picture)

		case r.URL.Path == "/open-apis/im/v1/chats":
			respBytes, _ := json.Marshal(map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"items": m.groups}})
			_, _ = w.Write(respBytes)

		case r.URL.Path == "/open-apis/im/v1/messages" && r.Method == http.MethodPost:
			var reqBody struct {
				UUID string `json:"uuid"`
			}
			_ = json.Unmarshal(raw, &reqBody)
			m.mu.Lock()
			refuse := m.createFailures > 0
			if refuse {
				m.createFailures--
			}
			m.mu.Unlock()
			if refuse {
				_, _ = w.Write([]byte(`{"code":230013,"msg":"bot not available to this user"}`))
				return
			}
			if len(reqBody.UUID) > 50 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, `{"code":99992402,"msg":"uuid length %d exceeds 50"}`, len(reqBody.UUID))
				return
			}
			m.mu.Lock()
			if m.createFail {
				m.mu.Unlock()
				_, _ = w.Write([]byte(`{"code":230013,"msg":"bot has no availability to this user"}`))
				return
			}
			if reqBody.UUID != "" {
				if existingID := m.sentByUUID[reqBody.UUID]; existingID != "" {
					lose := m.loseAnswers
					m.mu.Unlock()
					if lose {
						panic(http.ErrAbortHandler)
					}
					_, _ = fmt.Fprintf(w, `{"code":0,"msg":"ok","data":{"message_id":%q}}`, existingID)
					return
				}
			}
			m.mu.Unlock()
			id := fmt.Sprintf("om_crt_%d", atomic.AddInt64(&m.msgSeq, 1))
			m.mu.Lock()
			if reqBody.UUID != "" {
				m.sentByUUID[reqBody.UUID] = id
			}
			m.inbox = append(m.inbox, bodyStr)
			lose, hook := m.loseAnswers, m.onSendInteractive
			m.mu.Unlock()
			if hook != nil && strings.Contains(bodyStr, `"interactive"`) {
				hook(id)
			}
			if lose {
				panic(http.ErrAbortHandler)
			}
			_, _ = fmt.Fprintf(w, `{"code":0,"msg":"ok","data":{"message_id":%q}}`, id)

		case strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/") && r.Method == http.MethodPatch:
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))

		case strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/") && strings.HasSuffix(r.URL.Path, "/reactions") && r.Method == http.MethodPost:
			_, _ = fmt.Fprintf(w, `{"code":0,"msg":"ok","data":{"reaction_id":"rx_%d"}}`, reaction)

		case strings.Contains(r.URL.Path, "/reactions/") && r.Method == http.MethodDelete:
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))

		default:
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockFeishuOpenAPI) keep(id, parent string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.keeps == nil {
		return
	}
	m.listMessagesItems = append([]map[string]any{{"message_id": id, "parent_id": cmp.Or(m.topicRoot, parent), "create_time": fmt.Sprint(m.keeps().UnixMilli()),
		"sender": map[string]any{"id": "cli_test"}, "body": map[string]any{"content": "{}"}}}, m.listMessagesItems...)
}

func (m *mockFeishuOpenAPI) lookUp(id string) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byID[id]
}

func (m *mockFeishuOpenAPI) snapshotCalls() []mockFeishuCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]mockFeishuCall, len(m.calls))
	copy(out, m.calls)
	return out
}

func (m *mockFeishuOpenAPI) countPathContains(sub string, method string) int {
	n := 0
	for _, c := range m.snapshotCalls() {
		if (method == "" || c.Method == method) && strings.Contains(c.Path, sub) {
			n++
		}
	}
	return n
}

func waitForCondition(t *testing.T, timeout time.Duration, fn func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(patient(timeout))
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", msg)
}

// openFeishuGroup is what the owner's switch on the channel page saves.
func openFeishuGroup(t *testing.T, h *Hub, chatID string) {
	t.Helper()
	cfg := h.GetFeishuConfig(t.Context())
	cfg.AllowedChatIDs = append(cfg.AllowedChatIDs, chatID)
	if _, err := h.UpdateFeishuConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
}

func setupFeishuLiveHub(t *testing.T, mock *mockFeishuOpenAPI, showProcess bool) (*Hub, *feishu.OpenLarkClient) {
	t.Helper()
	return setupFeishuHubWithDispatch(t, mock, showProcess, nil)
}

// handleFeishuCardAction is a tap on a card of the main bot.
func (h *Hub) handleFeishuCardAction(ctx context.Context, event *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
	return h.handleFeishuCardActionWithBudget(ctx, nil, event, feishu.DefaultCardActionSyncBudget)
}

func setupFeishuHubWithDispatch(t *testing.T, mock *mockFeishuOpenAPI, showProcess bool, dispatch chan<- protocol.DispatchCommandParams) (*Hub, *feishu.OpenLarkClient) {
	t.Helper()
	ctx := context.Background()
	h := newTestHub(t)

	// Start a tiny loopback WS sink so h.nodes has a real attached online node.
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		c.SetReadLimit(protocol.MaxWSFrameBytes)
		defer func() { _ = c.CloseNow() }()
		for {
			_, raw, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var msg protocol.WireMessage
			known := json.Unmarshal(raw, &msg) == nil
			var answer any
			if known && msg.Method == protocol.MethodSteerTurn { // the page waits for this
				answer = map[string]bool{"ok": true}
			} else if known && msg.Method == protocol.MethodNodeRefreshCatalog { // nothing has changed
				as, _ := h.store.GetNode(r.Context(), "nod_test")
				answer = protocol.RefreshCatalogResult{Harnesses: as.Harnesses}
			} else if known && msg.Method == protocol.MethodTurnFile { // it has none
				answer = protocol.TurnFileResult{}
			} else if known && msg.Method == protocol.MethodFindCommit { // it is wherever one looks
				var q protocol.CommitQuery
				_ = json.Unmarshal(msg.Params, &q)
				answer = protocol.CommitPlace{Repository: q.Dirs[0]}
			}
			say := func(ctx context.Context, answer any) {
				result, _ := json.Marshal(answer)
				reply, _ := json.Marshal(protocol.WireMessage{JSONRPC: "2.0", ID: msg.ID, Result: result})
				_ = c.Write(ctx, websocket.MessageText, reply)
			}
			if answer != nil {
				say(r.Context(), answer)
			}
			if known && msg.Method == protocol.MethodAnswerOutsider {
				var q protocol.OutsiderParams
				_ = json.Unmarshal(msg.Params, &q)
				go func(ctx context.Context) {
					asideOf(h).hears(q)
					say(ctx, repeats(q))
				}(r.Context())
			}
			if dispatch != nil {
				if known && msg.Method == protocol.MethodDispatchCommand {
					var cmd protocol.DispatchCommandParams
					if json.Unmarshal(msg.Params, &cmd) == nil {
						select {
						case dispatch <- cmd:
						case <-r.Context().Done():
							return
						}
					}
				}
			}
		}
	}))
	t.Cleanup(wsSrv.Close)
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	wsConn, wsResp, err := websocket.Dial(ctx, wsURL, nil)
	if wsResp != nil && wsResp.Body != nil {
		_ = wsResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial ws sink: %v", err)
	}
	t.Cleanup(func() { _ = wsConn.CloseNow() })

	if err := h.store.UpsertNode(ctx, domain.Node{
		ID:        "nod_test",
		Name:      "TestNode",
		Status:    domain.NodeOnline,
		Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCodex, Status: "ready", Capabilities: map[string]any{"asks": true}}},
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	device := &nodeConn{nodeID: "nod_test", conn: wsConn, outsiders: true}
	h.nodes.attachConn("nod_test", device)
	go func() {
		for {
			_, raw, err := wsConn.Read(ctx)
			if err != nil {
				return
			}
			var msg protocol.WireMessage
			if json.Unmarshal(raw, &msg) == nil {
				h.nodes.handleMessage(ctx, device, "nod_test", msg)
			}
		}
	}()

	sp := showProcess
	_, err = h.SaveFeishuConfigWithSecret(ctx, domain.FeishuConfig{
		Enabled:       true,
		Mode:          "ws",
		Brand:         "feishu",
		AppID:         "cli_test",
		OwnerOpenID:   "ou_owner",
		DefaultTier:   "workhorse",
		ShowProcess:   &sp,
		ContextWindow: 0,
	}, "sec_test", false)
	if err != nil {
		t.Fatalf("SaveFeishuConfigWithSecret: %v", err)
	}
	cli := feishu.NewOpenLarkClientWithBaseURL("feishu", "cli_test", "sec_test", mock.srv.URL)
	cli.SetWebBaseURL("https://alex.example.com")
	h.SetFeishuClient(cli)
	h.publicHubURL = "https://alex.example.com"
	h.feishuLive.patience = 0
	return h, cli
}

func TestFeishuLiveCardKitLifecycleAndNoDoubleSend(t *testing.T) {
	ctx := context.Background()
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, true)
	defer h.StopFeishu(ctx)

	res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{
		MessageID: "om_origin_ck",
		ChatID:    "oc_chat_1",
		ChatType:  "p2p",
		SenderID:  "ou_owner",
		MsgType:   "text",
		Text:      "检查一下构建",
		IsMention: true,
	})
	if err != nil {
		t.Fatalf("HandleFeishuInbound: %v", err)
	}

	// Wait for CardKit create + ref reply + OnIt reaction.
	waitForCondition(t, 3*time.Second, func() bool {
		return mock.countPathContains("/cardkit/v1/cards", http.MethodPost) == 1 &&
			mock.countPathContains("/om_origin_ck/reply", http.MethodPost) == 1 &&
			mock.countPathContains("/reactions", http.MethodPost) >= 1
	}, "initial CardKit open")

	// Stream pure delta -> fast path CardElement.Content.
	deltaPayload, _ := json.Marshal(map[string]string{"text": "正在分析构建日志"})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventAssistantDelta, Payload: deltaPayload})
	waitForCondition(t, 3*time.Second, func() bool {
		return mock.countPathContains("/elements/final_output/content", "") >= 1
	}, "CardKit streaming fast-path")

	// Tool started -> immediate full Card.Update.
	wholeCard := func(c mockFeishuCall) bool {
		return c.Method == http.MethodPut && strings.HasSuffix(c.Path, "/cardkit/v1/cards/card_ck_1")
	}
	toolPayload, _ := json.Marshal(map[string]any{"id": "trn_1", "tool": "mcp__alex__alex_read_file_scoped", "target": "README.md", "kind": "file"})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventToolStarted, Payload: toolPayload})
	waitForCondition(t, 3*time.Second, func() bool {
		return slices.ContainsFunc(mock.snapshotCalls(), wholeCard) // the text above goes to one element of it
	}, "tool full card update")

	// Final message + completed -> outbox marked sent, trace_overview collapsed, DONE reaction, streaming_mode false.
	msgPayload, _ := json.Marshal(map[string]string{"text": "构建全部通过。"})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventAssistantMessage, Payload: msgPayload})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage(`{}`)})

	waitForCondition(t, 3*time.Second, func() bool {
		sent, _ := h.store.ListOutbox(ctx, "sent")
		return len(sent) == 1
	}, "outbox marked sent")

	// Verify monotonic seq across element + card updates and zero mcp__alex__ leakage.
	mock.mu.Lock()
	elSeqs := append([]int(nil), mock.elementSeqs...)
	ckSeqs := append([]int(nil), mock.cardSeqs...)
	mock.mu.Unlock()
	if len(elSeqs) == 0 || len(ckSeqs) < 2 {
		t.Fatalf("expected element fast-path and >=2 full card updates; el=%v ck=%v", elSeqs, ckSeqs)
	}
	allCalls := mock.snapshotCalls()
	var sawDoneReaction, sawFinalCollapsed, sawLeakedPrefix bool
	for _, c := range allCalls {
		if strings.Contains(c.Body, `"emoji_type":"DONE"`) {
			sawDoneReaction = true
		}
		if strings.Contains(c.Path, "/cardkit/v1/cards/card_ck_1") && c.Method == http.MethodPut {
			if wholeCard(c) && strings.Contains(c.Body, "构建全部通过。") && !strings.Contains(c.Body, `\"streaming_mode\":true`) {
				sawFinalCollapsed = true
			}
			if strings.Contains(c.Body, "mcp__alex__") {
				sawLeakedPrefix = true
			}
		}
	}
	if !sawDoneReaction {
		t.Fatal("expected DONE emoji reaction on completion")
	}
	if !sawFinalCollapsed {
		t.Fatal("expected final CardKit update without streaming_mode=true")
	}
	if sawLeakedPrefix {
		t.Fatal("raw mcp__alex__ prefix leaked into Feishu card payload")
	}

	// DrainOutboxOnce must send zero duplicate messages.
	beforeReplies := mock.countPathContains("/reply", http.MethodPost)
	stats, _ := h.DrainOutboxOnce(ctx)
	if stats.Sent != 0 || mock.countPathContains("/reply", http.MethodPost) != beforeReplies {
		t.Fatalf("expected zero duplicate sends from outbox drain; stats=%+v", stats)
	}
}

func TestFeishuLiveCardKitFallbackAndImageFallback(t *testing.T) {
	ctx := context.Background()
	mock := newMockFeishuOpenAPI(t)
	mock.cardKitCreateCode = 99991672
	mock.imageFail = true
	h, _ := setupFeishuLiveHub(t, mock, true)
	defer h.StopFeishu(ctx)

	res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{
		MessageID: "om_origin_fb",
		ChatID:    "oc_chat_fb",
		ChatType:  "p2p",
		SenderID:  "ou_owner",
		MsgType:   "text",
		Text:      "回退测试",
	})
	if err != nil {
		t.Fatalf("HandleFeishuInbound: %v", err)
	}

	waitForCondition(t, 3*time.Second, func() bool {
		return mock.countPathContains("/om_origin_fb/reply", http.MethodPost) == 1
	}, "fallback IM interactive reply")

	// Tool event triggers IM PatchCard instead of CardKit Update.
	toolPayload, _ := json.Marshal(map[string]any{"id": "trn_fb", "tool": "commandExecution", "target": "ls", "kind": "command"})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventToolStarted, Payload: toolPayload})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventAssistantMessage, Payload: json.RawMessage(`{"text":"已完成回退测试"}`)})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage(`{}`)})

	waitForCondition(t, 3*time.Second, func() bool {
		return mock.countPathContains("/im/v1/messages/om_srv_", http.MethodPatch) >= 1
	}, "fallback PATCH updates")

	var sawLoadingOutlined bool
	for _, c := range mock.snapshotCalls() {
		if strings.Contains(c.Body, "loading_outlined") {
			sawLoadingOutlined = true
		}
	}
	if !sawLoadingOutlined {
		t.Fatal("expected fallback to standard_icon loading_outlined when /images upload fails")
	}
}

// With the process switched off, the mark on the message is all there is while the
// work goes on, however long that takes. Then one message says how it ended, and
// nothing of the way there. What the owner has to do himself still comes at once.
func TestFeishuQuietModeSaysOnlyHowItEnded(t *testing.T) {
	const answer = "最慢的是 internal/hub。"
	for name, tc := range map[string]struct {
		end        func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams)
		says, mark string
	}{
		"做完": {func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.answers(cmd, answer)
		}, answer, "DONE"},
		"没做完": {func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.fails(cmd, domain.ErrProtocol, "它自己停了")
		}, "没做完", "ERROR"},
		"写了一半没做完": {func(_ *testing.T, _ *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.says(cmd, "2", "最慢的是")
			mac.fails(cmd, domain.ErrProtocol, "它自己停了")
		}, "最慢的是", "ERROR"},
		"在网页上停下": {func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mustStop(t, h, cmd.ThreadID, "正在停止")
			mac.killed(cmd)
		}, "已停止。", ""},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(name+map[bool]string{true: "，中间重启过"}[restart], func(t *testing.T) {
				h, mac, mock, _ := ownerPhone(t)
				showProcess(t, h, false)
				h.feishuLive.tick = 20 * time.Millisecond
				tellFeishu(t, h, "om_a", "查一下哪个包的测试最慢")
				cmd := mac.dispatched(1)
				waitForCondition(t, 5*time.Second, func() bool { return keepsMark(t, h, "om_a") }, "the mark")
				mac.event(cmd.SessionID, protocol.EventActivityNote, ending(cmd, map[string]any{"kind": "thinking", "text": "先比较用时"}))
				mac.says(cmd, "1", "我先跑一遍。")
				mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": "toolu_1", "kind": "command", "tool": "Bash", "target": "go test ./..."}))
				if restart {
					h = rebootHub(t, h, mac, cmd.SessionID)
					h.StartOutboxWorker(t.Context())
					t.Cleanup(h.StopOutboxWorker)
				}
				h.SetClock(func() time.Time { return time.Now().Add(2 * time.Minute) })
				mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": "apr_1", "payload": `{"tool":"Bash","args":{"command":"make"}}`})
				waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "Alarm" && cardsUnder(mock, "om_a") == 1 }, "the request")
				if _, err := h.resolveApprovalWithSource(t.Context(), "apr_1", true, "owner", "web", "", false); err != nil {
					t.Fatal(err)
				}
				waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "OnIt" }, "the work to go on")
				mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": "toolu_1", "kind": "command", "tool": "Bash", "target": "go test ./...", "status": "ok"}))
				time.Sleep(200 * time.Millisecond) // several looks at the turn
				if n := cardsUnder(mock, "om_a"); n != 1 || mock.countPathContains("/cardkit/v1/cards", http.MethodPost) != 0 {
					t.Fatalf("%d cards while it works:\n%s", n, mock.under("om_a"))
				}
				tc.end(t, h, mac, cmd)
				waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == tc.mark && cardsUnder(mock, "om_a") > 1 }, "the end")
				cards, _ := mock.repliesTo("om_a")
				if len(cards) != 2 || mock.countPathContains("/cardkit/v1/cards", http.MethodPost) != 0 {
					t.Fatalf("%d cards:\n%s", len(cards), mock.under("om_a"))
				}
				said := cardWords(cards[1])
				if !strings.Contains(said, tc.says) {
					t.Errorf("no %q in\n%s", tc.says, said)
				}
				for _, way := range []string{"先比较用时", "我先跑一遍", "go test", "边做边说", "运行命令", "Claude"} {
					if strings.Contains(said, way) {
						t.Errorf("shows the process, %q:\n%s", way, said)
					}
				}
			})
		}
	}
}

func TestFeishuLiveChainAnchorRetry429AndPermGuard(t *testing.T) {
	ctx := context.Background()
	mock := newMockFeishuOpenAPI(t)
	mock.replyErrByMsgID["om_mid_bad"] = 230001 // deleted/invalid anchor -> fall back to origin
	mock.replyFail429Once["om_origin_chain"] = true
	cli := feishu.NewOpenLarkClientWithBaseURL("feishu", "cli_test", "sec_test", mock.srv.URL)

	target := feishu.ReplyTarget{
		ChatID:          "oc_chain",
		OriginMessageID: "om_origin_chain",
		ChainAnchorID:   "om_mid_bad",
		ChatType:        "p2p",
	}
	cards := feishu.BuildReplyCards(feishu.ReplyCardInput{Markdown: "接力成功", ChatType: "p2p"}, feishu.CardLinkOptions{})
	if _, err := cli.SendReplyCards(ctx, target, cards, "idem-chain-uuid"); err != nil {
		t.Fatalf("SendReplyCards: %v", err)
	}

	// Verify 429 retry reused exact same uuid.
	var uuids []string
	for _, c := range mock.snapshotCalls() {
		if strings.Contains(c.Path, "/om_origin_chain/reply") {
			var body map[string]any
			_ = json.Unmarshal([]byte(c.Body), &body)
			if u, _ := body["uuid"].(string); u != "" {
				uuids = append(uuids, u)
			}
		}
	}
	if len(uuids) != 2 || uuids[0] != "idem-chain-uuid:orig" || uuids[1] != "idem-chain-uuid:orig" {
		t.Fatalf("expected 429 retry to reuse identical origin uuid, got %v", uuids)
	}

	// Permission denied code 230002 must NEVER degrade to Create.
	countExactCreate := func() int {
		n := 0
		for _, c := range mock.snapshotCalls() {
			if c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" {
				n++
			}
		}
		return n
	}
	mock.mu.Lock()
	mock.replyErrByMsgID["om_perm_denied"] = 230002
	mock.mu.Unlock()
	beforeCreate := countExactCreate()
	_, err := cli.SendInteractiveCard(ctx, feishu.ReplyTarget{
		ChatID:          "oc_perm",
		OriginMessageID: "om_perm_denied",
		ChatType:        "group",
	}, cards[0], "idem-perm")
	if err == nil {
		t.Fatal("expected permission error from Reply")
	}
	if countExactCreate() != beforeCreate {
		t.Fatal("permission denied Reply MUST NOT degrade to Create")
	}
}

func TestFeishuLiveApprovalGateCardBidirectionalAndRace(t *testing.T) {
	ctx := context.Background()
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, true)
	defer h.StopFeishu(ctx)

	res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{
		MessageID: "om_origin_apr",
		ChatID:    "oc_chat_apr",
		ChatType:  "p2p",
		SenderID:  "ou_owner",
		MsgType:   "text",
		Text:      "执行敏感操作",
	})
	if err != nil {
		t.Fatalf("HandleFeishuInbound: %v", err)
	}
	waitForCondition(t, 3*time.Second, func() bool {
		return mock.countPathContains("/om_origin_apr/reply", http.MethodPost) >= 1
	}, "turn card opened")

	// Trigger approval request.
	aprPayload, _ := json.Marshal(map[string]any{
		"approval_id": "apr_live_1",
		"kind":        "tool_permission",
		"payload":     `{"command":"/bin/zsh -lc 'echo ok'","availableDecisions":["accept"]}`,
	})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventApprovalRequested, Payload: aprPayload})
	waitForCondition(t, 3*time.Second, func() bool {
		return mock.countPathContains("/reactions", http.MethodPost) >= 2 &&
			mock.countPathContains("/reply", http.MethodPost) >= 2
	}, "Alarm reaction and GateCard sent")

	// Non-owner click rejected with error toast.
	nonOwnerResp, err := h.handleFeishuCardAction(ctx, &callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_intruder"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": "approval_resolve", "approval_id": "apr_live_1", "decision": "approve"}},
		},
	})
	if err != nil || nonOwnerResp.Toast == nil || nonOwnerResp.Toast.Type != "error" {
		t.Fatalf("expected non-owner rejection toast, got %+v err=%v", nonOwnerResp, err)
	}

	// Owner approves via Feishu callback -> synchronous locked card returned, zero duplicate PATCH.
	ownerResp, err := h.handleFeishuCardAction(ctx, &callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_owner"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": "approval_resolve", "approval_id": "apr_live_1", "decision": "approve"}},
		},
	})
	if err != nil || ownerResp.Toast == nil || ownerResp.Toast.Type != "success" || ownerResp.Card == nil {
		t.Fatalf("expected synchronous approval lock card, got %+v err=%v", ownerResp, err)
	}
	time.Sleep(100 * time.Millisecond)
	if mock.countPathContains("/im/v1/messages/", http.MethodPatch) != 0 {
		t.Fatalf("expected zero duplicate PATCH after synchronous callback card update")
	}

	// Second approval tests Web resolve -> patches GateCard and restores OnIt reaction.
	apr2Payload, _ := json.Marshal(map[string]any{
		"approval_id": "apr_live_2",
		"kind":        "tool_permission",
		"payload":     `{"command":"ls -la"}`,
	})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventApprovalRequested, Payload: apr2Payload})
	waitForCondition(t, 3*time.Second, func() bool {
		h.feishuLive.mu.Lock()
		ref := h.feishuLive.approvals["apr_live_2"]
		h.feishuLive.mu.Unlock()
		if ref == nil {
			return false
		}
		ref.Mu.Lock()
		id := ref.MessageID
		ref.Mu.Unlock()
		return id != ""
	}, "second GateCard messageID recorded")

	if err := h.ResolveApproval(ctx, "apr_live_2", true, "owner_web", "looks safe"); err != nil {
		t.Fatalf("ResolveApproval web: %v", err)
	}
	waitForCondition(t, 3*time.Second, func() bool {
		return mock.countPathContains("/im/v1/messages/", http.MethodPatch) >= 1
	}, "web resolve patched Feishu GateCard")

	// Race test: Web resolves approval while SendInteractiveCard is still in flight.
	raceResolved := make(chan struct{})
	mock.mu.Lock()
	mock.onSendInteractive = func(_ string) {
		select {
		case <-raceResolved:
		default:
			close(raceResolved)
			go func() {
				_ = h.ResolveApproval(context.Background(), "apr_live_3", false, "owner_web", "denied mid-flight")
			}()
			time.Sleep(80 * time.Millisecond)
		}
	}
	mock.mu.Unlock()
	apr3Payload, _ := json.Marshal(map[string]any{
		"approval_id": "apr_live_3",
		"kind":        "tool_permission",
		"payload":     `{"command":"rm -rf /"}`,
	})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventApprovalRequested, Payload: apr3Payload})
	waitForCondition(t, 3*time.Second, func() bool {
		return mock.countPathContains("/im/v1/messages/", http.MethodPatch) >= 2
	}, "mid-flight approval race patched after send returned")
}

func TestFeishuLiveDeliveryFailureFallsBackToOutbox(t *testing.T) {
	ctx := context.Background()
	mock := newMockFeishuOpenAPI(t)
	mock.cardKitCreateCode = 99991672
	mock.replyErrByMsgID["om_origin_outbox"] = 230002 // fail initial reply (and perm denied prevents create fallback)
	h, _ := setupFeishuLiveHub(t, mock, false)
	defer h.StopFeishu(ctx)

	res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{
		MessageID: "om_origin_outbox",
		ChatID:    "oc_chat_ob",
		ChatType:  "p2p",
		SenderID:  "ou_owner",
		MsgType:   "text",
		Text:      "投递失败回退",
	})
	if err != nil {
		t.Fatalf("HandleFeishuInbound: %v", err)
	}
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventAssistantMessage, Payload: json.RawMessage(`{"text":"需要补发的内容"}`)})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage(`{}`)})

	waitForCondition(t, 3*time.Second, func() bool {
		pending, _ := h.store.ListOutbox(ctx, "pending")
		if len(pending) != 1 {
			return false
		}
		var pl OutboxPayload
		_ = json.Unmarshal([]byte(pending[0].PayloadJSON), &pl)
		return pl.Text == "需要补发的内容" && pl.ChatType == "p2p"
	}, "outbox populated with final text for retry")

	// Clear fault and drain outbox -> delivers rich card and marks sent.
	mock.mu.Lock()
	delete(mock.replyErrByMsgID, "om_origin_outbox")
	mock.mu.Unlock()

	stats, err := h.DrainOutboxOnce(ctx)
	if err != nil || stats.Sent != 1 {
		t.Fatalf("expected outbox retry to succeed with Sent=1, got stats=%+v err=%v", stats, err)
	}
}

func TestFeishuLiveSlowApprovalCallbackDoesNotCancelAsyncPatch(t *testing.T) {
	ctx := context.Background()
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, true)
	defer h.StopFeishu(ctx)

	res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{
		MessageID: "om_origin_slow",
		ChatID:    "oc_chat_slow",
		ChatType:  "p2p",
		SenderID:  "ou_owner",
		MsgType:   "text",
		Text:      "慢审批测试",
	})
	if err != nil {
		t.Fatalf("HandleFeishuInbound: %v", err)
	}
	waitForCondition(t, 3*time.Second, func() bool {
		return mock.countPathContains("/om_origin_slow/reply", http.MethodPost) >= 1
	}, "turn card opened")

	aprPayload, _ := json.Marshal(map[string]any{
		"approval_id": "apr_slow_1",
		"kind":        "tool_permission",
		"payload":     `{"command":"echo slow"}`,
	})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventApprovalRequested, Payload: aprPayload})
	waitForCondition(t, 3*time.Second, func() bool {
		h.feishuLive.mu.Lock()
		ref := h.feishuLive.approvals["apr_slow_1"]
		h.feishuLive.mu.Unlock()
		if ref == nil {
			return false
		}
		ref.Mu.Lock()
		id := ref.MessageID
		ref.Mu.Unlock()
		return id != ""
	}, "slow approval GateCard sent")

	// Block SendResolveApproval past the 20ms sync budget via nodeConn's write mutex.
	h.nodes.mu.RLock()
	nc := h.nodes.conns["nod_test"]
	h.nodes.mu.RUnlock()
	if nc == nil {
		t.Fatal("expected attached nod_test connection")
	}
	nc.wmu.Lock()
	resp, err := h.handleFeishuCardActionWithBudget(ctx, nil, &callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_owner"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": "approval_resolve", "approval_id": "apr_slow_1", "decision": "approve"}},
		},
	}, 20*time.Millisecond)
	if err != nil || resp == nil || resp.Toast == nil || resp.Toast.Type != "info" || !strings.Contains(resp.Toast.Content, "正在处理中") {
		nc.wmu.Unlock()
		t.Fatalf("expected async info toast when exceeding sync budget, got resp=%+v err=%v", resp, err)
	}
	// Hold well past sync budget to prove background goroutine was NOT cancelled at 20ms.
	time.Sleep(60 * time.Millisecond)
	nc.wmu.Unlock()

	waitForCondition(t, 3*time.Second, func() bool {
		return mock.countPathContains("/im/v1/messages/", http.MethodPatch) >= 1
	}, "async PatchCard completed after sync timeout")
}

func TestFeishuLiveDuplicateApprovalClickIdempotent(t *testing.T) {
	ctx := context.Background()
	mock := newMockFeishuOpenAPI(t)
	h, _ := setupFeishuLiveHub(t, mock, true)
	defer h.StopFeishu(ctx)

	res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{
		MessageID: "om_origin_dup",
		ChatID:    "oc_chat_dup",
		ChatType:  "p2p",
		SenderID:  "ou_owner",
		MsgType:   "text",
		Text:      "双击审批测试",
	})
	if err != nil {
		t.Fatalf("HandleFeishuInbound: %v", err)
	}
	aprPayload, _ := json.Marshal(map[string]any{
		"approval_id": "apr_dup_1",
		"kind":        "tool_permission",
		"payload":     `{"command":"echo dup"}`,
	})
	h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventApprovalRequested, Payload: aprPayload})
	waitForCondition(t, 3*time.Second, func() bool {
		_, err := h.lookupApproval(ctx, "apr_dup_1")
		return err == nil
	}, "approval created")

	ev := &callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_owner"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": "approval_resolve", "approval_id": "apr_dup_1", "decision": "approve"}},
		},
	}
	first, err := h.handleFeishuCardAction(ctx, ev)
	if err != nil || first.Toast == nil || first.Toast.Type != "success" || first.Card == nil {
		t.Fatalf("unexpected first click response: %+v err=%v", first, err)
	}

	// Second click (even with opposite decision) returns idempotent info toast and locked card.
	evDeny := &callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_owner"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": "approval_resolve", "approval_id": "apr_dup_1", "decision": "deny"}},
		},
	}
	second, err := h.handleFeishuCardAction(ctx, evDeny)
	if err != nil || second.Toast == nil || second.Toast.Type != "info" || second.Toast.Content != "该审批已处理" || second.Card == nil {
		t.Fatalf("expected idempotent info toast + locked card, got %+v err=%v", second, err)
	}
	cardJSON, _ := json.Marshal(second.Card.Data)
	if !strings.Contains(string(cardJSON), "已批准") {
		t.Fatalf("expected locked card to preserve original approved state, got %s", string(cardJSON))
	}
}

func TestFeishuAutoStartAndNoopEventHandlers(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	defer h.StopFeishu(ctx)

	// 1. Disabled by default -> quiet no-op.
	started, mode, err := h.AutoStartFeishu(ctx)
	if err != nil || started || mode != "ws" {
		t.Fatalf("expected disabled ws no-op, got started=%v mode=%q err=%v", started, mode, err)
	}

	// 2. Enabled ws without secret -> quiet no-op.
	if _, err := h.SaveFeishuConfigWithSecret(ctx, domain.FeishuConfig{
		Enabled: true,
		Mode:    "ws",
		Brand:   "feishu",
		AppID:   "cli_missing_secret",
	}, "", false); err != nil {
		t.Fatalf("save ws cfg: %v", err)
	}
	started, mode, err = h.AutoStartFeishu(ctx)
	if err != nil || started || mode != "ws" {
		t.Fatalf("expected missing-secret ws no-op, got started=%v mode=%q err=%v", started, mode, err)
	}

	// 3. Enabled http with BaseURL -> starts cleanly.
	if _, err := h.SaveFeishuConfigWithSecret(ctx, domain.FeishuConfig{
		Enabled: true,
		Mode:    "http",
		BaseURL: "http://127.0.0.1:19999",
	}, "", false); err != nil {
		t.Fatalf("save http cfg: %v", err)
	}
	started, mode, err = h.AutoStartFeishu(ctx)
	if err != nil || !started || mode != "http" {
		t.Fatalf("expected http auto-start, got started=%v mode=%q err=%v", started, mode, err)
	}
	if !h.FeishuStatus(ctx).Running {
		t.Fatal("expected FeishuStatus.Running=true after AutoStartFeishu")
	}
	h.StopFeishu(ctx)
	if h.FeishuStatus(ctx).Running {
		t.Fatal("expected FeishuStatus.Running=false after StopFeishu")
	}

	// 4. All 4 no-op WS event types are registered on buildOpenLarkEventDispatcher (no "not found handler" error).
	d := h.buildOpenLarkEventDispatcher(domain.FeishuConfig{Brand: "feishu"}, "ou_bot_1")
	for _, evType := range []string{
		"im.message.reaction.created_v1",
		"im.message.reaction.deleted_v1",
		"im.chat.member.bot.added_v1",
		"im.chat.member.bot.deleted_v1",
	} {
		payload := fmt.Sprintf(`{"schema":"2.0","header":{"event_id":"ev_1","event_type":%q,"create_time":"1","token":"","app_id":"cli_1","tenant_key":"tk"},"event":{}}`, evType)
		if _, err := d.Do(ctx, []byte(payload)); err != nil {
			t.Fatalf("dispatcher rejected %s: %v", evType, err)
		}
	}
}

func TestFeishuLiveMultiTurnWarmSessionDistinctReplies(t *testing.T) {
	for _, showProcess := range []bool{false, true} {
		name := "quiet"
		if showProcess {
			name = "process"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			mock := newMockFeishuOpenAPI(t)
			h, _ := setupFeishuLiveHub(t, mock, showProcess)
			defer h.StopFeishu(ctx)

			var (
				threadID  domain.ThreadID
				sessionID domain.SessionID
			)
			for turn := 1; turn <= 3; turn++ {
				msgID := fmt.Sprintf("om_warm_%s_%d", name, turn)
				res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{
					MessageID: msgID,
					ChatID:    "oc_warm",
					ChatType:  "p2p",
					SenderID:  "ou_owner",
					MsgType:   "text",
					Text:      fmt.Sprintf("第 %d 轮提问", turn),
				})
				if err != nil {
					t.Fatalf("turn %d HandleFeishuInbound: %v", turn, err)
				}
				if turn == 1 {
					threadID = res.ThreadID
					sessionID = res.SessionID
				} else if res.ThreadID != threadID {
					t.Fatalf("expected warm reuse of thread %s, got %s", threadID, res.ThreadID)
				}
				// Simulate usage event carrying resolved model so TurnCard picks it up.
				usagePayload, _ := json.Marshal(map[string]any{
					"model":         "gpt-5.4",
					"input_tokens":  1000,
					"output_tokens": 200,
				})
				h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventUsageReported, Payload: usagePayload})
				replyPayload, _ := json.Marshal(map[string]string{"text": fmt.Sprintf("第 %d 轮回复", turn)})
				h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventAssistantMessage, Payload: replyPayload})
				h.handleNodeEvent(ctx, protocol.NodeEventParams{SessionID: res.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage(`{}`)})

				waitForCondition(t, 3*time.Second, func() bool {
					sent, _ := h.store.ListOutbox(ctx, "sent")
					return len(sent) == turn
				}, fmt.Sprintf("turn %d outbox marked sent", turn))
				_ = sessionID
			}

			// Verify 3 distinct reply message IDs were created (none swallowed by uuid collision or >50 char uuid).
			distinctIDs := make(map[string]bool)
			sawModelOnCard := false
			sawShortFooter := false
			for _, c := range mock.snapshotCalls() {
				if strings.HasSuffix(c.Path, "/reply") {
					var body struct {
						UUID    string `json:"uuid"`
						Content string `json:"content"`
					}
					_ = json.Unmarshal([]byte(c.Body), &body)
					if len(body.UUID) > 50 {
						t.Fatalf("uuid exceeded 50 chars: %q", body.UUID)
					}
					if !showProcess && strings.Contains(body.Content, "查看详情") {
						sawShortFooter = true
					}
				}
				if strings.Contains(c.Path, "/cardkit/v1/cards/") && c.Method == http.MethodPut && strings.Contains(c.Body, "gpt-5.4") {
					sawModelOnCard = true
				}
			}
			mock.mu.Lock()
			for _, id := range mock.sentByUUID {
				distinctIDs[id] = true
			}
			mock.mu.Unlock()
			if len(distinctIDs) != 3 {
				t.Fatalf("expected 3 distinct Feishu reply message_ids across 3 warm turns, got %d (%v)", len(distinctIDs), distinctIDs)
			}
			if !showProcess && sawShortFooter {
				t.Fatal("short quiet-mode ReplyCard must omit [查看详情] footer")
			}
			if showProcess && !sawModelOnCard {
				t.Fatal("expected TurnCard to include resolved model gpt-5.4")
			}
		})
	}
}

func TestFeishuSlashCommandsProcessToggle(t *testing.T) {
	ctx := context.Background()
	mock := newMockFeishuOpenAPI(t)
	h, cli := setupFeishuLiveHub(t, mock, false)
	defer h.StopFeishu(ctx)

	// Default ShowProcessEnabled() must be false when ShowProcess is nil.
	var nilCfg domain.FeishuConfig
	if nilCfg.ShowProcessEnabled() {
		t.Fatal("expected default ShowProcessEnabled() == false")
	}

	// Cache activeClient to confirm /process on|off does NOT drop it.
	h.feishuMgr.mu.Lock()
	h.feishuMgr.activeClient = cli
	h.feishuMgr.mu.Unlock()

	sendSlash := func(msgID, text string) {
		t.Helper()
		res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{
			MessageID: msgID,
			ChatID:    "oc_slash",
			ChatType:  "p2p",
			SenderID:  "ou_owner",
			MsgType:   "text",
			Text:      text,
		})
		if err != nil {
			t.Fatalf("slash %q err: %v", text, err)
		}
		if res.SessionID != "" || res.ThreadID != "" && text != "/stop" {
			t.Fatalf("slash %q must not trigger LLM thread, got %+v", text, res)
		}
	}

	// 1. /process (status = off)
	sendSlash("om_sl_1", "/process")
	if got := mock.under("om_sl_1"); !strings.Contains(got, "做完只发结论") {
		t.Fatalf("/process says %s", got)
	}
	// 2. /process on (with mention prefix)
	sendSlash("om_sl_2", "@_user_1 /process on")
	if !h.GetFeishuConfig(ctx).ShowProcessEnabled() {
		t.Fatal("expected ShowProcessEnabled() == true after /process on")
	}
	h.feishuMgr.mu.Lock()
	stillCached := h.feishuMgr.activeClient == cli
	h.feishuMgr.mu.Unlock()
	if !stillCached {
		t.Fatal("/process on must NOT clear activeClient cache")
	}
	// 3. /process off
	sendSlash("om_sl_3", "/process off")
	if h.GetFeishuConfig(ctx).ShowProcessEnabled() {
		t.Fatal("expected ShowProcessEnabled() == false after /process off")
	}
	// 4. /status, /help, /stop
	sendSlash("om_sl_4", "/status")
	sendSlash("om_sl_5", "/help")
	sendSlash("om_sl_6", "/stop")
	if got := mock.countPathContains("/reply", http.MethodPost); got != 6 {
		t.Fatalf("expected 6 immediate slash reply cards, got %d", got)
	}
	// Only "/stop" with nothing to stop is kept, where questions about progress are.
	if kept := everyThread(t, h); len(kept) != 1 || !strings.HasPrefix(kept[0].Title, "问进度") {
		t.Fatalf("threads left by slash commands: %+v", kept)
	}
	// 5. In a group it is a sentence like any other
	if ask, q := inGroup(t, h, "ou_owner", "@_user_1 /process on"); ask.State != domain.AskAnswered || wordsOf(q) != "/process on" {
		t.Fatalf("%+v %q", ask, wordsOf(q))
	}
	if h.GetFeishuConfig(ctx).ShowProcessEnabled() {
		t.Fatal("group /process on must remain locked off")
	}
}

func TestFeishuCardKitReadbackSanitizedAndCleanThreadTitle(t *testing.T) {
	// 1. Interactive downgrade placeholder must sanitize to [机器人交互卡片].
	got := feishu.ExtractContentText("interactive", `{"title":"请升级至最新版本客户端，以查看内容"}`)
	if got != feishu.PlaceholderCardText {
		t.Fatalf("expected placeholder sanitization, got %q", got)
	}
	gotRaw := feishu.ExtractContentText("interactive", `请升级至最新版本客户端，以查看内容`)
	if gotRaw != feishu.PlaceholderCardText {
		t.Fatalf("expected raw placeholder sanitization, got %q", gotRaw)
	}

	// 2. HandleFeishuInbound must filter out placeholder cards from recent history context.
	ctx := context.Background()
	mock := newMockFeishuOpenAPI(t)
	mock.listMessagesItems = []map[string]any{
		{"message_id": "om_san_1", "msg_type": "text", "body": map[string]any{"content": `{"text":"hi"}`}},
		{"message_id": "om_cmd", "msg_type": "text", "body": map[string]any{"content": `{"text":"/process off"}`}},
		{"message_id": "om_post", "msg_type": "post", "body": map[string]any{"content": `{"title":null,"elements":[[{"tag":"text","text":"请升级至最新版本客户端，以查看内容"}]]}`}},
		{"message_id": "om_hist_card", "chat_id": "oc_san", "msg_type": "interactive", "body": map[string]any{"content": `{"title":"请升级至最新版本客户端，以查看内容"}`}},
		{"message_id": "om_hist_txt", "chat_id": "oc_san", "msg_type": "text", "body": map[string]any{"content": `{"text":"真实历史消息"}`}},
	}
	h, _ := setupFeishuLiveHub(t, mock, false)
	defer h.StopFeishu(ctx)
	_, err := h.SaveFeishuConfigWithSecret(ctx, domain.FeishuConfig{
		Enabled:       true,
		Mode:          "ws",
		Brand:         "feishu",
		AppID:         "cli_test",
		OwnerOpenID:   "ou_owner",
		DefaultTier:   "workhorse",
		ContextWindow: 5,
	}, "sec_test", false)
	if err != nil {
		t.Fatalf("save cfg: %v", err)
	}
	res, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{
		MessageID: "om_san_1",
		ChatID:    "oc_san",
		ChatType:  "p2p",
		SenderID:  "ou_owner",
		MsgType:   "text",
		Text:      "hi",
	})
	if err != nil {
		t.Fatalf("HandleFeishuInbound: %v", err)
	}
	msgs, _ := h.store.ListMessages(ctx, res.ThreadID, 10)
	if len(msgs) == 0 {
		t.Fatal("expected inbound user message")
	}
	if msgs[0].Content != "hi" {
		t.Fatal("expected only current user text in the conversation")
	}
	// Verify the write, independently of compatibility filtering on reads.
	var stored string
	if err := h.store.Reader().QueryRowContext(ctx, "SELECT content FROM messages WHERE id=?", msgs[0].ID).Scan(&stored); err != nil || stored != "hi" {
		t.Fatalf("model context was persisted as the user message: %v", err)
	}
	h.mu.Lock()
	dispatched := h.turnPrompt[res.SessionID].modelPrompt
	h.mu.Unlock()
	if !strings.Contains(dispatched, "真实历史消息") || !strings.Contains(dispatched, "<external_data nonce=") {
		t.Fatal("missing protected history on model input")
	}
	for _, unwanted := range []string{"请升级至最新版本客户端", feishu.PlaceholderCardText, "/process off", "om_san_1", "om_post"} {
		if strings.Contains(dispatched, unwanted) {
			t.Errorf("unexpected %q in model input", unwanted)
		}
	}
	hits, err := h.store.SearchMessages(ctx, "真实历史消息", 10, "")
	if err != nil || len(hits) > 0 {
		t.Fatalf("history indexed, hits=%d err=%v", len(hits), err)
	}

	// 3. cleanThreadTitle strips <external_data ...> cleanly with inner-text fallback.
	if got := feishu.CleanThreadTitle(`<external_data source="feishu:oc_1" nonce="bd716">hi</external_data>`); got != "hi" {
		t.Fatalf("expected inner text 'hi', got %q", got)
	}
	if got := feishu.CleanThreadTitle("请检查构建\n\n<external_data source=\"feishu:oc_1\" nonce=\"abc\">[om_1]: noise</external_data>"); got != "请检查构建" {
		t.Fatalf("expected user text '请检查构建', got %q", got)
	}
	if got := feishu.CleanThreadTitle(`<external_data source="feishu:oc_1" nonce="abc">truncated hello`); got != "truncated hello" {
		t.Fatalf("expected unclosed inner fallback 'truncated hello', got %q", got)
	}
}
