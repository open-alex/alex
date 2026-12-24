package node

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// Another session goes on in the native conversation of an earlier one.
func TestAnExecutorIsStartedWhereItsConversationBegan(t *testing.T) {
	t.Parallel()
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	began := t.TempDir()
	if err := d.journal.recordDirs(t.Context(), "ses_first", []string{began}); err != nil {
		t.Fatal(err)
	}
	for home, want := range map[domain.SessionID]bool{"ses_first": true, "": false} {
		at, err := d.workDir(t.Context(), protocol.DispatchCommandParams{CWD: ".", SessionID: "ses_next", HomeSession: home, ResumeRef: "native"})
		if err != nil || (at == began) != want {
			t.Errorf("home %q: %s %v", home, at, err)
		}
	}
}
