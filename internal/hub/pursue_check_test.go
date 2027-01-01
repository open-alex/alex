package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// twoPrograms is a desk whose device has two programs, and Claude does the work.
func twoPrograms(t *testing.T) *goalDesk {
	d := goalSite(t)
	d.mac.drop()
	d.mac = newStopDevice(t, d.h, "both", runs(domain.HarnessCC, domain.HarnessCodex))
	return d
}

// checker is the one who is asked to check what the conversation has come to.
func (d *goalDesk) checker(root protocol.DispatchCommandParams) protocol.DispatchCommandParams {
	d.t.Helper()
	cmd := d.next()
	if cmd.ThreadID == root.ThreadID || cmd.SessionID == root.SessionID || cmd.PermissionMode != domain.PermPlan || cmd.CWD != root.CWD || !strings.Contains(cmd.UserPrompt, "独立核对") {
		d.t.Fatalf("no check by itself: %+v", cmd)
	}
	return cmd
}

func finding(fails map[int]string, n int, left ...string) string {
	said := "看完了。\n\n| 标准 | 结论 | 依据 |\n|---|---|---|\n"
	for i := 1; i <= n; i++ {
		if why := fails[i]; why != "" {
			said += fmt.Sprintf("| %d | **没过** | %s |\n", i, why)
		} else {
			said += fmt.Sprintf("| %d | 过 | 逐行看过 |\n", i)
		}
	}
	for _, text := range left {
		said += "\n- 漏掉：" + text
	}
	return said
}

func (d *goalDesk) passes(root protocol.DispatchCommandParams, n int) {
	d.t.Helper()
	d.finish(d.checker(root), finding(nil, n))
}

func TestWhatLooksDoneIsCheckedBySomebodyElse(t *testing.T) {
	d := twoPrograms(t)
	mid, first := d.assign("")
	d.proves(first, 1)
	d.mac.works(first, "a")
	if _, refused := calls(t, d.h, first, "alex_product", map[string]any{
		"result":     map[string]any{"title": "核对报告", "summary": "对过了"},
		"products":   []map[string]any{{"kind": "finding", "title": "第 1 份", "note": "逐行对过，一致", "for": []int{1}}},
		"milestones": []map[string]any{{"number": 2, "evidence": "已完成"}},
	}); refused != "" {
		t.Fatal(refused)
	}
	d.finish(first, "都做完了，这句话不该让核对的人看到。")
	check := d.checker(first)
	if check.Harness != domain.HarnessCodex || first.Harness != domain.HarnessCC {
		t.Fatalf("%s checks its own work", check.Harness)
	}
	for _, want := range []string{"两份核对报告都由你负责到底", "甲的结果", `"evidence": "已完成"`, "逐行对过，一致"} {
		if !strings.Contains(check.UserPrompt, want) {
			t.Errorf("is not told %q:\n%s", want, check.UserPrompt)
		}
	}
	if strings.Contains(check.UserPrompt, "这句话不该") {
		t.Error("is told what the other one said about it")
	}
	if r := d.is(mid, goalUnderWay, 1); !strings.Contains(r.Reason, "核对") {
		t.Fatalf("%+v", r)
	}
	d.finish(check, finding(map[int]string{2: "只写了已完成，没有能打开的东西"}, 2))

	second := d.next()
	d.isRound(second, first.ThreadID, "第 2 轮", "1. 甲的结果（已有证据）", "2. 乙的结果（没做到：核对没过：只写了已完成", "没参与的另一个模型打开核对过", "第 2 条：只写了已完成")
	if items := criteriaOf(t.Context(), d.h, mid); items[0].Evidence == "" || items[1].Evidence != "" || !strings.Contains(items[1].Reason, "核对没过") {
		t.Fatalf("%+v", items)
	}
	d.proves(second, 2)
	d.finish(second, "乙补上了。")
	d.finish(d.checker(first), finding(nil, 2, "要用新表头"))
	d.rests()
	r := d.is(mid, goalMet, 2)
	if !strings.Contains(r.Reason, "Codex 逐条打开成果核对过了") || !strings.Contains(r.Reason, "没写进标准：要用新表头") || len(r.Checks) != 2 || r.Checks[0].State != checkRefused || r.Checks[1].State != checkPassed {
		t.Fatalf("%+v", r)
	}
	if missionStatus(t, d.h, mid) != domain.MissionActive {
		t.Fatal("it closed the goal")
	}
	w := webCall(t, d.h, "GET", "/api/v1/missions/"+string(mid), nil, viaDomain)
	var one struct{ Pursuit pursuitView }
	if err := json.Unmarshal(w.Body.Bytes(), &one); err != nil || len(one.Pursuit.Checks) != 2 || one.Pursuit.Checks[0].Thread != check.ThreadID || one.Pursuit.Checks[0].Found[1].Verdict != "fail" {
		t.Fatalf("%v %+v", err, one.Pursuit.Checks)
	}
}

// Nobody gives a verdict: first the one of another make, then the same one afresh. That is
// said, and it is left to him.
func TestACheckThatComesToNothing(t *testing.T) {
	d := twoPrograms(t)
	mid, cmd := d.assign("")
	d.proves(cmd, 1)
	d.proves(cmd, 2)
	d.finish(cmd, "都核对过了。")
	d.finish(d.checker(cmd), "看起来挺好的。")
	again := d.carries()
	if again.Harness != domain.HarnessCC || again.ThreadID == cmd.ThreadID || again.SessionID == cmd.SessionID {
		t.Fatalf("%+v", again)
	}
	d.fails(again, domain.ErrProtocol, 0)
	d.rests()
	if r := d.is(mid, goalMet, 1); !strings.Contains(r.Reason, "没能让另一个模型核对") || r.Checks[0].State != checkUnsure {
		t.Fatalf("%+v", r)
	}
}

// He says something while it is being checked. That comes first, and what there is then is
// checked anew.
func TestHeSaysSomethingDuringTheCheck(t *testing.T) {
	d := twoPrograms(t)
	mid, cmd := d.assign("")
	d.proves(cmd, 1)
	d.proves(cmd, 2)
	d.finish(cmd, "都核对过了。")
	check := d.checker(cmd)
	d.mac.works(check, "cli-check")
	ownerEntries["域名"](t, d.h, cmd.ThreadID, "表头改成新的")
	word := d.next()
	if word.ThreadID != cmd.ThreadID {
		t.Fatalf("it has to wait: %+v", word)
	}
	d.finish(word, "改好了。")
	if p := d.mac.stopped(1); p.SessionID != check.SessionID {
		t.Fatalf("stopped %s", p.SessionID)
	}
	d.passes(cmd, 2)
	d.rests()
	if r := d.is(mid, goalMet, 1); len(r.Checks) != 1 {
		t.Fatalf("%+v", r.Checks)
	}
}

func TestACheckSurvivesARestart(t *testing.T) {
	d := twoPrograms(t)
	mid, cmd := d.assign("")
	d.proves(cmd, 1)
	d.proves(cmd, 2)
	d.finish(cmd, "都核对过了。")
	check := d.checker(cmd)
	d.mac.works(check, "cli-check")
	d.h = rebootHub(t, d.h, d.mac, check.SessionID)
	d.rests()
	d.finish(check, finding(nil, 2))
	d.rests()
	d.is(mid, goalMet, 1)
}

func TestACheckThatTakesTooLong(t *testing.T) {
	d := twoPrograms(t)
	mid, cmd := d.assign("")
	d.proves(cmd, 1)
	d.proves(cmd, 2)
	d.finish(cmd, "都核对过了。")
	d.mac.works(d.checker(cmd), "cli-check")
	d.later(checkTakes + time.Minute)
	carryOn(t.Context(), d.h)
	if again := d.carries(); again.Harness != domain.HarnessCC {
		t.Fatalf("%+v", again)
	}
	d.is(mid, goalUnderWay, 1)
}

// The same criterion is refused again and again. He has to say what is to become of it.
func TestACriterionThatNeverPasses(t *testing.T) {
	d := twoPrograms(t)
	mid, cmd := d.assign("")
	d.proves(cmd, 1)
	for n := 1; n <= MissionMaxConsecutiveFailures; n++ {
		d.mac.works(cmd, "cli-"+string(cmd.SessionID))
		if _, refused := calls(t, d.h, cmd, "alex_product", map[string]any{
			"result":   map[string]any{"title": "核对报告", "summary": "对过了"},
			"products": []map[string]any{{"kind": "finding", "title": fmt.Sprintf("乙，第 %d 稿", n), "note": "逐行对过", "for": []int{2}}},
		}); refused != "" {
			t.Fatal(refused)
		}
		d.finish(cmd, "乙补上了。")
		d.finish(d.checker(cmd), finding(map[int]string{2: "第 7 行不一致。"}, 2))
		if n < MissionMaxConsecutiveFailures {
			cmd = d.next()
		}
	}
	d.rests()
	if r := d.is(mid, goalAsks, 3); !strings.Contains(r.Reason, "第 2 条连着 3 次核对没过：第 7 行不一致。说一声") {
		t.Fatalf("%+v", r.Reason)
	}
}

func TestReadVerdict(t *testing.T) {
	found, left := readVerdict("| 标准 | 结论 | 依据 |\n|---|---|---|\n| 2 | 过 | 跑了 `a \\| b`，没有差别 |\n| 1 | 大概过 | 像是对的 |\n\n- 漏掉：\n- 漏掉：要新表头\n", 3)
	if len(found) != 3 || len(left) != 1 || found[0].Verdict != "unseen" || found[1].Verdict != "pass" || found[1].Why != "跑了 `a | b`，没有差别" || found[2].Verdict != "unseen" {
		t.Fatalf("%+v %v", found, left)
	}
	// The last is what it was asked, read back.
	for _, none := range []string{"", "都做到了", "| 1 |", "| 9 | 过 | 没有这一条 |", "| 标准 | 结论 | 依据 |\n|---|---|---|\n| 编号 | 结论 | 依据 |"} {
		if found, _ := readVerdict(none, 2); found != nil {
			t.Errorf("%q is taken for a verdict", none)
		}
	}
}

// What it cannot open from there is for him to look at. If that is all of it, somebody else
// tries, and nobody says that it was checked.
func TestACheckThatCannotSeeEverything(t *testing.T) {
	d := twoPrograms(t)
	mid, cmd := d.assign("")
	d.proves(cmd, 1)
	d.proves(cmd, 2)
	d.finish(cmd, "都核对过了。")
	d.finish(d.checker(cmd), "| 1 | 看不到 | 要登录 |\n| 2 | 看不到 | 要登录 |")
	again := d.carries()
	if again.Harness != domain.HarnessCC {
		t.Fatalf("%+v", again)
	}
	d.finish(again, "| 1 | 过 | 看过 |\n| 2 | 看不到 | 网页要登录 |")
	d.rests()
	if r := d.is(mid, goalMet, 1); !strings.Contains(r.Reason, "有 1 条它看不到") || !strings.Contains(r.Reason, "第 2 条它看不到：网页要登录") || strings.Contains(r.Reason, "逐条") {
		t.Fatalf("%s", r.Reason)
	}
}
