package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
)

func after(t *testing.T, h *Hub, id string) (texts []string, ids []domain.MessageID) {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/routes/"+id+"/after", nil, viaLocal)
	var list []saidAfter
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, s := range list {
		texts, ids = append(texts, s.Text), append(ids, s.ID)
	}
	return texts, ids
}

// What was said right after a misplaced sentence may belong to it. The owner is
// asked, and what he takes along is not done in the wrong place.
func TestWhatFollowedAMisplacedSentenceGoesAlong(t *testing.T) {
	for _, along := range []bool{true, false} {
		h, mac := ownerDesk(t)
		d := sorted(t, h)
		letter := chat(t, h, "给邻居写封信", map[string]string{"harness": "cc"})
		mac.rest(1)
		d.says(decide.Say, "给邻居写封信", 0.95)
		say := sayOnWeb(viaLocal)
		say(t, h, "", "另写一封给物业")
		wrong := mac.dispatched(2)
		say(t, h, letter.ThreadID, "门牌号先不写") // waits behind it
		id := routeOf(t, h, letter.ThreadID, "另写一封给物业")
		texts, ids := after(t, h, id)
		if len(texts) != 1 || texts[0] != "门牌号先不写" {
			t.Fatalf("%q", texts)
		}
		body := map[string]any{"thread_id": ""}
		want := "另写一封给物业"
		if along {
			body["with"], want = ids, want+"\n\n门牌号先不写"
		}
		w := webCall(t, h, "POST", "/api/v1/routes/"+id+"/move", body, viaLocal)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if cmd := mac.dispatched(3); cmd.ThreadID == letter.ThreadID || !strings.HasPrefix(cmd.UserPrompt, want) || strings.Contains(cmd.UserPrompt, "门牌号") != along {
			t.Fatalf("%+v", cmd)
		}
		if p := mac.stopped(1); p.SessionID != wrong.SessionID {
			t.Fatalf("stopped %s", p.SessionID)
		}
		mac.killed(wrong)
		mac.rest(3)
		if along {
			if n := waitingIn(t, h, letter.ThreadID); len(n) != 0 {
				t.Fatalf("%+v", n)
			}
			if said := openThread(t, h, letter.ThreadID).said(); !strings.Contains(said, "「另写一封给物业」和后面 1 句改到了「新对话」。") || strings.Contains(said, "正在停止") {
				t.Fatal(said)
			}
			continue
		}
		if cmd := mac.dispatched(4); cmd.ThreadID != letter.ThreadID || !strings.Contains(cmd.UserPrompt, "门牌号先不写") {
			t.Fatalf("%+v", cmd)
		}
	}
}

// The note stands under whatever was said last, so it names the sentence, and it
// tells of work that goes on only if that work was told the sentence.
func TestTheNoteOnAMovedSentenceNamesIt(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	bike := chat(t, h, "挑一辆通勤自行车", map[string]string{"harness": "cc"})
	mac.rest(1)
	d.says(decide.Say, "挑一辆通勤自行车", 0.95)
	say := sayOnWeb(viaLocal)
	say(t, h, "", "接着改名字的命令")
	mac.rest(2)
	say(t, h, bike.ThreadID, "预算放宽到三千")
	mac.dispatched(3)
	if code, _, body := move(t, h, routeOf(t, h, bike.ThreadID, "接着改名字的命令"), ""); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if said := openThread(t, h, bike.ThreadID).said(); !strings.Contains(said, "「接着改名字的命令」这句改到了「新对话」。") || strings.Contains(said, "仍在继续") {
		t.Fatal(said)
	}
}
