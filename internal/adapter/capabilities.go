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

// NormalizeCanonicalEffort normalizes effort aliases onto default|none|low|medium|high|xhigh|max.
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
	case "max", "ultra", "persistent":
		return "max"
	default:
		return "default"
	}
}

// TranslatePermission maps a canonical PermissionMode to native CLI mode/flags honestly.
func TranslatePermission(harness domain.HarnessKind, raw domain.PermissionMode) PermissionTranslation {
	canon := domain.NormalizePermissionMode(raw)
	switch harness {
	case domain.HarnessCodex:
		switch canon {
		case domain.PermBypass:
			return PermissionTranslation{Canonical: canon, NativeMode: "danger-full-access", NativeArgs: []string{"sandbox=danger-full-access", "approvalPolicy=never"}}
		case domain.PermPlan:
			return PermissionTranslation{Canonical: canon, NativeMode: "read-only", NativeArgs: []string{"sandbox=read-only", "approvalPolicy=on-request"}}
		case domain.PermAcceptEdits:
			return PermissionTranslation{Canonical: canon, NativeMode: "workspace-write", NativeArgs: []string{"sandbox=workspace-write", "approvalPolicy=on-request"}, Degraded: true, Note: say.T("Codex app-server 使用 workspace-write + on-request（命令执行仍可能弹出审批）")}
		default:
			// In its directory Codex would write and run commands without a word.
			// Where it can only read it has to ask, and it is the owner who answers.
			return PermissionTranslation{Canonical: canon, NativeMode: "read-only", NativeArgs: []string{"sandbox=read-only", "approvalPolicy=on-request", "approvalsReviewer=user"}}
		}
	case domain.HarnessCC:
		switch canon {
		case domain.PermBypass:
			return PermissionTranslation{Canonical: canon, NativeMode: "bypassPermissions", NativeArgs: []string{"--permission-mode", "bypassPermissions"}}
		case domain.PermAcceptEdits:
			return PermissionTranslation{Canonical: canon, NativeMode: "acceptEdits", NativeArgs: []string{"--permission-mode", "acceptEdits"}}
		case domain.PermPlan:
			return PermissionTranslation{Canonical: canon, NativeMode: "plan", NativeArgs: []string{"--permission-mode", "plan"}}
		default:
			// Left out, the owner's own settings file would decide.
			return PermissionTranslation{Canonical: canon, NativeMode: "default", NativeArgs: []string{"--permission-mode", "default"}}
		}
	case domain.HarnessAgy:
		cannotAsk := say.T("它不能中途问你，碰到要批准的步骤按它自己的规则处理")
		switch canon {
		case domain.PermBypass:
			return PermissionTranslation{Canonical: canon, NativeMode: "dangerously-skip-permissions", NativeArgs: []string{"--dangerously-skip-permissions"}}
		case domain.PermAcceptEdits:
			return PermissionTranslation{Canonical: canon, NativeMode: "accept-edits", NativeArgs: []string{"--mode", "accept-edits"}, Degraded: true, Note: cannotAsk}
		case domain.PermPlan:
			return PermissionTranslation{Canonical: canon, NativeMode: "plan", NativeArgs: []string{"--mode", "plan"}}
		default:
			return PermissionTranslation{Canonical: canon, NativeMode: "default", Degraded: true, Note: cannotAsk}
		}
	case HarnessPi:
		return PermissionTranslation{Canonical: canon, NativeMode: "no-tools", NativeArgs: []string{"--no-tools", "--no-mcp"}, Degraded: true, Note: say.T("Pi 仅提供文本对话，不调用本机工具或 MCP")}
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
		domain.PermAcceptEdits,
		domain.PermPlan,
		domain.PermBypass,
	}
	canonEfforts := []string{"default", "none", "low", "medium", "high", "xhigh", "max"}

	harnesses := []struct {
		kind        domain.HarnessKind
		label       string
		supportsMCP bool
		notes       string
	}{
		{kind: domain.HarnessCodex, label: "Codex", supportsMCP: true, notes: say.T("原生 app-server 双向审批与图像输入")},
		{kind: domain.HarnessCC, label: "Claude", supportsMCP: true, notes: say.T("原生流式输出与 MCP 配置隔离，要批准的步骤会来问你；限定了目录的设备除外")},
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
