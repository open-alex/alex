package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/history"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// How far Alex and the owner got with getting to know each other. It is a
// conversation like any other. What needs his consent waits for his click on a
// card, never for words that sound like it.
const (
	meetOffered = "offered" // greeting on the home page
	meetSkipped = "skipped"
	meetTalking = "talking"
	meetAsking  = "asking"  // the card about his past conversations is up
	meetReading = "reading" // a conversation on each device goes through them
	meetWriting = "writing" // Alex was asked for a draft
	meetStuck   = "stuck"   // and wrote none
	meetDraft   = "draft"
	meetDone    = "done"
)

const (
	meetKey       = "meet"
	consentStands = 24 * time.Hour
	readersHave   = 20 * time.Minute
)

type meeting struct {
	// A line explicitly removed while declining a draft may suppress a
	// repeated suggestion, but must never be quoted to a later writer.
	LocalOut map[string]domain.ThreadID `json:"local_out,omitempty"`
	Reviewed bool                       `json:"reviewed,omitempty"`
	State    string                     `json:"state"`
	Thread   domain.ThreadID            `json:"thread_id,omitempty"`
	Again    bool                       `json:"again,omitempty"` // he is known already
	Until    time.Time                  `json:"until,omitzero"`
	Days     int                        `json:"days,omitempty"`
	Devices  []meetDevice               `json:"devices,omitempty"`
	DraftID  string                     `json:"draft_id,omitempty"`
	Story    string                     `json:"story,omitempty"`
	Revision string                     `json:"profile_revision,omitempty"`
	Draft    []draftLine                `json:"draft,omitempty"`
	Note     string                     `json:"note,omitempty"` // Alex has to be told this once the conversation is at rest
	Saved    time.Time                  `json:"saved,omitzero"`
	Tucked   string                     `json:"tucked,omitempty"` // the home page does not show it as long as it is at this step
	Out      []string                   `json:"out,omitempty"`    // lines he took out of a draft, kept so that they are not offered again
}

type meetDevice struct {
	ID     domain.NodeID        `json:"id"`
	Name   string               `json:"name"`
	State  string               `json:"state"` // waiting, reading, done, stopped, late, failed, away, old
	Why    string               `json:"why,omitempty"`
	Thread domain.ThreadID      `json:"thread_id,omitempty"`
	Tried  []domain.HarnessKind `json:"tried,omitempty"`
	Seen   *history.Seen        `json:"seen,omitempty"`
	Report string               `json:"report,omitempty"`
}

func (d meetDevice) open() bool { return d.State == "waiting" || d.State == "reading" }

// going tells whether the next step is up to Alex.
func (m meeting) going() bool {
	return m.Note != "" || m.State == meetAsking || m.State == meetReading || m.State == meetWriting
}

func (m meeting) under() bool {
	return m.Thread != "" && !slices.Contains([]string{"", meetOffered, meetSkipped, meetDone}, m.State)
}

func meetingNow(ctx context.Context, h *Hub) (meeting, error) {
	var m meeting
	raw, err := h.store.GetSystemState(ctx, meetKey)
	if errors.Is(err, sql.ErrNoRows) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal([]byte(raw), &m)
}

type meetLine string // key in Hub.lines

func meetTurn(h *Hub, name meetLine) func() {
	line, _ := h.lines.LoadOrStore(name, &sync.Mutex{})
	line.(*sync.Mutex).Lock()
	return line.(*sync.Mutex).Unlock
}

func changeMeeting(ctx context.Context, h *Hub, change func(*meeting) error) (meeting, error) {
	defer meetTurn(h, "record")()
	m, err := meetingNow(ctx, h)
	if err == nil {
		err = change(&m)
	}
	if err != nil {
		return m, err
	}
	raw, _ := json.Marshal(m)
	if err = h.store.SetSystemState(context.WithoutCancel(ctx), meetKey, string(raw)); err == nil {
		h.bus.Publish("meet.updated", map[string]any{"thread_id": m.Thread})
	}
	return m, err
}

var errMeetMoved = say.Errorf("这一步已经过去了，请看最新的卡片")

type meetRequest struct {
	Preview string          `json:"preview"`
	Thread  domain.ThreadID `json:"thread_id"`
	DraftID string          `json:"draft_id"`
	Story   *string         `json:"story"`
	Action  string          `json:"action"`
	Devices []domain.NodeID `json:"devices"`
	Days    int             `json:"days"`
	Lines   []draftLine     `json:"lines"`
	Out     []string        `json:"out"`
}

// meetView is what the page shows. It is handed only to the owner's own browser.
type meetView struct {
	meeting
	Choices []meetDevice `json:"choices,omitempty"`
}

func (h *Hub) meetHandler(w http.ResponseWriter, r *http.Request) {
	if !opensSettings(h, w, r) {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodGet && (r.URL.Query().Has("history") || r.URL.Query().Has("review")) {
		h.reviewHandler(w, r)
		return
	}
	m, err := meetingNow(ctx, h)
	if r.Method == http.MethodGet && err == nil && (m.State == "" || m.State == meetOffered) {
		m, err = offerMeeting(ctx, h, m)
	}
	if r.Method == http.MethodPost && err == nil {
		var q meetRequest
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&q) != nil {
			http.Error(w, say.T("请求无效"), http.StatusBadRequest)
			return
		}
		m, err = decideMeeting(ctx, h, q)
		if q.Action != "clear_review" {
			go meetGoesOn(context.WithoutCancel(ctx), h)
		}
	}
	switch {
	case errors.Is(err, errMeetMoved):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		view := meetView{meeting: m}
		if m.State == meetAsking {
			view.Choices, err = meetChoices(ctx, h)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// offerMeeting greets somebody who is here for the first time, and nobody else.
// Whoever goes to work without an answer has given one.
func offerMeeting(ctx context.Context, h *Hub, now meeting) (meeting, error) {
	p, err := h.readSettings()
	if err != nil {
		return now, err
	}
	var used bool
	err = h.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE sender_type='user' AND sender_id<>'trigger')`).Scan(&used)
	used = used || p.Revision != "new"
	if err != nil || used == (now.State == "") {
		return now, err // as it should be
	}
	return changeMeeting(ctx, h, func(m *meeting) error {
		if m.State == "" && !used {
			m.State = meetOffered
		} else if m.State == meetOffered && used {
			m.State = meetSkipped
		}
		return nil
	})
}

// decideMeeting is the only place where consent, saving and refusing come from:
// a request of the owner's own browser.
func decideMeeting(ctx context.Context, h *Hub, q meetRequest) (meeting, error) {
	switch q.Action {
	case "begin":
		return beginMeeting(ctx, h)
	case "save", "skip":
		return finishMeeting(ctx, h, q)
	case "clear_review":
		return clearReview(ctx, h, q.Thread)
	}
	m, err := changeMeeting(ctx, h, func(m *meeting) error {
		in := func(states ...string) bool { return slices.Contains(states, m.State) }
		switch {
		case q.Action == "ask" && in(meetTalking, meetStuck, meetDraft):
			askHistory(h, m)
		case q.Action == "allow" && in(meetAsking):
			return allowReading(ctx, h, m, q)
		case q.Action == "decline" && in(meetAsking):
			m.State, m.Until, m.Note = meetTalking, time.Time{}, "declined"
		case q.Action == "enough" && in(meetReading):
			m.Until = h.now()
		case q.Action == "tuck" && m.under():
			m.Tucked = m.State
		case q.Action == "write" && in(meetTalking, meetStuck):
			m.State, m.Note = meetWriting, "write"
		default:
			return errMeetMoved
		}
		return nil
	})
	return m, err
}

func askHistory(h *Hub, m *meeting) {
	m.State, m.Until, m.Days = meetAsking, h.now().Add(consentStands), cmp.Or(m.Days, 30)
}

// openConversation begins one in which nobody has spoken yet.
func openConversation(ctx context.Context, h *Hub, channel, title string, begun store.Origin) (domain.Thread, error) {
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		return domain.Thread{}, err
	}
	chat, err := h.store.UpsertChat(ctx, domain.Chat{Channel: channel, ExternalChatID: "main", AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		return domain.Thread{}, err
	}
	return h.store.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Title: title, Status: "open", SlotState: domain.SlotIdle}, begun)
}

// beginMeeting opens the conversation, or finds the one under way.
func beginMeeting(ctx context.Context, h *Hub) (meeting, error) {
	defer meetTurn(h, "begin")()
	m, err := meetingNow(ctx, h)
	if err != nil || m.under() {
		return m, err
	}
	p, err := h.readSettings()
	if err != nil {
		return m, err
	}
	title := say.T("互相认识")
	if again(p) {
		title = say.T("重新认识一下")
	}
	th, err := openConversation(ctx, h, "web", title, store.ByOwner)
	if err != nil {
		return m, err
	}
	// Alex greets the owner before there is a first session. Record the
	// owner's tier now so the page and the first reply use the same one.
	if err = h.store.SetSystemState(ctx, tierKey(th.ID), string(h.defaultTier(ctx))); err != nil {
		return m, err
	}
	hello := domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SenderType: "assistant", SenderID: "Alex", Direction: "outbound", Content: greeting(p)}
	if _, err = h.store.AppendMessage(ctx, hello); err != nil {
		return m, err
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	return changeMeeting(ctx, h, func(m *meeting) error {
		*m = meeting{State: meetTalking, Thread: th.ID, Again: again(p), Out: m.Out, LocalOut: m.LocalOut}
		return nil
	})
}

func again(p personalSettings) bool {
	return strings.TrimSpace(p.Name+p.Assistant+p.Preferences+p.Style+p.Focus+p.Tools+p.Projects) != ""
}

func greeting(p personalSettings) string {
	if again(p) {
		return say.T("我们重新认识一下。先说说，和你上次告诉我的比，有什么变了？比如在忙的事，或者希望我怎么配合你。中途有别的事随时说，先办那件。")
	}
	return say.T("你好，我是 Alex。我能在你的设备上直接动手干活，把大一点的事一直负责到做完，也能替你盯着别的事。先认识一下：我怎么称呼你？中途有别的事随时说，先办那件。")
}
