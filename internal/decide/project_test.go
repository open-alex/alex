package decide

import (
	"context"
	"testing"
	"time"
)

func TestLiveProjectSet(t *testing.T) {
	var cases []ProjectCase
	endpoint := localExam(t, "ALEX_PROJECT_SET", &cases)
	for _, c := range cases {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		a, err := endpoint.Ask(ctx, WhichProject(c.Current, c.Projects))
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		t.Logf("%s want=%s got=%s sure=%.5f %s", c.ID, c.Want, a.Choice, a.Sure, c.Current.Title)
	}
}
