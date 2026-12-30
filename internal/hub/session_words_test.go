package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

type importedPage struct {
	Lines   []store.ImportedLine
	Problem string
}

func importedWords(t *testing.T, h *Hub, path string) (page importedPage) {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/nodes/nod_mac/sessions/"+path, nil, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
	return page
}

// After a scan everything that was said comes here by itself, and stays: when the
// device is away, and when the tool there has thrown its record away.
func TestWhatWasSaidIsImportedAfterAScan(t *testing.T) {
	h, mac := ownerDesk(t)
	now := h.now()
	mac.words = func(p protocol.SessionWordsParams) (protocol.SessionWords, error) {
		switch p.ID {
		case "gone":
			return protocol.SessionWords{}, errors.New("设备上找不到这段记录了")
		case "long":
			all := []protocol.SpokenLine{{Mine: true, Text: "一"}, {Text: "二", At: now}, {Text: "三"}}
			return protocol.SessionWords{Lines: all[p.From : p.From+1], More: p.From < 2}, nil
		}
		return protocol.SessionWords{Lines: []protocol.SpokenLine{{Mine: true, Text: "你好"}}}, nil
	}
	of := func(ids ...string) (list protocol.DeviceSessions) {
		for _, id := range ids {
			list.Sessions = append(list.Sessions, protocol.DeviceSession{Source: "codex", ID: id, Title: id, Updated: now})
		}
		list.Sources = []protocol.SessionSource{{Source: "codex", Count: len(ids)}}
		return list
	}
	const page = "/api/v1/nodes/nod_mac/sessions"
	mac.outside(of("long", "short", "gone"))
	registered(t, h, "POST", page, 200)
	deadline := time.Now().Add(10 * time.Second)
	for registered(t, h, "GET", page, 200).Imported != 3 {
		if time.Now().After(deadline) {
			t.Fatal("they were not imported")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, s := range registered(t, h, "GET", page, 200).Sessions {
		if !s.Imported || (s.Note != "") != (s.ID == "gone") {
			t.Errorf("%+v", s)
		}
	}

	mac.drop()
	got := importedWords(t, h, "codex/long")
	if len(got.Lines) != 3 || !got.Lines[0].Mine || got.Lines[1].Text != "二" || !got.Lines[1].At.Equal(now) || got.Lines[2].N != 3 || got.Problem != "" {
		t.Fatalf("%+v", got)
	}
	if got = importedWords(t, h, "codex/long?before=3"); len(got.Lines) != 2 || got.Lines[1].N != 2 {
		t.Fatalf("%+v", got)
	}
	if w := webCall(t, h, "GET", page+"/codex/long", nil, func(r *http.Request) { r.Header.Del("X-Alex-Web") }); w.Code != 403 {
		t.Fatalf("anybody can read it: %d", w.Code)
	}

	// The tool threw one away, and another went on that cannot be asked for now.
	later := of("short")
	later.Sessions[0].Updated = now.Add(time.Minute)
	if err := h.store.SaveDeviceSessions(t.Context(), "nod_mac", later, now); err != nil {
		t.Fatal(err)
	}
	if left := registered(t, h, "GET", page, 200); left.Total != 2 || left.Imported != 1 {
		t.Fatalf("%+v", left)
	}
	if got = importedWords(t, h, "codex/short"); len(got.Lines) != 1 || got.Problem == "" {
		t.Fatalf("%+v", got)
	}
}

// A device that cannot be asked yet is asked once it can.
func TestWordsWaitForANewerDevice(t *testing.T) {
	h, mac := ownerDesk(t)
	mac.outside(protocol.DeviceSessions{Sessions: []protocol.DeviceSession{{Source: "codex", ID: "a", Title: "a"}}, Sources: []protocol.SessionSource{{Source: "codex", Count: 1}}})
	registered(t, h, "POST", "/api/v1/nodes/nod_mac/sessions", 200)
	if got := importedWords(t, h, "codex/a"); len(got.Lines) != 0 || got.Problem == "" {
		t.Fatalf("%+v", got)
	}
	mac.words = func(protocol.SessionWordsParams) (protocol.SessionWords, error) {
		return protocol.SessionWords{Lines: []protocol.SpokenLine{{Text: "在"}}}, nil
	}
	importWords(t.Context(), h, "nod_mac")
	if got := importedWords(t, h, "codex/a"); len(got.Lines) != 1 || got.Problem != "" {
		t.Fatalf("%+v", got)
	}
}
