package server

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
)

func (s *Server) handleGetUsageSummary(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	zone := r.URL.Query().Get("timezone")
	loc := time.UTC
	if zone != "" {
		if len(zone) > 80 || strings.Contains(zone, "..") || strings.HasPrefix(zone, "/") {
			writeJSONError(w, 400, "时区无效")
			return
		}
		var err error
		loc, err = time.LoadLocation(zone)
		if err != nil {
			writeJSONError(w, 400, "无法识别所选时区")
			return
		}
	}
	now := time.Now().In(loc)
	key, since, days := parseUsageRange(r.URL.Query().Get("range"), now)
	resp, err := s.buildUsageSummary(r.Context(), scope, r.URL.Query().Get("space_id"), key, since, now, days)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), "无法读取统计，请刷新重试")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRefreshUsageSummary(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	if s.nodeHub != nil {
		s.nodeHub.ProbeAllNodesUsage(r.Context())
	}
	s.handleGetUsageSummary(w, r, scope)
}

func parseUsageRange(raw string, now time.Time) (string, time.Time, int) {
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch strings.TrimSpace(raw) {
	case "24h":
		return "24h", now.Add(-24 * time.Hour), 1
	case "30d":
		return "30d", midnight.AddDate(0, 0, -29), 30
	default:
		return "7d", midnight.AddDate(0, 0, -6), 7
	}
}

func (s *Server) buildUsageSummary(ctx context.Context, scope domain.AuthScope, space, rangeKey string, since, now time.Time, days int) (openapi.UsageSummaryResponse, error) {
	if space == "" {
		space = s.engine.ResolveDefaultSpaceID(ctx, scope)
	}
	prior := since.Add(-now.Sub(since))

	nodes, err := s.store.Nodes().ListNodes(ctx, scope)
	if err != nil {
		return openapi.UsageSummaryResponse{}, err
	}
	healthList, err := s.store.Nodes().ListHarnessHealth(ctx, scope)
	if err != nil {
		return openapi.UsageSummaryResponse{}, err
	}
	const windowLimit = 5000
	runs, err := s.store.Runs().UsageWindow(ctx, scope, space, since, now, windowLimit+1)
	if err != nil {
		return openapi.UsageSummaryResponse{}, err
	}
	previous, err := s.store.Runs().UsageWindow(ctx, scope, space, prior, since, windowLimit+1)
	partial := len(runs) > windowLimit || len(previous) > windowLimit
	runs = runs[:min(len(runs), windowLimit)]
	previous = previous[:min(len(previous), windowLimit)]
	if err != nil {
		return openapi.UsageSummaryResponse{}, err
	}
	revokedIDs, err := s.store.Auth().ListRevokedNodeIDs(ctx, scope)
	if err != nil {
		return openapi.UsageSummaryResponse{}, err
	}

	var liveQuotas map[string][]domain.HarnessQuotaSnapshot
	if s.nodeHub != nil {
		liveQuotas = s.nodeHub.QuotaSnapshots()
	}

	ids := make([]string, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.ID)
	}
	audit, err := s.store.Runs().RunAudits(ctx, scope, ids)
	if err != nil {
		return openapi.UsageSummaryResponse{}, err
	}
	runs, rows := usageAudit(runs, audit)
	entries := usageEntries(runs, audit)
	var prev *openapi.UsageAuditRow
	if !partial && len(previous) > 0 {
		prevIDs := make([]string, 0, len(previous))
		for _, run := range previous {
			prevIDs = append(prevIDs, run.ID)
		}
		prevAudit, pErr := s.store.Runs().RunAudits(ctx, scope, prevIDs)
		if pErr != nil {
			return openapi.UsageSummaryResponse{}, pErr
		}
		prevVisible, _ := usageAudit(previous, prevAudit)
		if len(prevVisible) > 0 {
			b := usageBucket{}
			for _, run := range prevVisible {
				b.add(run, 0)
			}
			row := b.finish()
			prev = &row
		}
	}
	subscriptions := buildNodeSubscriptionQuotas(nodes, revokedIDs, healthList, liveQuotas)
	totals, daily, byHarness, byModel, byNode := aggregateRunUsage(runs, nodes, now, days)

	return openapi.UsageSummaryResponse{
		Range: rangeKey, Since: since, PriorStart: prior, Previous: prev, Timezone: now.Location().String(), Partial: partial, Recent: entries,
		Audit:         rows,
		GeneratedAt:   now,
		Subscriptions: subscriptions,
		Totals:        totals,
		Daily:         daily,
		ByHarness:     byHarness,
		ByModel:       byModel,
		ByNode:        byNode,
	}, nil
}

func buildNodeSubscriptionQuotas(
	nodes []domain.Node,
	revokedIDs map[string]bool,
	healthList []domain.HarnessHealth,
	liveQuotas map[string][]domain.HarnessQuotaSnapshot,
) []openapi.NodeSubscriptionQuotaDTO {
	type nhKey struct {
		nodeID    string
		harnessID string
	}
	healthByKey := make(map[nhKey]domain.HarnessHealth, len(healthList))
	for _, h := range healthList {
		healthByKey[nhKey{nodeID: h.NodeID, harnessID: h.HarnessInstanceID}] = h
	}

	quotaByKey := make(map[nhKey]domain.HarnessQuotaSnapshot)
	for nodeID, snaps := range liveQuotas {
		for _, snap := range snaps {
			quotaByKey[nhKey{nodeID: nodeID, harnessID: snap.HarnessInstanceID}] = snap
		}
	}

	out := make([]openapi.NodeSubscriptionQuotaDTO, 0, len(nodes)*3)
	for _, n := range nodes {
		if revokedIDs[n.ID] {
			continue
		}
		nodeName := strings.TrimSpace(n.Name)
		if nodeName == "" {
			nodeName = n.ID
		}
		seen := make(map[string]struct{})
		kindByID := make(map[string]string, len(n.HarnessDescriptors))
		for _, d := range n.HarnessDescriptors {
			kindByID[d.ID] = d.Kind
		}

		harnesses := make([]string, 0, len(n.HarnessInstances))
		for _, hID := range n.HarnessInstances {
			if hID == "" || hID == "mock" {
				continue
			}
			if _, dup := seen[hID]; dup {
				continue
			}
			seen[hID] = struct{}{}
			harnesses = append(harnesses, hID)
		}
		// Include any HarnessHealth entry whose harness wasn't listed yet.
		for k := range healthByKey {
			if k.nodeID != n.ID || k.harnessID == "" || k.harnessID == "mock" {
				continue
			}
			if _, dup := seen[k.harnessID]; !dup {
				seen[k.harnessID] = struct{}{}
				harnesses = append(harnesses, k.harnessID)
			}
		}
		slices.Sort(harnesses)

		for _, hID := range harnesses {
			key := nhKey{nodeID: n.ID, harnessID: hID}
			snap, hasSnap := quotaByKey[key]
			health, hasHealth := healthByKey[key]

			kind := kindByID[hID]
			if kind == "" && hasSnap {
				kind = snap.Kind
			}
			if kind == "" {
				kind = hID
			}

			healthState := string(domain.CircuitStateHealthy)
			var cooldownUntil *time.Time
			if hasHealth && health.State != "" {
				healthState = string(health.State)
				cooldownUntil = health.CooldownUntil
			}

			status := "unavailable"
			var planType, errMsg *string
			var fetchedAt *time.Time
			var groups *[]openapi.QuotaGroupDTO

			if hasSnap {
				status = snap.Status
				if snap.PlanType != "" {
					p := snap.PlanType
					planType = &p
				}
				if snap.ErrorMessage != "" {
					e := snap.ErrorMessage
					errMsg = &e
				}
				if !snap.FetchedAt.IsZero() {
					t := snap.FetchedAt
					fetchedAt = &t
				}
				if len(snap.Groups) > 0 {
					gs := make([]openapi.QuotaGroupDTO, 0, len(snap.Groups))
					for _, g := range snap.Groups {
						bs := make([]openapi.QuotaBucketDTO, 0, len(g.Buckets))
						for _, b := range g.Buckets {
							var rt, desc *string
							if b.ResetTime != "" {
								r := b.ResetTime
								rt = &r
							}
							if b.Description != "" {
								d := b.Description
								desc = &d
							}
							bs = append(bs, openapi.QuotaBucketDTO{
								Id:                b.ID,
								Name:              b.Name,
								Window:            b.Window,
								RemainingFraction: b.RemainingFraction,
								UsedPercent:       b.UsedPercent,
								ResetTime:         rt,
								Description:       desc,
							})
						}
						var gDesc *string
						if g.Description != "" {
							d := g.Description
							gDesc = &d
						}
						gs = append(gs, openapi.QuotaGroupDTO{
							Name:        g.Name,
							Description: gDesc,
							Buckets:     bs,
						})
					}
					groups = &gs
				}
			} else if n.State != domain.NodeStateOnline {
				msg := "节点离线，等待上线后同步额度"
				errMsg = &msg
			}

			out = append(out, openapi.NodeSubscriptionQuotaDTO{
				NodeId:            n.ID,
				NodeName:          nodeName,
				NodeState:         string(n.State),
				HarnessInstanceId: hID,
				Kind:              kind,
				Status:            status,
				PlanType:          planType,
				ErrorMessage:      errMsg,
				FetchedAt:         fetchedAt,
				HealthState:       healthState,
				CooldownUntil:     cooldownUntil,
				Groups:            groups,
			})
		}
	}

	slices.SortFunc(out, func(a, b openapi.NodeSubscriptionQuotaDTO) int {
		if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := cmp.Compare(a.NodeId, b.NodeId); c != 0 {
			return c
		}
		return cmp.Compare(a.HarnessInstanceId, b.HarnessInstanceId)
	})
	return out
}

func aggregateRunUsage(
	runs []domain.Run,
	nodes []domain.Node,
	now time.Time,
	days int,
) (
	openapi.UsageTotalsDTO,
	[]openapi.UsageDailyPointDTO,
	[]openapi.UsageBreakdownItemDTO,
	[]openapi.UsageBreakdownItemDTO,
	[]openapi.UsageBreakdownItemDTO,
) {
	nodeNames := make(map[string]string, len(nodes))
	for _, n := range nodes {
		if strings.TrimSpace(n.Name) != "" {
			nodeNames[n.ID] = n.Name
		} else {
			nodeNames[n.ID] = n.ID
		}
	}

	var totals openapi.UsageTotalsDTO
	dailyMap := make(map[string]*openapi.UsageDailyPointDTO, days+1)
	dayOrder := make([]string, 0, days)
	// Rolling windows and DST changes can cross multiple local midnights.
	if days == 1 {
		for _, r := range runs {
			for days < 3 && now.AddDate(0, 0, 1-days).Format("2006-01-02") > r.CreatedAt.In(now.Location()).Format("2006-01-02") {
				days++
			}
		}
	}
	for i := days - 1; i >= 0; i-- {
		d := now.AddDate(0, 0, -i).Format("2006-01-02")
		dayOrder = append(dayOrder, d)
		dailyMap[d] = &openapi.UsageDailyPointDTO{Date: d}
	}

	harnessMap := make(map[string]*openapi.UsageBreakdownItemDTO)
	modelMap := make(map[string]*openapi.UsageBreakdownItemDTO)
	nodeMap := make(map[string]*openapi.UsageBreakdownItemDTO)

	addBreakdown := func(m map[string]*openapi.UsageBreakdownItemDTO, key, label string, r domain.Run) {
		item, ok := m[key]
		if !ok {
			item = &openapi.UsageBreakdownItemDTO{Key: key, Label: label}
			m[key] = item
		}
		item.Runs++
		if !knownRunCost(r) {
			item.CostMissing++
		}
		if uncertainUsage(r.UsageBasis) {
			item.UncertainRuns++
		} else {
			addCacheSample(r, &item.CacheReadTokens, &item.CacheWriteTokens, &item.CacheSampleInput, &item.CacheReadSamples, &item.CacheWriteSamples)
			item.TokensIn += r.TokensIn
			item.TokensOut += r.TokensOut
			item.TotalTokens += r.TokensIn + r.TokensOut
			item.CostUsd += r.CostUSD
		}
	}

	var knownCostRuns int
	for _, r := range runs {
		totals.TotalRuns++
		if !knownRunCost(r) {
			totals.CostMissing++
		}
		switch r.State {
		case domain.RunStateSucceeded:
			totals.SucceededRuns++
		case domain.RunStateFailedQuota:
			totals.FailedRuns++
			totals.QuotaFailedRuns++
		case domain.RunStateFailedFatal, domain.RunStateFailedTransient:
			totals.FailedRuns++
		case domain.RunStateOutcomeUnknown, domain.RunStateQueued, domain.RunStateDispatching, domain.RunStateRunning,
			domain.RunStateAwaitingApproval, domain.RunStateCancelling, domain.RunStateCanceled:
			// Non-terminal or explicitly canceled runs do not increment succeeded/failed counters.
		}
		if uncertainUsage(r.UsageBasis) {
			totals.UncertainRuns++
		} else {
			knownCostRuns++
			addCacheSample(r, &totals.CacheReadTokens, &totals.CacheWriteTokens, &totals.CacheSampleInput, &totals.CacheReadSamples, &totals.CacheWriteSamples)
			totals.TokensIn += r.TokensIn
			totals.TokensOut += r.TokensOut
			totals.TotalTokens += r.TokensIn + r.TokensOut
			totals.TotalCostUsd += r.CostUSD
		}

		dayKey := r.CreatedAt.In(now.Location()).Format("2006-01-02")
		if pt, ok := dailyMap[dayKey]; ok {
			pt.Runs++
			if !knownRunCost(r) {
				pt.CostMissing++
			}
			if uncertainUsage(r.UsageBasis) {
				pt.UncertainRuns++
			} else {
				addCacheSample(r, &pt.CacheReadTokens, &pt.CacheWriteTokens, &pt.CacheSampleInput, &pt.CacheReadSamples, &pt.CacheWriteSamples)
				pt.TokensIn += r.TokensIn
				pt.TokensOut += r.TokensOut
				pt.TotalTokens += r.TokensIn + r.TokensOut
				pt.CostUsd += r.CostUSD
			}
		}

		hKey := strings.TrimSpace(r.HarnessInstanceID)
		if hKey == "" {
			hKey = "unknown"
		}
		addBreakdown(harnessMap, hKey, hKey, r)

		mKey := strings.TrimSpace(r.Model)
		mLabel := mKey
		if mKey == "" {
			mKey = hKey + ":default"
			mLabel = hKey + " (默认模型)"
		}
		addBreakdown(modelMap, mKey, mLabel, r)

		nKey := strings.TrimSpace(r.NodeID)
		if nKey == "" {
			nKey = "unassigned"
		}
		nLabel := nodeNames[nKey]
		if nLabel == "" {
			nLabel = nKey
		}
		addBreakdown(nodeMap, nKey, nLabel, r)
	}
	if knownCostRuns > 0 {
		totals.AvgCostUsd = totals.TotalCostUsd / float64(knownCostRuns)
	}

	daily := make([]openapi.UsageDailyPointDTO, 0, len(dayOrder))
	for _, d := range dayOrder {
		daily = append(daily, *dailyMap[d])
	}

	return totals, daily, sortedBreakdown(harnessMap), sortedBreakdown(modelMap), sortedBreakdown(nodeMap)
}

func sortedBreakdown(m map[string]*openapi.UsageBreakdownItemDTO) []openapi.UsageBreakdownItemDTO {
	out := make([]openapi.UsageBreakdownItemDTO, 0, len(m))
	for _, item := range m {
		out = append(out, *item)
	}
	slices.SortFunc(out, func(a, b openapi.UsageBreakdownItemDTO) int {
		if c := cmp.Compare(b.TotalTokens, a.TotalTokens); c != 0 {
			return c
		}
		if c := cmp.Compare(b.Runs, a.Runs); c != 0 {
			return c
		}
		return cmp.Compare(a.Key, b.Key)
	})
	return out
}

// Cache rates are ratios of sums over measured inputs, never averages of per-run percentages.
func addCacheSample(r domain.Run, read, write, input *int64, reads, writes *int) {
	if r.TokensIn <= 0 {
		return
	}
	if r.CacheReadTokens != nil && *r.CacheReadTokens >= 0 && *r.CacheReadTokens <= r.TokensIn {
		*read += *r.CacheReadTokens
		*input += r.TokensIn
		*reads++
	}
	if r.CacheWriteTokens != nil && *r.CacheWriteTokens >= 0 && *r.CacheWriteTokens <= r.TokensIn {
		*write += *r.CacheWriteTokens
		*writes++
	}
}

func uncertainUsage(basis string) bool {
	return !domain.UsageBasisKnown(basis)
}
