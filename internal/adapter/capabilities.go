package adapter

import (
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// PermissionTranslation describes how a canonical PermissionMode maps onto a Harness CLI.
type PermissionTranslation struct {
	Canonical  domain.PermissionMode `json:"canonical"`
	NativeMode string                `json:"native_mode"`
	NativeArgs []string              `json:"native_args,omitempty"`
	Degraded   bool                  `json:"degraded,omitempty"`
	Note       string                `json:"note,omitempty"`
}

// EffortTranslation describes how a canonical ReasoningEffort maps onto a Harness CLI.
type EffortTranslation struct {
	Canonical string `json:"canonical"`
	Native    string `json:"native"`
	Degraded  bool   `json:"degraded,omitempty"`
	Note      string `json:"note,omitempty"`
}

// HarnessCapabilityMatrix summarizes supported modes & effort translations for GET /api/v1/capabilities.
type HarnessCapabilityMatrix struct {
	Harness     domain.HarnessKind      `json:"harness"`
	Label       string                  `json:"label"`
	Permissions []PermissionTranslation `json:"permissions"`
	Efforts     []EffortTranslation     `json:"efforts"`
	SupportsMCP bool                    `json:"supports_mcp"`
	Notes       string                  `json:"notes,omitempty"`
}

// NormalizePermissionMode delegates to domain.NormalizePermissionMode for adapter callers.
func NormalizePermissionMode(raw domain.PermissionMode) domain.PermissionMode {
	return domain.NormalizePermissionMode(raw)
}

// NormalizeCanonicalEffort normalizes effort aliases onto default|none|low|medium|high|xhigh|max|ultra.
func NormalizeCanonicalEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "default", "auto":
		return "default"
	case "none", "off", "disabled":
		return "none"
	case "minimal", "low":
		return "low"
	case "med", "medium", "normal":
		return "medium"
	case "high":
		return "high"
	case "xhigh", "x-high", "extra_high", "extra-high":
		return "xhigh"
	case "max", "persistent":
		return "max"
	case "ultra":
		return "ultra"
	default:
		return "default"
	}
}

// TranslatePermission maps a canonical PermissionMode to native CLI mode/flags honestly.
// Every note was tried out with the real program. The owner chooses by them.
func TranslatePermission(harness domain.HarnessKind, raw domain.PermissionMode) PermissionTranslation {
	canon := domain.NormalizePermissionMode(raw)
	free := say.T("什么都不问，也不再检查")
	switch harness {
	case domain.HarnessCodex:
		// The reviewer is always named. Left out, Codex's own settings would decide.
		as := func(sandbox, policy, reviewer, note string) PermissionTranslation {
			return PermissionTranslation{Canonical: canon, NativeMode: sandbox, NativeArgs: []string{"sandbox=" + sandbox, "approvalPolicy=" + policy, "approvalsReviewer=" + reviewer}, Note: note}
		}
		switch canon {
		case domain.PermBypass:
			return as("danger-full-access", "never", "user", free)
		case domain.PermPlan:
			return as("read-only", "on-request", "user", "")
		case domain.PermAuto:
			return as("workspace-write", "on-request", "auto_review", say.T("在当前目录里直接动手。要联网，或者要改目录外的文件，由 Codex 自己审一遍，不同意就拦下并说明原因"))
		}
		// In its directory Codex would write and run commands without a word.
		// Where it can only read it has to ask, and it is the owner who answers.
		return as("read-only", "on-request", "user", say.T("改文件、联网之前先问你。只看不改的不问"))
	case domain.HarnessCC:
		as := func(mode, note string) PermissionTranslation {
			return PermissionTranslation{Canonical: canon, NativeMode: mode, NativeArgs: []string{"--permission-mode", mode}, Note: note}
		}
		switch canon {
		case domain.PermBypass:
			return as("bypassPermissions", free)
		case domain.PermPlan:
			return as("plan", "")
		case domain.PermAuto:
			return as("auto", say.T("直接动手，有风险的一步先由 Claude 另外检查，不放行就拦下并说明原因，连着拦几次会来问你"))
		}
		// Left out, the owner's own settings file would decide.
		return as("default", say.T("改文件、跑命令之前先问你。只看不改的，和你在 Claude 自己的设置里放行过的，不问"))
	case domain.HarnessAgy:
		as := func(mode, note string, args ...string) PermissionTranslation {
			return PermissionTranslation{Canonical: canon, NativeMode: mode, NativeArgs: args, Degraded: canon != domain.PermPlan && canon != domain.PermBypass, Note: note}
		}
		switch canon {
		case domain.PermBypass:
			return as("dangerously-skip-permissions", free, "--dangerously-skip-permissions")
		case domain.PermPlan:
			return as("plan", "", "--mode", "plan")
		case domain.PermAuto:
			return as("auto", say.T("改文件、跑命令都会直接做。拦不拦由它自己定，它不会告诉 Alex"), "--mode", "auto")
		}
		return as("default", say.T("它动手之前不会问你，所以选「询问」时不交给它，换别的执行器来做"))
	case HarnessPi:
		return PermissionTranslation{Canonical: canon, NativeMode: "no-tools", NativeArgs: []string{"--no-tools", "--no-mcp"}, Degraded: true, Note: say.T("只聊天，不改文件也不跑命令，三档都一样")}
	default:
		return PermissionTranslation{Canonical: canon, NativeMode: string(canon)}
	}
}

// TranslateEffort maps a canonical ReasoningEffort onto native CLI values.
func TranslateEffort(harness domain.HarnessKind, model string, raw string) EffortTranslation {
	canon := NormalizeCanonicalEffort(raw)
	if canon == "default" {
		return EffortTranslation{Canonical: "default", Native: ""}
	}
	// Only Codex has it. Whether the model there does, the Hub knows from its list.
	if canon == "ultra" && harness != domain.HarnessCodex {
		tr := TranslateEffort(harness, model, "max")
		tr.Canonical = canon
		if !tr.Degraded && tr.Native != "" {
			tr.Degraded, tr.Note = true, say.T("只有 Codex 有 ultra，这里用 max")
		}
		return tr
	}
	switch harness {
	case domain.HarnessCC:
		if canon == "none" {
			return EffortTranslation{Canonical: canon, Native: "low", Degraded: true, Note: say.T("Claude CLI 不支持 none，已降级为 low")}
		}
		return EffortTranslation{Canonical: canon, Native: canon}
	case domain.HarnessCodex:
		if canon == "none" {
			return EffortTranslation{Canonical: canon, Native: "low", Degraded: true, Note: say.T("Codex 最低档为 low，已自动调整为 low")}
		}
		return EffortTranslation{Canonical: canon, Native: canon}
	case domain.HarnessAgy:
		// Each model on its list is one at a set effort, and it refuses to start with another beside it.
		if model != "" && model != "default" {
			return EffortTranslation{Canonical: canon}
		}
		return EffortTranslation{Canonical: canon, Native: canon}
	case HarnessPi:
		if canon == "xhigh" || canon == "max" {
			return EffortTranslation{Canonical: canon, Native: "high", Degraded: true, Note: say.T("pi 最高仅映射到 high")}
		}
		if canon == "none" {
			return EffortTranslation{Canonical: canon, Native: "low", Degraded: true, Note: say.T("pi 最低映射到 low")}
		}
		return EffortTranslation{Canonical: canon, Native: canon}
	default:
		return EffortTranslation{Canonical: canon, Native: canon}
	}
}

// BuildCapabilitiesMatrix returns the full harness × permission × effort translation matrix.
func BuildCapabilitiesMatrix() []HarnessCapabilityMatrix {
	canonPerms := []domain.PermissionMode{
		domain.PermDefault,
		domain.PermAuto,
		domain.PermBypass,
	}
	canonEfforts := []string{"default", "none", "low", "medium", "high", "xhigh", "max", "ultra"}

	harnesses := []struct {
		kind        domain.HarnessKind
		label       string
		supportsMCP bool
		notes       string
	}{
		{kind: domain.HarnessCodex, label: "Codex", supportsMCP: true, notes: say.T("原生 app-server 双向审批与图像输入")},
		{kind: domain.HarnessCC, label: "Claude", supportsMCP: true, notes: say.T("原生流式输出与 MCP 配置隔离，要批准的步骤会来问你；限定了目录、又没有放开 Claude 的设备除外")},
		{kind: domain.HarnessAgy, label: "AGY", supportsMCP: false, notes: say.T("单次 print 模式，暂不支持每会话 UDS MCP 挂载")},
		{kind: HarnessPi, label: "Pi", supportsMCP: false, notes: say.T("开源 API 兜底执行器（零 CLI ENV 凭据泄漏）")},
	}

	out := make([]HarnessCapabilityMatrix, 0, len(harnesses))
	for _, h := range harnesses {
		perms := make([]PermissionTranslation, 0, len(canonPerms))
		for _, p := range canonPerms {
			perms = append(perms, TranslatePermission(h.kind, p))
		}
		effs := make([]EffortTranslation, 0, len(canonEfforts))
		for _, e := range canonEfforts {
			effs = append(effs, TranslateEffort(h.kind, "", e))
		}
		out = append(out, HarnessCapabilityMatrix{
			Harness:     h.kind,
			Label:       h.label,
			Permissions: perms,
			Efforts:     effs,
			SupportsMCP: h.supportsMCP,
			Notes:       h.notes,
		})
	}
	return out
}
