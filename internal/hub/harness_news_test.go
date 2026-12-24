package hub

import (
	"testing"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
)

func TestHangingExecutorGetsNoWorkUntilItAnswers(t *testing.T) {
	h := newTestHub(t)
	const id = domain.NodeID("studio")
	url, token := addDevice(t, h, id)
	changes, stop := h.bus.Subscribe()
	defer stop()
	c, _ := signIn(t, url, string(id), token, `{"protocol_version":1,"version":"3.0.1","harnesses":[{"Harness":"cc","Status":"ready"}]}`)
	pick := func() error {
		_, err := h.nodes.SelectNode(t.Context(), "", domain.HarnessCC, nil, nil)
		return err
	}
	if err := pick(); err != nil {
		t.Fatal(err)
	}
	<-changes // that it is here, which may come after the reply to the device
	for _, tc := range []struct {
		status string
		takes  bool
	}{{"stuck", false}, {"ready", true}} {
		if err := c.Write(t.Context(), websocket.MessageText, []byte(`{"method":"node.harnesses","params":{"harnesses":[{"Harness":"cc","Status":"`+tc.status+`"}]}}`)); err != nil {
			t.Fatal(err)
		}
		if ev := <-changes; ev.Type != "node.updated" {
			t.Fatalf("the pages were told %q", ev.Type)
		}
		if err := pick(); (err == nil) != tc.takes {
			t.Fatalf("%s: picking a device for Claude: %v", tc.status, err)
		}
	}
}
