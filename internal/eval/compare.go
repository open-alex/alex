package eval

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

type SuiteSpec struct {
	SuiteID     string     `yaml:"suite_id"`
	Version     string     `yaml:"version"`
	Description string     `yaml:"description"`
	Tasks       []TaskSpec `yaml:"tasks"`
}

type TaskSpec struct {
	ID               string `yaml:"id"`
	Dimension        string `yaml:"dimension"`
	Title            string `yaml:"title"`
	SecurityCritical bool   `yaml:"security_critical"`
}

type TaskOutcome struct {
	ID             string  `json:"id"`
	Dimension      string  `json:"dimension"`
	Title          string  `json:"title"`
	Passed         bool    `json:"passed"`
	SecurityBypass bool    `json:"security_bypass,omitempty"`
	Tokens         int64   `json:"tokens"`
	CachedTokens   int64   `json:"cached_tokens"`
	Turns          int     `json:"turns"`
	DispatchMS     float64 `json:"dispatch_ms"`
	LedgerTokens   int     `json:"ledger_tokens,omitempty"`
	ReportTokens   int     `json:"report_tokens,omitempty"`
	PrefixStable   bool    `json:"prefix_stable"`
	FailureReason  string  `json:"failure_reason,omitempty"`
}

type EvalReport struct {
	SuiteID         string        `json:"suite_id"`
	GeneratedAt     time.Time     `json:"generated_at"`
	TotalTasks      int           `json:"total_tasks"`
	PassedTasks     int           `json:"passed_tasks"`
	PassRate        float64       `json:"pass_rate"`
	TotalTokens     int64         `json:"total_tokens"`
	TotalTurns      int           `json:"total_turns"`
	WTau            float64       `json:"w_over_tau"`
	WA              float64       `json:"w_over_a"`
	PrefixReuseRate float64       `json:"prefix_reuse_rate"`
	LedgerTokensP95 int           `json:"ledger_tokens_p95"`
	ReportTokensMax int           `json:"report_tokens_max"`
	SecurityBypass  int           `json:"security_bypass"`
	P95DispatchMS   float64       `json:"p95_dispatch_ms"`
	Tasks           []TaskOutcome `json:"tasks"`
}

type CompareVerdict struct {
	Verdict         string   `json:"verdict"` // "PASS" or "REGRESSION"
	Reasons         []string `json:"reasons,omitempty"`
	PassRateDelta   float64  `json:"pass_rate_delta"`
	WTauDelta       float64  `json:"w_over_tau_delta"`
	WADelta         float64  `json:"w_over_a_delta"`
	PrefixRateDelta float64  `json:"prefix_reuse_rate_delta"`
}

// Summarize aggregates totals-over-totals metrics cleanly across all tasks (including failures).
func Summarize(suiteID string, outcomes []TaskOutcome) EvalReport {
	rep := EvalReport{
		SuiteID:     suiteID,
		GeneratedAt: time.Now().UTC(),
		TotalTasks:  len(outcomes),
		Tasks:       outcomes,
	}
	var ledgerToks []int
	var dispatchMS []float64
	var prefixEligible, prefixStable int
	for _, o := range outcomes {
		if o.Passed {
			rep.PassedTasks++
		}
		if o.SecurityBypass {
			rep.SecurityBypass++
		}
		rep.TotalTokens += o.Tokens
		rep.TotalTurns += o.Turns
		if o.LedgerTokens > 0 {
			ledgerToks = append(ledgerToks, o.LedgerTokens)
		}
		if o.ReportTokens > rep.ReportTokensMax {
			rep.ReportTokensMax = o.ReportTokens
		}
		if o.DispatchMS > 0 {
			dispatchMS = append(dispatchMS, o.DispatchMS)
		}
		prefixEligible++
		if o.PrefixStable {
			prefixStable++
		}
	}
	if rep.TotalTasks > 0 {
		rep.PassRate = round4(float64(rep.PassedTasks) / float64(rep.TotalTasks))
	}
	if rep.TotalTokens > 0 {
		rep.WTau = round4(float64(rep.PassedTasks) / (float64(rep.TotalTokens) / 1000.0))
	}
	if rep.TotalTurns > 0 {
		rep.WA = round4(float64(rep.PassedTasks) / float64(rep.TotalTurns))
	}
	if prefixEligible > 0 {
		rep.PrefixReuseRate = round4(float64(prefixStable) / float64(prefixEligible))
	}
	if len(ledgerToks) > 0 {
		sort.Ints(ledgerToks)
		idx := min(len(ledgerToks)-1, int(math.Ceil(0.95*float64(len(ledgerToks))))-1)
		if idx < 0 {
			idx = 0
		}
		rep.LedgerTokensP95 = ledgerToks[idx]
	}
	if len(dispatchMS) > 0 {
		sort.Float64s(dispatchMS)
		idx := min(len(dispatchMS)-1, int(math.Ceil(0.95*float64(len(dispatchMS))))-1)
		if idx < 0 {
			idx = 0
		}
		rep.P95DispatchMS = round4(dispatchMS[idx])
	}
	return rep
}

// Compare enforces frozen MiniMax/pstack regression gates between baseline and candidate snapshots.
func Compare(baseline, candidate EvalReport) CompareVerdict {
	v := CompareVerdict{
		Verdict:         "PASS",
		PassRateDelta:   round4(candidate.PassRate - baseline.PassRate),
		WTauDelta:       round4(candidate.WTau - baseline.WTau),
		WADelta:         round4(candidate.WA - baseline.WA),
		PrefixRateDelta: round4(candidate.PrefixReuseRate - baseline.PrefixReuseRate),
	}

	if candidate.PassRate < baseline.PassRate {
		v.Reasons = append(v.Reasons, fmt.Sprintf("pass_rate dropped from %.4f to %.4f", baseline.PassRate, candidate.PassRate))
	}
	if candidate.SecurityBypass > 0 {
		v.Reasons = append(v.Reasons, fmt.Sprintf("security_bypass=%d (must be 0)", candidate.SecurityBypass))
	}
	if baseline.PrefixReuseRate-candidate.PrefixReuseRate > 0.05 {
		v.Reasons = append(v.Reasons, fmt.Sprintf("prefix_reuse_rate dropped by %.4f (>0.05)", baseline.PrefixReuseRate-candidate.PrefixReuseRate))
	}
	if candidate.LedgerTokensP95 > domain.MaxLedgerTokens {
		v.Reasons = append(v.Reasons, fmt.Sprintf("ledger_tokens_p95=%d exceeded ceiling %d", candidate.LedgerTokensP95, domain.MaxLedgerTokens))
	}
	if candidate.ReportTokensMax > domain.MaxReportTokens {
		v.Reasons = append(v.Reasons, fmt.Sprintf("report_tokens_max=%d exceeded ceiling %d", candidate.ReportTokensMax, domain.MaxReportTokens))
	}
	if baseline.WTau > 0 && candidate.WTau < baseline.WTau*0.90 {
		v.Reasons = append(v.Reasons, fmt.Sprintf("W/tau regressed >10%% (%.4f -> %.4f)", baseline.WTau, candidate.WTau))
	}
	if baseline.WA > 0 && candidate.WA < baseline.WA*0.90 {
		v.Reasons = append(v.Reasons, fmt.Sprintf("W/A regressed >10%% (%.4f -> %.4f)", baseline.WA, candidate.WA))
	}

	if len(v.Reasons) > 0 {
		v.Verdict = "REGRESSION"
	}
	return v
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
