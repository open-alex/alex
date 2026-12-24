package store

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const planOne = `{"action":"work","task":"核对输出","check":"预期值相同"}`
const passOne = `{"action":"passed","summary":"已核对","evidence":"go test PASS"}`
const failOne = `{"action":"failed","summary":"不一致","evidence":"go test FAIL"}`

func startAdvanceTest(t *testing.T, steps int) (*Store, domain.MissionID) {
	t.Helper()
	s, _ := openTestStore(t)
	m, _, err := s.CreateMission(t.Context(), domain.Mission{AgentID: "agt", Title: "版本"}, "核对版本", nil, []string{"版本相同"}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	first := MissionMailboxItem{RequestID: "test", RequestHash: "h", NodeName: "node", CWD: "/tmp/example", Harness: "codex", Advance: &MissionAdvance{Phase: "review", State: "queued", Revision: 1, Remaining: steps}}
	a, err := s.StartAdvance(t.Context(), m.ID, first)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.StartAdvance(t.Context(), m.ID, first)
	if err != nil || again.ID != a.ID {
		t.Fatal("duplicate start")
	}
	first.RequestHash = "different"
	if _, err := s.StartAdvance(t.Context(), m.ID, first); err == nil {
		t.Fatal("request id incorrectly reused")
	}
	return s, m.ID
}

func finishAdvanceTest(t *testing.T, s *Store, mid domain.MissionID, text string, intervene func(string)) MissionMailboxItem {
	t.Helper()
	return finishAdvanceAnswers(t, s, mid, []string{text}, intervene)
}

// finishAdvanceAnswers gives all the answers of a turn in one message, as Claude does.
func finishAdvanceAnswers(t *testing.T, s *Store, mid domain.MissionID, answers []string, intervene func(string)) MissionMailboxItem {
	t.Helper()
	text := strings.Join(answers, "\n\n")
	ctx := t.Context()
	item, err := s.ClaimNextMissionMailboxItem(ctx, mid)
	if err != nil || item == nil {
		t.Fatalf("missing pending turn: %v", err)
	}
	if err := s.BindMissionRun(ctx, mid, item.ID, "th", "ses", "node", "in"); err != nil {
		t.Fatal(err)
	}
	if intervene != nil {
		intervene(item.ID)
	}
	if text != "" {
		msg, err := s.AppendMessage(ctx, domain.Message{ThreadID: "th", SessionID: "ses", SenderType: "assistant", Content: text})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.LinkMissionReply(ctx, mid, item.ID, "ses", msg.ID, strings.TrimSpace(answers[len(answers)-1])); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.SettleMissionRun(ctx, mid, item.ID, "done", "", 3); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SettleMissionRun(ctx, mid, item.ID, "done", "", 3); err == nil {
		t.Fatal("settled twice")
	}
	history, err := s.ListMissionMailbox(ctx, mid)
	if err != nil {
		t.Fatal(err)
	}
	return history[len(history)-1]
}

func TestAdvanceStops(t *testing.T) {
	for _, tc := range []struct{ name, reply string }{
		{"ask", `{"action":"ask","summary":"目标版本？"}`},
		{"no work", `{"action":"ready","summary":"done"}`},
		{"no check", `{"action":"work","task":"run"}`},
		{"unexpected routing", `{"action":"work","task":"run","check":"x","node":"other"}`},
		{"missing", ""}, {"mixed", planOne + " trailing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, mid := startAdvanceTest(t, 1)
			it := finishAdvanceTest(t, s, mid, tc.reply, nil)
			if it.Advance.State != "blocked" || it.Advance.Summary == "" {
				t.Fatalf("should wait: %+v", it)
			}
			if tasks, err := s.ListTasksByMission(t.Context(), mid); err != nil || len(tasks) != 0 {
				t.Fatal("unexpected work")
			}
		})
	}
	for _, mode := range []string{"pause", "revise", "unknown", "manual", "stopped as it got done"} {
		t.Run(mode, func(t *testing.T) {
			s, mid := startAdvanceTest(t, 2)
			ctx := t.Context()
			finishAdvanceTest(t, s, mid, planOne, func(id string) {
				var err error
				switch mode {
				case "pause":
					err = s.PauseAdvance(ctx, mid)
				case "revise":
					_, _, err = s.ReviseMission(ctx, mid, "只看文档", nil, nil, "owner", "调整")
				case "stopped as it got done":
					_, err = s.writer.ExecContext(ctx, `UPDATE instructions SET delivery='sent' WHERE id=?`, id)
					if err == nil {
						_, err = s.RequestStop(ctx, id, time.Now())
					}
				case "unknown":
					err = s.MarkMissionUnknown(ctx, mid, id)
				case "manual":
					_, _, err = s.EnqueueMissionMailbox(ctx, mid, MissionMailboxItem{Instruction: "由我接手"})
				}
				if err != nil {
					t.Fatal(err)
				}
			})
			items, err := s.ListMissionMailbox(ctx, mid)
			if err != nil || items[0].Advance.State != "paused" || (mode != "manual" && len(items) != 1) || (mode == "manual" && (len(items) != 2 || items[1].Advance != nil)) {
				t.Fatalf("obsolete plan continued: %+v %v", items, err)
			}
		})
	}
}

func TestAdvanceDurableWork(t *testing.T) {
	ctx := t.Context()
	s, mid := startAdvanceTest(t, 1)
	job := finishAdvanceTest(t, s, mid, planOne, nil)
	if job.Advance.TaskID == "" || job.Advance.Remaining != 0 || job.CWD != "/tmp/example" || job.Harness != "codex" || job.NodeName != "node" {
		t.Fatalf("lost binding: %+v", job)
	}
	path := s.Path()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	s = reopened
	tasks, err := s.ListTasksByMission(ctx, mid)
	if err != nil || len(tasks) != 1 || tasks[0].ID != job.Advance.TaskID || tasks[0].Status != domain.TaskPending {
		t.Fatalf("task not durable: %+v", tasks)
	}
	snap := filepath.Join(t.TempDir(), "copy.db")
	if err := s.Backup(ctx, snap); err != nil {
		t.Fatal(err)
	}
	restored, err := Restore(ctx, snap, filepath.Join(t.TempDir(), "restored.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restored.Close() }()
	if _, err := restored.ClaimNextMissionMailboxItem(ctx, mid); err != ErrMissionReview {
		t.Fatal("restored queued action not quarantined")
	}
	if err := restored.ReviewMissionRun(ctx, mid, job.ID); err != nil {
		t.Fatal(err)
	}
	if v, err := restored.ClaimNextMissionMailboxItem(ctx, mid); err != nil || v != nil {
		t.Fatal("review replayed work")
	}
	if tasks, err := restored.ListTasksByMission(ctx, mid); err != nil || len(tasks) != 1 || tasks[0].Status != domain.TaskBlocked {
		t.Fatal("restored task still runnable")
	}
	finishAdvanceTest(t, s, mid, passOne, nil)
	if it := finishAdvanceTest(t, s, mid, planOne, nil); it.Advance.State != "paused" {
		t.Fatal("exceeded step limit")
	}
}

func TestAdvanceRequiresEvidence(t *testing.T) {
	for _, mode := range []string{"missing", "failed", "three", "paused"} {
		t.Run(mode, func(t *testing.T) {
			s, mid := startAdvanceTest(t, 5)
			job := finishAdvanceTest(t, s, mid, planOne, nil)
			switch mode {
			case "missing":
				it := finishAdvanceTest(t, s, mid, `{"action":"passed","summary":"ok"}`, nil)
				if it.Advance.State != "blocked" {
					t.Fatal("accepted unsupported success")
				}
			case "failed":
				finishAdvanceTest(t, s, mid, failOne, nil)
				if it := finishAdvanceTest(t, s, mid, `{"action":"ready","summary":"ok"}`, nil); it.Advance.State != "blocked" {
					t.Fatal("accepted failed work")
				}
			case "three":
				for i := range 3 {
					if i > 0 {
						finishAdvanceTest(t, s, mid, planOne, nil)
					}
					it := finishAdvanceTest(t, s, mid, failOne, nil)
					if i == 2 && it.Advance.State != "paused" {
						t.Fatal("did not stop after three failures")
					}
				}
			case "paused":
				if err := s.PauseAdvance(t.Context(), mid); err != nil {
					t.Fatal(err)
				}
				items, _ := s.ListMissionMailbox(t.Context(), mid)
				if items[1].ID != job.ID || items[1].Status != "cancelled" {
					t.Fatal("paused work still queued")
				}
			}
		})
	}
}

// Claude may have answered before, while a command was running. The step ends with
// its last answer. A decision within other words may be quoted, so it is not one.
func TestAdvanceReadsTheLastAnswer(t *testing.T) {
	const words = "测试在后台跑，跑完告诉你结果。"
	const quote = "没有通过，第 3 个用例还在失败。上一次的记录 last-run.json 里写的是：\n\n" + passOne
	for _, c := range []struct {
		name    string
		answers []string
		status  domain.TaskStatus
	}{
		{"words, then the decision", []string{words, passOne}, domain.TaskDone},
		{"long words, then the decision", []string{strings.Repeat(words, 200), passOne}, domain.TaskDone},
		{"another decision before it", []string{passOne, failOne}, domain.TaskFailed},
		{"a quote before it", []string{quote, failOne}, domain.TaskFailed},
		{"the decision over several lines", []string{words, "{\n  \"action\": \"passed\",\n  \"summary\": \"已核对\",\n  \"evidence\": \"go test PASS\"\n}\n"}, domain.TaskDone},
		{"words after the decision", []string{passOne, words}, domain.TaskBlocked},
		{"more on the line of the decision", []string{words, passOne + " 应该没问题"}, domain.TaskBlocked},
		{"what a file says", []string{quote}, domain.TaskBlocked},
		{"what a file says, after other words", []string{words, quote}, domain.TaskBlocked},
		{"what a file says, after its own decision", []string{failOne, quote}, domain.TaskBlocked},
		{"what it would say", []string{"测试还没跑完，现在不能下结论。全部通过的话我会这样回：\n\n" + passOne}, domain.TaskBlocked},
		{"what it would say, in a fence", []string{"测试还没跑完。通过的话会是：\n\n```json\n" + passOne + "\n```"}, domain.TaskBlocked},
		{"a decision that is not one", []string{words, `{"action":"passed","summary":"已核对","evidence":"go test PASS","node":"other"}`}, domain.TaskBlocked},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, mid := startAdvanceTest(t, 5)
			finishAdvanceTest(t, s, mid, planOne, nil)
			finishAdvanceAnswers(t, s, mid, c.answers, nil)
			tasks, err := s.ListTasksByMission(t.Context(), mid)
			if err != nil || len(tasks) != 1 || tasks[0].Status != c.status {
				t.Fatalf("%+v %v", tasks, err)
			}
		})
	}
}
