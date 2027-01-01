package hub

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// speaker is who says something to Alex. Whoever lets it in fills this in once,
// from what the connection proved. It stays with the words while they wait, after
// a restart, when a schedule comes round and when another executor takes over.
// No request can name it. Without a name it is somebody Alex does not know.
type speaker struct {
	Name  string `json:"name,omitempty"`  // theOwner, itself, or somebody else: "cli", "principal:ops", "feishu", "model"
	Helps bool   `json:"helps,omitempty"` // a model that is carrying out what the owner said
	Token bool   `json:"token,omitempty"` // showed a token of his own, which no model has
	Away  bool   `json:"away,omitempty"`  // the owner, on the page he opens from outside

	// Proved is that it surely comes from the owner: from his own page or his Feishu
	// account, or out of a turn or a task that did. The alex command is not enough,
	// because a model can run it.
	Proved bool `json:"proved,omitempty"`

	// PickedFull follows the original page submission through routing and
	// queuing. A model or the desk passing it on is a new speaker.
	PickedFull bool `json:"picked_full,omitempty"`

	// Hops is how many models have passed on what this comes from, one conversation to
	// the next. What the owner says himself is at none, see carryWords.
	Hops int `json:"hops,omitempty"`

	unsure string // what to tell the owner where it could be him and nobody can say
}

const (
	theOwner = "owner"
	itself   = "alex" // a step that Alex takes for a goal of the owner's, and a schedule of his
)

// A page pick stays explicit even if routing placed the sentence elsewhere.
// An explicit request without proof or an internal placement still fails closed.
func (by speaker) mayNarrowFull(picked domain.PermissionMode, placed bool) bool {
	return !by.PickedFull && (picked == "" || placed || by.Proved)
}

// whoSays is who says a sentence now. If a Feishu account proved that it was the
// owner, the account may not be his any more.
func whoSays(ctx context.Context, h *Hub, req SendRequest) speaker {
	if req.ownerBinding == "" {
		return req.by
	}
	if h.verifiedOwner(ctx, req.ownerBinding) {
		return speaker{Name: theOwner, Proved: req.by.Proved} // the binding may only tell whose conversation it is
	}
	return speaker{}
}

// vouched is what a device hears of whose turn it is, and nothing where it is not
// proved to be the owner's or done for him. The step that only settles what a goal
// does next has no use for more than to read.
func vouched(by speaker, settles bool) string {
	switch {
	case !by.Proved:
		return ""
	case by.Name == theOwner:
		return protocol.ByOwner
	case (by.Name == itself || by.Helps) && !settles:
		return protocol.ByTask
	}
	return ""
}

// fromRequest is who sends a request over HTTP. binding is what proves that it
// is the owner's own page. His name on anything else does not make it his word.
func fromRequest(h *Hub, r *http.Request, binding string) speaker {
	if binding != "" {
		return speaker{Name: theOwner, Proved: true}
	}
	if by := whoSends(h, r); by.Name != theOwner {
		return by
	}
	return speaker{Name: "cli"}
}

type asked struct{} // context key: who sends a request

// whoSends is who sends a request. It is made out once, at the door.
func whoSends(h *Hub, r *http.Request) speaker {
	if by, ok := r.Context().Value(asked{}).(speaker); ok {
		return by
	}
	if h.ownerWorkspace(r) {
		return speaker{Name: theOwner}
	}
	if p, err := h.ResolveRequestPrincipal(r.Context(), r); err == nil && p.Role != RoleOwner {
		return speaker{Name: "principal:" + p.ID, Token: p.TokenHash != ""} // apart from the names Alex itself signs with
	}
	return speaker{Name: "cli"}
}

var (
	accountChanged = say.Later("说这句话的飞书账号已经不是本人绑定的了。要办这件事，请本人在网页或现在的飞书账号里再说一遍")
	wordsAreMixed  = say.Later("这一轮里不只本人说过话，分不清这是谁的意思。要改的话，请本人单独再说一遍")
)

// worksFor is who a session's running turn works for. It is the owner only while
// he began the turn and said the last word in it.
func worksFor(ctx context.Context, h *Hub, sess domain.Session) speaker {
	turn, err := h.store.SpokenTurn(ctx, sess.ID)
	if err != nil || formerAccounts(ctx, h, turn) {
		return speaker{}
	}
	if turn.Entry != "" {
		return speaker{Name: theOwner, Proved: turn.Proved}
	}
	names, err := h.store.TurnSaidBy(ctx, turn.Command)
	if err != nil || len(names) == 0 {
		return speaker{}
	}
	if !slices.ContainsFunc(names, func(n string) bool { return n != theOwner && n != itself }) {
		return speaker{Name: itself, Proved: turn.Proved}
	}
	if len(names) == 1 {
		return speaker{Name: names[0]}
	}
	if slices.Contains(names, theOwner) {
		return speaker{unsure: wordsAreMixed}
	}
	return speaker{}
}

// noteSpeaker keeps with a message who said it.
func noteSpeaker(ctx context.Context, h *Hub, req SendRequest, id domain.MessageID) {
	by := whoSays(ctx, h, req)
	if req.controlNotice != "" || req.missionItemID != "" { // goes on in the owner's name, but he says nothing now, see inHisName
		by = req.by
	}
	_ = h.store.MarkSaidBy(ctx, id, by.Name)
	_ = h.store.MarkHops(ctx, id, by.Hops)
	_ = h.store.MarkAnswer(ctx, id, req.asked)
	if req.FromChatPage && req.ownerBinding == webOwner && req.Channel == "web" {
		_ = h.store.MarkFromChatPage(ctx, id)
	}
	if req.by.Away && req.feishuRoute == nil {
		_ = h.store.MarkFromDomain(ctx, id)
	}
}

// fromFeishu is who writes there. binding is empty unless it is the owner in his
// private chat.
func fromFeishu(binding string) speaker {
	if binding == "" {
		return speaker{Name: "feishu"}
	}
	return speaker{Name: theOwner, Proved: true}
}

// ofStep is who asked for a step of a goal. Alex takes the others itself.
func ofStep(it store.MissionMailboxItem) speaker {
	switch {
	case it.OwnerEntry != "":
		return speaker{Name: theOwner, Proved: it.Proved}
	case it.Advance != nil || it.ControlRevision != 0 || it.AuthorID == handoverAuthor || it.AuthorID == goalAuthor:
		return speaker{Name: itself, Proved: it.Proved}
	}
	author := it.AuthorID
	if !strings.HasPrefix(author, "principal:") { // earlier versions let anybody sign as the owner
		author = "cli"
	}
	return speaker{Name: author}
}
