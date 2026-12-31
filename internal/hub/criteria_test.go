package hub

import (
	"fmt"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// Whoever works on a goal knows by what the owner tells that it is done and what he does
// not want, from the first sentence. It is said again only when it has changed.
func TestWorkKnowsWhatTheOwnerNamed(t *testing.T) {
	for where, tell := range ownerEntries {
		t.Run(where, func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid := tell(t, h, "", "把交付清单整理完").ThreadID
			cmd := nextDispatch(t, cmds)
			mid := domain.MissionID(asks(t, h, cmd, map[string]any{"action": "goal", "goal": "交付清单整理完", "milestones": []string{"每项都有负责人", "手机上能看", "导出一份 PDF"}})["mission_id"].(string))
			finishReply(t, h, cmd)
			next := func(words string) string {
				t.Helper()
				tell(t, h, tid, words)
				cmd = nextDispatch(t, cmds)
				finishReply(t, h, cmd)
				return cmd.LedgerBlock
			}
			has(t, next("先做第一项"), "交付清单整理完", "每项都有负责人", "手机上能看", "导出一份 PDF")
			// Only the numbered list to report against goes along with every turn.
			if again := next("接着做"); strings.Count(again, "每项都有负责人") != 1 || !strings.Contains(again, "[本人完成标准]") {
				t.Errorf("said again though nothing changed: %q", again)
			}

			m, _, err := h.store.ReviseMission(t.Context(), mid, "交付清单整理完", []string{"不改旧报价"}, []string{"每项都有负责人", "平板上能看", "导出一份 PDF"}, theOwner, "换了设备")
			if err != nil {
				t.Fatal(err)
			}
			told := next("继续")
			has(t, told, "不改旧报价", "平板上能看", "每项都有负责人")
			if strings.Contains(told, "手机上能看") {
				t.Errorf("still the old one: %q", told)
			}
			if err := h.store.ChangeMission(t.Context(), mid, store.MissionChange{Checked: &[]int{0}, Revision: m.CurrentRevisionNo}); err != nil {
				t.Fatal(err)
			}
			if told = next("再继续"); !strings.Contains(told, "（已完成）每项都有负责人") || strings.Contains(told, "（已完成）平板上能看") {
				t.Errorf("does not know what is done: %q", told)
			}

			// What does not fit is one call away.
			many := make([]string, 20)
			for i := range many {
				many[i] = fmt.Sprintf("标准%02d", i) + strings.Repeat("说得很细的要求", 20)
			}
			if _, _, err = h.store.ReviseMission(t.Context(), mid, "交付清单整理完", nil, many, theOwner, "写细了"); err != nil {
				t.Fatal(err)
			}
			has(t, next("按新的来"), "交付清单整理完", "不改旧报价", "标准00", "alex_mission_status")
			out, refused := calls(t, h, cmd, "alex_mission_status", nil)
			if refused != "" || len(out["criteria"].([]any)) != 20 || len(out["constraints"].([]any)) != 1 {
				t.Errorf("the record shows %v %v %q", out["criteria"], out["constraints"], refused)
			}
		})
	}
}

// A goal that takes several lines is told to its end, with all that he named beside it.
func TestALongGoalIsToldToItsEnd(t *testing.T) {
	const goal = "整理六月的交付清单。先对照合同逐项核对，再到仓库和测试环境确认做完没有；没做完的写明差什么、谁在做、哪天能好，做完的附截图和版本号。分两份：一份给客户，价格与付款条件照抄原文；一份只给我，另写风险和先催谁。两份都放进 docs，文件名带日期，旧文件一律不覆盖"
	limits := []string{"不替我联系客户", "合同原件不动", "测试环境只看，不重启也不改里面的数据，哪怕看起来像是坏的"}
	marks := []string{}
	for i := range 7 {
		marks = append(marks, fmt.Sprintf("标准%d：每一项都写着负责人和预计完成的日期，拿不准的单独列在最后，一起来问我，不要自己先定下来", i))
	}
	for where, tell := range ownerEntries {
		t.Run(where, func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid := tell(t, h, "", "整理交付清单").ThreadID
			cmd := nextDispatch(t, cmds)
			mid := domain.MissionID(asks(t, h, cmd, map[string]any{"action": "goal", "goal": goal, "milestones": marks})["mission_id"].(string))
			finishReply(t, h, cmd)
			if _, _, err := h.store.ReviseMission(t.Context(), mid, goal, limits, marks, theOwner, "补上约束"); err != nil {
				t.Fatal(err)
			}
			tell(t, h, tid, "先做第一项")
			cmd = nextDispatch(t, cmds)
			has(t, cmd.LedgerBlock, goal, limits[0], limits[1], "测试环境只看，不重启", "标准0：每一项", "标准6：每一项", "没写全，用 alex_mission_status 看")

			// One that is longer than a turn has room for is whole in the record.
			longer := goal + strings.Repeat("。每一处改动都写明依据", 40) + "。最后给我一句话的结论"
			if _, _, err := h.store.ReviseMission(t.Context(), mid, longer, nil, nil, theOwner, "写细了"); err != nil {
				t.Fatal(err)
			}
			if out, refused := calls(t, h, cmd, "alex_mission_status", nil); refused != "" || out["goal"] != longer || len(out["criteria"].([]any)) != 7 {
				t.Errorf("the record shows %v %q", out, refused)
			}
			finishReply(t, h, cmd)
		})
	}
}
