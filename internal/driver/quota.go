package driver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const (
	quotaProbeTimeout     = 12 * time.Second
	codexSessionScanBytes = 2 << 20 // 2 MiB max read from latest session file
)

// ProbeHarnessQuotas collects safe, authorized subscription quota snapshots for each configured
// harness profile on this Node. It never calls unofficial vendor HTTP endpoints:
//   - agy: runs official `agy usage --json`
//   - codex: inspects the newest local Codex session JSONL for recorded `rate_limits`
//   - claude-code / others: reports explicit "unavailable" status (tracked via HarnessHealth cooldowns)
func ProbeHarnessQuotas(ctx context.Context, profiles []InstanceProfile) []domain.HarnessQuotaSnapshot {
	out := make([]domain.HarnessQuotaSnapshot, 0, len(profiles))
	for _, p := range profiles {
		if p.Kind == "mock" {
			continue
		}
		out = append(out, ProbeHarnessQuota(ctx, p))
	}
	return out
}

// ProbeHarnessQuota samples subscription quota for a single Harness instance profile.
func ProbeHarnessQuota(ctx context.Context, p InstanceProfile) domain.HarnessQuotaSnapshot {
	now := time.Now().UTC()
	base := domain.HarnessQuotaSnapshot{
		HarnessInstanceID: p.ID,
		Kind:              p.Kind,
		FetchedAt:         now,
	}
	switch p.Kind {
	case "agy":
		return probeAGYQuota(ctx, p, base)
	case "codex":
		return probeCodexLocalQuota(p, base)
	case "claude-code":
		base.Status = "unavailable"
		base.ErrorMessage = "Claude CLI 未暴露公开账号额度窗口接口（已由 HarnessHealth 熔断器实时监控冷却）"
		return base
	default:
		base.Status = "unavailable"
		base.ErrorMessage = "当前 Harness 未提供订阅配额查询"
		return base
	}
}

func probeAGYQuota(ctx context.Context, p InstanceProfile, base domain.HarnessQuotaSnapshot) domain.HarnessQuotaSnapshot {
	bin := strings.TrimSpace(p.Binary)
	if bin == "" {
		bin = "agy"
	}
	probeCtx, cancel := context.WithTimeout(ctx, quotaProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, bin, "usage", "--json")
	cmd.Env = mergeEnv(os.Environ(), p.Env)
	out, err := cmd.Output()
	if err != nil {
		base.Status = "error"
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			base.ErrorMessage = truncateQuotaErr(string(exitErr.Stderr))
		} else {
			base.ErrorMessage = truncateQuotaErr(err.Error())
		}
		return base
	}
	snap, parseErr := ParseAGYUsageJSON(out, base)
	if parseErr != nil {
		base.Status = "error"
		base.ErrorMessage = truncateQuotaErr(parseErr.Error())
		return base
	}
	return snap
}

type agyUsageResponse struct {
	Status  string `json:"status"`
	Command struct {
		Name string `json:"name"`
		Data struct {
			Groups []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				Buckets     []struct {
					ID                string  `json:"id"`
					Name              string  `json:"name"`
					Description       string  `json:"description"`
					Window            string  `json:"window"`
					RemainingFraction float64 `json:"remaining_fraction"`
					ResetTime         string  `json:"reset_time"`
				} `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

// ParseAGYUsageJSON decodes the official `agy usage --json` output into a HarnessQuotaSnapshot.
func ParseAGYUsageJSON(raw []byte, base domain.HarnessQuotaSnapshot) (domain.HarnessQuotaSnapshot, error) {
	var parsed agyUsageResponse
	if err := json.Unmarshal(bytes.TrimSpace(raw), &parsed); err != nil {
		return base, err
	}
	groups := make([]domain.QuotaGroup, 0, len(parsed.Command.Data.Groups))
	for _, g := range parsed.Command.Data.Groups {
		buckets := make([]domain.QuotaBucket, 0, len(g.Buckets))
		for _, b := range g.Buckets {
			rem := clampFloat(b.RemainingFraction, 0, 1)
			used := math.Round((1.0-rem)*1000) / 10
			buckets = append(buckets, domain.QuotaBucket{
				ID:                b.ID,
				Name:              b.Name,
				Window:            b.Window,
				RemainingFraction: rem,
				UsedPercent:       clampFloat(used, 0, 100),
				ResetTime:         strings.TrimSpace(b.ResetTime),
				Description:       strings.TrimSpace(b.Description),
			})
		}
		groups = append(groups, domain.QuotaGroup{
			Name:        strings.TrimSpace(g.Name),
			Description: strings.TrimSpace(g.Description),
			Buckets:     buckets,
		})
	}
	if len(groups) == 0 {
		base.Status = "unavailable"
		base.ErrorMessage = "agy usage 未返回配额分组"
		return base, nil
	}
	base.Status = "ok"
	base.Groups = groups
	return base, nil
}

func probeCodexLocalQuota(p InstanceProfile, base domain.HarnessQuotaSnapshot) domain.HarnessQuotaSnapshot {
	codexHome := strings.TrimSpace(p.Env["CODEX_HOME"])
	if codexHome == "" {
		codexHome = strings.TrimSpace(os.Getenv("CODEX_HOME"))
	}
	if codexHome == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			base.Status = "unavailable"
			base.ErrorMessage = "未找到本地 Codex 目录"
			return base
		}
		codexHome = filepath.Join(home, ".codex")
	}
	return ParseCodexSessionsQuotaDir(filepath.Join(codexHome, "sessions"), base)
}

type codexSessionRateLimitWindow struct {
	UsedPercent   *float64 `json:"used_percent"`
	WindowMinutes int      `json:"window_minutes"`
	ResetsAt      *int64   `json:"resets_at"`
}

type codexSessionLine struct {
	Type    string `json:"type"`
	Payload struct {
		Type       string `json:"type"`
		RateLimits *struct {
			LimitID   string                       `json:"limit_id"`
			LimitName string                       `json:"limit_name"`
			PlanType  string                       `json:"plan_type"`
			Primary   *codexSessionRateLimitWindow `json:"primary"`
			Secondary *codexSessionRateLimitWindow `json:"secondary"`
		} `json:"rate_limits"`
	} `json:"payload"`
}

// ParseCodexSessionsQuotaDir reads the newest Codex session JSONL inside sessionsDir
// (confined via os.OpenRoot) and extracts the latest non-empty rate_limits snapshot.
func ParseCodexSessionsQuotaDir(sessionsDir string, base domain.HarnessQuotaSnapshot) domain.HarnessQuotaSnapshot {
	root, err := os.OpenRoot(sessionsDir)
	if err != nil {
		base.Status = "unavailable"
		base.ErrorMessage = "尚无本地 Codex 会话记录"
		return base
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil {
			base.ErrorMessage = truncateQuotaErr(closeErr.Error())
		}
	}()

	type cand struct {
		rel   string
		mtime time.Time
	}
	var cands []cand
	if walkErr := fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(rel, ".jsonl") {
			return nil
		}
		if info, statErr := d.Info(); statErr == nil {
			cands = append(cands, cand{rel: rel, mtime: info.ModTime()})
		}
		return nil
	}); walkErr != nil {
		base.Status = "unavailable"
		base.ErrorMessage = truncateQuotaErr(walkErr.Error())
		return base
	}
	if len(cands) == 0 {
		base.Status = "unavailable"
		base.ErrorMessage = "尚无本地 Codex 会话记录"
		return base
	}
	slices.SortFunc(cands, func(a, b cand) int {
		if a.mtime.After(b.mtime) {
			return -1
		}
		if a.mtime.Before(b.mtime) {
			return 1
		}
		return 0
	})

	limit := min(len(cands), 5)
	for i := range limit {
		f, openErr := root.Open(cands[i].rel)
		if openErr != nil {
			continue
		}
		snap, found := parseCodexSessionRateLimits(f, base)
		if closeErr := f.Close(); closeErr != nil && !found {
			base.ErrorMessage = truncateQuotaErr(closeErr.Error())
		}
		if found {
			return snap
		}
	}
	base.Status = "unavailable"
	base.ErrorMessage = "当前 Codex Provider 未上报订阅额度窗口"
	return base
}

func parseCodexSessionRateLimits(r io.Reader, base domain.HarnessQuotaSnapshot) (domain.HarnessQuotaSnapshot, bool) {
	sc := bufio.NewScanner(io.LimitReader(r, codexSessionScanBytes))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var latest *codexSessionLine
	for sc.Scan() {
		line := sc.Bytes()
		if !bytes.Contains(line, []byte(`"rate_limits"`)) {
			continue
		}
		var parsed codexSessionLine
		if err := json.Unmarshal(line, &parsed); err != nil {
			continue
		}
		if parsed.Payload.RateLimits != nil &&
			(parsed.Payload.RateLimits.Primary != nil || parsed.Payload.RateLimits.Secondary != nil) {
			cp := parsed
			latest = &cp
		}
	}
	if latest == nil || latest.Payload.RateLimits == nil {
		return base, false
	}
	rl := latest.Payload.RateLimits
	buckets := make([]domain.QuotaBucket, 0, 2)
	addWin := func(id, fallbackName, win string, w *codexSessionRateLimitWindow) {
		if w == nil || w.UsedPercent == nil {
			return
		}
		used := clampFloat(*w.UsedPercent, 0, 100)
		rem := clampFloat(1.0-used/100.0, 0, 1)
		resetStr := ""
		if w.ResetsAt != nil && *w.ResetsAt > 0 {
			resetStr = time.Unix(*w.ResetsAt, 0).UTC().Format(time.RFC3339)
		}
		name := fallbackName
		if w.WindowMinutes > 0 {
			if w.WindowMinutes >= 1440 {
				name = fallbackName
			}
		}
		buckets = append(buckets, domain.QuotaBucket{
			ID:                id,
			Name:              name,
			Window:            win,
			RemainingFraction: rem,
			UsedPercent:       used,
			ResetTime:         resetStr,
		})
	}
	addWin("codex-primary", "Primary Window", "5h", rl.Primary)
	addWin("codex-secondary", "Weekly Window", "weekly", rl.Secondary)
	if len(buckets) == 0 {
		return base, false
	}
	groupName := strings.TrimSpace(rl.LimitName)
	if groupName == "" {
		groupName = "Codex"
	}
	base.Status = "ok"
	base.PlanType = strings.TrimSpace(rl.PlanType)
	base.Groups = []domain.QuotaGroup{{Name: groupName, Buckets: buckets}}
	return base, true
}

func clampFloat(v, lo, hi float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func truncateQuotaErr(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}
