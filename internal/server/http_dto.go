package server

import (
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
)

func toMatterDTO(m domain.Matter) openapi.MatterDTO {
	pid := m.ProjectID
	sourceChannel := m.SourceChannel
	if sourceChannel == "" {
		sourceChannel = "web"
	}
	sourceActor := m.SourceActor
	sourceRef := m.SourceRef
	maxBudget := m.MaxBudgetUSD
	spent := m.SpentUSD
	createdAt := m.CreatedAt
	updatedAt := m.UpdatedAt
	cp := toContextPackDTO(m.ContextPack)
	dto := openapi.MatterDTO{
		Id:            m.ID,
		SpaceId:       m.SpaceID,
		ProjectId:     &pid,
		Kind:          string(m.Kind),
		Mode:          string(m.Mode),
		State:         string(m.State),
		Title:         m.Title,
		SourceChannel: &sourceChannel,
		SourceActor:   &sourceActor,
		SourceRef:     &sourceRef,
		MaxBudgetUsd:  &maxBudget,
		SpentUsd:      &spent,
		ContextPack:   &cp,
		CreatedAt:     &createdAt,
		UpdatedAt:     &updatedAt,
	}
	if m.ParentMatterID != "" {
		v := m.ParentMatterID
		dto.ParentMatterId = &v
	}
	if m.ThreadID != "" {
		v := m.ThreadID
		dto.ThreadId = &v
	}
	if m.OriginThreadID != "" {
		v := m.OriginThreadID
		dto.OriginThreadId = &v
	}
	if m.OriginTurnID != "" {
		v := m.OriginTurnID
		dto.OriginTurnId = &v
	}
	return dto
}

func applyMatterRunSummary(dto *openapi.MatterDTO, runs []domain.Run) {
	if dto == nil || len(runs) == 0 {
		return
	}
	count := len(runs)
	dto.RunCount = &count
	var active []string
	for _, r := range runs {
		if domain.IsActiveRunState(r.State) {
			active = append(active, string(r.State))
		}
	}
	if len(active) > 0 {
		dto.ActiveRunStates = &active
	}
	latest := runs[len(runs)-1]
	hid := latest.HarnessInstanceID
	model := latest.Model
	nid := latest.NodeID
	st := string(latest.State)
	sum := strings.TrimSpace(latest.Summary)
	dto.LatestHarnessId = &hid
	if model != "" {
		dto.LatestModel = &model
	}
	if nid != "" {
		dto.LatestNodeId = &nid
	}
	dto.LatestRunState = &st
	ro := latest.ReadOnly
	dto.LatestRunReadonly = &ro
	dto.LatestRunUpdate = &latest.UpdatedAt
	if sum != "" {
		dto.LatestSummary = &sum
	}
}

func toContextPackDTO(cp domain.ContextPack) openapi.ContextPackDTO {
	dirs := make([]openapi.DirectiveDTO, 0, len(cp.Directives))
	for _, d := range cp.Directives {
		src := d.SourceRef
		dirs = append(dirs, openapi.DirectiveDTO{
			Id:        d.ID,
			Text:      d.Text,
			SourceRef: &src,
			Pinned:    d.Pinned,
		})
	}
	pits := make([]openapi.PitfallDTO, 0, len(cp.Pitfalls))
	for _, p := range cp.Pitfalls {
		pits = append(pits, openapi.PitfallDTO{
			Tried:         p.Tried,
			FailedBecause: p.FailedBecause,
			DoNotRepeat:   p.DoNotRepeat,
		})
	}
	ac := cp.AcceptanceCriteria
	ng := cp.NonGoals
	ptrs := cp.Pointers
	comp := cp.Progress.Completed
	rem := cp.Progress.Remaining
	cf := cp.Progress.ChangedFiles
	ts := cp.Progress.TestStatus
	arts := cp.Progress.Artifacts
	prog := openapi.ProgressFactsDTO{
		Completed:    &comp,
		Remaining:    &rem,
		ChangedFiles: &cf,
		TestStatus:   &ts,
		Artifacts:    &arts,
	}
	dto := openapi.ContextPackDTO{
		Version:            max(cp.Version, 1),
		Intent:             cp.Intent,
		AcceptanceCriteria: &ac,
		NonGoals:           &ng,
		Directives:         &dirs,
		Pitfalls:           &pits,
		Progress:           &prog,
		Pointers:           &ptrs,
	}
	if bg := strings.TrimSpace(cp.Background); bg != "" {
		dto.Background = &bg
	}
	return dto
}

func toStepDTO(st domain.Step) openapi.StepDTO {
	capProf := st.CapabilityProfile
	model := st.Model
	effort := st.ReasoningEffort
	prompt := st.Prompt
	deps := st.DependsOn
	hc := st.HandoffCount
	mh := st.MaxHandoffs
	createdAt := st.CreatedAt
	updatedAt := st.UpdatedAt
	return openapi.StepDTO{
		Id:                st.ID,
		MatterId:          st.MatterID,
		Name:              st.Name,
		State:             string(st.State),
		CapabilityProfile: &capProf,
		Model:             &model,
		ReasoningEffort:   &effort,
		Prompt:            &prompt,
		DependsOn:         &deps,
		HandoffCount:      &hc,
		MaxHandoffs:       &mh,
		CreatedAt:         &createdAt,
		UpdatedAt:         &updatedAt,
	}
}

func computeResumeCommand(harnessID, sessionID, workdir string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ""
	}
	var cmd string
	h := strings.ToLower(harnessID)
	switch {
	case strings.Contains(h, "claude"):
		cmd = "claude --resume " + sid
	case strings.Contains(h, "codex"):
		cmd = "codex resume " + sid
	case strings.Contains(h, "agy") || strings.Contains(h, "antigravity"):
		cmd = "agy --resume " + sid
	default:
		return ""
	}
	if wd := strings.TrimSpace(workdir); wd != "" {
		return fmt.Sprintf("cd %q && %s", wd, cmd)
	}
	return cmd
}

// Progress silence is independent of the execution FSM and of human decisions.
func runStallAt(r domain.Run) *time.Time {
	if r.UpdatedAt.IsZero() || (r.State != domain.RunStateRunning && r.State != domain.RunStateDispatching) {
		return nil
	}
	deadline := r.UpdatedAt.Add(domain.DefaultRunStallTimeout)
	return &deadline
}

func toRunDTO(r domain.Run) openapi.RunDTO {
	tr := r.TraceID
	model := r.Model
	effort := r.ReasoningEffort
	sum := r.Summary
	ec := r.ErrorCode
	em := r.ErrorMessage
	psid := r.ParkedSessionID
	wd := r.Workdir
	rd := r.RepoDir
	br := r.BaseRef
	ro := r.ReadOnly
	wt := r.WorktreePath
	resumeDir := wt
	if resumeDir == "" {
		resumeDir = wd
	}
	resumeCmd := computeResumeCommand(r.HarnessInstanceID, r.ParkedSessionID, resumeDir)
	cp := r.LastCheckpointRef
	pr := r.Prompt
	tin := r.TokensIn
	tout := r.TokensOut
	cost := r.CostUSD
	createdAt := r.CreatedAt
	updatedAt := r.UpdatedAt
	usageKnown := domain.UsageBasisKnown(r.UsageBasis)
	costSource := r.CostSource
	dto := openapi.RunDTO{
		Id:                r.ID,
		MatterId:          r.MatterID,
		StepId:            r.StepID,
		NodeId:            r.NodeID,
		HarnessInstanceId: r.HarnessInstanceID,
		Model:             &model,
		ReasoningEffort:   &effort,
		State:             string(r.State),
		ParkedSessionId:   &psid,
		ResumeCommand:     &resumeCmd,
		Workdir:           &wd,
		RepoDir:           &rd,
		BaseRef:           &br,
		Readonly:          &ro,
		WorktreePath:      &wt,
		LastCheckpointRef: &cp,
		LastAckedSeq:      r.LastAckedSeq,
		StallAt:           runStallAt(r),
		TraceId:           &tr,
		Prompt:            &pr,
		Summary:           &sum,
		ErrorCode:         &ec,
		ErrorMessage:      &em,
		UsageBasis:        &r.UsageBasis, UsageKnown: &usageKnown, CostSource: &costSource, ColdRetry: &r.ColdRetry,
		ReportedInput: r.ReportedInput, ReportedOutput: r.ReportedOutput, ReportedRead: r.ReportedRead, ReportedWrite: r.ReportedWrite, ReportedCost: r.ReportedCost,
		CacheReadTokens:  r.CacheReadTokens,
		CacheWriteTokens: r.CacheWriteTokens,
		ResumeRequested:  r.ResumeRequested,
		TokensIn:         &tin,
		TokensOut:        &tout,
		CostUsd:          &cost,
		StartedAt:        r.StartedAt,
		FinishedAt:       r.FinishedAt,
		CreatedAt:        &createdAt,
		UpdatedAt:        &updatedAt,
	}
	if r.ThreadID != "" {
		v := r.ThreadID
		dto.ThreadId = &v
	}
	if r.TurnID != "" {
		v := r.TurnID
		dto.TurnId = &v
	}
	return dto
}

func toEventDTO(e domain.Event) openapi.EventDTO {
	sp := e.SpaceID
	vis := string(e.Visibility)
	src := e.Source
	id := string(e.Identity)
	mid := e.MatterID
	sid := e.StepID
	rid := e.RunID
	nid := e.NodeID
	gid := e.GateID
	tr := e.TraceID
	dto := openapi.EventDTO{
		Id:         e.ID,
		SpaceId:    &sp,
		Visibility: &vis,
		Source:     &src,
		Identity:   &id,
		Kind:       e.Kind,
		MatterId:   &mid,
		StepId:     &sid,
		RunId:      &rid,
		NodeId:     &nid,
		GateId:     &gid,
		TraceId:    &tr,
		Summary:    e.Summary,
		OccurredAt: e.OccurredAt,
	}
	if e.Admission != "" {
		adm := openapi.EventDTOAdmission(e.Admission)
		dto.Admission = &adm
	}
	if e.ThreadID != "" {
		v := e.ThreadID
		dto.ThreadId = &v
	}
	return dto
}

func toGateDTO(g domain.Gate) openapi.GateDTO {
	mid := g.MatterID
	sid := g.StepID
	rid := g.RunID
	chosen := g.ChosenOption
	note := g.DecisionNote
	createdAt := g.CreatedAt
	opts := make([]openapi.GateOptionDTO, 0, len(g.Options))
	for _, o := range g.Options {
		st := o.Style
		opts = append(opts, openapi.GateOptionDTO{
			Id:    o.ID,
			Label: o.Label,
			Style: &st,
		})
	}
	refs := g.EvidenceRefs
	dto := openapi.GateDTO{
		Id:            g.ID,
		MatterId:      &mid,
		StepId:        &sid,
		RunId:         &rid,
		Kind:          string(g.Kind),
		Priority:      string(g.Priority),
		State:         string(g.State),
		Title:         g.Title,
		Summary:       g.Summary,
		EvidenceRefs:  &refs,
		Options:       &opts,
		ChosenOption:  &chosen,
		DecisionNote:  &note,
		DeferredUntil: g.DeferredUntil,
		ExpiresAt:     g.ExpiresAt,
		CreatedAt:     &createdAt,
		ResolvedAt:    g.ResolvedAt,
	}
	if g.ThreadID != "" {
		v := g.ThreadID
		dto.ThreadId = &v
	}
	return dto
}
