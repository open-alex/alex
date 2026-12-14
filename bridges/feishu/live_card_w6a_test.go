package feishu

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/open-alex/alex/pkg/plugin"
)

func TestCardKitSeqHighWaterReservationAndResume(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p := &Plugin{
		cfg:             Config{HubURL: "http://127.0.0.1:9740"},
		logger:          slog.Default(),
		loadingImgTried: true,
	}

	sess := &cardKitTurnSession{
		plugin:       p,
		cardID:       "card_ck_1",
		messageID:    "om_card_1",
		seq:          1,
		seqHighWater: cardKitSeqReserveStep,
	}

	var (
		persistedStates []string
		sentSeqs        []int
		fullUpdates     int
		streamUpdates   int
		failPersist     bool
	)
	sess.SetOnStateChange(func(_ context.Context, renderStateJSON string) error {
		if failPersist {
			return errors.New("hub unavailable")
		}
		persistedStates = append(persistedStates, renderStateJSON)
		return nil
	})
	sess.streamElementFn = func(_ context.Context, _, _, _ string, seq int) error {
		sentSeqs = append(sentSeqs, seq)
		streamUpdates++
		return nil
	}
	sess.updateEntityFn = func(_ context.Context, _, _ string, seq int) error {
		sentSeqs = append(sentSeqs, seq)
		fullUpdates++
		return nil
	}

	initialState := sess.RenderState()
	var parsed feishuCardRenderState
	if err := json.Unmarshal([]byte(initialState), &parsed); err != nil {
		t.Fatalf("unmarshal initial RenderState: %v", err)
	}
	if parsed.Mode != "cardkit" || parsed.CardID != "card_ck_1" || parsed.MessageID != "om_card_1" || parsed.SeqHighWater != cardKitSeqReserveStep {
		t.Fatalf("unexpected initial RenderState: %+v", parsed)
	}

	snap := plugin.TurnCardSnapshot{
		State:    plugin.TurnStateRunning,
		RunID:    "run-1",
		Phase:    "执行中",
		Markdown: "hello",
		Elapsed:  time.Second,
	}
	// Sequences 2..256 must fit inside the initial 256 reservation with zero extra state writes.
	for i := 0; i < cardKitSeqReserveStep-1; i++ {
		if err := sess.Update(ctx, snap); err != nil {
			t.Fatalf("Update %d failed: %v", i, err)
		}
	}
	if len(persistedStates) != 0 {
		t.Fatalf("expected 0 extra persist writes within initial 256 window, got %d", len(persistedStates))
	}
	if got := sentSeqs[len(sentSeqs)-1]; got != cardKitSeqReserveStep {
		t.Fatalf("last seq inside initial window = %d, want %d", got, cardKitSeqReserveStep)
	}

	// Failing persistence BEFORE crossing 256 must abort BEFORE invoking Feishu API.
	failPersist = true
	if err := sess.Update(ctx, snap); err == nil {
		t.Fatal("expected Update to fail when seq high-water persistence fails")
	}
	if len(sentSeqs) != cardKitSeqReserveStep-1 {
		t.Fatalf("Feishu API must not be called when reserve persist fails; sentSeqs=%d", len(sentSeqs))
	}

	// Next update succeeds: persists seq_high_water=512 first, then sends seq=257.
	failPersist = false
	if err := sess.Update(ctx, snap); err != nil {
		t.Fatalf("Update crossing 256 failed: %v", err)
	}
	if len(persistedStates) != 1 {
		t.Fatalf("expected 1 persist write on 256->512 crossing, got %d", len(persistedStates))
	}
	if err := json.Unmarshal([]byte(persistedStates[0]), &parsed); err != nil {
		t.Fatalf("unmarshal reserved state: %v", err)
	}
	if parsed.SeqHighWater != 2*cardKitSeqReserveStep {
		t.Fatalf("reserved seq_high_water = %d, want %d", parsed.SeqHighWater, 2*cardKitSeqReserveStep)
	}
	maxPreRestartSeq := sentSeqs[len(sentSeqs)-1]
	if maxPreRestartSeq != cardKitSeqReserveStep+1 {
		t.Fatalf("first seq after crossing = %d, want %d", maxPreRestartSeq, cardKitSeqReserveStep+1)
	}

	// Simulate Hub/Bridge restart from persisted state JSON.
	resumedRaw, err := p.ResumeTurnCard(persistedStates[0])
	if err != nil {
		t.Fatalf("ResumeTurnCard(cardkit): %v", err)
	}
	resumed, ok := resumedRaw.(*cardKitTurnSession)
	if !ok {
		t.Fatalf("expected *cardKitTurnSession, got %T", resumedRaw)
	}
	if resumed.MessageID() != "om_card_1" {
		t.Fatalf("resumed MessageID = %q, want om_card_1", resumed.MessageID())
	}
	var (
		postStates      []string
		postSeqs        []int
		postFullUpdates int
	)
	resumed.SetOnStateChange(func(_ context.Context, renderStateJSON string) error {
		postStates = append(postStates, renderStateJSON)
		return nil
	})
	resumed.streamElementFn = func(_ context.Context, _, _, _ string, seq int) error {
		postSeqs = append(postSeqs, seq)
		return nil
	}
	resumed.updateEntityFn = func(_ context.Context, _, _ string, seq int) error {
		postSeqs = append(postSeqs, seq)
		postFullUpdates++
		return nil
	}
	if err := resumed.Update(ctx, snap); err != nil {
		t.Fatalf("resumed Update failed: %v", err)
	}
	if len(postStates) != 1 {
		t.Fatalf("expected resumed Update to immediately reserve next high-water block, got %d writes", len(postStates))
	}
	if err := json.Unmarshal([]byte(postStates[0]), &parsed); err != nil {
		t.Fatalf("unmarshal post-restart state: %v", err)
	}
	if parsed.SeqHighWater != 3*cardKitSeqReserveStep {
		t.Fatalf("post-restart seq_high_water = %d, want %d", parsed.SeqHighWater, 3*cardKitSeqReserveStep)
	}
	if len(postSeqs) != 1 || postSeqs[0] != 2*cardKitSeqReserveStep+1 || postSeqs[0] <= maxPreRestartSeq {
		t.Fatalf("post-restart seq must strictly exceed all pre-restart seqs; got %v (maxPre=%d)", postSeqs, maxPreRestartSeq)
	}
	if postFullUpdates != 1 {
		t.Fatalf("first post-restart update should render full card entity (structSig reset), got postFullUpdates=%d", postFullUpdates)
	}

	// Verify patchTurnCardSession round-trip.
	patchSess := &patchTurnCardSession{plugin: p, messageID: "om_patch_1"}
	resumedPatch, err := p.ResumeTurnCard(patchSess.RenderState())
	if err != nil {
		t.Fatalf("ResumeTurnCard(patch): %v", err)
	}
	if resumedPatch.MessageID() != "om_patch_1" {
		t.Fatalf("resumed patch MessageID = %q, want om_patch_1", resumedPatch.MessageID())
	}
}
