package engine_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestEngineA10L0L3IdentityContractVisibilityGatingAndByteStability(t *testing.T) {
	t.Parallel()
	owner := domain.OwnerProfile{
		Name:             "Alex Owner",
		Location:         "Secret Base City",
		Timezone:         "Asia/Shanghai",
		Preferences:      "Always verify private internal assumptions.",
		ActiveProjects:   "- TopSecretProject: /private/topsecret",
		DispatchPlaybook: "Route private builds to devbox.",
	}
	emptySoulMask := &engine.ChannelMaskWithDocs{
		Mask: domain.ChannelMask{
			ID:          "helper-nosoul",
			DisplayName: "Dynamic Persona",
			Visibility:  domain.VisibilityPrivate,
			Enabled:     true,
		},
		SoulMarkdown: "", // Opus N8: empty soul.md must STILL inject persona name!
	}
	extMask := &engine.ChannelMaskWithDocs{
		Mask: domain.ChannelMask{
			ID:          "ext-assistant",
			DisplayName: "External Assistant",
			Visibility:  domain.VisibilityExternalSafe,
			Enabled:     true,
		},
		AgentsMarkdown: "Answer only whitelisted product questions.",
		SoulMarkdown:   "Polite and concise.",
	}

	// 1. Private P2P L0 includes full OwnerProfile, Core Policy, Identity Contract, and empty-soul mask DisplayName (N8).
	priv1 := engine.BuildL0StaticContext(owner, emptySoulMask, true, domain.AudienceOwnerPrivate)
	priv2 := engine.BuildL0StaticContext(owner, emptySoulMask, true, domain.AudienceOwnerPrivate)
	if priv1 != priv2 {
		t.Fatalf("private L0 must be byte-stable across repeated calls")
	}
	for _, want := range []string{
		"## Identity & Speaker Contract",
		"speaker=",
		"Owner Name: Alex Owner",
		"Base Location: Secret Base City",
		"TopSecretProject",
		"## Alex Core Operating Policy",
		"## Channel Persona Mask: Dynamic Persona",
		"Outward persona name: Dynamic Persona",
	} {
		if !strings.Contains(priv1, want) {
			t.Fatalf("private L0 missing %q:\n%s", want, priv1)
		}
	}

	// 2. Shared Group L0 omits Base Location and appends Audience Boundary: Shared Group.
	grpL0 := engine.BuildL0StaticContext(owner, emptySoulMask, true, domain.AudienceSharedGroup)
	if strings.Contains(grpL0, "Secret Base City") {
		t.Fatalf("shared_group L0 must omit Owner Location:\n%s", grpL0)
	}
	if !strings.Contains(grpL0, "## Audience Boundary: Shared Group") {
		t.Fatalf("shared_group L0 missing Audience Boundary section:\n%s", grpL0)
	}

	// 3. External_safe L0 strips ALL private OwnerProfile fields & private core policy, keeps neutral Timezone & Identity Contract.
	ext1 := engine.BuildL0StaticContext(owner, extMask, true, domain.AudienceExternalPerson)
	ext2 := engine.BuildL0StaticContext(owner, extMask, true, domain.AudienceExternalPerson)
	if ext1 != ext2 {
		t.Fatalf("external_safe L0 must be byte-stable across repeated calls")
	}
	for _, forbidden := range []string{
		"Alex Owner",
		"Secret Base City",
		"TopSecretProject",
		"Route private builds",
		"Always verify private",
		"alex_open_matter",
		"alex_brain_write",
		"## Alex Core Operating Policy",
	} {
		if strings.Contains(ext1, forbidden) {
			t.Fatalf("external_safe L0 leaked private token %q:\n%s", forbidden, ext1)
		}
	}
	for _, want := range []string{
		"## Identity & Speaker Contract",
		"- Timezone: Asia/Shanghai",
		"## Alex Scoped Operating Policy",
		"Answer only whitelisted product questions.",
		"## Channel Persona Mask: External Assistant",
	} {
		if !strings.Contains(ext1, want) {
			t.Fatalf("external_safe L0 missing %q:\n%s", want, ext1)
		}
	}

	// 4. L3 Turn Meta Tail formatting: speaker=, chat=group, unknown fallback when speaker empty.
	ts := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	l3Grp := engine.BuildL3TurnMetaTail(ts, "Asia/Shanghai", "feishu:work", "Alex Owner", "default", "node-1",
		engine.FormatSpeakerTag(domain.SenderTrustOwner, "channel"), domain.AudienceSharedGroup)
	if !strings.Contains(l3Grp, "speaker=owner") || !strings.Contains(l3Grp, "chat=group") || !strings.Contains(l3Grp, "sender=Alex Owner") {
		t.Fatalf("unexpected group L3 tail: %s", l3Grp)
	}
	l3Timer := engine.BuildL3TurnMetaTail(ts, "UTC", "timer", "", "default", "node-1",
		engine.FormatSpeakerTag(domain.SenderTrustSystem, "timer"), domain.AudienceOwnerPrivate)
	if !strings.Contains(l3Timer, "speaker=system:timer") || strings.Contains(l3Timer, "chat=group") {
		t.Fatalf("unexpected timer L3 tail: %s", l3Timer)
	}
	l3Unknown := engine.BuildL3TurnMetaTail(ts, "UTC", "feishu:x", "", "default", "node-1", "", domain.AudienceOwnerPrivate)
	if !strings.Contains(l3Unknown, "speaker=unknown") {
		t.Fatalf("empty speaker must render speaker=unknown, not owner: %s", l3Unknown)
	}
}

func TestEngineA10SenderTrustAdmissionAndDerivedRunInheritance(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "a10-engine.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer func() { _ = hubRoot.Close() }()

	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "node-a",
		Name:             "Node A",
		State:            domain.NodeStateOnline,
		CapacitySlots:    8,
		HarnessInstances: []string{"codex", "claude-code", "mock"},
		Capabilities:     []string{domain.NodeCapPrincipalIsolation},
		CreatedAt:        now,
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}

	svc := engine.NewService(st, obs.NewMetrics())
	svc.SetBrainStore(fsroot.NewBrainStore(hubRoot))
	if _, err := svc.SaveOwnerProfile(ctx, scope, domain.OwnerProfile{
		Name:     "Verified Owner Name",
		Location: "Private City",
		Timezone: "Asia/Shanghai",
	}); err != nil {
		t.Fatalf("SaveOwnerProfile: %v", err)
	}

	mainTh, err := svc.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}
	topicTh, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID:       domain.DefaultSpaceID,
		Title:         "Group Topic",
		SourceChannel: "feishu:work",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}

	// 1. Channel turn without SenderTrust or with SenderTrustExternal fails closed with ErrUntrustedSender.
	for _, badTrust := range []domain.SenderTrust{"", domain.SenderTrustExternal} {
		if _, err := svc.SendThreadTurn(ctx, scope, topicTh.ID, engine.SendThreadTurnInput{
			Prompt:            "untrusted probe",
			HarnessInstanceID: "codex",
			SourceChannel:     "feishu:work",
			Origin:            "channel",
			SenderTrust:       badTrust,
		}); !errors.Is(err, domain.ErrUntrustedSender) {
			t.Fatalf("expected ErrUntrustedSender for trust=%q, got %v", badTrust, err)
		}
	}

	// 2. Non-private audience (shared_group) targeting canonical main thread is rejected with ErrForbidden.
	if _, err := svc.SendThreadTurn(ctx, scope, mainTh.ID, engine.SendThreadTurnInput{
		Prompt:            "group into main",
		HarnessInstanceID: "codex",
		SourceChannel:     "feishu:work",
		Origin:            "channel",
		SenderTrust:       domain.SenderTrustOwner,
		Audience:          domain.AudienceSharedGroup,
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for shared_group on main thread, got %v", err)
	}

	// 3. ResetChannelBinding targetMode="main" on group chat is rejected with ErrForbidden.
	if _, _, err := svc.ResetChannelBinding(ctx, scope, "feishu:work", "oc_grp", "oc_grp", "", "group", domain.DefaultSpaceID, "main", "", "Owner"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for ResetChannelBinding(main) in group chat, got %v", err)
	}

	// 4. Verified Owner shared_group turn succeeds, forces ShowProcess=false, injects owner.Name fallback & chat=group & omits Location in L0!
	spTrue := true
	sent, err := svc.SendThreadTurn(ctx, scope, topicTh.ID, engine.SendThreadTurnInput{
		Prompt:            "群里查一下接口状态",
		HarnessInstanceID: "codex",
		SourceChannel:     "feishu:work",
		SourceActor:       "", // empty -> must fallback to OwnerProfile.Name ("Verified Owner Name")
		SourceActorID:     "ou_owner",
		Origin:            "channel",
		SenderTrust:       domain.SenderTrustOwner,
		Audience:          domain.AudienceSharedGroup,
		ShowProcess:       &spTrue, // must be forced false!
	})
	if err != nil || sent.Turn == nil || sent.Run == nil {
		t.Fatalf("owner shared_group turn failed: res=%+v err=%v", sent, err)
	}
	if sent.Turn.ShowProcess == nil || *sent.Turn.ShowProcess {
		t.Fatalf("expected shared_group ShowProcess forced false, got %v", sent.Turn.ShowProcess)
	}
	if sent.Turn.SenderTrust != domain.SenderTrustOwner || sent.Turn.Audience != domain.AudienceSharedGroup {
		t.Fatalf("unexpected persisted trust/audience: %+v", sent.Turn)
	}

	latestPayload := func(runID string) engine.DispatchStartRunPayload {
		t.Helper()
		tasks, lErr := st.Outbox().LeaseDueOutbox(ctx, now.Add(5*time.Minute), time.Minute, 50)
		if lErr != nil {
			t.Fatalf("LeaseDueOutbox: %v", lErr)
		}
		for _, task := range tasks {
			if task.Topic != engine.OutboxTopicNodeStartRun {
				continue
			}
			var p engine.DispatchStartRunPayload
			if json.Unmarshal(task.PayloadJSON, &p) == nil && p.RunID == runID {
				return p
			}
		}
		t.Fatalf("dispatch outbox payload not found for run %s", runID)
		return engine.DispatchStartRunPayload{}
	}

	p1 := latestPayload(sent.Run.ID)
	if !strings.Contains(p1.StaticContextMarkdown, "## Audience Boundary: Shared Group") || strings.Contains(p1.StaticContextMarkdown, "Private City") {
		t.Fatalf("shared_group L0 must include group boundary and omit Location:\n%s", p1.StaticContextMarkdown)
	}
	if !strings.Contains(p1.Prompt, "speaker=owner") || !strings.Contains(p1.Prompt, "chat=group") || !strings.Contains(p1.Prompt, "sender=Verified Owner Name") {
		t.Fatalf("L3 tail missing speaker=owner / chat=group / owner name fallback:\n%s", p1.Prompt)
	}
	if strings.Contains(p1.Prompt, "ou_owner") {
		t.Fatalf("raw open_id must NEVER appear in model prompt:\n%s", p1.Prompt)
	}

	// 5. Derived Matter (PromoteThreadToMatter) inherits AudienceSharedGroup AND DAG child Step inherits it in L0/L3!
	childMatter, _, err := svc.PromoteThreadToMatter(ctx, scope, topicTh.ID, engine.PromoteThreadInput{
		Title:        "Group Derived Check",
		OriginTurnID: sent.Turn.ID,
		Fork:         true,
	})
	if err != nil {
		t.Fatalf("PromoteThreadToMatter: %v", err)
	}
	if childMatter.Audience != domain.AudienceSharedGroup {
		t.Fatalf("derived Matter must inherit AudienceSharedGroup, got %q", childMatter.Audience)
	}
	stepRun, _, err := svc.DispatchRun(ctx, scope, childMatter.ID, engine.DispatchRunInput{
		StepName:          "inspect",
		HarnessInstanceID: "codex",
		Prompt:            "Inspect service health",
	})
	if err != nil {
		t.Fatalf("DispatchRun: %v", err)
	}
	pStep := latestPayload(stepRun.ID)
	if !strings.Contains(pStep.StaticContextMarkdown, "## Audience Boundary: Shared Group") || !strings.Contains(pStep.Prompt, "speaker=system:matter") || !strings.Contains(pStep.Prompt, "chat=group") {
		t.Fatalf("DAG step must inherit shared_group L0/L3:\nL0=%s\nPrompt=%s", pStep.StaticContextMarkdown, pStep.Prompt)
	}

	// 6. Wakeup Timer scheduled from a group run inherits AudienceSharedGroup!
	tm, err := svc.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{
		ThreadID:          topicTh.ID,
		Prompt:            "Recheck status",
		DelaySeconds:      30,
		CreatedByRunID:    sent.Run.ID,
		HarnessInstanceID: "codex",
	})
	if err != nil {
		t.Fatalf("ScheduleThreadWakeup: %v", err)
	}
	var wp engine.ThreadWakeupPayload
	if err := json.Unmarshal(tm.PayloadJSON, &wp); err != nil {
		t.Fatalf("unmarshal wakeup payload: %v", err)
	}
	if wp.CreatorTrust != domain.SenderTrustOwner || wp.Audience != domain.AudienceSharedGroup {
		t.Fatalf("wakeup timer must inherit trust=owner and audience=shared_group, got %+v", wp)
	}

	// 7. Untrusted external turn persisted directly in DB cannot spawn ANY derived Run (Promote, Timer, Retry, Permission Resume).
	untrustedTh, err := svc.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID:       domain.DefaultSpaceID,
		Title:         "Untrusted External Thread",
		SourceChannel: "feishu:work",
	})
	if err != nil {
		t.Fatalf("CreateThread untrusted: %v", err)
	}
	extTurn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID:            domain.NewID(),
		ThreadID:      untrustedTh.ID,
		Origin:        "channel",
		SourceChannel: "feishu:work",
		SenderTrust:   domain.SenderTrustExternal,
		Audience:      domain.AudienceExternalPerson,
		UserText:      "external probe",
		Status:        domain.TurnStatusFailed,
		CreatedAt:     now,
	})
	if err != nil {
		t.Fatalf("CreateTurn external: %v", err)
	}
	if _, _, err := svc.PromoteThreadToMatter(ctx, scope, untrustedTh.ID, engine.PromoteThreadInput{
		Title:        "Should Fail",
		OriginTurnID: extTurn.ID,
		Fork:         true,
	}); !errors.Is(err, domain.ErrUntrustedSender) {
		t.Fatalf("expected ErrUntrustedSender promoting external turn, got %v", err)
	}
	extRun := domain.Run{
		ID:                domain.NewID(),
		TenantID:          scope.TenantID,
		ThreadID:          untrustedTh.ID,
		TurnID:            extTurn.ID,
		NodeID:            "node-a",
		HarnessInstanceID: "codex",
		FallbackHarnesses: []string{"claude-code"},
		State:             domain.RunStateFailedQuota,
		Prompt:            "external probe",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := st.Runs().CreateRun(ctx, scope, extRun); err != nil {
		t.Fatalf("CreateRun external: %v", err)
	}
	if _, err := svc.ScheduleThreadWakeup(ctx, scope, engine.ScheduleWakeupInput{
		ThreadID:       untrustedTh.ID,
		Prompt:         "Should fail",
		DelaySeconds:   30,
		CreatedByRunID: extRun.ID,
	}); !errors.Is(err, domain.ErrUntrustedSender) {
		t.Fatalf("expected ErrUntrustedSender scheduling wakeup from external run, got %v", err)
	}
	// Quota fallback retry on untrusted external turn MUST NOT create a new Run!
	svc.OnRunTerminal(ctx, scope, extRun, nil)
	runsAfter, err := st.Runs().ListRunsByThread(ctx, scope, untrustedTh.ID)
	if err != nil || len(runsAfter) != 1 {
		t.Fatalf("quota retry must NOT create a run for untrusted external turn, got %d runs err=%v", len(runsAfter), err)
	}
}

func TestEngineA10CrossSurfaceMessageRefIsolationAndInboxDrain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "a10-engine-cross.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "node-a",
		Name:             "Node A",
		State:            domain.NodeStateOnline,
		CapacitySlots:    8,
		HarnessInstances: []string{"codex"},
		Capabilities:     []string{domain.NodeCapPrincipalIsolation},
		CreatedAt:        now,
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}

	svc := engine.NewService(st, obs.NewMetrics())

	// 1. ResetChannelBinding(targetMode="main") must reject empty chat_type (Opus P2-9).
	if _, _, err := svc.ResetChannelBinding(ctx, scope, "feishu:work", "oc_unknown", "oc_unknown", "", "", domain.DefaultSpaceID, "main", "", "Owner"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for ResetChannelBinding(main) with empty chat_type, got %v", err)
	}

	// 2. Establish one P2P binding and two distinct group bindings.
	dmRoute, err := svc.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:    "feishu:work",
		SessionKey: "oc_owner_dm",
		ChatID:     "oc_owner_dm",
		ChatType:   "p2p",
		P2PMode:    "dedicated",
		SpaceID:    domain.DefaultSpaceID,
	})
	if err != nil {
		t.Fatalf("route DM: %v", err)
	}
	grpARoute, err := svc.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:    "feishu:work",
		SessionKey: "oc_group_a",
		ChatID:     "oc_group_a",
		ChatType:   "group",
		SpaceID:    domain.DefaultSpaceID,
	})
	if err != nil {
		t.Fatalf("route group A: %v", err)
	}
	grpBRoute, err := svc.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:    "feishu:work",
		SessionKey: "oc_group_b",
		ChatID:     "oc_group_b",
		ChatType:   "group",
		SpaceID:    domain.DefaultSpaceID,
	})
	if err != nil {
		t.Fatalf("route group B: %v", err)
	}

	// Record a message_ref on Group A and on Owner DM.
	if err := svc.RecordChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
		Channel:           "feishu:work",
		ExternalMessageID: "om_grp_a_msg",
		ThreadID:          grpARoute.Thread.ID,
	}); err != nil {
		t.Fatalf("RecordChannelMessageRef grpA: %v", err)
	}
	if err := svc.RecordChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
		Channel:           "feishu:work",
		ExternalMessageID: "om_dm_msg",
		ThreadID:          dmRoute.Thread.ID,
	}); err != nil {
		t.Fatalf("RecordChannelMessageRef dm: %v", err)
	}

	// Opus P1-1 Layer B: P2P quoting a group thread's message_ref MUST NOT jump into group thread!
	resDMQuoteGrp, err := svc.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:         "feishu:work",
		SessionKey:      "oc_owner_dm",
		ChatID:          "oc_owner_dm",
		ChatType:        "p2p",
		P2PMode:         "dedicated",
		ParentMessageID: "om_grp_a_msg",
		SpaceID:         domain.DefaultSpaceID,
	})
	if err != nil {
		t.Fatalf("route DM quoting grpA: %v", err)
	}
	if resDMQuoteGrp.Thread.ID != dmRoute.Thread.ID || resDMQuoteGrp.MatchedBy == "message_ref" {
		t.Fatalf("P2P quoting group message_ref must stay on DM thread %s, got thread=%s matchedBy=%s", dmRoute.Thread.ID, resDMQuoteGrp.Thread.ID, resDMQuoteGrp.MatchedBy)
	}

	// Group quoting a P2P thread's message_ref MUST NOT jump into DM thread!
	resGrpQuoteDM, err := svc.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:         "feishu:work",
		SessionKey:      "oc_group_a",
		ChatID:          "oc_group_a",
		ChatType:        "group",
		ParentMessageID: "om_dm_msg",
		SpaceID:         domain.DefaultSpaceID,
	})
	if err != nil {
		t.Fatalf("route grpA quoting DM: %v", err)
	}
	if resGrpQuoteDM.Thread.ID != grpARoute.Thread.ID || resGrpQuoteDM.MatchedBy == "message_ref" {
		t.Fatalf("group quoting DM message_ref must stay on group A thread %s, got thread=%s matchedBy=%s", grpARoute.Thread.ID, resGrpQuoteDM.Thread.ID, resGrpQuoteDM.MatchedBy)
	}

	// Group B quoting Group A's message_ref MUST NOT jump into Group A's thread!
	resGrpBQuoteA, err := svc.ResolveInboundRoute(ctx, scope, engine.RouteInboundChannelInput{
		Channel:         "feishu:work",
		SessionKey:      "oc_group_b",
		ChatID:          "oc_group_b",
		ChatType:        "group",
		ParentMessageID: "om_grp_a_msg",
		SpaceID:         domain.DefaultSpaceID,
	})
	if err != nil {
		t.Fatalf("route grpB quoting grpA: %v", err)
	}
	if resGrpBQuoteA.Thread.ID != grpBRoute.Thread.ID || resGrpBQuoteA.MatchedBy == "message_ref" {
		t.Fatalf("group B quoting group A message_ref must stay on group B thread %s, got thread=%s matchedBy=%s", grpBRoute.Thread.ID, resGrpBQuoteA.Thread.ID, resGrpBQuoteA.MatchedBy)
	}

	// 3. Opus P2-4: tainted untrusted row in thread_inbox is discarded on drain instead of permanently jamming the queue.
	activeSent, err := svc.SendThreadTurn(ctx, scope, dmRoute.Thread.ID, engine.SendThreadTurnInput{
		Prompt:            "first owner turn",
		HarnessInstanceID: "codex",
		SourceChannel:     "feishu:work",
		SourceActorID:     "ou_owner",
		Origin:            "channel",
		SenderTrust:       domain.SenderTrustOwner,
		Audience:          domain.AudienceOwnerPrivate,
	})
	if err != nil || activeSent.Run == nil {
		t.Fatalf("SendThreadTurn active: res=%+v err=%v", activeSent, err)
	}
	taintedItem := domain.ThreadInboxItem{
		ID:            domain.NewID(),
		ThreadID:      dmRoute.Thread.ID,
		SourceChannel: "feishu:work",
		Origin:        "channel",
		SenderTrust:   domain.SenderTrustExternal,
		Audience:      domain.AudienceExternalPerson,
		Prompt:        "tainted pre-upgrade item",
		Status:        domain.ThreadInboxStatusQueued,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if _, err := st.Threads().EnqueueThreadInbox(ctx, scope, taintedItem); err != nil {
		t.Fatalf("EnqueueThreadInbox tainted: %v", err)
	}
	ownerItem := domain.ThreadInboxItem{
		ID:                domain.NewID(),
		ThreadID:          dmRoute.Thread.ID,
		SourceChannel:     "feishu:work",
		SourceActorID:     "ou_owner",
		Origin:            "channel",
		SenderTrust:       domain.SenderTrustOwner,
		Audience:          domain.AudienceOwnerPrivate,
		HarnessInstanceID: "codex",
		Prompt:            "subsequent legitimate owner message",
		Status:            domain.ThreadInboxStatusQueued,
		CreatedAt:         now.Add(time.Second),
		UpdatedAt:         now.Add(time.Second),
	}
	if _, err := st.Threads().EnqueueThreadInbox(ctx, scope, ownerItem); err != nil {
		t.Fatalf("EnqueueThreadInbox owner: %v", err)
	}

	// Persist the active run through its FSM to succeeded before OnRunTerminal triggers drainThreadInbox!
	finishedAt := now.Add(2 * time.Second)
	for _, tr := range []struct {
		from, to domain.RunState
	}{
		{domain.RunStateQueued, domain.RunStateDispatching},
		{domain.RunStateDispatching, domain.RunStateRunning},
		{domain.RunStateRunning, domain.RunStateSucceeded},
	} {
		patch := domain.RunPatch{UpdatedAt: finishedAt}
		if tr.to == domain.RunStateSucceeded {
			patch.FinishedAt = &finishedAt
		}
		if err := st.Runs().TransitionRunState(ctx, scope, activeSent.Run.ID, tr.from, tr.to, patch); err != nil {
			t.Fatalf("TransitionRunState(%s->%s): %v", tr.from, tr.to, err)
		}
	}
	finished, err := st.Runs().GetRun(ctx, scope, activeSent.Run.ID)
	if err != nil {
		t.Fatalf("GetRun finished: %v", err)
	}
	svc.OnRunTerminal(ctx, scope, finished, nil)

	remaining, err := st.Threads().ListQueuedThreadInbox(ctx, scope, dmRoute.Thread.ID, 10)
	if err != nil {
		t.Fatalf("ListQueuedThreadInbox: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected tainted untrusted inbox item discarded and owner item consumed, still %d queued", len(remaining))
	}
	// Verify the legitimate subsequent Owner message was dispatched into a new Turn (excluding tainted text)!
	turnsAfterDrain, err := st.Threads().ListTurnsByThread(ctx, scope, dmRoute.Thread.ID, 10)
	if err != nil {
		t.Fatalf("ListTurnsByThread: %v", err)
	}
	if len(turnsAfterDrain) != 2 {
		t.Fatalf("expected 2 turns (initial + drained owner item), got %d", len(turnsAfterDrain))
	}
	if !strings.Contains(turnsAfterDrain[1].UserText, "subsequent legitimate owner message") || strings.Contains(turnsAfterDrain[1].UserText, "tainted pre-upgrade item") {
		t.Fatalf("drained turn must contain only owner item, got %q", turnsAfterDrain[1].UserText)
	}
	evs, err := st.Events().QueryEvents(ctx, scope, domain.EventQuery{ThreadID: dmRoute.Thread.ID, Limit: 20})
	if err != nil {
		t.Fatalf("QueryEvents: %v", err)
	}
	foundDiscard := false
	for _, ev := range evs {
		if ev.Kind == "decision.inbox.untrusted_discarded" {
			foundDiscard = true
			break
		}
	}
	if !foundDiscard {
		t.Fatalf("expected decision.inbox.untrusted_discarded audit event")
	}
}
