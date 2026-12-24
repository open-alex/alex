package node

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// A big file on a slow line. The sentence waits a while for the earlier ones,
// for all of them together, and then goes without.
func TestEarlierFilesAreNotWaitedForForever(t *testing.T) {
	t.Parallel()
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "slow") {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
		_, _ = w.Write([]byte("预算"))
	}))
	defer srv.Close()
	d.cfg.HubWSURL = "ws" + strings.TrimPrefix(srv.URL, "http")
	p := protocol.DispatchCommandParams{SessionID: "ses_a", Attachments: []protocol.AttachmentRef{
		{ID: "ast_new", Name: "预算.txt"}, {ID: "ast_1_slow", Name: "甲.zip", Earlier: true}, {ID: "ast_2_slow", Name: "乙.zip", Earlier: true},
	}}
	began := time.Now()
	staged, _, err := d.stageFiles(t.Context(), &p, 300*time.Millisecond)
	if err != nil || len(staged) != 1 || time.Since(began) > 5*time.Second {
		t.Fatalf("%d files after %s: %v", len(staged), time.Since(began), err)
	}
	if text, err := os.ReadFile(staged[0].LocalPath); err != nil || string(text) != "预算" {
		t.Errorf("%q %v", text, err)
	}
	if !strings.Contains(p.LedgerBlock, "之前的附件 甲.zip、乙.zip 没有取到") {
		t.Errorf("the executor is told %q", p.LedgerBlock)
	}
	p.Attachments[0].ID = "ast_3_slow"
	p.Attachments[0].Earlier = false
	d.cfg.HubWSURL = "ws://127.0.0.1:1"
	if _, _, err := d.stageFiles(t.Context(), &p, 300*time.Millisecond); err == nil {
		t.Error("began without the file it was about")
	}
}
