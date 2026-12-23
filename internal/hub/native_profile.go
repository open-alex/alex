package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/collab"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

const nativeKey = "native-profile-v1"

type nativeSource struct {
	Node      domain.NodeID
	Name      string
	Query     collab.Query
	Inventory collab.Inventory
}

func (s nativeSource) key() string { return string(s.Node) + "/" + s.Query.Source }

type nativeReviewer struct {
	Node    domain.NodeID
	Harness string
}
type modelReceipt struct {
	nativeReviewer
	Result collab.Verdict
	Reused bool
}
type nativeJob struct {
	LastVerified       []nativeReviewer
	Summaries          []collab.Finding
	MaterialCount      int
	ThreadID           domain.ThreadID
	Fresh              bool
	Corrections        map[string]string
	Revision           int
	ID, Status, Digest string
	Days               int
	Automatic          bool
	Reviewed           bool
	At                 time.Time
	Sources            []nativeSource
	Reviewers          []nativeReviewer
	Receipts           []modelReceipt
	Findings           []collab.Finding
	Decisions          map[string]string
	Changed            []string
}
type nativeRequest struct {
	Text           string
	Action, Key    string
	Revision, Days int
	Sources        []nativeSource
	Reviewers      []nativeReviewer
	Automatic      bool
}
type nativeControl struct {
	sync.Mutex
	cancel context.CancelFunc
	active string
}

func (h *Hub) nativeState(ctx context.Context) (nativeJob, error) {
	var s nativeJob
	raw, e := h.store.GetSystemState(ctx, nativeKey)
	if errors.Is(e, sql.ErrNoRows) {
		return s, nil
	}
	if e != nil {
		return s, e
	}
	e = json.Unmarshal([]byte(raw), &s)
	return s, e
}
func (h *Hub) saveNative(ctx context.Context, s nativeJob) error {
	for _, row := range s.Sources {
		if len(row.Inventory.Extracts) != 0 {
			return say.Errorf("禁止保存模型输入")
		}
	}
	b, e := json.Marshal(s)
	if e != nil {
		return e
	}
	if len(b) > 40<<20 {
		return say.Errorf("画像证据超出上限，请缩短时间范围")
	}
	if e := h.store.SetSystemState(ctx, nativeKey, string(b)); e != nil {
		return e
	}
	if s.Status != "running" {
		return h.syncProfile(ctx)
	}
	return nil
}
func publicNative(s nativeJob) nativeJob {
	s.Sources = slices.Clone(s.Sources)
	s.Receipts = slices.Clone(s.Receipts)
	for i := range s.Receipts {
		s.Receipts[i].Result.Proposals = nil
	}
	for i := range s.Sources {
		if len(s.Sources[i].Inventory.Records) > 0 {
			counts := map[string]bool{}
			for _, r := range s.Sources[i].Inventory.Records {
				counts[r.ID] = true
			}
			s.Sources[i].Inventory.Sessions = len(counts)
		}
		s.Sources[i].Inventory.Evidence = nil
		s.Sources[i].Inventory.Records = nil
		s.Sources[i].Inventory.Extracts = nil
	}
	return s
}
func (h *Hub) nativeRead(ctx context.Context, s nativeSource) nativeSource {
	if !h.nodes.IsOnline(s.Node) {
		s.Inventory = collab.Inventory{Problem: say.T("设备离线")}
		return s
	}
	b, e := h.nodes.callRPC(ctx, s.Node, collab.Method, s.Query, 115*time.Second)
	var r collab.Inventory
	if e != nil || json.Unmarshal(b, &r) != nil || r.Source != s.Query.Source || len(r.Evidence) > 20000 || len(r.Projects) > 10000 {
		s.Inventory = collab.Inventory{Problem: reasonOr(e, say.T("设备未响应或尚未支持原生读取"))}
		return s
	}
	if s.Query.Account != "" && r.Account != s.Query.Account {
		r = collab.Inventory{Problem: say.T("用户或来源目录已变化")}
	}
	if r.Unreadable > 0 || r.Limited {
		r.Problem = say.T("部分记录未读完，请缩小范围或重新检查")
		r.Evidence = nil
	}
	s.Inventory = r
	return s
}
func (h *Hub) nativePreview(ctx context.Context, days int) ([]nativeSource, error) {
	nodes, e := h.store.ListNodes(ctx)
	if e != nil {
		return nil, e
	}
	var list []nativeSource
	for _, n := range nodes {
		for _, source := range []string{"codex", "cc"} {
			list = append(list, nativeSource{Node: n.ID, Name: n.Name, Query: collab.Query{Source: source, Days: days}})
		}
	}
	var wg sync.WaitGroup
	pool := make(chan struct{}, 8)
	for i := range list {
		wg.Go(func() {
			pool <- struct{}{}
			defer func() { <-pool }()
			s := h.nativeRead(ctx, list[i])
			s.Inventory.Evidence = nil
			s.Query.Account = s.Inventory.Account
			for _, p := range s.Inventory.Projects {
				s.Query.Projects = append(s.Query.Projects, p.ID)
			}
			list[i] = s
		})
	}
	wg.Wait()
	return list, nil
}
func (h *Hub) nativeHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in nativeRequest
	if r.Method == http.MethodPost {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || in.Days < 0 || in.Days > 365 {
			http.Error(w, say.T("请求无效"), 400)
			return
		}
		if in.Action == "preview" {
			if in.Days == 0 {
				in.Days = 90
			}
			list, e := h.nativePreview(ctx, in.Days)
			if e != nil {
				http.Error(w, say.T("清点失败"), 500)
				return
			}
			writeJSON(w, 200, map[string]any{"Sources": list})
			return
		}
	} else if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.native.Lock()
	defer h.native.Unlock()
	s, e := h.nativeState(ctx)
	if e != nil {
		http.Error(w, say.T("读取画像失败"), 500)
		return
	}
	if r.Method == http.MethodGet {
		if s.Status == "running" && s.ID != h.native.active {
			s.Status = "interrupted"
		}
		writeJSON(w, 200, publicNative(s))
		return
	}
	if in.Revision != s.Revision {
		http.Error(w, say.T("状态已变化，请刷新后核对"), http.StatusConflict)
		return
	}
	if in.Action == "sessions" {
		writeJSON(w, 200, s.sessions())
		return
	}
	if s.Decisions == nil {
		s.Decisions = map[string]string{}
	}
	if in.Action == "clear" || in.Action == "revoke" {
		if m, e := h.repoState(ctx); e == nil && m.UseSessions {
			empty := repositoryState{Revision: m.Revision}
			if err := h.saveRepoState(ctx, &empty); err != nil {
				http.Error(w, say.T("仓库清单已变化，请刷新后重试"), http.StatusConflict)
				return
			}
		}
		if h.native.cancel != nil {
			s.Status = "stopped"
			h.finishProfileReceipt(ctx, s, nil)
			h.native.cancel()
			h.native.cancel = nil
			h.native.active = ""
		}
		if in.Action == "clear" {
			s = nativeJob{Revision: s.Revision}
		} else {
			s.Sources = slices.DeleteFunc(s.Sources, func(row nativeSource) bool { return row.key() == in.Key })
			s.Receipts = nil
			s.Reviewed = false
			s.Reviewers = nil
			s.Digest = ""
			s.Automatic = false
			s.rebuild(h.now(), false)
		}
		s.Status = "stopped"
	} else if h.native.active != "" {
		http.Error(w, say.T("正在处理，请先停止或等待结果"), http.StatusConflict)
		return
	} else if in.Action == "run" || in.Action == "retry" || in.Action == "refresh" || in.Action == "regenerate" {
		if in.Action == "run" {
			if in.Days < 1 || len(in.Sources) == 0 || len(in.Sources) > 32 || len(in.Reviewers) != 0 && len(in.Reviewers) != 2 {
				http.Error(w, say.T("请选择来源与复核方式"), 400)
				return
			}
			seen := map[string]bool{}
			var sources []nativeSource
			for _, row := range in.Sources {
				n, err := h.store.GetNode(ctx, row.Node)
				q := row.Query
				if err != nil || q.Days != in.Days || !slices.Contains([]string{"cc", "codex"}, q.Source) || len(q.Account) != 24 || len(q.Projects) == 0 || len(q.Projects) > 10000 || seen[row.key()] {
					http.Error(w, say.T("来源已变化，请重新清点"), 400)
					return
				}
				q.Omit = nil
				q.Fresh = false
				q.Extract = false
				q.DiscoveryOnce = false
				seen[row.key()] = true
				sources = append(sources, nativeSource{Node: n.ID, Name: n.Name, Query: q})
			}
			if len(in.Reviewers) == 2 {
				a, b := in.Reviewers[0], in.Reviewers[1]
				if a.Node == b.Node || a.Harness != "codex" || b.Harness != "cc" || !h.nodes.IsOnline(a.Node) || !h.nodes.IsOnline(b.Node) {
					http.Error(w, say.T("请选择两个不同的在线设备"), 400)
					return
				}
			}
			if !slices.EqualFunc(s.Sources, sources, func(a, b nativeSource) bool {
				return a.key() == b.key() && a.Query.Account == b.Query.Account && a.Query.Days == b.Query.Days && slices.Equal(a.Query.Projects, b.Query.Projects)
			}) {
				s.Findings = nil
				s.Summaries = nil
				for k, d := range s.Decisions {
					if d == "pin" {
						delete(s.Decisions, k)
						delete(s.Corrections, k)
					}
				}
				s.Receipts = nil
				s.Digest = ""
				s.Reviewed = false
			}
			s.Sources = sources
			s.Days = in.Days
			s.Automatic = in.Automatic
			s.Reviewers = in.Reviewers
		} else if len(s.Sources) == 0 {
			http.Error(w, say.T("请先清点来源"), 400)
			return
		}
		if in.Action != "run" {
			s.Reviewers = nil
			if in.Action == "regenerate" && len(in.Reviewers) > 0 {
				if len(in.Reviewers) != 2 || in.Reviewers[0].Harness != "codex" || in.Reviewers[1].Harness != "cc" || in.Reviewers[0].Node == in.Reviewers[1].Node || !h.nodes.IsOnline(in.Reviewers[0].Node) || !h.nodes.IsOnline(in.Reviewers[1].Node) {
					http.Error(w, say.T("请选择两个不同的在线设备"), 400)
					return
				}
				s.Reviewers = in.Reviewers
			}
		}
		if err := h.startNative(ctx, &s, in.Action); err != nil {
			http.Error(w, say.T("无法登记画像任务"), 500)
			return
		}
		writeJSON(w, 202, publicNative(s))
		return
	} else {
		switch in.Action {
		case "correct":
			value := strings.TrimSpace(in.Text)
			if !slices.ContainsFunc(s.Findings, func(f collab.Finding) bool { return f.Key == in.Key }) || value == "" || utf8.RuneCountInString(value) > 200 || strings.ContainsAny(value, "\r\n\x00") || store.RedactAndBoundPreview(value, len(value)) != value {
				http.Error(w, say.T("请填写 200 字以内、不含凭据的更正"), 400)
				return
			}
			if s.Corrections == nil {
				s.Corrections = map[string]string{}
			}
			s.Corrections[in.Key] = value
			s.Decisions[in.Key] = "pin"
		case "pin", "reject", "forget", "undo":
			delete(s.Corrections, in.Key)
			if _, ok := collab.Lookup(in.Key); !ok {
				http.Error(w, say.T("未知画像条目"), 400)
				return
			}
			if in.Action == "pin" && !slices.ContainsFunc(s.Findings, func(f collab.Finding) bool { return f.Key == in.Key && !f.Conflict }) {
				http.Error(w, say.T("请先核对冲突"), http.StatusConflict)
				return
			}
			if in.Action == "undo" {
				delete(s.Decisions, in.Key)
			} else {
				s.Decisions[in.Key] = in.Action
			}
			if in.Action == "forget" {
				for i := range s.Sources {
					row := &s.Sources[i]
					row.Inventory.Evidence = slices.DeleteFunc(row.Inventory.Evidence, func(e collab.Evidence) bool { return e.Topic == in.Key })
				}
				s.Reviewed = false
				s.Receipts = nil
				s.Digest = ""
				s.rebuild(h.now(), false)
			}
		default:
			http.Error(w, say.T("操作无效"), 400)
			return
		}
	}
	s.Revision++
	if slices.Contains([]string{"clear", "revoke", "reject", "forget"}, in.Action) {
		e = noteForgotten(ctx, h)
	}
	if e = errors.Join(e, h.saveNative(ctx, s)); e != nil {
		http.Error(w, say.T("保存画像失败"), 500)
		return
	}
	writeJSON(w, 200, publicNative(s))
}

func (s *nativeJob) rebuild(now time.Time, refreshing bool) {
	all := map[string][]collab.Evidence{}
	unavailable := map[string]bool{}
	for _, row := range s.Sources {
		if row.Inventory.Problem == "" {
			all[row.key()] = row.Inventory.Evidence
		} else if refreshing {
			unavailable[row.key()] = true
		}
	}
	old := map[string]int{}
	for _, f := range s.Findings {
		old[f.Key] = f.Support + f.Against
	}
	prior := s.Findings
	cutoff := now.Add(-time.Duration(s.Days) * 24 * time.Hour)
	s.Findings = collab.Aggregate(all, cutoff)
	s.applySummaries(now)
	s.Changed = nil
	for _, f := range s.Findings {
		if old[f.Key] != f.Support+f.Against {
			s.Changed = append(s.Changed, f.Key)
		}
		delete(old, f.Key)
	}
	// An offline device does not revoke an owner-confirmed preference.
	// Never restore findings when a source was removed or its scope changed.
	for _, f := range prior {
		if _, missing := old[f.Key]; !missing || s.Decisions[f.Key] != "pin" || f.Last < cutoff.Unix() {
			continue
		}
		if slices.ContainsFunc(f.Sources, func(source string) bool { return unavailable[source] }) {
			s.Findings = append(s.Findings, f)
			delete(old, f.Key)
		}
	}
	for k := range old {
		if s.Decisions[k] == "pin" {
			delete(s.Decisions, k)
			delete(s.Corrections, k)
		}
		s.Changed = append(s.Changed, k)
	}
	sort.Strings(s.Changed)
}
func (h *Hub) startNative(ctx context.Context, s *nativeJob, action string) error {
	retry := action == "retry" || action == "scheduled" && s.Status != "done"
	s.Fresh = action == "regenerate"
	s.MaterialCount = 0
	if s.Fresh {
		s.Digest = ""
		s.Receipts = nil
		s.Reviewed = false
	}
	if err := h.profileReceipt(ctx, s, action); err != nil {
		return err
	}
	s.ID = domain.NewID("profile")
	s.Status = "running"
	s.Revision++
	s.At = h.now()
	if !retry {
		for i := range s.Sources {
			s.Sources[i].Inventory = collab.Inventory{Problem: say.T("等待分析")}
		}
	}
	if e := h.saveNative(ctx, *s); e != nil {
		h.finishProfileReceipt(ctx, *s, e)
		return e
	}
	work, cancel := context.WithCancel(context.WithoutCancel(ctx))
	h.native.cancel = cancel
	h.native.active = s.ID
	clone := *s
	clone.Sources = slices.Clone(s.Sources)
	go h.runNative(work, clone, retry)
	return nil
}
func (h *Hub) runNative(ctx context.Context, s nativeJob, retry bool) {
	defer func() {
		h.native.Lock()
		defer h.native.Unlock()
		if h.native.active == s.ID {
			h.native.active = ""
			h.native.cancel()
			h.native.cancel = nil
		}
	}()
	var wg sync.WaitGroup
	pool := make(chan struct{}, 6)
	var update sync.Mutex
	extracts := make([][]collab.Extract, len(s.Sources))
	for i, source := range s.Sources {
		if retry && source.Inventory.Problem == "" && source.Inventory.Revision != "" {
			continue
		}
		wg.Go(func() {
			pool <- struct{}{}
			defer func() { <-pool }()
			if ctx.Err() != nil {
				return
			}
			source.Query.Omit = nil
			for key, action := range s.Decisions {
				if action == "forget" {
					source.Query.Omit = append(source.Query.Omit, key)
				}
			}
			source.Query.Fresh = s.Fresh
			source.Query.Extract = len(s.Reviewers) == 2
			result := h.nativeRead(ctx, source)
			result.Query.Fresh = false
			result.Query.Extract = false
			extracts[i] = result.Inventory.Extracts
			result.Inventory.Extracts = nil
			update.Lock()
			defer update.Unlock()
			s.Sources[i] = result
			h.native.Lock()
			defer h.native.Unlock()
			if h.native.active == s.ID {
				_ = h.saveNative(ctx, s)
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}
	s.rebuild(h.now(), true)
	if len(s.Reviewers) == 2 {
		s.synthesize(ctx, h, extracts)
		if ctx.Err() != nil {
			return
		}
		if s.Reviewed {
			s.LastVerified = slices.Clone(s.Reviewers)
			s.rebuild(h.now(), true)
		}
	} else {
		s.Receipts = nil
		s.Reviewed = false
		s.Digest = ""
	}
	s.Status = "done"
	for _, src := range s.Sources {
		if src.Inventory.Problem != "" {
			s.Status = "partial"
		}
	}
	if len(s.Reviewers) > 0 && !s.Reviewed {
		s.Status = "partial"
	}
	s.At = h.now()
	s.Revision++
	h.native.Lock()
	defer h.native.Unlock()
	if h.native.active == s.ID {
		err := h.saveNative(ctx, s)
		h.finishProfileReceipt(ctx, s, err)
		if err != nil && ctx.Err() == nil {
			h.bus.Publish("profile.update.failed", map[string]string{"status": "needs_review"})
		}
	}
}
func (h *Hub) judgeNative(ctx context.Context, id string, r nativeReviewer, req collab.VerdictRequest) modelReceipt {
	out := modelReceipt{nativeReviewer: r, Result: collab.Verdict{Problem: say.T("预算或设备不可用，本轮未执行")}}
	if paused, _ := h.IsBudgetPaused(ctx); paused || ctx.Err() != nil {
		return out
	}
	ag, e := h.store.GetAgentByName(ctx, h.cfg.DefaultAgent)
	if e != nil {
		return out
	}
	sid := domain.SessionID(domain.NewID("review"))
	if !h.slots.reserveReview(ag.ID, ag.SlotCap, sid) {
		out.Result.Problem = say.T("执行槽位已满")
		return out
	}
	defer func() {
		for _, turn := range h.slots.Complete(ag.ID, sid) {
			h.dispatchPromoted(context.WithoutCancel(ctx), turn)
		}
	}()
	req.ID = collab.ID(id, string(r.Node), r.Harness)
	b, e := h.nodes.callRPC(ctx, r.Node, collab.ModelMethod, req, 280*time.Second)
	if e != nil || json.Unmarshal(b, &out.Result) != nil {
		out.Result = collab.Verdict{Problem: reasonOr(e, say.T("未取得模型回执，未自动重试"))}
	}
	return out
}
func (h *Hub) refreshNative(ctx context.Context) {
	h.native.Lock()
	defer h.native.Unlock()
	if h.native.active != "" {
		return
	}
	s, e := h.nativeState(ctx)
	if e != nil || !s.Automatic || len(s.Sources) == 0 {
		return
	}
	if s.Status == "running" || s.Status == "partial" && h.now().Sub(s.At) >= time.Hour || h.now().Sub(s.At) >= 24*time.Hour {
		s.Reviewers = nil
		_ = h.startNative(ctx, &s, "scheduled")
	}
}

func (s nativeJob) agree(key string) bool {
	return s.Reviewed && len(s.Receipts) == 2 && slices.Contains(s.Receipts[0].Result.Accepted, key) && slices.Contains(s.Receipts[1].Result.Accepted, key)
}

// analysing tells how far the analysis of his sessions is that the owner allowed.
func analysing(h *Hub, s nativeJob) string {
	done := 0
	for _, row := range s.Sources {
		if row.Inventory.Problem == "" && row.Inventory.Revision != "" {
			done++
		}
	}
	status := say.T("最近一次分析")
	if h.native.active != "" {
		status = say.T("正在分析")
	} else if s.Status == "running" {
		status = say.T("任务中断，可补读缺失来源")
	}
	return say.T("%s，%d/%d 个来源已完成。", status, done, len(s.Sources))
}

// profileAnalysis is for a report. It is empty before the owner chose what may
// be analysed.
func profileAnalysis(ctx context.Context, h *Hub) string {
	h.native.Lock()
	defer h.native.Unlock()
	s, err := h.nativeState(ctx)
	if err != nil || len(s.Sources) == 0 {
		return ""
	}
	return analysing(h, s)
}

// refreshProfile analyses the owner's sessions again. It never broadens the last
// approved scope or authorizes model spending. New scopes are confirmed on the
// owner's settings page.
func (c *ownerCall) refreshProfile(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	link := say.T("[查看个人档案](/settings)")
	if c.turn.Entry == entryFeishu {
		return none, say.Errorf("请本人在网页里操作：%s", link)
	}
	h := c.h
	h.native.Lock()
	defer h.native.Unlock()
	s, err := h.nativeState(ctx)
	switch {
	case err != nil || len(s.Sources) == 0:
		return none, say.Errorf("请先在个人档案中选择会话来源。%s", link)
	case h.native.active != "":
		return store.OwnerRequest{Receipt: analysing(h, s) + link}, nil
	case s.Status == "stopped":
		return none, say.Errorf("分析已停止，请重新选择范围。%s", link)
	}
	s.Reviewers = nil
	if h.startNative(ctx, &s, "regenerate") != nil {
		return none, say.Errorf("未能登记分析，请稍后重试。%s", link)
	}
	return store.OwnerRequest{Receipt: say.T("正在按已授权的会话更新个人档案，完成后自动保存。本次不调用外部模型。[查看生成会话](/c/%s) %s", string(s.ThreadID), link)}, nil
}
