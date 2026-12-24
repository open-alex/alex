package hub

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// mind has the classifier find that this sentence does away with the step that
// waits, that sure. The option is known by its words.
func (d *decider) mind(sentence string, sure float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.where, d.sure = map[string]string{sentence: "yes: the user does not want it done"}, sure
}

// counting is a turn that waits for the owner's approval of a command.
func counting(t *testing.T, h *Hub, mac *stopDevice, harness domain.HarnessKind) (SendResult, protocol.DispatchCommandParams) {
	t.Helper()
	res := chat(t, h, "看看导出目录里的表一共多少行", map[string]string{"harness": string(harness)})
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	mac.says(cmd, "1", "我先都找出来数一遍。")
	mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"command_id": cmd.CommandID, "approval_id": "apr_1", "payload": `{"command":"wc -l export/*.csv"}`})
	return res, cmd
}

func approvalIs(t *testing.T, h *Hub, id domain.ApprovalID, status domain.ApprovalStatus, by string) {
	t.Helper()
	a, err := h.lookupApproval(t.Context(), id)
	if err != nil || a.Status != status || a.Resolver != by {
		t.Fatalf("%s is %s by %q (%v), want %s by %q", id, a.Status, a.Resolver, err, status, by)
	}
}

// Said instead of approving, words go to the executor right away, and the step
// is refused only once they are there: the refusal is what sends it on.
func TestWordsInsteadOfApprovingGoStraightThrough(t *testing.T) {
	const words = "不用数了，说个大概就行"
	for name, c := range map[string]struct {
		harness domain.HarnessKind
		one     bool // of the two has been approved by then, and the turn goes on with it
	}{"claude": {domain.HarnessCC, false}, "codex": {domain.HarnessCodex, false}, "claude after one yes": {domain.HarnessCC, true}, "codex after one yes": {domain.HarnessCodex, true}} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac", func(d *stopDevice, n *domain.Node) { d.runs = append(d.runs, domain.HarnessCodex) })
			judge := sorted(t, h)
			judge.mind(words, .8)
			res, cmd := counting(t, h, mac, c.harness)
			mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"command_id": cmd.CommandID, "approval_id": "apr_2", "payload": `{"command":"du -sh export"}`})
			wait := []domain.ApprovalID{"apr_1", "apr_2"}
			if c.one {
				if err := h.ResolveApproval(t.Context(), "apr_1", true, "owner-web", ""); err != nil {
					t.Fatal(err)
				}
				mac.wait(protocol.MethodResolveApproval, 1, new(protocol.ResolveApprovalParams))
				wait = wait[1:]
			}
			mac.quick = func() { // by the time the device hears of the words, nothing is settled
				approvalIs(t, h, "apr_2", domain.ApprovalPending, "")
			}
			if out := tell(t, h, res.ThreadID, words, nil); out.Held || !out.Steered {
				t.Fatalf("%+v", out)
			}
			var told protocol.SteerTurnParams
			if mac.wait(protocol.MethodSteerTurn, 1, &told); told.Prompt != words || told.SessionID != cmd.SessionID {
				t.Fatalf("%+v", told)
			}
			state := judge.judgedBy()
			for i, id := range wait {
				var no protocol.ResolveApprovalParams
				if mac.wait(protocol.MethodResolveApproval, 2-len(wait)+i+1, &no); no.Approved {
					t.Fatalf("words approved of %s", no.ApprovalID)
				}
				approvalIs(t, h, id, domain.ApprovalDenied, changedMindBy)
			}
			wantWaiting(t, h, res.ThreadID, "", "")
			mac.answers(cmd, "大概一万行。")
			said := openThread(t, h, res.ThreadID).said()
			if !strings.Contains(said, "user: "+words) || strings.Count(said, words) != 1 || !strings.HasSuffix(strings.TrimSpace(said), "大概一万行。") || mac.count(protocol.MethodDispatchCommand) != 1 {
				t.Fatalf("it says\n%s", said)
			}
			if strings.Contains(state, "wc -l export/*.csv") == c.one || !strings.Contains(state, "du -sh export") || !strings.Contains(state, "多少行") || !strings.Contains(state, "我先都找出来数一遍") {
				t.Fatalf("it was judged by %s", state)
			}
		})
	}
}

// Said in a group, by others or by the owner, it is not what a step is given up for.
func TestWordsInAGroupGiveNothingUp(t *testing.T) {
	const words = "不用数了，说个大概就行"
	h, mac := ownerDesk(t)
	judge := sorted(t, h)
	judge.mind(words, .99)
	openFeishuGroup(t, h, "oc_ops")
	say := func(id, under, by, text, bound string) SendResult {
		t.Helper()
		out, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{ChatID: "oc_ops", ChatType: "group", MsgType: "text", IsMention: true, MessageID: id, ParentID: under, SenderID: by, Text: text, ownerBinding: bound})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := say("om_a", "", "ou_colleague", "看看导出目录里的表一共多少行", "")
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"command_id": cmd.CommandID, "approval_id": "apr_1", "payload": `{"command":"wc -l export/*.csv"}`})
	say("om_b", "om_a", "ou_colleague", words, "")
	say("om_c", "om_a", "ou_owner", words, feishuOwnerBinding(h.GetFeishuConfig(t.Context())))
	approvalIs(t, h, "apr_1", domain.ApprovalPending, "")
	if asked := judge.questions(); len(asked) != 0 || mac.count(protocol.MethodSteerTurn)+mac.count(protocol.MethodResolveApproval) != 0 {
		t.Fatalf("it was taken for a change of mind: %v", asked)
	}
	wantWaiting(t, h, first.ThreadID, store.FollowupHeld, "请先点那张批准卡片，这句随后送到", words, words)
}

func (d *decider) judgedBy() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.seen) == 0 {
		return ""
	}
	return d.seen[len(d.seen)-1]
}

// Whatever else is said waits for the button. No words are ever a yes.
func TestNoWordsApproveOfAStep(t *testing.T) {
	const words = "不用数了，说个大概就行"
	for name, c := range map[string]struct {
		say   string
		judge func(t *testing.T, h *Hub)
		deaf  *protocol.WireError
	}{
		"a yes":                                  {"可以", func(t *testing.T, h *Hub) { sorted(t, h).mind(words, .99) }, nil},
		"a yes after the button for another one": {"可以", func(t *testing.T, h *Hub) { sorted(t, h).mind(words, .99) }, nil},
		"not sure enough":                        {words, func(t *testing.T, h *Hub) { sorted(t, h).mind(words, .69) }, nil},
		"nobody to judge it":                     {words, func(*testing.T, *Hub) {}, nil},
		"the device is too old":                  {words, func(t *testing.T, h *Hub) { sorted(t, h).mind(words, .99) }, &protocol.WireError{Code: -32000, Message: "queued for next turn"}},
		"the judge has no trial": {words, func(t *testing.T, h *Hub) {
			d := newDecider(t)
			setClassifier(t, h, true, nil, d.candidate())
			d.mind(words, .99)
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			mac.deaf = c.deaf
			c.judge(t, h)
			res, cmd := counting(t, h, mac, domain.HarnessCC)
			given := 0
			if strings.Contains(name, "another") {
				mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"command_id": cmd.CommandID, "approval_id": "apr_0", "payload": `{"command":"ls export"}`})
				if err := h.ResolveApproval(t.Context(), "apr_0", true, "owner-web", ""); err != nil {
					t.Fatal(err)
				}
				mac.wait(protocol.MethodResolveApproval, 1, new(protocol.ResolveApprovalParams))
				given = 1
			}
			if out := tell(t, h, res.ThreadID, c.say, nil); !out.Held {
				t.Fatalf("%+v", out)
			}
			wantWaiting(t, h, res.ThreadID, store.FollowupHeld, "请先点那张批准卡片，这句随后送到", c.say)
			approvalIs(t, h, "apr_1", domain.ApprovalPending, "")
			if n := mac.count(protocol.MethodResolveApproval); n != given {
				t.Fatal("the device was given an answer")
			}
			if err := h.ResolveApproval(t.Context(), "apr_1", true, "owner-web", ""); err != nil {
				t.Fatal(err)
			}
			var yes protocol.ResolveApprovalParams
			if mac.wait(protocol.MethodResolveApproval, given+1, &yes); !yes.Approved {
				t.Fatal("the button did nothing")
			}
			mac.answers(cmd, "一共 12000 行。")
			if next := mac.dispatched(2); !strings.Contains(next.UserPrompt, c.say) {
				t.Fatalf("the next turn is about %q", next.UserPrompt)
			}
		})
	}
}
