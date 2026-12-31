package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestDeskTaskViewUsesOriginalMessage(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("整理文档", nil)
	cmd := r.turn(1)
	tid := r.starts(cmd, eventAbout(t, cmd, "整理文档"), 1, "写手册")
	r.work(tid, 1)
	ctx := t.Context()
	snapshot, err := r.h.store.ThreadSnapshot(ctx, tid, 10, "")
	if err != nil {
		t.Fatal(err)
	}
	msgs := snapshot.Window.Messages
	view := deskTaskView(ctx, r.h, tid, msgs)
	if view == nil || view.Message != msgs[0].ID || view.Title != "写手册" || view.Source != r.desk || view.Reply == "" {
		t.Fatalf("missing assignment or origin: %+v", view)
	}
	original, err := r.h.store.ThreadSnapshot(ctx, r.desk, 10, string(view.Reply))
	if err != nil || original.Window.Messages[0].ID != view.Reply {
		t.Fatalf("wrong original message: %v", err)
	}
	if _, err = r.h.store.RecallMessageByExternalID(ctx, original.Window.Messages[0].ExternalMsgID); err != nil {
		t.Fatal(err)
	}
	if got := deskTaskView(ctx, r.h, tid, msgs); got == nil || got.Source != "" || got.Reply != "" {
		t.Fatalf("link to recalled message: %+v", got)
	}
	msgs[0].ExternalMsgID += "0"
	if got := deskTaskView(ctx, r.h, tid, msgs); got != nil {
		t.Fatalf("unrelated control was labeled: %+v", got)
	}
}
