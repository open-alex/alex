package hub

import (
	"encoding/json"
	"github.com/open-alex/alex/internal/collab"
	"strings"
	"testing"
	"time"
)

func TestNativeProfileRevoke(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.gateway.sag2().Close() }()
	if err = h.writeSettings(personalSettings{Web: true, Name: "owner"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	a := collab.Evidence{Session: "a", Turn: "a", Topic: "frontend", At: now.Unix()}
	b := a
	b.Session = "b"
	b.Turn = "b"
	s := nativeJob{ID: "test", Status: "done", Days: 90, Automatic: true, Reviewed: true, Sources: []nativeSource{{Node: "a", Query: collab.Query{Source: "cc"}, Inventory: collab.Inventory{Evidence: []collab.Evidence{a}}}, {Node: "b", Query: collab.Query{Source: "codex"}, Inventory: collab.Inventory{Evidence: []collab.Evidence{b}}}}, Receipts: []modelReceipt{{Result: collab.Verdict{Accepted: []string{"frontend"}}}, {Result: collab.Verdict{Accepted: []string{"frontend"}}}}}
	s.rebuild(now, false)
	if err = h.saveNative(ctx, s); err != nil || !strings.Contains(h.ownerProfile(webOwner), "界面设计与交互体验") {
		t.Fatal(err)
	}
	if h.ownerTurnData(ctx, "unbound", ag, "").Profile != "" {
		t.Fatal("unbound profile")
	}
	const route = "/api/v1/settings/native-profile"
	post := func(action, key string, rev int, want int) nativeJob {
		w := webCall(t, h, "POST", route, map[string]any{"Action": action, "Key": key, "Revision": rev}, nil)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
		var result nativeJob
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal("bad response")
		}
		return result
	}
	var removed, cleared nativeJob
	if !forgets(t, h, func() { removed = post("revoke", "b/codex", 0, 200) }) {
		t.Fatal("old sessions may still pass it on")
	}
	if strings.Contains(h.ownerProfile(webOwner), "界面设计与交互体验") || len(removed.Sources) != 1 || removed.Findings[0].Support != 1 || removed.Reviewed {
		t.Fatal("not withdrawn")
	}
	post("pin", "frontend", 0, 409)
	if forgets(t, h, func() { post("pin", "frontend", 1, 200) }) {
		t.Fatal("confirming it took something away")
	}
	if !strings.Contains(h.ownerProfile(webOwner), "界面设计与交互体验") {
		t.Fatal("pin")
	}
	if !forgets(t, h, func() { cleared = post("forget", "frontend", 2, 200) }) {
		t.Fatal("old sessions may still pass it on")
	}
	if len(cleared.Findings) != 0 || strings.Contains(h.ownerProfile(webOwner), "界面设计与交互体验") {
		t.Fatal("forget")
	}
}
