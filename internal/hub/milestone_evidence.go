package hub

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func milestoneInstruction(names []string) string {
	if len(names) == 0 {
		return ""
	}
	var list []string
	for i, name := range names {
		list = append(list, fmt.Sprintf("%d. %s", i+1, inOneLine(name)))
	}
	return "[本人完成标准] " + strings.Join(list, "；") + "。登记成果时在 alex_product 的 milestones 逐条填 number 和 evidence（命令及结果、提交、网址或截图），没做到或没验证则改填 reason 说明原因。"
}

func recordMilestones(ctx context.Context, h *Hub, mid domain.MissionID, turn string, reports []store.MilestoneReport, receipt map[string]any) {
	for i := range reports {
		r := &reports[i]
		r.Evidence = shorten(inOneLine(r.Evidence), longestProductNote)
		r.Reason = shorten(inOneLine(r.Reason), longestProductNote)
		if r.Reason != "" {
			r.Evidence = ""
		}
	}
	missing, err := h.store.RecordMilestones(ctx, mid, alexAuthor, turn, reports)
	if err != nil {
		deviceLog.Printf("products: milestone reports for %s: %v", mid, err)
		receipt["milestone_error"] = "成果已登记，未能保存完成标准的证据。"
	} else if len(missing) > 0 {
		receipt["reminder"] = "缺少证据：" + strings.Join(itemNames(missing), "；") + "。请在本轮用原 result.id 再调 alex_product 补 milestones（number 和 evidence，没做到或没验证填 reason 说明原因）。已经说明原因的不用重报。"
	}
}

type milestoneView struct {
	Count   int                   `json:"count"`
	Total   int                   `json:"total"`
	Missing []string              `json:"missing,omitempty"`
	Items   []store.MilestoneItem `json:"items,omitempty"`
	// These facts apply only to the specific commit. They do not prove a criterion.
	Verified []deliveryFact `json:"verified,omitempty"`
}
type deliveryFact struct {
	Commit  string `json:"commit"`
	Branch  string `json:"branch,omitempty"`
	Live    bool   `json:"live,omitempty"`
	Version string `json:"version,omitempty"`
}

func itemNames(items []store.MilestoneItem) []string {
	var names []string
	for _, item := range items {
		if item.Evidence == "" {
			names = append(names, fmt.Sprintf("%d. %s", item.Number, inOneLine(item.Text)))
		}
	}
	return names
}

func milestoneViews(ctx context.Context, h *Hub, ids []domain.MissionID) (map[domain.MissionID]*milestoneView, error) {
	lists, err := h.store.MilestoneReports(ctx, ids, alexAuthor)
	if err != nil {
		return nil, err
	}
	views := map[domain.MissionID]*milestoneView{}
	for mid, reports := range lists {
		items := reports.Items
		missing := itemNames(items)
		v := &milestoneView{Count: len(items) - len(missing), Total: len(items), Missing: missing, Items: items}
		if c := reports.Control; c.VerifiedJob() && (c.Job.Finish == "commit" || c.Job.Finish == "staging") {
			for _, ev := range c.Evidence {
				if ev.Step == "分支集成" && ev.Commit != "" {
					v.Verified = append(v.Verified, deliveryFact{Commit: ev.Commit, Branch: c.Job.Change.Branch})
				}
			}
		}
		for _, live := range reports.Live {
			v.Verified = append(v.Verified, deliveryFact{Commit: live.Commit, Live: true, Version: live.Version})
		}
		views[mid] = v
	}
	return views, nil
}

// A goal set in conversation can be attached to the product alone. Do not
// change the result's identity or its close action when projecting the review.
func resultMission(r store.Result) domain.MissionID {
	mid := r.Mission
	for _, p := range r.Products {
		if p.State == store.ProductReplaced || p.State == "dropped" || p.Mission == "" {
			continue
		}
		if mid != "" && mid != p.Mission {
			return ""
		}
		mid = p.Mission
	}
	return mid
}

// resultGoal is the goal that a list shows a result under. What is on record from
// before products named theirs, or from before its conversation was linked, goes by
// that conversation, unless the goal is the younger of the two.
func resultGoal(r store.Result) domain.MissionID {
	if mid := resultMission(r); mid != "" {
		return mid
	}
	if r.Mission != "" || slices.ContainsFunc(r.Products, func(p store.Product) bool { return p.Mission != "" }) {
		return "" // it was made for several
	}
	return r.Under
}

type reviewNote struct {
	Unchecked string         `json:"unchecked_note,omitempty"`
	Standards *milestoneView `json:"standards,omitempty"`
}

func resultNote(r store.Result, views map[domain.MissionID]*milestoneView) reviewNote {
	var notes []string
	for _, p := range r.Products {
		if note := strings.TrimSpace(p.Unchecked); p.State != store.ProductReplaced && p.State != "dropped" && note != "" && !slices.Contains(notes, note) {
			notes = append(notes, note)
		}
	}
	return reviewNote{Unchecked: strings.Join(notes, "；"), Standards: views[resultMission(r)]}
}

func deskReviews(ctx context.Context, h *Hub, p *Progress, results []store.Result) error {
	var ids []domain.MissionID
	for _, r := range results {
		if mid := resultMission(r); mid != "" {
			ids = append(ids, mid)
		}
	}
	for _, r := range p.Desk {
		if r.Mission != "" {
			ids = append(ids, r.Mission)
		}
	}
	for _, it := range p.Owner {
		if len(it.Criteria) > 0 {
			ids = append(ids, it.Mission)
		}
	}
	views, err := milestoneViews(ctx, h, ids)
	if err != nil {
		return err
	}
	for _, view := range views {
		view.Items = nil
	}
	notes := make(map[string]reviewNote, len(results))
	for _, r := range results {
		notes[r.ID] = resultNote(r, views)
	}
	byMatter := make(map[string]reviewNote)
	for i := range p.Desk {
		row := &p.Desk[i]
		if row.State == "replied" || row.State == delivered || row.State == unverified {
			row.reviewNote = notes[row.Result]
			row.Standards = cmp.Or(row.Standards, views[row.Mission])
			byMatter[row.ID] = row.reviewNote
		}
	}
	// The task pane also presents these same rows without the desk layout.
	for _, lane := range [][]ProgressItem{p.Done, p.Replied, p.Idle} {
		for i := range lane {
			lane[i].reviewNote = byMatter[lane[i].Matter]
		}
	}
	for i := range p.Owner {
		it := &p.Owner[i]
		if len(it.Criteria) > 0 {
			it.Standards = views[it.Mission]
		}
	}
	return nil
}
