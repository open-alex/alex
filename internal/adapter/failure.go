package adapter

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A broken turn is sorted by the codes in the executor's report, never by its
// wording: "Could not read authors.txt" is no expired login. A code that is not
// listed here is a plain failure, told in the executor's own words and with the
// code. The codes are from the published types named below. No real report of a
// used up quota has been captured so far.

func statusClass(status int64) domain.ErrorClass {
	switch {
	case status == 429:
		return domain.ErrRateLimit
	case status == 401:
		return domain.ErrAuthInvalid
	case status == 413:
		return domain.ErrTooLarge
	case status >= 500 && status < 600: // 529 is "overloaded"
		return domain.ErrAPI5xx
	}
	return domain.ErrProtocol
}

// withCode keeps an unknown code in the record, or nobody could look it up.
func withCode(class domain.ErrorClass, message string, code ...string) string {
	if known := strings.TrimSpace(strings.Join(code, " ")); class == domain.ErrProtocol && known != "" {
		message = strings.TrimSpace(message + " (" + known + ")")
	}
	return message
}

// claudeTrouble is what Claude Code says about its own state during a turn.
// Types: SDKAssistantMessageError, SDKRateLimitInfo, SDKModelRefusalNoFallbackMessage
// and SDKResultMessage of @anthropic-ai/claude-agent-sdk 0.3.354 (CLI 2.1.354).
type claudeTrouble struct {
	code     string // of the latest answer, empty when that one was fine
	refused  bool
	usedUp   bool
	resetsAt int64  // the CLI describes resetsAt as "unix epoch seconds"
	only     string // the models that limit is for, if not for all
}

func (t *claudeTrouble) hear(raw map[string]any) {
	switch raw["type"] {
	case "assistant":
		// A subagent's trouble is for the main conversation to deal with.
		if raw["parent_tool_use_id"] == nil {
			t.code, _ = raw["error"].(string)
		}
	case "system":
		t.refused = t.refused || raw["subtype"] == "model_refusal_no_fallback"
	case "rate_limit_event":
		info, _ := raw["rate_limit_info"].(map[string]any)
		t.usedUp, t.resetsAt, t.only = info["status"] == "rejected", int64FromAny(info["resetsAt"]), claudeQuota(info).For
	}
}

// claudeQuota is one window as the CLI reports it, which it mostly does when little
// is left. "utilization" goes from 0 to 1 and is not always there.
func claudeQuota(info map[string]any) protocol.QuotaWindow {
	w := protocol.QuotaWindow{ResetsAt: int64FromAny(info["resetsAt"])}
	switch w.Name, _ = info["rateLimitType"].(string); w.Name {
	case "five_hour":
		w.Minutes = 5 * 60
	case "seven_day", "seven_day_overage_included":
		w.Minutes = 7 * 24 * 60
	case "seven_day_opus":
		w.Minutes, w.For = 7*24*60, "Opus"
	case "seven_day_sonnet":
		w.Minutes, w.For = 7*24*60, "Sonnet"
	}
	if used, ok := info["utilization"].(float64); ok {
		w.Used = &used
	}
	if info["status"] == "rejected" {
		all := 1.0
		w.Used = &all
	}
	return w
}

func (t *claudeTrouble) class(status int64) domain.ErrorClass {
	switch t.code {
	case "rate_limit":
		if t.usedUp {
			return domain.ErrQuotaExhaust
		}
		return domain.ErrRateLimit
	case "billing_error":
		return domain.ErrNoCredit
	case "authentication_failed", "oauth_org_not_allowed", "cloud_credential_error":
		return domain.ErrAuthInvalid
	case "model_not_found":
		return domain.ErrModel
	case "server_error", "overloaded":
		return domain.ErrAPI5xx
	}
	if t.refused {
		return domain.ErrPolicyBlocked
	}
	return statusClass(status)
}

// ended reads the result that closes a failed turn.
func (t *claudeTrouble) ended(result map[string]any, said string) (class domain.ErrorClass, message string, resetsAt int64) {
	status := int64FromAny(result["api_error_status"])
	class = t.class(status)
	if list, _ := result["errors"].([]any); len(list) > 0 {
		var lines []string
		for _, e := range list {
			lines = append(lines, fmt.Sprint(e))
		}
		said = strings.Join(lines, "\n")
	}
	var http string
	if status != 0 {
		http = fmt.Sprint(status)
	}
	why, _ := result["startup_failure_reason"].(string)
	if class == domain.ErrQuotaExhaust && t.usedUp {
		resetsAt = t.resetsAt
	}
	return class, withCode(class, said, t.code, http, why), resetsAt
}

// codexFailure sorts a TurnError of the app-server protocol. Types: TurnError and
// CodexErrorInfo as written by "codex app-server generate-ts" of codex-cli 0.179.0.
func codexFailure(e map[string]any) (class domain.ErrorClass, message string) {
	message, _ = e["message"].(string)
	class = domain.ErrProtocol
	var code, http string
	switch info := e["codexErrorInfo"].(type) {
	case string:
		code = info
	case map[string]any:
		for name, detail := range info {
			code = name
			if d, _ := detail.(map[string]any); int64FromAny(d["httpStatusCode"]) != 0 {
				class, http = statusClass(int64FromAny(d["httpStatusCode"])), fmt.Sprint(int64FromAny(d["httpStatusCode"]))
			}
		}
	}
	switch code {
	case "usageLimitExceeded", "apiKeySpendLimitExceeded", "projectSpendLimitExceeded", "organizationSpendLimitExceeded", "gatewaySpendLimitExceeded":
		class = domain.ErrQuotaExhaust
	case "rateLimitExceeded":
		class = domain.ErrRateLimit
	case "unauthorized":
		class = domain.ErrAuthInvalid
	case "modelNotFound":
		class = domain.ErrModel
	case "serverOverloaded", "internalServerError", "policyCapacityUnavailable":
		class = domain.ErrAPI5xx
	case "httpConnectionFailed", "responseStreamConnectionFailed", "responseStreamDisconnected", "responseTooManyFailedAttempts":
		if http == "" { // there was no answer at all
			class = domain.ErrUnreachable
		}
	case "cyberPolicy", "bioPolicy", "misalignmentPolicyViolation":
		class = domain.ErrPolicyBlocked
	}
	return class, withCode(class, message, code, http)
}

// codexQuotas is what Codex has said of the limits of its account in one connection.
// It tells of one limit at a time and leaves out what did not change. The one called
// "codex" is for all models. Type: RateLimitSnapshot of codex-cli 0.180.0, resetsAt in
// seconds.
type codexQuotas map[string]*codexQuota

type codexQuota struct {
	only    string
	windows [2]*protocol.QuotaWindow
}

const codexForAll = "codex"

func (q codexQuotas) hear(limits map[string]any) {
	id, _ := limits["limitId"].(string)
	if id == "" { // older versions have only that one
		id = codexForAll
	}
	it := q[id]
	if it == nil {
		it = &codexQuota{}
		q[id] = it
	}
	if name, _ := limits["limitName"].(string); id != codexForAll {
		it.only = cmp.Or(name, it.only, id)
	}
	for i, name := range []string{"primary", "secondary"} {
		w, _ := limits[name].(map[string]any)
		if w == nil {
			continue
		}
		now := protocol.QuotaWindow{Name: id + "/" + name, Minutes: int64FromAny(w["windowDurationMins"]), For: it.only, ResetsAt: int64FromAny(w["resetsAt"])}
		if percent, ok := w["usedPercent"].(float64); ok {
			used := percent / 100
			now.Used = &used
		}
		it.windows[i] = &now
	}
}

func (q codexQuotas) all() (list []protocol.QuotaWindow) {
	for _, id := range slices.Sorted(maps.Keys(q)) {
		for _, w := range q[id].windows {
			if w != nil {
				list = append(list, *w)
			}
		}
	}
	return list
}

// resets tells when a used up window opens again, and the models it is for if some
// could go on. What is for all of them comes first, and of two windows the later one.
func (q codexQuotas) resets() (at int64, only string) {
	for _, id := range slices.SortedFunc(maps.Keys(q), func(a, b string) int { return cmp.Compare(q[a].only, q[b].only) }) {
		for _, w := range q[id].windows {
			if w != nil && w.Used != nil && *w.Used >= 1 {
				at = max(at, w.ResetsAt)
			}
		}
		if at != 0 {
			return at, q[id].only
		}
	}
	return 0, ""
}

// noAccountUntil is how a gateway that several accounts stand behind says that all of
// them are used up. The words are its own and always the same, and whichever executor
// asked it passes them on in its report. For the owner that is a used up quota.
var noAccountUntil = regexp.MustCompile(`no eligible upstream account is currently available; the earliest account is expected to be available at (\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d))`)

// AsUsedUp takes the report of a failed turn for a used up quota if that is what such a
// gateway says in it.
func AsUsedUp(ev protocol.AdapterEvent) protocol.AdapterEvent {
	said := ev.ErrorMessage
	if ev.Kind == "activity" {
		said = ev.Text
	}
	if m := noAccountUntil.FindStringSubmatch(said); m != nil && ev.ErrorClass != "" {
		if at, err := time.Parse(time.RFC3339, m[1]); err == nil {
			ev.ErrorClass, ev.ResetsAt, ev.ResetsFor = domain.ErrQuotaExhaust, at.Unix(), ""
		}
	}
	return ev
}

// Pi 1.5.2 has no field for the status, its errorMessage begins with it:
// "529 overloaded" (docs/json.md), "429: {…}" or "OpenAI API error (429): …"
// (formatProviderError in pi-ai). A number further on means nothing.
var leadingStatus = regexp.MustCompile(`^(?:HTTP |[^()\n]{1,60} \()?([45]\d\d)\b`)

func spokenStatus(text string) domain.ErrorClass {
	var status int64
	if m := leadingStatus.FindStringSubmatch(text); m != nil {
		_, _ = fmt.Sscan(m[1], &status)
	}
	return statusClass(status)
}

// The names of google.rpc.Code that say what to do next.
var googleCode = regexp.MustCompile(`\b(RESOURCE_EXHAUSTED|UNAUTHENTICATED|UNAVAILABLE)\b`)

func agyFailure(text string) domain.ErrorClass {
	if strings.Contains(text, "is not recognized as a known model") { // it has no code for that
		return domain.ErrModel
	}
	switch googleCode.FindString(text) {
	case "RESOURCE_EXHAUSTED":
		return domain.ErrRateLimit
	case "UNAUTHENTICATED":
		return domain.ErrAuthInvalid
	case "UNAVAILABLE":
		return domain.ErrAPI5xx
	}
	return spokenStatus(text)
}

// agyReported reads the line agy 1.2.6 and later print about a failed turn, with
// "canonical status, HTTP or gRPC error code, retryability, and error ID". Its
// release notes do not name the fields, so only a value that is one of the
// canonical names counts. A bare number could be anything.
func agyReported(stderr string) domain.ErrorClass {
	for line := range strings.Lines(stderr) {
		body, ok := strings.CutPrefix(strings.TrimSpace(line), "AGY_ERROR: ")
		var fields map[string]any
		if !ok || json.Unmarshal([]byte(body), &fields) != nil {
			continue
		}
		for _, v := range fields {
			if s, _ := v.(string); s != "" && googleCode.FindString(s) == s {
				return agyFailure(s)
			}
		}
	}
	return ""
}
