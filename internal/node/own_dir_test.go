package node

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// An executor finds its own conversation by the directory in which it began.
func TestAnExecutorIsStartedWhereItsConversationBegan(t *testing.T) {
	t.Parallel()
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	began := t.TempDir()
	if err := d.journal.recordDirs(t.Context(), "ses_first", []string{began}); err != nil {
		t.Fatal(err)
	}
	for sid, want := range map[domain.SessionID]bool{"ses_first": true, "ses_next": false} {
		at, err := d.workDir(t.Context(), protocol.DispatchCommandParams{CWD: ".", SessionID: sid, ResumeRef: "native"})
		if err != nil || (at == began) != want {
			t.Errorf("%s: %s %v", sid, at, err)
		}
	}
}
