package engine_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
)

func TestOwnerProfileRoundTripAndL0L3Separation(t *testing.T) {
	t.Parallel()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("resolve home: %v", err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatalf("open hub: %v", err)
	}
	defer hubRoot.Close()

	eng := engine.NewService(nil, obs.NewMetrics())
	eng.SetBrainStore(fsroot.NewBrainStore(hubRoot))
	scope := domain.DefaultAuthScope()
	ctx := context.Background()

	saved, err := eng.SaveOwnerProfile(ctx, scope, domain.OwnerProfile{
		Name:           "Alice",
		Location:       "Hangzhou",
		Timezone:       "Asia/Shanghai",
		Preferences:    "- Keep answers concise\n- Always verify tests",
		ActiveProjects: "- Alex: /work/Alex",
	})
	if err != nil {
		t.Fatalf("save owner profile: %v", err)
	}
	if saved.Name != "Alice" || saved.Location != "Hangzhou" || saved.Timezone != "Asia/Shanghai" {
		t.Fatalf("unexpected saved profile: %+v", saved)
	}

	got, err := eng.GetOwnerProfile(ctx, scope)
	if err != nil {
		t.Fatalf("get owner profile: %v", err)
	}
	if got.Name != "Alice" || got.Location != "Hangzhou" || !strings.Contains(got.Preferences, "Keep answers concise") || !strings.Contains(got.ActiveProjects, "/work/Alex") {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}

	l0 := engine.BuildL0StaticContext(got, nil, true, domain.AudienceOwnerPrivate)
	if !strings.Contains(l0, "Owner Name: Alice") || !strings.Contains(l0, "Base Location: Hangzhou") {
		t.Fatalf("expected owner details in L0: %s", l0)
	}
	// L0 must be strictly static (no per-turn clock timestamps) so Prefix Cache stays warm.
	if strings.Contains(l0, "time=") || strings.Contains(l0, "channel=") {
		t.Fatalf("L0 must not include ephemeral L3 fields: %s", l0)
	}

	ts := time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC)
	l3 := engine.BuildL3TurnMetaTail(ts, "Asia/Shanghai", "feishu:personal", "Alice", "personal", "node-1", "owner", domain.AudienceOwnerPrivate)
	if !strings.Contains(l3, "2026-12-10 09:02:03 +08:00") || !strings.Contains(l3, "speaker=owner") || !strings.Contains(l3, "channel=feishu:personal") || !strings.Contains(l3, "sender=Alice") {
		t.Fatalf("unexpected L3 tail: %s", l3)
	}
}

func TestOwnerSuggestionsAcceptAndDismiss(t *testing.T) {
	t.Parallel()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("resolve home: %v", err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatalf("open hub: %v", err)
	}
	defer hubRoot.Close()

	eng := engine.NewService(nil, obs.NewMetrics())
	eng.SetBrainStore(fsroot.NewBrainStore(hubRoot))
	scope := domain.DefaultAuthScope()
	ctx := context.Background()

	sug, err := eng.AddOwnerSuggestion(ctx, scope, domain.OwnerProfileSuggestion{
		Field:          "preferences",
		ProposedText:   "Prefer SQLite WAL for derived local caches",
		Reason:         "Observed in architecture review",
		SourceThreadID: "thr-1",
	})
	if err != nil {
		t.Fatalf("add suggestion: %v", err)
	}
	if sug.Status != domain.OwnerSuggestionPending {
		t.Fatalf("expected pending, got %s", sug.Status)
	}

	resolved, profile, err := eng.ResolveOwnerSuggestion(ctx, scope, sug.ID, true)
	if err != nil {
		t.Fatalf("resolve suggestion: %v", err)
	}
	if resolved.Status != domain.OwnerSuggestionAccepted {
		t.Fatalf("expected accepted, got %s", resolved.Status)
	}
	if !strings.Contains(profile.Preferences, "Prefer SQLite WAL") {
		t.Fatalf("expected accepted suggestion merged into preferences: %q", profile.Preferences)
	}
}
