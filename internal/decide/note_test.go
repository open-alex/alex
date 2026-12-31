package decide

import (
	"context"
	"testing"
	"time"
)

// Ask a local model with ALEX_NOTE_SET=testdata/note_cases.json. A missed
// rewording is reported; joining two different matters fails.
func TestLiveNoteSet(t *testing.T) {
	var cases []struct{ Earlier, Now, Want string }
	endpoint := localExam(t, "ALEX_NOTE_SET", &cases)
	found, same := 0, 0
	for _, c := range cases {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		a, err := endpoint.Ask(ctx, SameNote(c.Earlier, c.Now))
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		joined := a.Choice == Same && a.Sure >= SameNoteSure
		if c.Want == Same {
			same++
			if joined {
				found++
			}
		} else if joined {
			t.Errorf("joined %q and %q at %.4f", c.Earlier, c.Now, a.Sure)
		}
		t.Logf("want=%s got=%s sure=%.4f joined=%t", c.Want, a.Choice, a.Sure, joined)
	}
	t.Logf("found %d of %d rewordings", found, same)
}
