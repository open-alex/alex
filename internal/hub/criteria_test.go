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
			if again := next("接着做"); strings.Contains(again, "每项都有负责人") {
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
