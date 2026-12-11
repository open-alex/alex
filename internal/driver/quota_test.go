package driver

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestParseAGYUsageJSON(t *testing.T) {
	t.Parallel()
	fixture := []byte(`{
		"status":"SUCCESS",
		"command":{
			"name":"usage",
			"data":{
				"groups":[
					{
						"name":"Gemini Models",
						"buckets":[
							{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.49,"reset_time":"2026-12-15T13:39:04Z"},
							{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.97,"reset_time":"2026-12-11T22:21:26Z"}
						]
					},
					{
						"name":"Claude and GPT models",
						"buckets":[
							{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.75,"reset_time":"2026-12-16T03:42:43Z"}
						]
					}
				]
			}
		}
	}`)
	base := domain.HarnessQuotaSnapshot{
		HarnessInstanceID: "agy",
		Kind:              "agy",
		FetchedAt:         time.Now().UTC(),
	}
	snap, err := ParseAGYUsageJSON(fixture, base)
	if err != nil {
		t.Fatalf("ParseAGYUsageJSON: %v", err)
	}
	if snap.Status != "ok" {
		t.Fatalf("expected ok, got %q", snap.Status)
	}
	if len(snap.Groups) != 2 || len(snap.Groups[0].Buckets) != 2 {
		t.Fatalf("unexpected groups: %+v", snap.Groups)
	}
	if snap.Groups[0].Buckets[0].UsedPercent != 51 {
		t.Fatalf("expected 51%% used, got %v", snap.Groups[0].Buckets[0].UsedPercent)
	}
	if snap.Groups[0].Buckets[1].UsedPercent != 3 {
		t.Fatalf("expected 3%% used, got %v", snap.Groups[0].Buckets[1].UsedPercent)
	}
}

func TestParseCodexSessionsQuotaDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sub := filepath.Join(dir, "2026", "12", "11")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	line := `{"type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","plan_type":"pro","primary":{"used_percent":18.5,"window_minutes":300,"resets_at":1797020000},"secondary":{"used_percent":42.0,"window_minutes":10080,"resets_at":1797500000}}}}` + "\n"
	if err := os.WriteFile(filepath.Join(sub, "rollout-1.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	snap := ParseCodexSessionsQuotaDir(dir, domain.HarnessQuotaSnapshot{
		HarnessInstanceID: "codex",
		Kind:              "codex",
		FetchedAt:         time.Now().UTC(),
	})
	if snap.Status != "ok" {
		t.Fatalf("expected ok, got %q (%s)", snap.Status, snap.ErrorMessage)
	}
	if snap.PlanType != "pro" || len(snap.Groups) != 1 || len(snap.Groups[0].Buckets) != 2 {
		t.Fatalf("unexpected codex snap: %+v", snap)
	}
	if snap.Groups[0].Buckets[0].UsedPercent != 18.5 || snap.Groups[0].Buckets[1].UsedPercent != 42.0 {
		t.Fatalf("unexpected codex percents: %+v", snap.Groups[0].Buckets)
	}
}
