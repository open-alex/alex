package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// A conversation goes on in the executor's own program, in a terminal on the page. That is a
// terminal like others, see terminal.go. What is added here is whose the conversation is: Alex
// lets go of it before the program starts, and has it back once the owner leaves that.

type takenOver struct {
	id       string
	node     domain.NodeID
	stopping bool // the turn that ran has not ended yet, ask again
}

func takeoverRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/threads/{thread}/takeover", func(w http.ResponseWriter, r *http.Request) {
		var in size
		_ = json.NewDecoder(r.Body).Decode(&in)
		res, err := openTakeover(context.WithoutCancel(r.Context()), h, domain.ThreadID(r.PathValue("thread")), in)
		switch {
		case err != nil:
			unreachable(w, err)
		case res.stopping:
			writeJSON(w, http.StatusOK, map[string]any{"stopping": true})
		default:
			grantTerminal(h, w, res.node, res.id)
		}
	})
}

// takeoversOf are the terminals in which a session goes on. There should be one.
func takeoversOf(h *Hub, sid domain.SessionID) (list []terminalThere) {
	for _, it := range h.nodes.terminals.all() {
		if it.TakesOver() && it.SessionID == sid {
			list = append(list, it)
		}
	}
	return list
}

// openTakeover finds the terminal in which a conversation goes on, or opens it. That stops the
// turn that runs.
func openTakeover(ctx context.Context, h *Hub, tid domain.ThreadID, fits size) (takenOver, error) {
	got, err, _ := h.nodes.terminals.opening.Do(string(tid), func() (any, error) {
		none := takenOver{}
		sess, err := worksIn(ctx, h, tid)
		if err != nil {
			return none, err
		}
		if err = h.nodes.reach(sess.NodeID, protocol.WayTakeover); err != nil {
			return none, err
		}
		if open := takeoversOf(h, sess.ID); len(open) > 0 {
			return takenOver{id: open[0].ID, node: open[0].Node}, nil
		}
		if !strings.Contains(sess.CLIResumeCmd, " node resume ") {
			return none, say.Errorf("这个执行器的对话还不能在网页终端里接着做")
		}
		was := sess.Status
		if sess, err = h.DetachSession(ctx, sess.ID, "web terminal"); err != nil {
			return none, err
		}
		turns, err := h.store.LiveTurns(ctx, tid)
		if err != nil {
			return none, err
		}
		for _, turn := range turns {
			if turn.State == "sent" && turn.Item.SessionID == sess.ID {
				return takenOver{stopping: true}, nil
			}
		}
		info, err := openTerminal(ctx, h, sess.NodeID, protocol.TerminalOpen{TerminalInfo: protocol.TerminalInfo{SessionID: sess.ID}, Cols: fits.Cols, Rows: fits.Rows})
		if err != nil {
			if was != domain.SessionDetachedExternal {
				_, _ = handBack(ctx, h, sess.ID)
			}
			return none, err
		}
		h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
		return takenOver{id: info.ID, node: sess.NodeID}, nil
	})
	return got.(takenOver), err
}

// endTakeoverTerminals is for a conversation that goes back to Alex while its program is
// still open on the page.
func endTakeoverTerminals(ctx context.Context, h *Hub, sid domain.SessionID) error {
	for _, it := range takeoversOf(h, sid) {
		if err := endTerminal(ctx, h, it.ID); err != nil {
			return err
		}
	}
	return nil
}

// terminalOver is told by the device of a terminal that had a conversation, also if it ended
// while the Hub was away. Who leaves the program is done with it, so the conversation goes
// back to Alex. One that was cut off says nothing of the kind.
func terminalOver(ctx context.Context, h *Hub, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session) {
	var e protocol.TerminalEnded
	if json.Unmarshal(ev.Payload, &e) != nil {
		return
	}
	h.nodes.terminals.gone(sess.NodeID, e.ID)
	deviceLog.Printf("terminal %s of %s ended (code %d, cut=%v)", e.ID, sess.ID, e.Code, e.Cut)
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	if e.Shell || e.Cut {
		return
	}
	go func() { // what waits here goes out then, over the connection that is being read now
		if len(takeoversOf(h, sess.ID)) > 0 { // he has taken it over again since
			return
		}
		if _, err := handBack(context.WithoutCancel(ctx), h, sess.ID); err != nil {
			deviceLog.Printf("%s could not go back to Alex after its terminal: %v", sess.ID, err)
		}
	}()
}

// leaveSession has the device let go of a conversation that goes on in a terminal. One
// that does not answer keeps nobody waiting for long: the program there says so itself.
func leaveSession(ctx context.Context, h *Hub, sess domain.Session) {
	switch h.nodes.way(sess.NodeID, protocol.WayTakeover) {
	case protocol.WayAway, protocol.WayOld:
		return
	}
	if _, err := h.nodes.callRPC(ctx, sess.NodeID, protocol.MethodLeaveSession, protocol.LeaveSession{SessionID: sess.ID}, 12*time.Second); err != nil {
		deviceLog.Printf("%q did not let go of %s: %v", sess.NodeID, sess.ID, err)
	}
}
