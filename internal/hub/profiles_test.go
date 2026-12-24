package hub

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/store"
)

// feishuTown answers the owner's scan and keeps the connection of every bot, on
// top of the message API of the other mock.
type feishuTown struct {
	mu      sync.Mutex
	scans   int
	waiting map[string]bool
	refused map[string]bool
	down    chan struct{} // nobody answers a bot that wants to connect, until it is closed
	open    map[string]*websocket.Conn
	again   string              // what he chooses instead of a new application
	unnamed bool                // does not say who scanned
	quoting string              // the message that what is said next answers
	hold    func(*http.Request) // before the message API answers
}

func newFeishuTown(t *testing.T, mock *mockFeishuOpenAPI) *feishuTown {
	t.Helper()
	town := &feishuTown{waiting: map[string]bool{}, refused: map[string]bool{}, open: map[string]*websocket.Conn{}}
	messages := mock.srv.Config.Handler
	mock.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case feishuRegEndpointPath:
			_ = r.ParseForm()
			town.mu.Lock()
			defer town.mu.Unlock()
			if r.Form.Get("action") == "begin" {
				town.scans++
				code := fmt.Sprint("dev", town.scans)
				town.waiting[code] = true
				_ = json.NewEncoder(w).Encode(map[string]any{"device_code": code, "verification_uri_complete": "https://open.feishu.cn/page/launcher?user_code=" + code, "interval": 1, "expires_in": 600})
				return
			}
			code := r.Form.Get("device_code")
			if town.waiting[code] {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
				return
			}
			code = cmp.Or(town.again, code)
			who := "ou_me_" + code
			if town.unnamed {
				who = ""
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "cli_" + code, "client_secret": "never-shown-" + code, "user_info": map[string]any{"open_id": who, "tenant_brand": "feishu"}})
		case ws.GenEndpointUri:
			var in ws.BootstrapRequest
			_ = json.NewDecoder(r.Body).Decode(&in)
			town.mu.Lock()
			refused, down := town.refused[in.AppID], town.down
			town.mu.Unlock()
			if down != nil {
				select {
				case <-down:
				case <-r.Context().Done():
				}
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			if refused || in.AppSecret != "never-shown-"+strings.TrimPrefix(in.AppID, "cli_") && in.AppID != "cli_test" {
				_, _ = fmt.Fprintf(w, `{"code":%d,"msg":"app disabled"}`, ws.AuthFailed)
				return
			}
			_ = json.NewEncoder(w).Encode(ws.EndpointResp{Data: &ws.Endpoint{Url: "ws" + strings.TrimPrefix(mock.srv.URL, "http") + "/ws?service_id=1&app=" + in.AppID, ClientConfig: &ws.ClientConfig{ReconnectCount: -1, ReconnectInterval: 1, PingInterval: 60}}})
		case "/ws":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			app := r.URL.Query().Get("app")
			town.mu.Lock()
			town.open[app] = c
			town.mu.Unlock()
			for err == nil {
				_, _, err = c.Read(r.Context())
			}
			town.mu.Lock()
			if town.open[app] == c {
				delete(town.open, app)
			}
			town.mu.Unlock()
		default:
			town.mu.Lock()
			hold := town.hold
			town.mu.Unlock()
			if hold != nil {
				hold(r)
			}
			messages.ServeHTTP(w, r)
		}
	})
	return town
}

func (f *feishuTown) connected(app string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.open[app] != nil
}

// says puts a message on the connection of one bot, as Feishu does.
func (f *feishuTown) says(t *testing.T, app, id, sender, chatType, text string) {
	t.Helper()
	content, _ := json.Marshal(map[string]string{"text": text})
	f.mu.Lock()
	parent := f.quoting
	f.mu.Unlock()
	f.happens(t, app, id, "im.message.receive_v1", map[string]any{"sender": map[string]any{"sender_type": "user", "sender_id": map[string]any{"open_id": sender}},
		"message": map[string]any{"message_id": id, "parent_id": parent, "chat_id": "oc_" + chatType + app, "chat_type": chatType, "message_type": "text", "content": string(content),
			"mentions": []any{map[string]any{"key": "@_user_1", "name": "bot", "id": map[string]any{"open_id": "ou_bot_1"}}}}})
}

// taps presses a button of a card that one bot sent.
func (f *feishuTown) taps(t *testing.T, app, who string, button map[string]any) {
	t.Helper()
	f.happens(t, app, domain.NewID("tap"), "card.action.trigger", map[string]any{"operator": map[string]any{"open_id": who},
		"action": map[string]any{"tag": "button", "value": button}, "context": map[string]any{"open_message_id": "om_card", "open_chat_id": "oc_p2p" + app}})
}

func (f *feishuTown) happens(t *testing.T, app, id, kind string, what map[string]any) {
	t.Helper()
	event, _ := json.Marshal(map[string]any{"schema": "2.0", "header": map[string]any{"event_id": "ev_" + id, "event_type": kind, "app_id": app}, "event": what})
	frame := ws.Frame{Method: int32(ws.FrameTypeData), Service: 1, Payload: event, Headers: []ws.Header{
		{Key: ws.HeaderType, Value: string(ws.MessageTypeEvent)}, {Key: ws.HeaderMessageID, Value: id}, {Key: ws.HeaderSum, Value: "1"}, {Key: ws.HeaderSeq, Value: "0"}}}
	raw, err := frame.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err = f.open[app].Write(t.Context(), websocket.MessageBinary, raw); err != nil {
		t.Fatal(err)
	}
}

type profilePage struct {
	t    *testing.T
	h    *Hub
	mock *mockFeishuOpenAPI
	town *feishuTown
	seen strings.Builder // everything the page was ever told
}

func newProfilePage(t *testing.T, dispatch chan<- protocol.DispatchCommandParams) *profilePage {
	t.Helper()
	mock := newMockFeishuOpenAPI(t)
	town := newFeishuTown(t, mock)
	h, _ := setupFeishuHubWithDispatch(t, mock, false, dispatch)
	h.cfg.HomeDir = t.TempDir()
	h.feishuMgr.openBaseURL = mock.srv.URL
	t.Cleanup(func() {
		h.StopFeishu(context.Background())
		if idx := h.gateway.sag2(); idx != nil {
			_ = idx.Close()
		}
	})
	if err := h.StartFeishu(t.Context()); err != nil {
		t.Fatal(err)
	}
	return &profilePage{t: t, h: h, mock: mock, town: town}
}

func (p *profilePage) call(method, path string, body any) *httptest.ResponseRecorder {
	p.t.Helper()
	w := webCall(p.t, p.h, method, "/api/v1/profiles"+path, body, nil)
	p.seen.WriteString(w.Body.String())
	return w
}

func (p *profilePage) do(method, path string, body, out any) {
	p.t.Helper()
	w := p.call(method, path, body)
	if w.Code != 200 || out != nil && json.Unmarshal(w.Body.Bytes(), out) != nil {
		p.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
}

func (p *profilePage) list() map[string]profileView {
	p.t.Helper()
	var rows []profileView
	p.do("GET", "", nil, &rows)
	out := map[string]profileView{}
	for _, row := range rows {
		out[row.Name] = row
	}
	return out
}

func (p *profilePage) create(name string) string {
	p.t.Helper()
	var made struct{ ID string }
	p.do("POST", "", store.ProfileSave{ProfileContent: domain.ProfileContent{Name: name, Solves: "回答" + name, Style: name + "的口气", WaitMinutes: 3}}, &made)
	return made.ID
}

// scan is the owner opening the code and finishing in Feishu. It answers the app.
func (p *profilePage) scan(id string) string {
	p.t.Helper()
	var start FeishuRegistrationStartView
	p.do("POST", "/"+id+"/bot", nil, &start)
	var poll FeishuRegistrationPollView
	if p.do("GET", "/"+id+"/bot/"+start.SessionID, nil, &poll); poll.Status != "pending" {
		p.t.Fatalf("before the scan: %+v", poll)
	}
	p.town.mu.Lock()
	code := fmt.Sprint("dev", p.town.scans)
	p.town.waiting[code] = false
	p.town.mu.Unlock()
	if p.do("GET", "/"+id+"/bot/"+start.SessionID, nil, &poll); poll.Status != "completed" || poll.AppID != "cli_"+code {
		p.t.Fatalf("after the scan: %+v", poll)
	}
	return poll.AppID
}

func (p *profilePage) waits(name, state string) {
	p.t.Helper()
	waitForCondition(p.t, 10*time.Second, func() bool { b := p.list()[name].Bot; return b != nil && b.State == state }, name+" "+state)
}

func TestScanningGivesAProfileItsOwnBot(t *testing.T) {
	p := newProfilePage(t, nil)
	ctx, h := t.Context(), p.h
	main := h.GetFeishuConfig(ctx)
	id := p.create("支付答疑")

	var start FeishuRegistrationStartView
	p.do("POST", "/"+id+"/bot", nil, &start)
	link, err := url.Parse(start.CreateURL)
	if err != nil || link.Query().Get("name") != "支付答疑" {
		t.Fatalf("the name to start with: %s %v", start.CreateURL, err)
	}
	packed, err := base64.RawURLEncoding.DecodeString(link.Query().Get("addons"))
	if err != nil {
		t.Fatal(err)
	}
	unzip, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		t.Fatal(err)
	}
	asked, _ := io.ReadAll(unzip)
	for _, want := range []string{"im.chat.member.bot.added_v1", "im.chat.member.bot.deleted_v1", "im.chat.disbanded_v1", "im:chat.members:bot_access", "im:message.group_msg"} {
		if !strings.Contains(string(asked), `"`+want+`"`) {
			t.Errorf("Feishu is not asked for %s", want)
		}
	}

	app := p.scan(id)
	p.waits("支付答疑", botConnected)
	if !p.town.connected(app) {
		t.Fatal("the page says connected and Feishu does not")
	}
	saved, err := h.store.GetProfile(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if value, scope, err := h.vault.GetSecret(ctx, saved.Bot.Secret); err != nil || value != "never-shown-dev2" || scope != "channel:feishu" {
		t.Fatalf("key in the vault: %q %q %v", value, scope, err)
	}
	row, _ := json.Marshal(saved)
	if strings.Contains(string(row)+p.seen.String(), "never-shown") || strings.Contains(p.seen.String(), saved.Bot.Secret) {
		t.Fatal("the key, or where it is kept, got out")
	}
	if now := h.GetFeishuConfig(ctx); now.AppID != main.AppID || now.OwnerOpenID != main.OwnerOpenID {
		t.Fatalf("the main bot was replaced: %+v", now)
	}

	// A second scan replaces the bot, off cuts the line, on brings it back.
	next := p.scan(id)
	p.waits("支付答疑", botConnected)
	waitForCondition(t, 5*time.Second, func() bool { return p.town.connected(next) && !p.town.connected(app) }, "the new bot alone")
	if h.vault.HasSecret(ctx, saved.Bot.Secret) {
		t.Fatal("the key of the bot before stayed")
	}
	p.do("PUT", "/"+id+"/enabled", false, nil)
	p.waits("支付答疑", "off")
	waitForCondition(t, 5*time.Second, func() bool { return !p.town.connected(next) }, "it to let go")
	p.do("PUT", "/"+id+"/enabled", true, nil)
	p.waits("支付答疑", botConnected)

	// They live as long as the main connection does, and come back with it.
	h.StopFeishu(ctx)
	p.waits("支付答疑", "waiting")
	waitForCondition(t, 5*time.Second, func() bool { return !p.town.connected(next) }, "it to stop with the main one")
	if err := h.StartFeishu(ctx); err != nil {
		t.Fatal(err)
	}
	p.waits("支付答疑", botConnected)

	saved, err = h.store.GetProfile(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	reply, _ := json.Marshal(OutboxPayload{BotScope: feishuOwnerBinding(botConfig(saved)), ChatID: "oc_dm", ReplyTo: "om_1"})
	if _, err = h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: "late", PayloadJSON: string(reply)}); err != nil {
		t.Fatal(err)
	}
	p.do("DELETE", "/"+id, nil, nil)
	waitForCondition(t, 5*time.Second, func() bool { return !p.town.connected(next) }, "the deleted one to go")
	if _, left := p.list()["支付答疑"]; left || h.vault.HasSecret(ctx, saved.Bot.Secret) {
		t.Fatal("something of it stayed")
	}
	if rows, err := h.store.ListOutbox(ctx, "pending"); err != nil || len(rows) != 0 {
		t.Fatalf("an answer waits for a bot that is gone: %+v %v", rows, err)
	}
}

func TestAnyNumberOfBotsAndNoListByHand(t *testing.T) {
	p := newProfilePage(t, nil)
	byHand := filepath.Join(p.h.cfg.HomeDir, "feishu-bots.json")
	if err := os.WriteFile(byHand, []byte(`[{"name":"旧","app_id":"cli_old","owner_open_id":"ou_x","persona":"chief-of-staff"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	var names []string
	for i := range 12 {
		names = append(names, fmt.Sprint("答疑", i))
		p.scan(p.create(names[i]))
	}
	if err := p.h.StartFeishu(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		p.waits(name, botConnected)
	}
	if len(p.list()) != len(names) || p.town.connected("cli_old") {
		t.Fatal("the list by hand still counts")
	}
}

func TestABotThatCannotConnectSaysSo(t *testing.T) {
	p := newProfilePage(t, nil)
	id := p.create("支付答疑")
	p.town.mu.Lock()
	p.town.refused["cli_dev1"] = true
	p.town.mu.Unlock()
	app := p.scan(id)
	p.waits("支付答疑", botFailed)
	if b := p.list()["支付答疑"].Bot; !strings.Contains(b.Problem, "应用停用了") || strings.Contains(b.Problem, "app disabled") {
		t.Fatalf("no reason he can read: %+v", b)
	}
	p.town.mu.Lock()
	p.town.refused[app] = false
	p.town.mu.Unlock()
	p.do("PUT", "/"+id+"/enabled", true, nil)
	p.waits("支付答疑", botConnected)
	// A copy on another machine has the row and not the key.
	saved, err := p.h.store.GetProfile(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.h.vault.DeleteSecret(t.Context(), saved.Bot.Secret); err != nil {
		t.Fatal(err)
	}
	if err = p.h.StartFeishu(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.waits("支付答疑", botFailed)
	if b := p.list()["支付答疑"].Bot; !strings.Contains(b.Problem, "重新扫码") {
		t.Fatalf("no way out: %+v", b)
	}
}

// The line to Feishu breaks and comes back on its own. The page says so all along,
// without being asked to look again.
func TestABotThatLostItsLineSaysSoUntilItIsBack(t *testing.T) {
	p := newProfilePage(t, nil)
	id := p.create("支付答疑")
	app := p.scan(id)
	p.waits("支付答疑", botConnected)
	news, done := p.h.bus.Subscribe()
	defer done()
	until := func(state, problem string) {
		t.Helper()
		soon := time.After(4 * time.Second) // well before a try that nobody answers is given up
		for {
			if b := p.list()["支付答疑"].Bot; b.State == state && b.Problem == problem {
				return
			}
			select {
			case <-news:
			case <-soon:
				t.Fatalf("the page was not told of %q %q: %+v", state, problem, p.list()["支付答疑"].Bot)
			}
		}
	}
	const gone = "网络不通，或者飞书没有回应。会自己再试"
	p.town.mu.Lock()
	down := make(chan struct{})
	p.town.down = down
	line := p.town.open[app]
	p.town.mu.Unlock()
	_ = line.CloseNow()
	until(botConnecting, gone)
	close(down)
	time.Sleep(1200 * time.Millisecond) // it tried in vain meanwhile
	until(botConnecting, gone)
	p.town.mu.Lock()
	p.town.down = nil
	p.town.mu.Unlock()
	until(botConnected, "")
}

// Nothing answers in a group yet, and in private the scanner alone is answered,
// in the profile's words.
func TestAProfileBotTalksToItsOwnerAloneAndNeverInAGroup(t *testing.T) {
	cmds := make(chan protocol.DispatchCommandParams, 4)
	p := newProfilePage(t, cmds)
	main := p.h.GetFeishuConfig(t.Context())
	main.DefaultTier = "frontier"
	if _, err := p.h.SaveFeishuConfigWithSecret(t.Context(), main, "", false); err != nil {
		t.Fatal(err)
	}
	first := p.create("支付答疑")
	app := p.scan(first)
	p.waits("支付答疑", botConnected)
	p.town.says(t, app, "om_group", "ou_me_dev1", "group", "@_user_1 退款多久到账")
	p.town.says(t, app, "om_other", "ou_someone", "p2p", "退款多久到账")
	p.town.says(t, app, "om_mine", "ou_me_dev1", "p2p", "退款多久到账")
	cmd := nextDispatch(t, cmds)
	said, err := json.Marshal(cmd)
	if err != nil || !strings.Contains(string(said), "支付答疑的口气") {
		t.Fatalf("not in the words of the profile: %s", said)
	}
	select {
	case more := <-cmds:
		t.Fatalf("answered somebody else too: %+v", more)
	case <-time.After(300 * time.Millisecond):
	}
	// It takes on another way to talk while connected.
	second := p.create("退款答疑")
	content := p.list()["支付答疑"]
	p.do("PUT", "/"+first, store.ProfileSave{ProfileContent: content.ProfileContent, Base: content.Revision, StyleOf: second}, nil)
	bot := p.h.feishuMgr.bots[feishuOwnerBinding(domain.FeishuConfig{Mode: "ws", Brand: "feishu", AppID: app, OwnerOpenID: "ou_me_dev1"})]
	if sess, err := p.h.store.GetSession(t.Context(), cmd.SessionID); err != nil || sess.Tier != "frontier" {
		t.Fatalf("a tier of its own: %q %v", sess.Tier, err)
	}
	per, err := bot.persona(t.Context(), p.h)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := p.h.store.GetPersona(t.Context(), domain.PersonaID(per)); err != nil || got.StylePrompt != "退款答疑的口气" || !p.town.connected(app) {
		t.Fatalf("%+v %v", got, err)
	}
	p.do("PUT", "/"+first+"/enabled", false, nil)
	if _, err = bot.persona(t.Context(), p.h); err == nil {
		t.Fatal("a profile that is off still answers")
	}
}

func TestProfilePageTakesOnlyWhatThereIsToPick(t *testing.T) {
	p := newProfilePage(t, nil)
	h, ctx := p.h, t.Context()
	services := connections{Items: map[string]connection{"logs": {Allowed: map[string]bool{"search": true}, Tools: []connector.Tool{{Name: "search", Digest: "d1"}, {Name: "drop", Digest: "d2"}}}}}
	keep := func() {
		raw, _ := json.Marshal(services)
		if err := h.store.SetSystemState(ctx, connectionsKey, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	keep()
	id := p.create("支付答疑")
	save := func(edit func(*store.ProfileSave)) *httptest.ResponseRecorder {
		now := p.list()["支付答疑"]
		in := store.ProfileSave{ProfileContent: now.ProfileContent, Base: now.Revision}
		edit(&in)
		return p.call("PUT", "/"+id, in)
	}
	search := domain.ProfileTool{Service: "logs", Tool: "search", Digest: "d1", Changes: true}
	if w := save(func(in *store.ProfileSave) { in.Tools = []domain.ProfileTool{search} }); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for name, edit := range map[string]func(*store.ProfileSave){
		"本人没放行的工具": func(in *store.ProfileSave) {
			in.Tools = []domain.ProfileTool{{Service: "logs", Tool: "drop", Digest: "d2"}}
		},
		"编出来的工具":   func(in *store.ProfileSave) { in.Tools[0].Digest = "d9" },
		"同一个选两遍":   func(in *store.ProfileSave) { in.Tools = append(in.Tools, search) },
		"没有的仓库":    func(in *store.ProfileSave) { in.Repos = []domain.ProfileItem{{ID: "repo_x", Name: "x"}} },
		"没有的资料":    func(in *store.ProfileSave) { in.Docs = []domain.ProfileItem{{ID: "doc_x", Name: "x"}} },
		"没有的设备":    func(in *store.ProfileSave) { in.Devices = []domain.ProfileItem{{ID: "nod_x", Name: "x"}} },
		"没有的skill": func(in *store.ProfileSave) { in.Skills = []string{"x"} },
		"没有名字":     func(in *store.ProfileSave) { in.Name = " " },
		"名字太长":     func(in *store.ProfileSave) { in.Name = strings.Repeat("长", 33) },
		"不等人":      func(in *store.ProfileSave) { in.WaitMinutes = 0 },
		"等太久":      func(in *store.ProfileSave) { in.WaitMinutes = 24*60 + 1 },
		"文字太长":     func(in *store.ProfileSave) { in.Style = strings.Repeat("a", maxProfileBytes+1) },
	} {
		if w := save(edit); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := p.call("PUT", "/"+id, map[string]string{"x": strings.Repeat("a", 256<<10)}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "文字太长了") {
		t.Errorf("a page of that size: %d %s", w.Code, w.Body)
	}
	if idx := h.gateway.sag2(); idx != nil {
		ag, _, err := h.EnsureDefaults(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for title, status := range map[string]string{"退款手册": "active", "去年的退款手册": "superseded"} {
			if _, _, err = idx.WriteDoc(ctx, sag2.Document{ID: "doc_" + status, AgentID: string(ag.ID), Kind: "doc", TrustOrigin: "owner", Status: status, Title: title, Body: title, VisibilityRank: domain.VisibilityPrivate}, 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	if there, err := profileChoices(ctx, h); err != nil || len(there.Docs) != 1 || there.Docs[0].Name != "退款手册" {
		t.Errorf("to pick from: %+v %v", there.Docs, err)
	}
	p.create(" 退款答疑 ")
	if w := save(func(in *store.ProfileSave) { in.Name = "退款答疑" }); w.Code != http.StatusBadRequest {
		t.Errorf("two of one name: %d", w.Code)
	}
	if w := save(func(in *store.ProfileSave) { in.Base-- }); w.Code != http.StatusConflict {
		t.Errorf("an older page: %d %s", w.Code, w.Body)
	}
	// The service changed the tool since. The old choice stays readable and is not
	// taken for a choice of the new one.
	services.Items["logs"] = connection{Allowed: map[string]bool{"search": true}, Tools: []connector.Tool{{Name: "search", Digest: "d3"}}}
	keep()
	if w := save(func(in *store.ProfileSave) { in.Solves = "也管对账" }); w.Code != 200 {
		t.Errorf("a changed tool blocks the rest: %d %s", w.Code, w.Body)
	}
	if got := p.list()["支付答疑"]; got.Tools[0].Digest != "d1" || got.Solves != "也管对账" {
		t.Errorf("%+v", got)
	}
	if w := p.call("GET", "/prf_nowhere/versions", nil); w.Body.String() != "[]\n" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	for _, path := range []string{"/prf_nowhere/enabled", "/prf_nowhere"} {
		if w := p.call("PUT", path, json.RawMessage(map[bool]string{true: "true", false: `{"name":"x","wait_minutes":3}`}[strings.HasSuffix(path, "enabled")])); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}

// He has the page open twice, or on the phone as well.
func TestEveryOpenPageHearsOfAChange(t *testing.T) {
	p := newProfilePage(t, nil)
	news, done := p.h.bus.Subscribe()
	defer done()
	heard := func(what string) {
		t.Helper()
		found := false
		for more := true; more; {
			select {
			case e := <-news:
				found = found || e.Type == "profile.updated"
			default:
				more = false
			}
		}
		if !found {
			t.Errorf("%s: nobody was told", what)
		}
	}
	id := p.create("支付答疑")
	heard("a new one")
	now := p.list()["支付答疑"]
	now.Style = "先说结论"
	p.do("PUT", "/"+id, store.ProfileSave{ProfileContent: now.ProfileContent, Base: 1}, nil)
	heard("a save")
	p.do("POST", "/"+id+"/return", map[string]int64{"base": 2, "revision": 1}, nil)
	heard("going back")
	p.h.StopFeishu(t.Context()) // no connection that would tell by itself
	p.scan(id)
	heard("a bot")
}

func TestScanOfOneProfileIsNotTheBotOfAnother(t *testing.T) {
	p := newProfilePage(t, nil)
	first, second := p.create("支付答疑"), p.create("退款答疑")
	var start FeishuRegistrationStartView
	p.do("POST", "/"+first+"/bot", nil, &start)
	p.town.mu.Lock()
	p.town.waiting["dev1"] = false
	p.town.mu.Unlock()
	var poll FeishuRegistrationPollView
	if p.do("GET", "/"+second+"/bot/"+start.SessionID, nil, &poll); poll.Status != "expired" || p.list()["退款答疑"].Bot != nil {
		t.Fatalf("took the bot of another: %+v", poll)
	}
	// Deleted while he was in Feishu: nothing to give the bot to, no key kept.
	p.do("DELETE", "/"+first, nil, nil)
	if w := p.call("GET", "/"+first+"/bot/"+start.SessionID, nil); w.Code != http.StatusNotFound {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	kept, err := p.h.vault.ListSecrets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range kept {
		if s.Name != feishuAppSecretVaultKey {
			t.Fatalf("kept the key of a bot nobody has: %s", s.Name)
		}
	}
}

// Feishu lets him choose an application he already has when he scans.
func TestABotBelongsToOneAlone(t *testing.T) {
	p := newProfilePage(t, nil)
	first, second := p.create("支付答疑"), p.create("退款答疑")
	refused := func(id, dev, why string) {
		t.Helper()
		var start FeishuRegistrationStartView
		p.do("POST", "/"+id+"/bot", nil, &start)
		p.town.mu.Lock()
		p.town.waiting[fmt.Sprint("dev", p.town.scans)] = false
		p.town.again = dev
		p.town.mu.Unlock()
		if w := p.call("GET", "/"+id+"/bot/"+start.SessionID, nil); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), why) {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	cfg := p.h.GetFeishuConfig(t.Context())
	refused(first, strings.TrimPrefix(cfg.AppID, "cli_"), "渠道")
	// A bot that knows no owner would have nobody to listen to.
	p.town.unnamed = true
	refused(first, "", "谁扫的码")
	if b := p.list()["支付答疑"].Bot; b != nil {
		t.Fatalf("%+v", b)
	}
	p.town.unnamed = false
	p.scan(first)
	p.waits("支付答疑", botConnected)
	refused(second, "dev3", "另一份 profile")
	if b := p.list()["退款答疑"].Bot; b != nil {
		t.Fatalf("%+v", b)
	}
	p.waits("支付答疑", botConnected)
	kept, err := p.h.vault.ListSecrets(t.Context())
	if err != nil || len(kept) != 2 {
		t.Fatalf("keys left over: %+v %v", kept, err)
	}
}

func TestProfilesAreForTheOwnerAlone(t *testing.T) {
	p := newProfilePage(t, nil)
	id := p.create("支付答疑")
	addTestCollaborator(t, p.h)
	for name, who := range map[string]func(*http.Request){
		"远程没有登录":  func(r *http.Request) { r.RemoteAddr = remotePeer },
		"本机上的协作者": asPrincipal("ops", "ops-token"),
		"别的网页":    func(r *http.Request) { r.Header.Set("Origin", "http://localhost:5178") },
		"不是网页":    func(r *http.Request) { r.Header.Del("X-Alex-Web") },
	} {
		for _, call := range []struct{ method, path string }{
			{"GET", ""}, {"POST", ""}, {"PUT", "/" + id}, {"DELETE", "/" + id}, {"GET", "/" + id + "/versions"}, {"POST", "/" + id + "/return"},
			{"PUT", "/" + id + "/enabled"}, {"POST", "/" + id + "/bot"}, {"GET", "/" + id + "/bot/freg_x"},
			{"GET", "/old-bots"}, {"DELETE", "/old-bots/cli_x"},
		} {
			if w := webCall(t, p.h, call.method, "/api/v1/profiles"+call.path, nil, who); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "支付") {
				t.Errorf("%s: %s %s: %d %s", name, call.method, call.path, w.Code, w.Body)
			}
		}
	}
	if len(p.list()) != 1 || p.town.scans != 0 {
		t.Fatal("something went through")
	}
}
