package hub

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// What he files himself, here or on a device, tells about the next one, and of that what is
// most like it. What Alex only guessed tells nothing.
func TestWhatHeFiledTellsAboutTheNextOne(t *testing.T) {
	h, mac := ownerDesk(t)
	oncall, err := h.store.SaveProject(t.Context(), store.Project{Name: "值班"})
	if err != nil {
		t.Fatal(err)
	}
	found := protocol.DeviceSessions{Sources: []protocol.SessionSource{{Source: "codex"}}}
	var filed []store.SessionInProject
	for i, title := range []string{"磁盘扩容", "整理周报", "群申请", "热点排查", "接口超时", "慢任务", "网络抖动"} {
		id := fmt.Sprintf("s%d", i)
		found.Sessions = append(found.Sessions, protocol.DeviceSession{Source: "codex", ID: id, Title: title, Updated: time.Now().Add(time.Duration(i) * time.Hour)})
		filed = append(filed, store.SessionInProject{Source: "codex", ID: id, Project: oncall})
	}
	if err = h.store.SaveDeviceSessions(t.Context(), mac.id, found, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.FileDeviceSessions(t.Context(), mac.id, filed, store.ByOwner.By); err != nil {
		t.Fatal(err)
	}
	guessed := chat(t, h, "磁盘坏了一块", withCC(nil)).ThreadID
	if _, err = h.store.FileInProject(t.Context(), guessed, store.Filed{Project: oncall, By: store.FiledByAlex}); err != nil {
		t.Fatal(err)
	}
	hints, err := projectHints(t.Context(), h, []store.Project{{ID: oncall, Name: "值班"}}, "", decide.Matter{First: "磁盘使用率超过 85%"})
	if err != nil {
		t.Fatal(err)
	}
	if got := hints[0].Recent; len(got) != likeTitles || got[0] != "磁盘扩容" || slices.Contains(got, "磁盘坏了一块") {
		t.Errorf("it goes by %q", got)
	}
}

// Not sure enough, it offers the likeliest, even if it would rather say that there is none.
// It offers nothing any more once he chose, also if he chose none.
func TestUnsureItOffersTheLikeliest(t *testing.T) {
	projects := []store.Project{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}, {ID: "e"}}
	odds := map[string]float64{"none": 0.9, "P1": 0.001, "P2": 0.05, "P4": 0.03, "P5": 0.002}
	if got := likeliest(projects, decide.Answer{Choice: "none", Sure: 0.9, Odds: odds}); !slices.Equal(got, []string{"b", "d", "e"}) {
		t.Errorf("it offers %q", got)
	}
	h, _ := ownerDesk(t)
	kite, err := h.store.SaveProject(t.Context(), store.Project{Name: "Kite"})
	if err != nil {
		t.Fatal(err)
	}
	(&projectJudge{sure: 0.6, word: "风筝", name: "Kite"}).serve(t, h)
	id := chat(t, h, "风筝的标签太长", withCC(nil)).ThreadID
	offered := func() string {
		w := webCall(t, h, "GET", "/api/v1/threads/"+string(id), nil, viaDomain)
		var page struct {
			Guesses []whichProject `json:"project_guesses"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); w.Code != 200 || err != nil {
			t.Fatal(w.Code, w.Body, err)
		}
		var names []string
		for _, one := range page.Guesses {
			names = append(names, one.Name)
		}
		return strings.Join(names, ",")
	}
	for range 300 {
		if offered() != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := offered(); got != "Kite" || listedIn(t, h, id) != "" {
		t.Fatalf("it offers %q and is in %q", got, listedIn(t, h, id))
	}
	for _, to := range []string{kite, ""} {
		if w := webCall(t, h, "PUT", "/api/v1/threads/"+string(id)+"/project", map[string]any{"project": to}, viaDomain); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		if got := offered(); got != "" {
			t.Errorf("he chose %q and is offered %q", to, got)
		}
	}
}
