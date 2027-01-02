package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/testprog"
)

// standInCLI answers as claude, codex, agy or pi, by the name it is started
// under. Like the real ones it keeps each conversation under a number of its
// own, adds a sentence only to the conversation it was handed, and refuses a
// number it does not know. The numbers contain a 429, as any of them may.
// "opens" lists the number it was started with every time, "turns" the number
// every sentence arrived with, "told" is all it was handed along with them and
// keeps, unlike a system prompt, less the wrap-up request agy and pi get there, and
// "mood" is how the model service behaves right now, for all of them or for one.
const standInCLI = `#!/bin/sh
cd 'DIR' || exit 9
name=$(basename "$0")
open() {
	ref=$1
	echo "${1:-new}" >>opens
	if [ -z "$ref" ]; then ref=$name-429-$$; : >"said-$ref"; fi
	[ -f "said-$ref" ]
}
heard() { printf '%s\n' "$1" | sed -e '/^<alex_delta>$/,/^<.alex_delta>$/d' -e '/^收尾另起末行写 ALEX_WRAP_/d' -e '/^$/d' -e 's/[\]n[\]n[\]u003calex_delta.*//' | tail -n 1 | tr -d '"\\' >>"said-$ref"; echo "$ref" >>turns; }
field() { printf '%s' "$line" | sed -n 's/.*"'$1'":"\([^"]*\)".*/\1/p'; }
answer() { printf '听到过：'; tr '\n' ' ' <"said-$ref"; }
feel() { mood=$(cat "mood-$name" 2>/dev/null || cat mood); }
feel
case $name in
codex)
	while read -r line; do
		feel
		case $line in
		*'"thread/start"'*|*'"thread/resume"'*)
			given=$(field threadId)
			if open "$given"; then echo '{"id":2,"result":{"thread":{"id":"'$ref'"},"approvalsReviewer":"'$(field approvalsReviewer)'"}}'
			else echo '{"id":2,"error":{"message":"no rollout found for thread id '$given'"}}'; fi ;;
		*'"turn/start"'*)
			printf '%s\n' "$line" >>told
			ref=$(field threadId)
			heard "$(field text)"
			echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
			case $mood in
			busy) sleep 60 </dev/null >/dev/null 2>&1 & ;;
			helper)
				echo '{"method":"turn/started","params":{"threadId":"helper","turn":{"id":"sub"}}}'
				echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"'$(answer)'"}}}'
				echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"completed"}}}'
				until [ -e limit ]; do sleep 0.05; done
				echo '{"method":"turn/completed","params":{"threadId":"helper","turn":{"id":"sub","status":"failed","error":{"message":"You have hit your usage limit.","codexErrorInfo":"usageLimitExceeded"}}}}' ;;
			413)
				echo '{"method":"error","params":{"error":{"message":"413 upstream","codexErrorInfo":{"responseStreamConnectionFailed":{"httpStatusCode":413}}},"willRetry":true}}' ;;
			fine)
				echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"'$(answer)'"}}}'
				echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"completed"}}}' ;;
			*) echo '{"method":"error","params":{"error":{"message":"'$mood' upstream","codexErrorInfo":{"responseTooManyFailedAttempts":{"httpStatusCode":'$mood'}}},"willRetry":false}}' ;;
			esac ;;
		*'"turn/interrupt"'*) echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"interrupted"}}}' ;;
		esac
	done ;;
*)
	for word; do
		case $word in *alex-context-*) cat "$(printf '%s' "$word" | sed "s/.*cat '\([^']*\)'.*/\1/")" >>told ;; esac
		case $last in --resume|--session) given=$word ;; esac
		last=$word
	done
	[ "$name" = pi ] && last=$(cat)
	[ "$name" = claude ] && last=$(printf '%s\n' "$last"; cat)
	printf '%s\n' "$last" >>told
	open "$given" || { echo "No conversation found with session ID: $given" >&2; exit 1; }
	case $name in
	claude) echo '{"type":"system","subtype":"init","session_id":"'$ref'"}' ;;
	agy) echo '{"event":"init","conversation_id":"'$ref'"}' ;;
	pi) echo '{"type":"session","id":"'$ref'"}' ;;
	esac
	heard "$last"
	[ "$mood" = busy ] && sleep 60
	case $name-$mood in
	claude-fine) echo '{"type":"result","is_error":false,"result":"'$(answer)'"}' ;;
	claude-*) echo '{"type":"result","is_error":true,"api_error_status":'$mood',"terminal_reason":"api_error","result":"API Error: '$mood' upstream"}'; exit 1 ;;
	agy-fine) echo '{"event":"result","result":{"status":"SUCCESS","response":"'$(answer)'"}}' ;;
	agy-*) echo '{"event":"result","result":{"status":"ERROR","error":"'$mood' upstream"}}'; exit 1 ;;
	pi-fine) echo '{"type":"result","text":"'$(answer)'"}' ;;
	pi-*) echo '{"type":"error","status":'$mood',"message":"'$mood' upstream"}'; exit 1 ;;
	esac ;;
esac
`

// resumeSite is one owner's Alex with one device: a real Hub, a real device
// program and the real adapters. Only the executors' programs are stand-ins.
type resumeSite struct {
	*testing.T
	hub     atomic.Pointer[Hub]
	dir     string
	url     string
	entry   string
	harness domain.HarnessKind
	feishu  feishu.Client
	mock    *mockFeishuOpenAPI
	claude  *adapter.ClaudeAdapter
	leave   func()
	shut    atomic.Bool // the device gets no connection, although it runs
	sent    int
}

func newResumeSite(t *testing.T, entry string, harness domain.HarnessKind) *resumeSite {
	t.Helper()
	s := &resumeSite{T: t, dir: t.TempDir(), entry: entry, harness: harness, mock: newMockFeishuOpenAPI(t)}
	for _, name := range []string{"claude", "codex", "agy", "pi"} {
		if err := testprog.WriteFile(filepath.Join(s.dir, name), []byte(strings.Replace(standInCLI, "DIR", s.dir, 1)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	s.mood("fine")
	h, cli := setupFeishuLiveHub(t, s.mock, false)
	h.nodes.DisconnectNode("nod_test")
	h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	s.feishu = cli
	s.hub.Store(h)
	if err := h.store.UpsertNode(t.Context(), domain.Node{ID: "nod_mac", Name: "mac", AuthTokenHash: store.HashToken("token-mac"), Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	s.tier(harness)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.shut.Load() {
			http.Error(w, "out of reach", http.StatusServiceUnavailable)
			return
		}
		s.hub.Load().nodes.ServeWS(w, r)
	}))
	t.Cleanup(srv.Close)
	s.url = "ws" + strings.TrimPrefix(srv.URL, "http")
	t.Cleanup(func() { s.leave(); s.hub.Load().StopFeishu(context.Background()) })
	s.arrive()
	return s
}

func (s *resumeSite) tier(harnesses ...domain.HarnessKind) {
	s.Helper()
	list := []map[string]string{}
	for _, h := range harnesses {
		list = append(list, map[string]string{"harness": string(h)})
	}
	if w := webCall(s.T, s.hub.Load(), "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": list, "is_default": true}, nil); w.Code != 200 {
		s.Fatalf("%d %s", w.Code, w.Body)
	}
}

func (s *resumeSite) arrive() {
	s.Helper()
	if err := s.launch().WaitConnected(s.Context()); err != nil {
		s.Fatal(err)
	}
}

// launch starts the device program, as the service manager does after a restart.
func (s *resumeSite) launch() *node.Daemon {
	s.Helper()
	bin := func(name string) string { return filepath.Join(s.dir, name) }
	s.claude = adapter.NewClaudeAdapter(bin("claude"), "")
	ads := map[domain.HarnessKind]protocol.HarnessAdapter{
		domain.HarnessCC:    s.claude,
		domain.HarnessCodex: adapter.NewCodexAdapter(bin("codex"), ""),
		domain.HarnessAgy:   adapter.NewAgyAdapter(bin("agy"), ""),
		domain.HarnessPi:    adapter.NewPiAdapter(bin("pi"), "", adapter.PiProviderConfig{}, nil),
	}
	var ready []domain.NodeHarness
	for kind := range ads {
		ready = append(ready, domain.NodeHarness{Harness: kind, Status: "ready"})
	}
	if signal.Ignored(os.Interrupt) {
		// So it is under test2json, and executors would inherit that and not hear a
		// stop before the next signal. The real program listens, which undoes it.
		signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	}
	ctx, cancel := context.WithCancel(s.Context())
	d, err := node.NewDaemon(ctx, node.DaemonConfig{NodeID: "nod_mac", NodeName: "mac", NodeDir: filepath.Join(s.dir, "node"), HubWSURL: s.url,
		BearerToken: "token-mac", Harnesses: ready, Adapters: ads, ShimSocketSeed: s.dir})
	if err != nil {
		cancel()
		s.Fatal(err)
	}
	go func() { _ = d.Run(ctx) }()
	s.leave = func() {
		cancel()
		_ = d.Close(context.Background())
		// The service manager starts the next one only after this one is gone.
		waitForCondition(s.T, 5*time.Second, func() bool { return !s.hub.Load().nodes.IsOnline("nod_mac") }, "device to leave")
	}
	return d
}

// restart replaces the Hub over the same database.
func (s *resumeSite) restart() {
	s.Helper()
	old := s.hub.Load()
	old.StopFeishu(context.Background())
	h := New(old.store, old.vault, old.cfg)
	h.SetFeishuClient(s.feishu)
	if _, err := h.RecoverMissionMailboxes(s.Context()); err != nil {
		s.Fatal(err)
	}
	s.hub.Store(h)
}

func (s *resumeSite) mood(what string, only ...string) {
	s.Helper()
	name := strings.Join(append([]string{"mood"}, only...), "-")
	if err := os.WriteFile(filepath.Join(s.dir, name), []byte(what), 0o600); err != nil {
		s.Fatal(err)
	}
}

func (s *resumeSite) move(from, to string) {
	s.Helper()
	if err := os.Rename(filepath.Join(s.dir, from), filepath.Join(s.dir, to)); err != nil {
		s.Fatal(err)
	}
}

// turns lists the executor's own conversation number for every sentence it got.
func (s *resumeSite) turns() []string { return s.read("turns") }

func (s *resumeSite) read(name string) []string {
	raw, _ := os.ReadFile(filepath.Join(s.dir, name))
	return strings.Fields(string(raw))
}

// say is the owner typing a sentence at this entry. The page names the
// conversation it has open, Feishu only knows the chat.
func (s *resumeSite) say(tid domain.ThreadID, text string) SendResult {
	s.Helper()
	h := s.hub.Load()
	s.sent++
	if s.entry == "飞书" {
		res, err := h.HandleFeishuInbound(s.Context(), FeishuInboundEvent{MessageID: "om_" + string(rune('a'+s.sent)), ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner",
			MsgType: "text", Text: text, ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(s.Context()))})
		if err != nil || res.ThreadID == "" {
			s.Fatalf("%s: %+v %v", text, res, err)
		}
		return res
	}
	body := map[string]string{"prompt": text, "cwd": ".", "tier": "workhorse"}
	if tid != "" {
		sess := openThread(s.T, h, tid).Session
		delete(body, "tier")
		body["thread_id"], body["node"], body["harness"], body["model"], body["effort"] = string(tid), "mac", string(sess.Harness), "default", "default"
	}
	via := viaLocal
	if s.entry == "域名" {
		via = viaDomain
	}
	return speak(s.T, h, "/api/v1/chat/send", body, via)
}

func (s *resumeSite) ends(tid domain.ThreadID, want ...domain.SessionStatus) stopView {
	s.Helper()
	var v stopView
	waitForCondition(s.T, 15*time.Second, func() bool {
		v = openThread(s.T, s.hub.Load(), tid)
		return slices.Contains(want, v.Session.Status) && !isEnding(s.hub.Load(), tid) // what is said in between waits
	}, "the turn to end as "+string(want[0]))
	return v
}

// settled has the owner agree on something with an executor that then leaves
// its memory, so that the next sentence has to open the conversation again.
func (s *resumeSite) settled() (SendResult, string) {
	s.Helper()
	first := s.say("", "先定下端口用 8080")
	s.ends(first.ThreadID, domain.SessionCompleted)
	s.leave()
	s.arrive()
	return first, s.turns()[0]
}

// goesOn says "继续" and expects the same session to end its turn like that.
func (s *resumeSite) goesOn(first SendResult, want domain.SessionStatus) {
	s.Helper()
	next := s.say(first.ThreadID, "继续")
	if next.ThreadID != first.ThreadID || next.SessionID != first.SessionID || next.Harness != first.Harness {
		s.Fatalf("went on in %s %s on %s, want %s %s on %s", next.ThreadID, next.SessionID, next.Harness, first.ThreadID, first.SessionID, first.Harness)
	}
	s.ends(first.ThreadID, want)
}

func (s *resumeSite) busyWith(n int) {
	s.Helper()
	waitForCondition(s.T, 10*time.Second, func() bool { return len(s.turns()) == n }, "the executor to start working")
}

// The owner settles something, asks for the work, and the work is cut short.
// "继续" has to reach the same conversation inside the executor, whatever cut it
// and wherever the owner says it.
func TestContinueReachesTheSameNativeSession(t *testing.T) {
	cuts := []struct {
		name, mood string
		cut        func(*resumeSite, domain.ThreadID)
	}{
		{"点停止", "busy", func(s *resumeSite, tid domain.ThreadID) {
			mustStop(s.T, s.hub.Load(), tid, "停止")
			s.ends(tid, domain.SessionInterrupted)
		}},
		{"报错", "503", func(s *resumeSite, tid domain.ThreadID) { s.ends(tid, domain.SessionFailed) }},
		{"限流", "429", func(s *resumeSite, tid domain.ThreadID) { s.ends(tid, domain.SessionPausedQuota) }},
		// The device lives in the same program, so both go. The owner does not
		// wait for it to be back: it comes after the sentence, which then decides
		// and the turn does not go on by itself first.
		{"服务重启", "busy", func(s *resumeSite, _ domain.ThreadID) {
			s.leave()
			s.restart()
		}},
		{"设备重启", "busy", func(s *resumeSite, tid domain.ThreadID) {
			// It goes on by itself only if its device has told that it may.
			waitForCondition(s.T, 15*time.Second, func() bool {
				open, err := s.hub.Load().store.OpenDeliveries(s.Context())
				return err == nil && slices.ContainsFunc(open, func(d store.Delivery) bool { return d.Item.ThreadID == tid && d.Reversible })
			}, "the device to say that the turn can go on")
			s.leave()
			s.mood("fine")
			s.arrive()
			s.ends(tid, domain.SessionCompleted) // by itself
			s.busyWith(3)
		}},
	}
	run := func(entry string, harness domain.HarnessKind) {
		t.Run(entry+"/"+string(harness), func(t *testing.T) {
			for _, c := range cuts {
				t.Run(c.name, func(t *testing.T) {
					t.Parallel()
					s := newResumeSite(t, entry, harness)
					first := s.say("", "先定下端口用 8080")
					s.ends(first.ThreadID, domain.SessionCompleted)
					s.mood(c.mood)
					if work := s.say(first.ThreadID, "开始改配置"); work.ThreadID != first.ThreadID || work.SessionID != first.SessionID {
						t.Fatalf("the work itself moved: %+v", work)
					}
					s.busyWith(2)
					c.cut(s, first.ThreadID)
					s.mood("fine")
					next := s.say(first.ThreadID, "继续")
					if c.name == "服务重启" {
						s.launch()
					}
					if next.ThreadID != first.ThreadID {
						t.Fatalf("another conversation took over (%s)", next.RouteReason)
					}
					v := s.ends(first.ThreadID, domain.SessionCompleted)
					heard, times := "端口用 8080 开始改配置 继续", 3
					if c.name == "设备重启" {
						heard, times = "端口用 8080 开始改配置 ", 4
					}
					if got := s.turns(); len(got) != times || len(slices.Compact(slices.Clone(got))) != 1 {
						t.Errorf("the executor was handed %v, want the same one %d times", got, times)
					}
					if answer := v.Messages[len(v.Messages)-1].Content; !strings.Contains(answer, heard) || !strings.HasSuffix(strings.TrimSpace(answer), "继续") {
						t.Errorf("it only remembers: %s", answer)
					}
					if v.Session.ID != first.SessionID || v.Session.Harness != harness {
						t.Errorf("went on in %s on %s, want %s on %s", v.Session.ID, v.Session.Harness, first.SessionID, harness)
					}
				})
			}
		})
	}
	for _, entry := range []string{"本机", "域名", "飞书"} {
		run(entry, domain.HarnessCC)
		run(entry, domain.HarnessCodex)
	}
	run("本机", domain.HarnessAgy)
	run("本机", domain.HarnessPi)
}

var allExecutors = map[domain.HarnessKind]string{domain.HarnessCC: "claude", domain.HarnessCodex: "codex", domain.HarnessAgy: "agy", domain.HarnessPi: "pi"}

func forEachExecutor(t *testing.T, run func(s *resumeSite, name string)) {
	for harness, name := range allExecutors {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(newResumeSite(t, "本机", harness), name)
		})
	}
}

// The executor's own record of the conversation is gone for good. The owner
// must not be stuck with it, and must not lose it over a single failure either.
func TestLostConversationIsGivenUpAfterTwoTries(t *testing.T) {
	check := func(s *resumeSite, _ string) {
		first, old := s.settled()
		s.move("said-"+old, "lost")
		s.goesOn(first, domain.SessionFailed)
		s.goesOn(first, domain.SessionFailed)
		third := s.say(first.ThreadID, "继续")
		if third.ThreadID != first.ThreadID || third.SessionID == first.SessionID || third.Harness != first.Harness {
			s.Fatalf("the third try went to %+v", third)
		}
		s.ends(first.ThreadID, domain.SessionCompleted)
		s.goesOn(third, domain.SessionCompleted)
		if got := s.read("opens"); len(got) < 4 || !slices.Equal(got[:4], []string{"new", old, old, "new"}) {
			s.Fatalf("opened %v, want %s twice and then a new one", got, old)
		}
		if got := s.turns(); len(got) != 3 || got[1] == old || got[2] != got[1] {
			s.Fatalf("sentences went to %v", got)
		}
		// The new one has only the hand-over note to know the port from.
		told := strings.ReplaceAll(strings.Join(s.read("told"), " "), `\`, "")
		if strings.Count(told, `"用户":"先定下端口用 8080"`) != 1 {
			s.Fatalf("the new conversation was told %s", told)
		}
		why := 0
		for _, m := range openThread(s.T, s.hub.Load(), first.ThreadID).Messages {
			if m.SenderType == "system" && m.Content == "已换新会话，原因是原会话连着两次打不开"+carried {
				why++
			}
		}
		if why != 1 || third.Notice == "" {
			s.Fatalf("the reason is given %d times, %q in the reply", why, third.Notice)
		}
	}
	forEachExecutor(t, check)
	t.Run("飞书", func(t *testing.T) {
		t.Parallel()
		check(newResumeSite(t, "飞书", domain.HarnessCC), "claude")
	})
}

// A conversation that got too large would be refused again whole. "Continue" has to
// begin a new one, and the owner is told why.
func TestTooLargeConversationIsLeftAtOnce(t *testing.T) {
	forEachExecutor(t, func(s *resumeSite, name string) {
		if name != "codex" && name != "claude" {
			return // it has no status of its own for that
		}
		first, old := s.settled()
		s.mood("413")
		s.goesOn(first, domain.SessionFailed)
		if said := openThread(s.T, s.hub.Load(), first.ThreadID).said(); !strings.Contains(said, "request_too_large") {
			s.Fatalf("it ended with %s", said)
		}
		s.mood("fine")
		next := s.say(first.ThreadID, "继续")
		s.ends(first.ThreadID, domain.SessionCompleted)
		if next.SessionID == first.SessionID || next.Harness != first.Harness || !strings.HasPrefix(next.Notice, "已换新会话，原因是原会话太大，模型收不下") {
			s.Fatalf("it went on in %+v", next)
		}
		if got := s.turns(); got[len(got)-1] == old {
			s.Fatalf("sentences went to %v", got)
		}
	})
}

func TestOneFailedOpeningKeepsTheConversation(t *testing.T) {
	forEachExecutor(t, func(s *resumeSite, _ string) {
		first, old := s.settled()
		for range 2 {
			s.move("said-"+old, "away")
			s.goesOn(first, domain.SessionFailed)
			s.move("away", "said-"+old)
			s.goesOn(first, domain.SessionCompleted)
			s.leave()
			s.arrive()
		}
		if got := s.turns(); !slices.Equal(got, []string{old, old, old}) {
			s.Fatalf("sentences went to %v, want %s", got, old)
		}
	})
}

// None of these says anything about the conversation, however often it happens.
func TestTroubleElsewhereNeverCostsTheConversation(t *testing.T) {
	forEachExecutor(t, func(s *resumeSite, name string) {
		first, old := s.settled()
		s.mood("429")
		for range 4 {
			s.goesOn(first, domain.SessionPausedQuota)
		}
		s.mood("503")
		for range 4 {
			s.goesOn(first, domain.SessionFailed)
		}
		s.leave()
		s.arrive()
		s.move(name, "not-installed")
		for range 3 {
			s.goesOn(first, domain.SessionFailed)
		}
		s.move("not-installed", name)
		s.mood("fine")
		s.goesOn(first, domain.SessionCompleted)
		if got := s.turns(); len(got) != 10 || slices.ContainsFunc(got, func(ref string) bool { return ref != old }) {
			s.Fatalf("sentences went to %v, want %s ten times", got, old)
		}
	})
}

// Feishu names a tier with every sentence. The other executor of that tier is
// there for new work, not to take over a conversation it knows nothing about.
func TestFeishuStaysWithTheExecutorThatKnows(t *testing.T) {
	for mood, end := range map[string]domain.SessionStatus{"503": domain.SessionFailed, "429": domain.SessionPausedQuota} {
		t.Run(mood, func(t *testing.T) {
			t.Parallel()
			s := newResumeSite(t, "飞书", domain.HarnessCC)
			first, old := s.settled()
			s.mood(mood)
			s.goesOn(first, end)
			s.tier(domain.HarnessCodex, domain.HarnessCC)
			s.mood("fine")
			s.goesOn(first, domain.SessionCompleted)
			if got := s.turns(); !slices.Equal(got, []string{old, old, old}) {
				t.Fatalf("sentences went to %v, want %s", got, old)
			}
		})
	}
}

// A limit makes Alex move the work to the tier's other executor by itself. From
// then on that one knows, and "继续" has to stay with it like with any other.
func TestContinueAfterAlexSwitchedExecutors(t *testing.T) {
	for _, entry := range []string{"本机", "域名", "飞书"} {
		t.Run(entry, func(t *testing.T) {
			t.Parallel()
			s := newResumeSite(t, entry, domain.HarnessCC)
			rules := map[string]any{"revision": 0, "markdown": "回答要短", "on": true}
			if w := webCall(t, s.hub.Load(), "PUT", "/api/v1/settings/instructions", rules, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			first, _ := s.settled()
			s.tier(domain.HarnessCC, domain.HarnessCodex)
			switched := func(limited string, turns int, now domain.HarnessKind) SendResult {
				s.mood("429", limited)
				s.say(first.ThreadID, "继续")
				s.busyWith(turns)
				moved := s.ends(first.ThreadID, domain.SessionCompleted).Session
				if moved.Harness != now {
					t.Fatalf("the limit left it on %s", moved.Harness)
				}
				s.mood("fine", limited)
				s.hub.Load().circuit.ResetNode("nod_mac")
				return SendResult{ThreadID: first.ThreadID, SessionID: moved.ID, Harness: now}
			}
			s.goesOn(switched("claude", 3, domain.HarnessCodex), domain.SessionCompleted)
			s.goesOn(switched("codex", 6, domain.HarnessCC), domain.SessionCompleted)
			if got := s.turns(); len(got) != 7 || got[3] != got[2] || got[4] != got[2] || got[6] != got[5] {
				t.Fatalf("sentences went to %v", got)
			}
		})
	}
}

// The device is still away, so nobody knows how far the turn got.
func TestContinueWhileTheDeviceIsAway(t *testing.T) {
	s := newResumeSite(t, "本机", domain.HarnessCC)
	first := s.say("", "先定下端口用 8080")
	s.ends(first.ThreadID, domain.SessionCompleted)
	s.mood("busy")
	s.say(first.ThreadID, "开始改配置")
	s.busyWith(2)
	s.leave()
	s.hub.Load().startedAt = time.Now().Add(-time.Minute)
	s.say(first.ThreadID, "继续")
	wantWaiting(t, s.hub.Load(), first.ThreadID, "held", "设备 mac 不在线，等它回来再发。", "继续")
	s.mood("fine")
	s.arrive()
	v := s.ends(first.ThreadID, domain.SessionCompleted)
	if got := s.turns(); len(got) != 3 || got[2] != got[0] || v.Session.ID != first.SessionID {
		t.Fatalf("the executor was handed %v in %s", got, v.Session.ID)
	}
}

// On a device with a grant Claude used to get the owner's profile and what they
// had it remember with the first turn only, in a system prompt that it forgets
// with that turn. A conversation from then is told once more.
func TestClaudeKeepsWhatItIsToldUnderAGrant(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	s := newResumeSite(t, "本机", domain.HarnessCC)
	inSettings(t, s.hub.Load(), "auto")
	s.leave()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	grant := protocol.WorkspaceGrant{Work: filepath.Join(root, "work"), Scratch: filepath.Join(root, "scratch")}
	for _, dir := range []string{grant.Work, grant.Scratch} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(grant)
	if err := os.WriteFile(filepath.Join(s.dir, "node", "workspace-grant.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s.hub.Load().cfg.HomeDir = t.TempDir()
	s.arrive()
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"PUT", "/api/v1/settings", map[string]any{"revision": "new", "name": "林舟", "on": true}},
		{"POST", "/api/v1/settings/memories", map[string]string{"title": "蓝鸟", "content": "蓝鸟周五交付"}},
	} {
		if w := webCall(t, s.hub.Load(), c.method, c.path, c.body, nil); w.Code != 200 {
			t.Fatalf("%s: %d %s", c.path, w.Code, w.Body)
		}
	}
	var tid domain.ThreadID
	told := func(text string, want int) {
		t.Helper()
		tid = s.say(tid, text).ThreadID
		s.ends(tid, domain.SessionCompleted)
		all, _ := os.ReadFile(filepath.Join(s.dir, "told"))
		for _, what := range []string{"林舟", "蓝鸟周五交付"} {
			if n := strings.Count(string(all), what); n != want {
				t.Errorf("after %q Claude has %q %d times, want %d:\n%s", text, what, n, want, all)
			}
		}
	}
	told("蓝鸟的端口用 8080", 1)
	told("蓝鸟再改一处", 1)
	if _, err := s.hub.Load().store.Writer().Exec(`UPDATE system_state SET key=replace(key,'kept_context:','turn_context:')`); err != nil {
		t.Fatal(err)
	}
	told("蓝鸟再改一处", 2)
	told("蓝鸟再改一处", 2)
	if n := slices.Compact(s.turns()); len(n) != 1 {
		t.Errorf("not one conversation: %v", n)
	}
}
