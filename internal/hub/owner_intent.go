package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

func shorten(text string, n int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) > n {
		return string(runes[:n]) + "…"
	}
	return string(runes)
}

func (h *Hub) projectPolicy(w http.ResponseWriter, r *http.Request) {
	if !h.ownerWorkspace(r) {
		http.Error(w, say.T("请在本人网页管理项目托管范围"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodGet {
		list, err := h.store.HostedProjects(ctx)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, 200, list)
		return
	}
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ProjectID string               `json:"project_id"`
		Policy    *store.ProjectPolicy `json:"policy"`
		Disable   bool                 `json:"disable"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || body.ProjectID == "" || (body.Policy == nil) != body.Disable {
		http.Error(w, say.T("请明确项目和策略，或者明确停用"), http.StatusBadRequest)
		return
	}
	if err := h.store.SetProjectPolicy(ctx, body.ProjectID, body.Policy); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.bus.Publish("project.updated", map[string]any{"id": body.ProjectID})
	writeJSON(w, 200, map[string]any{"project_id": body.ProjectID, "enabled": body.Policy != nil})
}

// Only verified owner input enters the deterministic control path.
// Free-form work still goes to the selected native CLI. Remote content,
// copied quotes and automation payloads cannot grant control of a project.
func (h *Hub) submitWeb(r *http.Request, req SendRequest, route bool) (SendResult, error) {
	switch req.Channel {
	case "", "web", "cli":
	default: // the others say that Alex, Feishu or a scheduled task speaks
		return SendResult{}, say.Errorf("channel 只能是 web 或 cli，没有 %q", req.Channel)
	}
	h.identifyWebRequest(r, &req)
	req.program = req.ownerBinding != webOwner
	req.by.PickedFull = domain.NormalizePermissionMode(req.PermissionMode) == domain.PermBypass
	if err := h.authorizeRecognition(r, &req); err != nil {
		return SendResult{}, err
	}
	if err := mayBeginIn(r.Context(), h, &req); err != nil {
		return SendResult{}, err
	}
	if req.ExternalMsgID != "" {
		ctx, release := once(r.Context(), h, req.ExternalMsgID)
		defer release()
		r = r.WithContext(ctx)
		again := req // one that never went out goes on in Send, where its old place counts
		if res, done, err := saidBefore(ctx, h, &again); done || err != nil {
			return res, err
		}
	}
	if req.Quote != "" {
		if err := quoteOnPage(r.Context(), h, &req); err != nil {
			return SendResult{}, err
		}
		route = true // which goes by the quote, and by what he chose before that
	}
	if err := mentionsOnPage(r.Context(), h, &req); err != nil {
		return SendResult{}, err
	}
	if h.verifiedOwner(r.Context(), req.ownerBinding) && req.missionItemID == "" && req.AgentName == "" && req.PersonaName == "" {
		if result, handled, err := stopCommand(r.Context(), h, req); handled {
			return result, err
		}
		if result, handled, err := goalCommand(r.Context(), h, req); handled {
			return result, err
		}
		if _, sets := goalSet(req.Prompt); sets && isDesk(r.Context(), h, req.ThreadID) { // the work is not done there
			req.ThreadID, route = "", true
		}
		if !route {
			if saysStop(r.Context(), h, &req, req.ThreadID) {
				res, err := stopNamed(r.Context(), h, req, req.ThreadID, nil)
				return offerOther(r.Context(), h, req, res), err
			}
			if req.Recognition == nil { // that names a project to look up, not a place to work
				hearPlace(r.Context(), h, &req, req.ThreadID)
			}
		}
	}
	fromOutside(r.Context(), h, &req)
	if route {
		if !req.ForceNewSession && ownWords(r.Context(), h, req) {
			defer inTurn(r.Context(), h)()
		}
		return h.IntakeSend(r.Context(), req)
	}
	if err := inDefaultProject(r.Context(), h, &req); err != nil {
		return SendResult{}, err
	}
	res, err := h.Send(r.Context(), req)
	return offerOther(r.Context(), h, req, res), err
}

// inDefaultProject opens a new conversation of the owner's in the default
// project, unless they said where. A conversation that goes on stays where it is,
// except for one that only looked back so far: what comes out of that is work in a
// project like any other, which is checked and committed, and it finds its place as if
// it was new. See placing for when the project's device cannot take it.
func inDefaultProject(ctx context.Context, h *Hub, req *SendRequest) error {
	if req.CWD == "." || req.small || !ownWords(ctx, h, *req) || req.missionItemID != "" || asksAnother(*req) {
		return nil
	}
	var last *domain.Session
	if req.ThreadID != "" {
		sess, only, err := onlyLookedBack(ctx, h, req.ThreadID)
		if err != nil || !only {
			return err
		}
		if last = &sess; !req.placed && !req.PickedNode && nodeNamed(ctx, h, req.NodeName) == last.NodeID { // its page says it with every sentence
			req.NodeName = ""
		}
		if req.ProjectID != "" && given(req.CWD) == "" {
			req.home = &placing{begins: true}
			return nil
		}
	}
	// An implicit tier doesn't opt out of the default project. An explicit
	// full-access choice still leaves the working directory to the owner.
	tier := tierOf(ctx, h, *req)
	explicitFull := tier == domain.PermBypass && (req.PermissionMode != "" && !req.placed || h.GetRuntimeConfig(ctx).DefaultPermission != "")
	if explicitFull || tier == domain.PermPlan || req.CWD != "" || req.ProjectID != "" || req.FiledIn != "" {
		return nil
	}
	if req.MissionID != "" {
		if w, err := h.store.MissionWorkspace(ctx, req.MissionID, 0); err != nil || w.ProjectID != "" {
			return err // placeTurn goes by that
		}
	}
	projects, err := h.store.HostedProjects(ctx)
	if err != nil {
		return err
	}
	var selected domain.NodeID
	if req.NodeName != "" && req.NodeName != "auto" {
		selected = domain.NodeID(req.NodeName)
		if n, e := h.store.GetNodeByName(ctx, req.NodeName); e == nil {
			selected = n.ID
		}
	}
	if project, ok := store.MatchProject(projects, selected, req.ScopeRoots); !ok || !req.Repository.mayBeOn(h, project.NodeID) {
		return nil
	} else if anyOf(req.Nodes).has(project.NodeID) {
		if last != nil && last.NodeID != project.NodeID { // that one was away, and there are files on this one now
			if wrote, err := wroteThere(ctx, h, *last); err != nil || wrote {
				return err
			}
		}
		req.home = &placing{project: project, named: len(req.ScopeRoots) > 0, begins: last != nil}
	} else if holds(ctx, h, project.ID, req.Nodes) { // the device they named has it too
		if req.ProjectID = project.ID; last != nil {
			req.home = &placing{begins: true}
		}
	}
	return nil
}

// onlyLookedBack tells whether a conversation began with a look back, belongs to no goal
// and has been in no directory yet. last is the session it is in.
func onlyLookedBack(ctx context.Context, h *Hub, tid domain.ThreadID) (last domain.Session, only bool, err error) {
	last, err = h.store.GetLatestSessionByThread(ctx, tid)
	if errors.Is(err, sql.ErrNoRows) || err == nil && given(last.CWD) != "" {
		return last, false, nil
	}
	if err != nil {
		return last, false, err
	}
	if back, err := lookedBack(ctx, h, tid); err != nil || !back {
		return last, false, err
	}
	th, err := h.store.GetThread(ctx, tid)
	return last, th.MissionID == "", err
}

// lookedBack tells whether a conversation began with a question about what was done.
func lookedBack(ctx context.Context, h *Hub, tid domain.ThreadID) (bool, error) {
	began, err := h.store.ThreadsBegunBy(ctx, decide.Recap)
	return began[tid], err
}

func (h *Hub) boundProject(ctx context.Context, mid domain.MissionID, all []store.HostedProject) (store.HostedProject, bool) {
	var id string
	if h.store.Reader().QueryRowContext(ctx, "SELECT project_id FROM mission_workspace WHERE mission_id=?", mid).Scan(&id) == nil {
		for _, p := range all {
			if p.ID == id {
				return p, true
			}
		}
	}
	return store.HostedProject{}, false
}

func (h *Hub) receipt(ctx context.Context, req SendRequest, mid domain.MissionID, text string) (SendResult, error) {
	var out SendResult
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		return out, err
	}
	var th domain.Thread
	if req.ThreadID == "" {
		ch, e := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "main", AgentID: ag.ID, PersonaID: per.ID})
		if e != nil {
			return out, e
		}
		th, err = beginThread(ctx, h, domain.Thread{ChatID: ch.ID, AgentID: ag.ID, PersonaID: per.ID, MissionID: mid, Title: titleFrom(req.Prompt), Status: "completed", SlotState: domain.SlotReleased}, originOf(ctx, h, req))
		if err == nil {
			err = fileBegun(ctx, h, req, th.ID)
		}
	} else {
		th, err = h.store.GetThread(ctx, req.ThreadID)
	}
	if err != nil {
		return out, err
	}
	question := domain.Message{ID: domain.MessageID(domain.NewID("msg")), ThreadID: th.ID, ChatID: th.ChatID, SenderID: cmp.Or(req.Channel, "web"), Content: req.Prompt, ExternalMsgID: req.ExternalMsgID}
	if err = h.store.AppendReceipt(ctx, question, text); err != nil {
		return out, err
	}
	if ordersCheck(req.Prompt) {
		_ = h.store.MarkOrder(ctx, question.ID)
	}
	markOwnerWord(ctx, h, req, question.ID, ownWords(ctx, h, req), saidAt(req))
	noteSpeaker(ctx, h, req, question.ID)
	h.bus.Publish("mission.updated", map[string]any{"mission_id": mid, "thread_id": th.ID})
	return SendResult{ChatID: th.ChatID, ThreadID: th.ID, RouteAction: "receipt", StatusText: text}, nil
}
