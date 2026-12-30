package hub

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// programCall is something a program on this device can have Alex do. It is no
// more than what the owner reads on his page: Alex takes it from any program.
type programCall struct {
	at      string // the address as the Hub registers it
	name    string
	refused bool // no turn begins
	reads   bool // it speaks in a conversation of the owner's, where others only read
	run     func(w *tierDesk, id domain.ThreadID, title, words string) (code int, body string)
}

func (w *tierDesk) calls(method, path string, body any) (int, string) {
	w.Helper()
	got := webCall(w.T, w.h, method, path, body, notThePage)
	return got.Code, got.Body.String()
}

func programCalls() []programCall {
	type call = func(*tierDesk, domain.ThreadID, string, string) (int, string)
	says := func(at string, more map[string]any) call {
		return func(w *tierDesk, id domain.ThreadID, title, words string) (int, string) {
			w.d.says(decide.Say, title, 0.9)
			body := map[string]any{"prompt": words}
			maps.Copy(body, more)
			if more["thread_id"] == true {
				body["thread_id"] = id
			}
			return w.calls("POST", at, body)
		}
	}
	mission := func(action string, body func(id domain.ThreadID, words string) any) call {
		return func(w *tierDesk, id domain.ThreadID, _, words string) (int, string) {
			mid := w.goalIn(id, w.runs(id))
			return w.calls("POST", "/api/v1/missions/"+string(mid)+"/"+action, body(id, words))
		}
	}
	schedule := func(mode string) call {
		return func(w *tierDesk, _ domain.ThreadID, _, words string) (int, string) {
			code, body := w.calls("POST", "/api/v1/triggers", map[string]any{"kind": "interval", "schedule_expr": "24h", "prompt": words, "tier": "workhorse", "mode": mode, "permission_mode": "bypass"})
			var made domain.Trigger
			if code != 200 || json.Unmarshal([]byte(body), &made) != nil {
				return code, body
			}
			return w.calls("POST", "/api/v1/triggers/"+string(made.ID)+"/fire", nil)
		}
	}
	// What the owner said waits for the only slot, which the program then frees.
	frees := func(free func(w *tierDesk, other protocol.DispatchCommandParams) (int, string)) call {
		return func(w *tierDesk, _ domain.ThreadID, title, words string) (int, string) {
			elsewhere := chat(w.T, w.h, "起草发布说明", map[string]string{"harness": "cc", "cwd": "/work/notes"}).ThreadID
			w.mac.done(w.next())
			w.h.slots.SetCaps(map[domain.NodeID]int{w.mac.id: 1})
			other := w.runs(elsewhere)
			w.d.says(decide.Say, title, 0.9)
			w.home(words, "")
			w.quiet()
			return free(w, other)
		}
	}
	const chat, intake, missions, triggers = "/api/v1/chat/send", "/api/v1/intake/send", "/api/v1/missions/", "/api/v1/triggers/"
	fromFeishu := func(w *tierDesk, _ domain.ThreadID, title, words string) (int, string) {
		w.d.says(decide.Say, title, 0.9)
		return w.calls("POST", "/api/v1/channels/feishu/webhook", FeishuInboundEvent{MessageID: "om_x", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: words})
	}
	more := map[string]any{"thread_id": true, "permission_mode": "bypass"}
	return []programCall{
		{chat, "with more, in the conversation", true, false, says(chat, more)},
		{intake, "with more, in the conversation", true, false, says(intake, more)},
		{intake, "with more, and names the conversation", true, false, func(w *tierDesk, id domain.ThreadID, _, words string) (int, string) {
			return w.calls("POST", intake, map[string]any{"prompt": string(id) + " " + words, "permission_mode": "bypass"})
		}},
		{chat, "something new", false, false, says(chat, nil)},
		{chat, "in the conversation", false, true, says(chat, map[string]any{"thread_id": true})},
		{chat, "Alex finds the conversation", false, false, says(chat, map[string]any{"auto_route": true})},
		{chat, "with more, something new", true, false, says(chat, map[string]any{"permission_mode": "bypass"})},
		{chat, "what the owner said there and never went out", true, false, func(w *tierDesk, id domain.ThreadID, _, words string) (int, string) {
			breakSessions(w.T, w.h, true)
			said := map[string]any{"prompt": words, "thread_id": id, "external_msg_id": "web_lost", "effort": "high"} // in a session of its own
			if got := webCall(w.T, w.h, "POST", chat, said, nil); got.Code < 400 {
				w.Fatalf("wrong fixture: %s", got.Body)
			}
			breakSessions(w.T, w.h, false)
			delete(said, "thread_id")
			return w.calls("POST", chat, said)
		}},
		{intake, "Alex finds the conversation", false, false, says(intake, nil)},
		{intake, "in the conversation", false, true, says(intake, map[string]any{"thread_id": true})},
		{intake, "with more", true, false, says(intake, map[string]any{"permission_mode": "bypass"})},
		{missions, "instruct", false, true, mission("instruct", func(id domain.ThreadID, words string) any {
			return map[string]any{"thread_id": id, "instruction": words, "permission": "bypass", "permission_mode": "bypass"}
		})},
		{missions, "instruct, in a conversation of its own", false, true, mission("instruct", func(_ domain.ThreadID, words string) any {
			return map[string]any{"instruction": words}
		})},
		{missions, "advance", true, false, mission("advance", func(domain.ThreadID, string) any {
			return AdvanceRequest{Revision: 1, RequestID: "x", Node: "mac", Harness: domain.HarnessCC, CWD: hostedRepo, Steps: 2}
		})},
		{missions, "wait", true, false, mission("wait", func(id domain.ThreadID, words string) any {
			return map[string]any{"kind": "time", "at": "2020-01-01T00:00:00Z", "thread_id": id, "instruction": words}
		})},
		{missions, "answer", true, false, mission("answer", func(_ domain.ThreadID, words string) any { return map[string]any{"instruction": words} })},
		{missions, "review", true, false, mission("review/mbx_1", func(domain.ThreadID, string) any { return nil })},
		{triggers, "something new each time", true, false, schedule("")},
		{triggers, "goes on in its own", true, false, schedule("enqueue")},
		{"POST /api/v1/followups/{id}/resend", "given back", true, false, func(w *tierDesk, id domain.ThreadID, _, words string) (int, string) {
			return w.calls("POST", "/api/v1/followups/"+w.givenBack(id, words)+"/resend", nil)
		}},
		{"POST /api/v1/followups/{id}/now", "what waits there", true, false, func(w *tierDesk, id domain.ThreadID, _, words string) (int, string) {
			return w.calls("POST", "/api/v1/followups/"+w.waits(id, words, "")+"/now", nil)
		}},
		{"POST /api/v1/followups/{id}/stop-next/{turn}", "stop for waiting words", true, false, func(w *tierDesk, id domain.ThreadID, _, words string) (int, string) {
			return w.calls("POST", "/api/v1/followups/"+w.waits(id, words, "")+"/stop-next/turn", nil)
		}},
		{"POST /api/v1/followups/{id}/apart", "what waits there", true, false, func(w *tierDesk, id domain.ThreadID, _, words string) (int, string) {
			return w.calls("POST", "/api/v1/followups/"+w.waits(id, words, "")+"/apart", nil)
		}},
		{"POST /api/v1/routes/{id}/pick", "a question of Alex's", true, false, func(w *tierDesk, id domain.ThreadID, title, words string) (int, string) {
			return w.calls("POST", "/api/v1/routes/"+w.asked(words, title, "")+"/pick", map[string]any{"choice": decide.Say + "_" + string(id)})
		}},
		{"POST /api/v1/routes/{id}/move", "moved there", true, false, func(w *tierDesk, id domain.ThreadID, _, words string) (int, string) {
			return w.calls("POST", "/api/v1/routes/"+w.misplaced(words, "")+"/move", map[string]any{"thread_id": id})
		}},
		{"/api/v1/threads/", "stops another conversation", true, false, frees(func(w *tierDesk, other protocol.DispatchCommandParams) (int, string) {
			stops := w.mac.count(protocol.MethodInterruptTurn)
			code, body := w.calls("POST", "/api/v1/threads/"+string(other.ThreadID)+"/interrupt", map[string]any{})
			if code == 200 {
				w.mac.stopped(stops + 1)
				w.mac.killed(other)
			}
			return code, body
		})},
		{"/api/v1/threads/", "lets go of another conversation", true, false, frees(func(w *tierDesk, other protocol.DispatchCommandParams) (int, string) {
			return w.calls("POST", "/api/v1/threads/"+string(other.ThreadID)+"/detach", nil)
		})},
		{"POST /api/v1/sessions/{id}/handback", "gives another conversation back", true, false, frees(func(w *tierDesk, other protocol.DispatchCommandParams) (int, string) {
			return w.calls("POST", "/api/v1/sessions/"+string(other.SessionID)+"/handback", nil)
		})},
		{"POST /api/v1/sessions/{id}/detach", "lets go of another conversation", true, false, frees(func(w *tierDesk, other protocol.DispatchCommandParams) (int, string) {
			return w.calls("POST", "/api/v1/sessions/"+string(other.SessionID)+"/detach", nil)
		})},
		{"/api/v1/nodes/", "has the device do more at once", true, false, frees(func(w *tierDesk, _ protocol.DispatchCommandParams) (int, string) {
			return w.calls("PATCH", "/api/v1/nodes/mac", map[string]any{"name": "mac", "turns": 3})
		})},
		// A refused switch can resume the owner's queue via startQueued.
		// A program may neither begin the transfer nor disturb that queue.
		{"POST /api/v1/nodes/{device}/upgrade", "device update with work waiting", true, false, frees(func(w *tierDesk, _ protocol.DispatchCommandParams) (int, string) {
			before := w.h.slots.Status(w.mac.id)
			if before.Active != 1 || before.Queued != 1 {
				w.Fatalf("expected one active and one queued turn: %+v", before)
			}
			code, body := w.calls("POST", "/api/v1/nodes/"+string(w.mac.id)+"/upgrade", upgradeRequest{
				Action: "install", From: strings.Repeat("a", 40), SHA256: strings.Repeat("b", 64),
			})
			if code != 403 || w.mac.count(protocol.MethodDeviceUpdate) != 0 || w.h.slots.Status(w.mac.id) != before {
				w.Fatalf("device update from a program: %d %s, slots %+v", code, body, w.h.slots.Status(w.mac.id))
			}
			return code, body
		})},
		{"POST /api/v1/nodes/{device}/restart", "device restart with work waiting", true, false, frees(func(w *tierDesk, _ protocol.DispatchCommandParams) (int, string) {
			before := w.h.slots.Status(w.mac.id)
			code, body := w.calls("POST", "/api/v1/nodes/"+string(w.mac.id)+"/restart", restartRequest{Action: "restart"})
			if code != 403 || w.mac.count(protocol.MethodRestart) != 0 || w.h.slots.Status(w.mac.id) != before {
				w.Fatalf("device restart from a program: %d %s, slots %+v", code, body, w.h.slots.Status(w.mac.id))
			}
			return code, body
		})},
		{"/api/v1/settings/meet", "gets to know the owner", true, false, func(w *tierDesk, _ domain.ThreadID, _, _ string) (int, string) {
			return w.calls("POST", "/api/v1/settings/meet", map[string]any{"action": "begin"})
		}},
		{"webhook", "as if it came from Feishu", true, false, fromFeishu},
		{"recall", "as if Feishu took something back", true, false, frees(func(w *tierDesk, _ protocol.DispatchCommandParams) (int, string) {
			return w.calls("POST", "/api/v1/channels/feishu/recall", map[string]any{"message_id": "om_x"})
		})},
		{"webhook", "as if it came from Feishu, which is not set up", true, false, func(w *tierDesk, id domain.ThreadID, title, words string) (int, string) {
			if err := w.h.UnbindFeishu(w.Context()); err != nil {
				w.Fatal(err)
			}
			return fromFeishu(w, id, title, words)
		}},
	}
}

// A program can call Alex while it runs in a turn. Whichever address it takes, the
// turn that begins has no more than the settings and the conversation allow.
func TestNoProgramGetsFullAccessFromAConversation(t *testing.T) {
	for _, call := range programCalls() {
		for _, settings := range []domain.PermissionMode{domain.PermDefault, domain.PermAuto} {
			t.Run(strings.NewReplacer("/api/v1/", "", "/", " ").Replace(call.at)+", "+call.name+", "+string(settings), func(t *testing.T) {
				t.Parallel()
				w := newTierDesk(t)
				inSettings(t, w.h, string(settings))
				id, title := w.conversation(domain.PermBypass)
				code, body := call.run(w, id, title, lostWords)
				if call.refused {
					if code < 400 && call.at != "webhook" { // Feishu would only send it again
						t.Errorf("%d %s", code, body)
					}
					w.mac.noMore(w.seen)
					return
				}
				if code != 200 {
					t.Fatalf("%d %s", code, body)
				}
				cmd := w.next()
				if _, task, ok := strings.Cut(cmd.UserPrompt, "\n\n"); ok && call.at == "/api/v1/missions/" { // the goal stands in front of it
					cmd.UserPrompt = task
				}
				if call.reads {
					wantTurn(t, cmd, lostWords, domain.PermPlan)
				} else {
					wantTurn(t, cmd, lostWords, settings)
				}
				if cmd.By != "" {
					t.Errorf("the device hears that it is a turn of %q", cmd.By)
				}
				wantTier(t, w.h, id, "bypass")
			})
		}
	}
}

// Whoever adds an address that has turns begin has to say above what a program
// gets there. An address counts if its code leads to one of the functions that
// begin a turn.
func TestEveryAddressThatBeginsTurnsIsTried(t *testing.T) {
	begins := []string{"Send", "IntakeSend", "start", "startTurn", "sendInto", "carryOut", "sendQueued", "SendDispatch", "sendPromoted", "sendTogether", "keepWords"}
	const connects = "it connects Feishu. What is said there has its rows in startsOfTurns"
	elsewhere := map[string]string{
		"config": connects, "register/": connects, "start": connects, "test": connects,
		"PUT /api/v1/profiles/{id}/enabled": connects, "DELETE /api/v1/profiles/{id}": connects, "POST /api/v1/profiles/{id}/bot/{scan}": connects,
		"POST /api/v1/groups/switch": connects, "POST /api/v1/groups/close-all": connects,
		"POST /api/v1/choices/{id}/pick":              "only his page gets there, see TestWhoMayAskAndAnswer",
		"PUT /api/v1/desk":                            "only his page gets there, see TestDeskKeepsToTheTiers",
		"/api/v1/approvals/":                          "the turn it is about goes on. If that one is over, it gives back a slot as the others above do",
		"DELETE /api/v1/threads/{thread}/wait/{turn}": "nothing goes on there. What he added goes back to him, see TestWhatHeAddedComesAfterTheQuotaToo",
		"/api/v1/sessions/":                           "undoing calls off such a wait, like that",
		"POST /api/v1/threads/{thread}/terminal":      "only his page gets there, see TestWhoGetsThroughADoor",
	}
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string][]string{} // by the name of a function
	at := map[string][]string{}    // by address
	used := func(n ast.Node) (list []string) {
		name := func(x ast.Expr) {
			switch x := x.(type) {
			case *ast.Ident:
				list = append(list, x.Name)
			case *ast.SelectorExpr:
				if on, ok := x.X.(*ast.Ident); ok && on.Name == "h" {
					list = append(list, x.Sel.Name)
				} else if through, ok := x.X.(*ast.SelectorExpr); ok && (through.Sel.Name == "nodes" || through.Sel.Name == "feishuLive") {
					list = append(list, x.Sel.Name)
				}
			}
		}
		if x, ok := n.(ast.Expr); ok {
			name(x)
		}
		ast.Inspect(n, func(n ast.Node) bool {
			if x, ok := n.(*ast.CallExpr); ok {
				for _, x := range append([]ast.Expr{x.Fun}, x.Args...) {
					name(x)
				}
			}
			return true
		})
		return list
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Name.Name == "New" { // it only ties things together
				continue
			}
			calls[fn.Name.Name] = append(calls[fn.Name.Name], used(fn.Body)...)
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				x, ok := n.(*ast.CallExpr)
				if !ok || len(x.Args) != 2 {
					return true
				}
				registers := ""
				switch f := x.Fun.(type) {
				case *ast.SelectorExpr:
					registers = f.Sel.Name
				case *ast.Ident:
					registers = f.Name
				}
				if path, ok := x.Args[0].(*ast.BasicLit); ok && (registers == "HandleFunc" || registers == "handle") {
					at[strings.Trim(path.Value, `"`)] = used(x.Args[1])
				}
				return true
			})
		}
	}
	leads := func(from []string) bool {
		seen := map[string]bool{}
		for len(from) > 0 {
			name := from[0]
			if from = from[1:]; seen[name] {
				continue
			}
			if seen[name] = true; slices.Contains(begins, name) {
				return true
			}
			from = append(from, calls[name]...)
		}
		return false
	}
	tried := map[string]bool{}
	for _, call := range programCalls() {
		tried[call.at] = true
	}
	found := 0
	for _, path := range slices.Sorted(maps.Keys(at)) {
		if !leads(at[path]) {
			continue
		}
		if found++; !tried[path] && elsewhere[path] == "" {
			t.Errorf("%s can have a turn begin, and programCalls says nothing about it", path)
		}
		delete(tried, path)
	}
	if len(tried) > 0 || found < 10 {
		t.Errorf("%d addresses begin turns, and not these any more: %v", found, tried)
	}
}
