package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

type learningView struct {
	learningSettings
	learningNumbers
	Shared   bool
	Model    string
	Tokens   int
	Points   []store.LearnPoint
	Projects []struct{ ID, Name string }
	Preview  *store.LearnPreview
}

type learningNumbers struct{ Pending, Failed, Done, Excluded, Calls int }

func learningCounts(ctx context.Context, h *Hub) (n learningNumbers, err error) {
	err = h.store.Reader().QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE state='pending'),count(*) FILTER(WHERE state='pending' AND retry>0),count(*) FILTER(WHERE state='done'),count(*) FILTER(WHERE state='excluded'),coalesce((SELECT value FROM system_state WHERE key=?),0) FROM learn_sources`, "learning-calls:"+h.todayDateStr()).Scan(&n.Pending, &n.Failed, &n.Done, &n.Excluded, &n.Calls)
	return n, err
}

func learningHandler(h *Hub, w http.ResponseWriter, r *http.Request) {
	if !opensSettings(h, w, r) {
		return
	}
	if !byHisHand(h, r) || r.Header.Get("Authorization") != "" || r.Header.Get("X-Alex-Principal") != "" || r.Header.Get("X-Alex-Principal-Token") != "" {
		http.Error(w, say.T("请在本人网页查看提取记录"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	fail := func() {
		http.Error(w, say.T("读取提取记录失败，请刷新后重试"), http.StatusServiceUnavailable)
	}
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		fail()
		return
	}
	who := learnReader(ctx, h, ag.ID)
	v := learningView{learningSettings: learningConfig(ctx, h), Shared: sharesProfile(ctx, h, webOwner)}
	if c, _, ok := titleCandidate(ctx, h); ok {
		v.Model = cmp.Or(c.Model, string(c.Harness))
	}
	if r.Method == http.MethodPost {
		var in struct {
			Action, ID, Revision, Project, Receipt, Text string
			Local                                        bool
			Days                                         int
			Config                                       *learningSettings
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		invalid := func() { http.Error(w, say.T("记录或范围已变化，请刷新后重试"), http.StatusConflict) }
		if dec.Decode(&in) != nil {
			invalid()
			return
		}
		switch in.Action {
		case "settings":
			if in.Config == nil || in.Config.Limit < 1 || in.Config.Limit > 2000 {
				invalid()
				return
			}
			raw, _ := json.Marshal(in.Config)
			if h.store.SetSystemState(ctx, learnKey, string(raw)) != nil {
				fail()
				return
			}
			v.learningSettings = *in.Config
		case "history":
			if !v.Shared || in.Project == "" || in.Days < 1 || in.Days > 90 {
				invalid()
				return
			}
			preview, e := h.store.LearningHistory(ctx, who, in.Project, h.now().AddDate(0, 0, -in.Days).UTC().Format(time.RFC3339Nano), in.Receipt)
			if e != nil {
				invalid()
				return
			}
			if in.Receipt == "" {
				v.Preview = &preview
			}
		case "accept", "dismiss", "forget", "correct":
			points, e := h.store.LearnPoints(ctx, who, "", true)
			if e != nil {
				fail()
				return
			}
			i := slices.IndexFunc(points, func(p store.LearnPoint) bool { return p.ID == in.ID && p.Revision == in.Revision })
			if i < 0 {
				invalid()
				return
			}
			if in.Action == "correct" {
				e = h.store.CorrectLearnPoint(ctx, points[i], strings.TrimSpace(in.Text), in.Local)
			} else {
				e = h.store.ReviewLearnPoint(ctx, points[i], in.Action)
			}
			if e != nil {
				invalid()
				return
			}
		default:
			invalid()
			return
		}
	} else if r.Method != http.MethodGet {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	v.Points, err = h.store.LearnPoints(ctx, who, "", true)
	if err != nil {
		fail()
		return
	}
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		fail()
		return
	}
	for _, p := range projects {
		v.Projects = append(v.Projects, struct{ ID, Name string }{p.ID, p.Name})
	}
	v.learningNumbers, err = learningCounts(ctx, h)
	if err != nil {
		fail()
		return
	}
	if err = h.store.Reader().QueryRowContext(ctx, "SELECT coalesce(sum(input_tokens+output_tokens),0) FROM usage_events WHERE session_id='knowledge-learning'").Scan(&v.Tokens); err != nil {
		fail()
		return
	}
	writeJSON(w, http.StatusOK, v)
}
