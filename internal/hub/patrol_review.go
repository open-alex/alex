package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const patrolQuietKey = "patrol:quiet"

func noticeID(kind, source string) string {
	return "notice_" + domain.ComputeHash(kind, source)[:24]
}

// The stable key survives a language or display-name change. The version
// protects a newer patrol (including an intervening restore) from an old tab.
type quietNotice struct {
	Until   time.Time
	Version string
}

func (h *Hub) patrolQuiet(ctx context.Context) (map[string]quietNotice, error) {
	state := map[string]quietNotice{}
	raw, err := h.store.GetSystemState(ctx, patrolQuietKey)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(raw), &state); err != nil || state == nil {
		return nil, errors.New("invalid patrol quiet state")
	}
	return state, nil
}

// Caller holds rsiMu. Keep the observations separate from the owner's choice
// so a refresh cannot undo it or move the 30-day deadline.
func (h *Hub) patrolNotices(ctx context.Context) ([]RSIProposal, []RSIProposal, error) {
	findings, err := h.savedNotices(ctx)
	if err != nil {
		return nil, nil, err
	}
	state, err := h.patrolQuiet(ctx)
	if err != nil {
		return nil, nil, err
	}
	shown, quiet := []RSIProposal{}, []RSIProposal{}
	now := h.now()
	for _, item := range findings {
		record := state[item.ID]
		item.Version = domain.ComputeHash(item.ID, item.CreatedAt.Format(time.RFC3339Nano), item.Evidence, record.Version)[:24]
		if record.Until.After(now) {
			item.QuietUntil = &record.Until
			quiet = append(quiet, item)
		} else {
			shown = append(shown, item)
		}
	}
	return shown, quiet, nil
}

type patrolGroup struct {
	ID        string                `json:"id"`
	Version   string                `json:"version"`
	Title     string                `json:"title"`
	Node      string                `json:"node"`
	Harness   domain.HarnessKind    `json:"harness"`
	Events    int                   `json:"events"`
	Threads   int                   `json:"threads"`
	Latest    time.Time             `json:"latest"`
	ThreadID  domain.ThreadID       `json:"thread_id"`
	MessageID domain.MessageID      `json:"message_id"`
	Goal      string                `json:"goal"`
	Checks    []string              `json:"checks"`
	Baseline  *store.PatrolBaseline `json:"baseline,omitempty"`
}

type trackedFailure struct {
	store.PatrolInvestigation
	Events  int `json:"events"`
	Threads int `json:"threads"`
}

// A session can fail more than once, recover, and change its model. Count
// the original events, then rank only the conversations still visible today.
func (h *Hub) patrolGroups(ctx context.Context) ([]patrolGroup, []trackedFailure, error) {
	until := h.now()
	failures, err := h.store.PatrolFailures(ctx, until.AddDate(0, 0, -14), until)
	if err != nil {
		return nil, nil, err
	}
	saved, err := h.store.PatrolMissions(ctx)
	if err != nil {
		return nil, nil, err
	}
	type groupKey struct {
		Node    domain.NodeID
		Harness domain.HarnessKind
		Class   domain.ErrorClass
	}
	type counts struct {
		last    store.PatrolFailure
		events  int
		threads map[domain.ThreadID]bool
	}
	allowed := map[domain.ThreadID]bool{}
	by := map[groupKey]*counts{}
	for _, event := range failures {
		if event.Feishu {
			if _, seen := allowed[event.ThreadID]; !seen {
				allowed[event.ThreadID] = h.localProfileAllowed(ctx, domain.Thread{ID: event.ThreadID, ChatID: event.ChatID})
			}
			if !allowed[event.ThreadID] {
				continue
			}
		}
		key := groupKey{event.NodeID, event.Harness, event.Class}
		if by[key] == nil {
			by[key] = &counts{last: event, threads: map[domain.ThreadID]bool{}}
		}
		c := by[key]
		c.events++
		c.threads[event.ThreadID] = true
	}
	type score struct {
		id string
		*counts
	}
	order := make([]score, 0, len(by))
	for key, c := range by {
		id := "issue_" + domain.ComputeHash(string(key.Node), string(key.Harness), string(key.Class))[:24]
		order = append(order, score{id, c})
	}
	slices.SortFunc(order, func(a, b score) int {
		if a.events != b.events {
			return b.events - a.events
		}
		if c := b.last.At.Compare(a.last.At); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	groups := []patrolGroup{}
	for _, g := range order[:min(3, len(order))] {
		f := g.last
		group := patrolGroup{
			ID: g.id, Node: nameOfDevice(ctx, h, f.NodeID), Harness: f.Harness,
			Title:  whyStopped("failed", trouble{class: f.Class}.String(), until).Why,
			Events: g.events, Threads: len(g.threads), Latest: f.At, ThreadID: f.ThreadID, MessageID: f.MessageID,
		}
		group.Goal = say.T("排查「%s」。近 14 天，%s 上的 %s 共出现 %d 次，涉及 %d 条对话。请先复现，再给出可审核的改动和验证结果。",
			group.Title, group.Node, feishuFriendlyHarnessName(string(group.Harness)), group.Events, group.Threads)
		group.Checks = []string{
			say.T("给出复现步骤，区分执行器、设备和服务端原因。"),
			say.T("说明改了什么，附上改动前后的同一项检查结果。"),
			say.T("记录实际生效日期，满 14 天后用相同的错误类别、设备和执行器复查。"),
		}
		group.Version = domain.ComputeHash(group.ID, string(f.MessageID), group.Goal)[:24]
		groups = append(groups, group)
	}
	// Always compare like with like. If a recorded group is no longer
	// among the top results, report its actual count, including zero.
	current := make(map[string]*counts, len(order))
	for _, g := range order {
		current[g.id] = g.counts
	}
	tracked := []trackedFailure{}
	for i := range saved {
		record := &saved[i]
		if j := slices.IndexFunc(groups, func(g patrolGroup) bool { return g.ID == record.Key }); j >= 0 {
			groups[j].Baseline = &record.Baseline
			continue
		}
		entry := trackedFailure{PatrolInvestigation: *record}
		if c := current[record.Key]; c != nil {
			entry.Events, entry.Threads = c.events, len(c.threads)
		}
		tracked = append(tracked, entry)
	}
	return groups, tracked, nil
}

func (h *Hub) showPatrolReview(w http.ResponseWriter, r *http.Request) {
	if !h.ownerWorkspace(r) || !onHisPage(h, r) {
		http.Error(w, say.T(ownerOnly), http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	h.rsiMu.Lock()
	shown, quiet, err := h.patrolNotices(ctx)
	h.rsiMu.Unlock()
	if err != nil {
		http.Error(w, say.T("暂时无法读取巡检记录。"), http.StatusInternalServerError)
		return
	}
	groups, tracked, err := h.patrolGroups(ctx)
	if err != nil {
		http.Error(w, say.T("暂时无法读取巡检记录。"), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proposals": shown, "acknowledged": quiet, "failures": groups, "tracked": tracked})
}

var errPatrolChanged = errors.New("patrol changed")

type patrolChange struct {
	Action  string `json:"action"`
	ID      string `json:"id"`
	Version string `json:"version"`
}

func (h *Hub) changePatrolReview(w http.ResponseWriter, r *http.Request) {
	var change patrolChange
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&change); err != nil || change.ID == "" || change.Version == "" ||
		!slices.Contains([]string{"record", "acknowledge", "restore"}, change.Action) {
		http.Error(w, say.T("无法识别这次巡检操作。"), http.StatusBadRequest)
		return
	}
	h.rsiMu.Lock()
	id, err := h.applyPatrolChange(r.Context(), change)
	h.rsiMu.Unlock()
	switch {
	case errors.Is(err, errPatrolChanged):
		http.Error(w, say.T("巡检结果已更新，请刷新后再试。"), http.StatusConflict)
	case err != nil:
		http.Error(w, say.T("没有保存这次操作，请重试。"), http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"mission_id": id})
	}
}

// All changes are manual. The owner gets a normal, unassigned mission with
// review criteria. Nothing is dispatched, moved, approved or sent here.
func (h *Hub) applyPatrolChange(ctx context.Context, change patrolChange) (domain.MissionID, error) {
	if change.Action == "record" {
		groups, _, err := h.patrolGroups(ctx)
		if err != nil {
			return "", err
		}
		for _, group := range groups {
			if group.ID != change.ID {
				continue
			}
			if group.Baseline != nil {
				return group.Baseline.Mission, nil
			}
			if group.Version != change.Version {
				break
			}
			agent, _, err := h.EnsureDefaults(ctx)
			if err != nil {
				return "", err
			}
			m, err := h.store.CreatePatrolMission(ctx, group.ID, store.PatrolBaseline{Events: group.Events, Threads: group.Threads},
				domain.Mission{AgentID: agent.ID, Title: say.T("排查%s", group.Title)}, group.Goal,
				[]string{say.T("变更须经本人审核，不自动发布或修改授权。")}, group.Checks)
			if err != nil {
				return "", err
			}
			h.bus.Publish("mission.updated", map[string]any{"mission_id": m.ID, "revision_no": m.CurrentRevisionNo})
			return m.ID, nil
		}
		return "", errPatrolChanged
	}
	shown, quiet, err := h.patrolNotices(ctx)
	if err != nil {
		return "", err
	}
	list := shown
	if change.Action == "restore" {
		list = quiet
	}
	for _, item := range list {
		if item.ID != change.ID || item.Version != change.Version {
			continue
		}
		state, err := h.patrolQuiet(ctx)
		if err != nil {
			return "", err
		}
		now := h.now()
		for id, v := range state {
			if !v.Until.After(now) && !slices.ContainsFunc(shown, func(item RSIProposal) bool { return item.ID == id }) {
				delete(state, id)
			}
		}
		record := quietNotice{Version: domain.NewID("ack")}
		if change.Action == "acknowledge" {
			record.Until = now.AddDate(0, 0, 30)
		}
		state[item.ID] = record
		data, err := json.Marshal(state)
		if err != nil {
			return "", err
		}
		return "", h.store.SetSystemState(ctx, patrolQuietKey, string(data))
	}
	return "", errPatrolChanged
}
