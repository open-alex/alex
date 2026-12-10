package sqlite

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) UpsertNode(ctx context.Context, scope domain.AuthScope, n domain.Node) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if n.State == "" {
		n.State = domain.NodeStateOffline
	}
	if n.SharedScope == "" {
		n.SharedScope = domain.SharedScopePersonal
	}
	labelsJSON, err := marshalJSONString(n.Labels)
	if err != nil {
		return err
	}
	harnessesJSON, err := marshalJSONString(n.HarnessInstances)
	if err != nil {
		return err
	}
	descriptorsJSON, err := marshalJSONString(n.HarnessDescriptors)
	if err != nil {
		return err
	}
	cachedRepos := dedupSortedStrings(n.CachedRepoKeys)
	cachedReposJSON, err := marshalJSONString(cachedRepos)
	if err != nil {
		return err
	}
	caps := dedupSortedStrings(n.Capabilities)
	capsJSON, err := marshalJSONString(caps)
	if err != nil {
		return err
	}
	now := time.Now().UTC().UnixNano()
	row := nodeRow{
		ID:                     n.ID,
		TenantID:               scope.TenantID,
		OwnerUserID:            scope.UserID,
		SharedScope:            string(n.SharedScope),
		Name:                   n.Name,
		State:                  string(n.State),
		LabelsJSON:             labelsJSON,
		HarnessInstancesJSON:   harnessesJSON,
		HarnessDescriptorsJSON: descriptorsJSON,
		CachedRepoKeysJSON:     cachedReposJSON,
		CapacitySlots:          n.CapacitySlots,
		ActiveSlots:            n.ActiveSlots,
		CPUUsage:               n.CPUUsage,
		MemFreeBytes:           n.MemFreeBytes,
		MemTotalBytes:          n.MemTotalBytes,
		DiskFreeBytes:          n.DiskFreeBytes,
		DiskTotalBytes:         n.DiskTotalBytes,
		Hostname:               n.Hostname,
		OSVersion:              n.OSVersion,
		Arch:                   n.Arch,
		CPUCores:               n.CPUCores,
		NodeVersion:            n.NodeVersion,
		NodeCommit:             n.NodeCommit,
		CapabilitiesJSON:       capsJSON,
		ProtocolVersion:        n.ProtocolVersion,
		LastHeartbeatAt:        int64PtrFromTime(n.LastHeartbeatAt),
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	// Guard against cross-tenant PK hijack: only update existing row if tenant_id matches.
	res := b.w.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "nodes.tenant_id = excluded.tenant_id"},
			},
		},
		DoUpdates: clause.AssignmentColumns([]string{
			"name", "labels_json", "harness_instances_json", "harness_descriptors_json", "cached_repo_keys_json", "capacity_slots", "active_slots",
			"cpu_usage", "mem_free_bytes", "mem_total_bytes", "disk_free_bytes", "disk_total_bytes",
			"hostname", "os_version", "arch", "cpu_cores", "node_version", "node_commit", "capabilities_json",
			"protocol_version", "last_heartbeat_at", "updated_at",
		}),
	}).Create(&row)
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("node(%s) belongs to another tenant: %w", n.ID, domain.ErrForbidden)
	}
	return nil
}

func (b *repoBundle) GetNode(ctx context.Context, scope domain.AuthScope, id string) (domain.Node, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Node{}, err
	}
	var row nodeRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND id = ?", scope.TenantID, id).First(&row).Error; err != nil {
		return domain.Node{}, b.store.classifyErr(err)
	}
	return mapNode(row)
}

func (b *repoBundle) ListNodes(ctx context.Context, scope domain.AuthScope) ([]domain.Node, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []nodeRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ?", scope.TenantID).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Node, 0, len(rows))
	for _, row := range rows {
		n, err := mapNode(row)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func (b *repoBundle) DeleteNode(ctx context.Context, scope domain.AuthScope, id string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("node id required: %w", domain.ErrInvalidInput)
	}
	return b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row nodeRow
		if err := tx.Where("tenant_id = ? AND id = ?", scope.TenantID, id).First(&row).Error; err != nil {
			return b.store.classifyErr(err)
		}
		if row.State == string(domain.NodeStateOnline) {
			return fmt.Errorf("node(%s) is still online; revoke or disconnect before deleting: %w", id, domain.ErrConflict)
		}
		var activeRuns int64
		if err := tx.Model(&runRow{}).
			Where("tenant_id = ? AND node_id = ? AND state IN ?", scope.TenantID, id, []string{
				string(domain.RunStateQueued),
				string(domain.RunStateDispatching),
				string(domain.RunStateRunning),
				string(domain.RunStateAwaitingApproval),
				string(domain.RunStateCancelling),
			}).Count(&activeRuns).Error; err != nil {
			return b.store.classifyErr(err)
		}
		if activeRuns > 0 {
			return fmt.Errorf("node(%s) still has %d active runs: %w", id, activeRuns, domain.ErrConflict)
		}
		for _, del := range []struct {
			table string
			col   string
		}{
			{"repo_node_bindings", "node_id"},
			{"project_node_bindings", "node_id"},
			{"space_node_bindings", "node_id"},
			{"harness_health", "node_id"},
			{"node_credentials", "node_id"},
			{"nodes", "id"},
		} {
			if err := tx.Table(del.table).Where("tenant_id = ? AND "+del.col+" = ?", scope.TenantID, id).Delete(nil).Error; err != nil {
				return b.store.classifyErr(err)
			}
		}
		b.metrics.NodeOnline.WithLabelValues(id).Set(0)
		b.metrics.NodeSlotsUsed.WithLabelValues(id).Set(0)
		return nil
	})
}

func (b *repoBundle) TransitionNodeState(ctx context.Context, scope domain.AuthScope, id string, from, to domain.NodeState, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if err := domain.TransitionNode(from, to); err != nil {
		b.metrics.FSMConflicts.WithLabelValues("node").Inc()
		b.metrics.FSMTransitions.WithLabelValues("node", string(from), string(to), "invalid").Inc()
		return err
	}
	res := b.w.WithContext(ctx).Model(&nodeRow{}).
		Where("tenant_id = ? AND id = ? AND state = ?", scope.TenantID, id, string(from)).
		Updates(map[string]any{
			"state":      string(to),
			"updated_at": updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		b.metrics.FSMConflicts.WithLabelValues("node").Inc()
		return fmt.Errorf("node(%s) state mismatch for %s->%s: %w", id, from, to, domain.ErrConflict)
	}
	if to == domain.NodeStateOnline {
		b.metrics.NodeOnline.WithLabelValues(id).Set(1)
	} else {
		b.metrics.NodeOnline.WithLabelValues(id).Set(0)
	}
	b.metrics.FSMTransitions.WithLabelValues("node", string(from), string(to), "ok").Inc()
	return nil
}

func (b *repoBundle) UpdateNodeVitals(ctx context.Context, scope domain.AuthScope, id string, activeSlots int, cpu float64, memFree, diskFree int64, hb time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	ns := hb.UTC().UnixNano()
	res := b.w.WithContext(ctx).Model(&nodeRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(map[string]any{
			"active_slots":      activeSlots,
			"cpu_usage":         cpu,
			"mem_free_bytes":    memFree,
			"disk_free_bytes":   diskFree,
			"last_heartbeat_at": ns,
			"updated_at":        ns,
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	b.metrics.NodeSlotsUsed.WithLabelValues(id).Set(float64(activeSlots))
	return nil
}

func (b *repoBundle) UpdateNodeCapacitySlots(ctx context.Context, scope domain.AuthScope, id string, capacitySlots int, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if capacitySlots < domain.DefaultMinCapacitySlots || capacitySlots > domain.MaxAllowedCapacitySlots {
		return fmt.Errorf("capacity_slots %d out of range [%d,%d]: %w",
			capacitySlots, domain.DefaultMinCapacitySlots, domain.MaxAllowedCapacitySlots, domain.ErrInvalidInput)
	}
	ns := updatedAt.UTC().UnixNano()
	if updatedAt.IsZero() {
		ns = time.Now().UTC().UnixNano()
	}
	res := b.w.WithContext(ctx).Model(&nodeRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(map[string]any{
			"capacity_slots": capacitySlots,
			"updated_at":     ns,
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	b.metrics.NodeSlotsCapacity.WithLabelValues(id).Set(float64(capacitySlots))
	return nil
}

func (b *repoBundle) UpdateNodeCapacityTotals(ctx context.Context, scope domain.AuthScope, id string, cpuCores int, memTotal, diskTotal int64, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	updates := map[string]any{}
	if cpuCores > 0 {
		updates["cpu_cores"] = cpuCores
	}
	if memTotal > 0 {
		updates["mem_total_bytes"] = memTotal
	}
	if diskTotal > 0 {
		updates["disk_total_bytes"] = diskTotal
	}
	if len(updates) == 0 {
		return nil
	}
	ns := updatedAt.UTC().UnixNano()
	if updatedAt.IsZero() {
		ns = time.Now().UTC().UnixNano()
	}
	updates["updated_at"] = ns
	res := b.w.WithContext(ctx).Model(&nodeRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(updates)
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) UpdateNodeCachedRepos(ctx context.Context, scope domain.AuthScope, id string, cachedRepoKeys []string, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	raw, err := marshalJSONString(dedupSortedStrings(cachedRepoKeys))
	if err != nil {
		return err
	}
	ns := updatedAt.UTC().UnixNano()
	if updatedAt.IsZero() {
		ns = time.Now().UTC().UnixNano()
	}
	res := b.w.WithContext(ctx).Model(&nodeRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(map[string]any{
			"cached_repo_keys_json": raw,
			"updated_at":            ns,
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) UpsertHarnessHealth(ctx context.Context, scope domain.AuthScope, h domain.HarnessHealth) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if h.State == "" {
		h.State = domain.CircuitStateHealthy
	}
	updatedAt := h.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	// Enforce Harness Circuit Breaker FSM (`domain.TransitionCircuit`) on every state change.
	var existing harnessHealthRow
	findErr := b.w.WithContext(ctx).
		Where("tenant_id = ? AND node_id = ? AND harness_instance_id = ?", scope.TenantID, h.NodeID, h.HarnessInstanceID).
		First(&existing).Error
	if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
		return b.store.classifyErr(findErr)
	}
	if findErr == nil {
		from := domain.CircuitState(existing.State)
		if from != h.State {
			if err := domain.TransitionCircuit(from, h.State); err != nil {
				b.metrics.FSMConflicts.WithLabelValues("harness_circuit").Inc()
				b.metrics.FSMTransitions.WithLabelValues("harness_circuit", string(from), string(h.State), "invalid").Inc()
				return err
			}
			b.metrics.FSMTransitions.WithLabelValues("harness_circuit", string(from), string(h.State), "ok").Inc()
		}
		res := b.w.WithContext(ctx).Model(&harnessHealthRow{}).
			Where("tenant_id = ? AND node_id = ? AND harness_instance_id = ? AND state = ?",
				scope.TenantID, h.NodeID, h.HarnessInstanceID, existing.State).
			Updates(map[string]any{
				"quota_pool":     h.QuotaPool,
				"state":          string(h.State),
				"cooldown_until": int64PtrFromTime(h.CooldownUntil),
				"last_reason":    h.LastReason,
				"updated_at":     updatedAt.UTC().UnixNano(),
			})
		if res.Error != nil {
			return b.store.classifyErr(res.Error)
		}
		if res.RowsAffected == 0 {
			b.metrics.FSMConflicts.WithLabelValues("harness_circuit").Inc()
			return fmt.Errorf("harness_circuit(%s/%s) concurrent state change: %w", h.NodeID, h.HarnessInstanceID, domain.ErrConflict)
		}
		return nil
	}

	// New row: validate initial state against healthy baseline if non-healthy.
	if h.State != domain.CircuitStateHealthy {
		if err := domain.TransitionCircuit(domain.CircuitStateHealthy, h.State); err != nil {
			b.metrics.FSMConflicts.WithLabelValues("harness_circuit").Inc()
			b.metrics.FSMTransitions.WithLabelValues("harness_circuit", string(domain.CircuitStateHealthy), string(h.State), "invalid").Inc()
			return err
		}
		b.metrics.FSMTransitions.WithLabelValues("harness_circuit", string(domain.CircuitStateHealthy), string(h.State), "ok").Inc()
	}
	row := harnessHealthRow{
		TenantID:          scope.TenantID,
		NodeID:            h.NodeID,
		HarnessInstanceID: h.HarnessInstanceID,
		QuotaPool:         h.QuotaPool,
		State:             string(h.State),
		CooldownUntil:     int64PtrFromTime(h.CooldownUntil),
		LastReason:        h.LastReason,
		UpdatedAt:         updatedAt.UTC().UnixNano(),
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&row).Error)
}

func (b *repoBundle) ListHarnessHealth(ctx context.Context, scope domain.AuthScope) ([]domain.HarnessHealth, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []harnessHealthRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ?", scope.TenantID).
		Order("node_id ASC, harness_instance_id ASC").Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.HarnessHealth, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.HarnessHealth{
			TenantID:          row.TenantID,
			NodeID:            row.NodeID,
			HarnessInstanceID: row.HarnessInstanceID,
			QuotaPool:         row.QuotaPool,
			State:             domain.CircuitState(row.State),
			CooldownUntil:     timePtrFromInt64Ptr(row.CooldownUntil),
			LastReason:        row.LastReason,
			UpdatedAt:         time.Unix(0, row.UpdatedAt).UTC(),
		})
	}
	return out, nil
}

func mapNode(row nodeRow) (domain.Node, error) {
	labels := map[string]string{}
	if err := unmarshalJSONString(row.LabelsJSON, &labels); err != nil {
		return domain.Node{}, err
	}
	var harnesses []string
	if err := unmarshalJSONString(row.HarnessInstancesJSON, &harnesses); err != nil {
		return domain.Node{}, err
	}
	var descriptors []domain.HarnessDescriptor
	if row.HarnessDescriptorsJSON != "" {
		if err := unmarshalJSONString(row.HarnessDescriptorsJSON, &descriptors); err != nil {
			return domain.Node{}, err
		}
	}
	var cachedRepos []string
	if row.CachedRepoKeysJSON != "" {
		if err := unmarshalJSONString(row.CachedRepoKeysJSON, &cachedRepos); err != nil {
			return domain.Node{}, err
		}
	}
	var caps []string
	if row.CapabilitiesJSON != "" {
		if err := unmarshalJSONString(row.CapabilitiesJSON, &caps); err != nil {
			return domain.Node{}, err
		}
	}
	return domain.Node{
		ID:                 row.ID,
		TenantID:           row.TenantID,
		OwnerUserID:        row.OwnerUserID,
		SharedScope:        domain.SharedScope(row.SharedScope),
		Name:               row.Name,
		State:              domain.NodeState(row.State),
		Labels:             labels,
		HarnessInstances:   harnesses,
		HarnessDescriptors: descriptors,
		CachedRepoKeys:     cachedRepos,
		CapacitySlots:      row.CapacitySlots,
		ActiveSlots:        row.ActiveSlots,
		CPUUsage:           row.CPUUsage,
		MemFreeBytes:       row.MemFreeBytes,
		MemTotalBytes:      row.MemTotalBytes,
		DiskFreeBytes:      row.DiskFreeBytes,
		DiskTotalBytes:     row.DiskTotalBytes,
		Hostname:           row.Hostname,
		OSVersion:          row.OSVersion,
		Arch:               row.Arch,
		CPUCores:           row.CPUCores,
		NodeVersion:        row.NodeVersion,
		NodeCommit:         row.NodeCommit,
		Capabilities:       caps,
		ProtocolVersion:    row.ProtocolVersion,
		LastHeartbeatAt:    timePtrFromInt64Ptr(row.LastHeartbeatAt),
		CreatedAt:          time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:          time.Unix(0, row.UpdatedAt).UTC(),
	}, nil
}
