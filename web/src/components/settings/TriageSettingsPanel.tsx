import { useCallback, useEffect, useState } from "react";
import { ArrowDown, ArrowUp, Check, Play, Plus, RefreshCw, Trash2 } from "lucide-react";
import {
  api,
  type CapabilityProfileDTO,
  type ChannelInstanceDTO,
  type SpaceDTO,
  type ThreadDTO,
  type TriageBackendTestResultDTO,
  type TriageMode,
  type TriageRuleAction,
  type TriageRuleDTO,
  type TriageRuleMatchKind,
  type TriageSettingsDTO,
} from "../../api/client";
import { resolveDefaultSpaceId } from "../../lib/spaces";
import { Button } from "../beautifui/Button";
import { ValuePill } from "../beautifui/ValuePill";

export interface TriageStatusSummary {
  tone: "green" | "amber";
  label: string;
}

interface TriageSettingsPanelProps {
  spaces?: SpaceDTO[];
  defaultSpaceId?: string;
  capabilities?: CapabilityProfileDTO[];
  channels?: ChannelInstanceDTO[];
  threads?: ThreadDTO[];
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
  onSummaryChange?: (summary: TriageStatusSummary) => void;
}

export function computeTriageSummary(cfg: TriageSettingsDTO | null): TriageStatusSummary {
  if (!cfg) return { tone: "amber", label: "加载中" };
  const hasJev = Boolean(cfg.jev_key_configured);
  const hasHelper = Boolean(cfg.local_url?.trim() && cfg.local_model?.trim());
  if (cfg.mode === "off") {
    return { tone: "amber", label: "仅规则" };
  }
  if (hasJev && hasHelper) {
    return { tone: "green", label: "完整双引擎" };
  }
  if (hasJev) {
    return { tone: "green", label: "仅 Jev" };
  }
  if (hasHelper) {
    return { tone: "green", label: "仅快模型" };
  }
  return { tone: "amber", label: "规则兜底" };
}

export function TriageSettingsPanel({
  spaces = [],
  defaultSpaceId = "",
  capabilities = [],
  channels = [],
  threads = [],
  onNotify,
  onSummaryChange,
}: TriageSettingsPanelProps) {
  const fallbackSpace = defaultSpaceId || resolveDefaultSpaceId(spaces);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [cfg, setCfg] = useState<TriageSettingsDTO | null>(null);
  const [testResult, setTestResult] = useState<TriageBackendTestResultDTO | null>(null);

  const [mode, setMode] = useState<TriageMode>("auto");
  const [jevURL, setJevURL] = useState("https://api.typesafe.ai/v1/systemone");
  const [jevModel, setJevModel] = useState("jev-latest");
  const [jevKey, setJevKey] = useState("");
  const [localURL, setLocalURL] = useState("");
  const [localModel, setLocalModel] = useState("");
  const [localKey, setLocalKey] = useState("");
  const [timeoutMS, setTimeoutMS] = useState("2000");
  const [disambigThreshold, setDisambigThreshold] = useState("0.65");
  const [crystallizeTurns, setCrystallizeTurns] = useState("3");
  const [rules, setRules] = useState<TriageRuleDTO[]>([]);
  const [spaceModes, setSpaceModes] = useState<Record<string, TriageMode>>({});

  // New rule draft state
  const [addingRule, setAddingRule] = useState(false);
  const [newRuleName, setNewRuleName] = useState("");
  const [newMatchKind, setNewMatchKind] = useState<TriageRuleMatchKind>("keyword_any");
  const [newMatchValue, setNewMatchValue] = useState("");
  const [newAction, setNewAction] = useState<TriageRuleAction>("route_thread");
  const [newTargetThread, setNewTargetThread] = useState("");
  const [newTargetSpace, setNewTargetSpace] = useState(fallbackSpace);
  const [newTargetCapability, setNewTargetCapability] = useState("");

  const enabledCapabilities = capabilities.filter((c) => c.enabled);
  const topicThreads = threads.filter((t) => t.kind !== "main");

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const data = await api.getTriageSettings();
      setCfg(data);
      setMode(data.mode || "auto");
      setJevURL(data.jev_url || "https://api.typesafe.ai/v1/systemone");
      setJevModel(data.jev_model || "jev-latest");
      setLocalURL(data.local_url || "");
      setLocalModel(data.local_model || "");
      setTimeoutMS(String(data.timeout_ms || 2000));
      setDisambigThreshold(String(data.disambiguate_threshold ?? 0.65));
      setCrystallizeTurns(String(data.auto_crystallize_turns ?? 3));
      setRules(data.rules ?? []);
      setSpaceModes({ ...(data.space_modes ?? {}) });
      onSummaryChange?.(computeTriageSummary(data));
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "加载总台分诊配置失败");
    } finally {
      setLoading(false);
    }
  }, [onNotify, onSummaryChange]);

  useEffect(() => {
    void load();
  }, [load]);

  const applyPreset = (kind: "cloud_gateway" | "lmstudio" | "ollama") => {
    if (kind === "cloud_gateway") {
      if (!localURL.trim()) {
        setLocalURL("https://api.example.com/v1");
      }
      setLocalModel("gemini-3.1-flash-lite");
      setTimeoutMS("4500");
      onNotify("info", "已填入云端快模型预设（请核对网关地址与 API Key，云端建议超时 4500ms）");
    } else if (kind === "lmstudio") {
      setLocalURL("http://127.0.0.1:1234/v1");
      setLocalModel("qwen/qwen3.6-35b-a3b");
      setTimeoutMS("2500");
      onNotify("info", "已填入本机 LM Studio 预设（免 Key，需确认已加载模型）");
    } else {
      setLocalURL("http://127.0.0.1:11434/v1");
      setLocalModel("qwen3:4b");
      setTimeoutMS("2000");
      onNotify("info", "已填入本机 Ollama 预设");
    }
  };

  const handleSave = async () => {
    setSaving(true);
    try {
      const cleanedSpaceModes: Record<string, TriageMode> = {};
      for (const [sid, m] of Object.entries(spaceModes)) {
        const cleanSid = sid.trim();
        if (cleanSid && m) cleanedSpaceModes[cleanSid] = m;
      }
      const saved = await api.updateTriageSettings({
        mode,
        jev_url: jevURL.trim(),
        jev_model: jevModel.trim(),
        local_url: localURL.trim(),
        local_model: localModel.trim(),
        timeout_ms: Number(timeoutMS) || 2000,
        disambiguate_threshold: Number(disambigThreshold) || 0.65,
        auto_crystallize_turns: Number.isNaN(Number(crystallizeTurns)) ? 3 : Number(crystallizeTurns),
        rules,
        space_modes: cleanedSpaceModes,
        ...(jevKey.trim() ? { jev_api_key: jevKey.trim() } : {}),
        ...(localKey.trim() ? { local_api_key: localKey.trim() } : {}),
      });
      setCfg(saved);
      setRules(saved.rules ?? []);
      setJevKey("");
      setLocalKey("");
      onSummaryChange?.(computeTriageSummary(saved));
      onNotify("success", "总台分诊与规则已保存（API Key 已加密写入 Vault）");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存失败");
    } finally {
      setSaving(false);
    }
  };

  const handleClearKey = async (which: "jev" | "local") => {
    setSaving(true);
    try {
      const saved = await api.updateTriageSettings(
        which === "jev" ? { clear_jev_api_key: true } : { clear_local_api_key: true },
      );
      setCfg(saved);
      onSummaryChange?.(computeTriageSummary(saved));
      onNotify("info", which === "jev" ? "已清除 Jev API Key" : "已清除辅助模型 Key");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "清除失败");
    } finally {
      setSaving(false);
    }
  };

  const handleTest = async () => {
    setTesting(true);
    try {
      const res = await api.testTriageSettings();
      setTestResult(res);
      if (res.jev_ok || res.local_ok) {
        onNotify("success", "连通性检测完成");
      } else {
        onNotify("info", "当前尚未检通外部后端，将自动退回零延迟本地规则分诊");
      }
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "连通性测试失败");
    } finally {
      setTesting(false);
    }
  };

  const handleAddRule = () => {
    const val = newMatchValue.trim();
    if (!val) {
      onNotify("error", "请填写匹配条件值（如关键词、前缀或渠道标识）");
      return;
    }
    if (newAction === "route_thread" && !newTargetThread.trim()) {
      onNotify("error", "请选择或填写要归入的目标话题名称");
      return;
    }
    if (newAction === "spawn_with_capability" && !newTargetCapability.trim()) {
      onNotify("error", "请选择要自动调度的能力画像");
      return;
    }
    const created: TriageRuleDTO = {
      id: `rule-${Date.now()}`,
      name: newRuleName.trim() || undefined,
      enabled: true,
      match_kind: newMatchKind,
      match_value: val,
      action: newAction,
      ...(newAction === "route_thread" ? { target_thread: newTargetThread.trim() } : {}),
      ...(newAction === "force_space_readonly"
        ? { target_space: newTargetSpace.trim() || fallbackSpace }
        : {}),
      ...(newAction === "spawn_with_capability"
        ? { target_capability_id: newTargetCapability.trim() }
        : {}),
    };
    setRules((prev) => [...prev, created]);
    setNewRuleName("");
    setNewMatchValue("");
    setNewTargetThread("");
    setAddingRule(false);
    onNotify("info", "已加入规则列表，点击右上角「保存配置」生效");
  };

  const moveRule = (index: number, delta: -1 | 1) => {
    setRules((prev) => {
      const nextIdx = index + delta;
      if (nextIdx < 0 || nextIdx >= prev.length) return prev;
      const copy = [...prev];
      const [item] = copy.splice(index, 1);
      copy.splice(nextIdx, 0, item);
      return copy;
    });
  };

  const describeRule = (r: TriageRuleDTO): { cond: string; act: string } => {
    const cond =
      r.match_kind === "keyword_any"
        ? `消息包含关键词「${r.match_value}」`
        : r.match_kind === "prefix"
          ? `消息以前缀「${r.match_value}」开头`
          : `消息来自渠道「${r.match_value}」`;
    const capName =
      capabilities.find((c) => c.id === r.target_capability_id)?.name || r.target_capability_id;
    const act =
      r.action === "route_thread"
        ? `直接归入话题「${r.target_thread}」（0ms 跳过模型）`
        : r.action === "direct_answer"
          ? "总台 1 秒轻答，不创建侧栏新话题"
          : r.action === "force_space_readonly"
            ? `锁定空间「${r.target_space}」并保持只读分诊`
            : `自动新建话题并按能力「${capName}」调度执行`;
    return { cond, act };
  };

  const hasJevReady = Boolean(cfg?.jev_key_configured || jevKey.trim());
  const hasHelperReady = Boolean(localURL.trim() && localModel.trim());
  const enabledRulesCount = rules.filter((r) => r.enabled).length;

  return (
    <div className="ade-tab-enter space-y-5">
      {/* Focused Page Header */}
      <div className="flex flex-wrap items-end justify-between gap-3 border-b border-line pb-3.5">
        <div className="min-w-0">
          <h2 className="text-[17px] font-semibold tracking-tight text-ink">总台分诊与规则</h2>
          <p className="mt-1 text-[12.5px] text-ink-3">
            按 <strong>① 你的自定义 0ms 规则 → ② 概率分类器（Jev） → ③ 辅助快模型</strong> 顺序执行，规则永远拥有最高优先级。
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button variant="secondary" size="xs" disabled={loading} onClick={() => void load()}>
            <RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />
            刷新
          </Button>
          <Button variant="secondary" size="xs" disabled={testing} onClick={() => void handleTest()}>
            <Play className="size-3.5" />
            {testing ? "测试中…" : "测试连通性"}
          </Button>
          <Button variant="primary" size="xs" disabled={saving} onClick={() => void handleSave()}>
            <Check className="size-3.5" />
            {saving ? "保存中…" : "保存配置"}
          </Button>
        </div>
      </div>

      {/* 3-Stage Live Pipeline */}
      <div className="grid grid-cols-1 gap-2.5 md:grid-cols-3">
        <div className="rounded-[9px] border border-green/35 bg-inset/70 px-3.5 py-3">
          <div className="flex items-center justify-between gap-2 text-[12px] font-semibold text-ink">
            <span>① 0ms 硬规则</span>
            <ValuePill tone="green">
              内置 + {enabledRulesCount} 条自定义
            </ValuePill>
          </div>
          <p className="mt-1.5 text-[11.5px] leading-relaxed text-ink-3">
            话题内锁定当前流、<code className="font-mono">@话题</code> 直达，以及下方你自定义的顺序匹配规则。
          </p>
        </div>

        <div
          className={`rounded-[9px] border bg-inset/70 px-3.5 py-3 ${
            hasJevReady ? "border-green/35" : "border-orange/35"
          }`}
        >
          <div className="flex items-center justify-between gap-2 text-[12px] font-semibold text-ink">
            <span>② 概率分类器（Jev）</span>
            <ValuePill tone={hasJevReady ? "green" : "orange"}>
              {cfg?.jev_key_configured ? "Vault 已存" : jevKey.trim() ? "待保存" : "未填 Key"}
            </ValuePill>
          </div>
          <p className="mt-1.5 text-[11.5px] leading-relaxed text-ink-3">
            校准评估目标话题概率、问进展拦截与多意图拆单；低置信度自动给出 2 选 1 确认。
          </p>
        </div>

        <div
          className={`rounded-[9px] border bg-inset/70 px-3.5 py-3 ${
            hasHelperReady ? "border-green/35" : "border-orange/35"
          }`}
        >
          <div className="flex items-center justify-between gap-2 text-[12px] font-semibold text-ink">
            <span>③ 辅助快模型</span>
            <ValuePill tone={hasHelperReady ? "green" : "orange"}>
              {hasHelperReady ? "已配置" : "未配置"}
            </ValuePill>
          </div>
          <p className="mt-1.5 text-[11.5px] leading-relaxed text-ink-3">
            负责多意图拆句、起短标题、1 秒轻问答，以及 Jev 不可用或隐私空间下的兜底分类。
          </p>
        </div>
      </div>

      {/* Live Connectivity Test Result Banner */}
      {testResult && (
        <div className="ade-card grid grid-cols-1 gap-3 p-3.5 sm:grid-cols-2">
          <div className="flex items-start justify-between gap-2 rounded-[8px] bg-inset px-3 py-2">
            <div className="min-w-0">
              <div className="text-[12px] font-semibold text-ink">概率分类器（Jev）</div>
              <div className="mt-0.5 text-[11.5px] text-ink-3">{testResult.jev_detail}</div>
            </div>
            <ValuePill tone={testResult.jev_ok ? "green" : testResult.jev_configured ? "red" : "neutral"}>
              {testResult.jev_ok ? `${testResult.jev_latency_ms}ms` : testResult.jev_configured ? "失败" : "未配"}
            </ValuePill>
          </div>
          <div className="flex items-start justify-between gap-2 rounded-[8px] bg-inset px-3 py-2">
            <div className="min-w-0">
              <div className="text-[12px] font-semibold text-ink">辅助快模型</div>
              <div className="mt-0.5 text-[11.5px] text-ink-3">{testResult.local_detail}</div>
            </div>
            <ValuePill tone={testResult.local_ok ? "green" : testResult.local_configured ? "red" : "neutral"}>
              {testResult.local_ok ? `${testResult.local_latency_ms}ms` : testResult.local_configured ? "失败" : "未配"}
            </ValuePill>
          </div>
        </div>
      )}

      {/* Editable Layer-0 Custom Hard Rules */}
      <section className="ade-card space-y-3.5 p-5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-[14px] font-semibold text-ink">
            ① 自定义硬规则（0ms 优先命中，顺序匹配）
          </h3>
          <Button
            variant="secondary"
            size="xs"
            onClick={() => {
              setAddingRule((v) => !v);
              if (!newTargetCapability && enabledCapabilities[0]) {
                setNewTargetCapability(enabledCapabilities[0].id);
              }
            }}
          >
            <Plus className="size-3.5" />
            {addingRule ? "收起表单" : "新增规则"}
          </Button>
        </div>
        <p className="text-[12.5px] text-ink-3">
          按关键词、前缀或消息渠道固定分诊动作，命中后立即执行、不耗任何分诊模型额度（改动后请点右上角「保存配置」）。
        </p>

        {addingRule && (
          <div className="space-y-3 rounded-[9px] border border-line-strong bg-inset/70 p-3.5">
            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <span>匹配条件</span>
                <select
                  value={newMatchKind}
                  onChange={(e) => setNewMatchKind(e.target.value as TriageRuleMatchKind)}
                  className="ade-input text-[12px]"
                >
                  <option value="keyword_any">包含任一关键词（逗号分隔）</option>
                  <option value="prefix">消息前缀开头</option>
                  <option value="source_channel">来自指定消息渠道</option>
                </select>
              </label>
              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <span>
                  {newMatchKind === "keyword_any"
                    ? "关键词（如：告警, 巡检, 宕机）"
                    : newMatchKind === "prefix"
                      ? "前缀文本（如：随口问：）"
                      : "渠道标识（如：feishu:personal）"}
                </span>
                {newMatchKind === "source_channel" && channels.length > 0 ? (
                  <select
                    value={newMatchValue}
                    onChange={(e) => setNewMatchValue(e.target.value)}
                    className="ade-input font-mono text-[12px]"
                  >
                    <option value="">选择渠道…</option>
                    {channels.map((c) => (
                      <option key={c.id} value={c.source_channel}>
                        {c.display_name} ({c.source_channel})
                      </option>
                    ))}
                  </select>
                ) : (
                  <input
                    type="text"
                    value={newMatchValue}
                    onChange={(e) => setNewMatchValue(e.target.value)}
                    placeholder={
                      newMatchKind === "keyword_any"
                        ? "告警, 巡检, 宕机"
                        : newMatchKind === "prefix"
                          ? "随口问："
                          : "feishu:personal"
                    }
                    className="ade-input text-[12px]"
                  />
                )}
              </label>

              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <span>命中后动作</span>
                <select
                  value={newAction}
                  onChange={(e) => setNewAction(e.target.value as TriageRuleAction)}
                  className="ade-input text-[12px]"
                >
                  <option value="route_thread">直接归入指定话题（不存在则自动创建）</option>
                  <option value="direct_answer">总台 1 秒轻答（不新建侧栏话题）</option>
                  <option value="spawn_with_capability">自动新建话题并按能力画像调度</option>
                  <option value="force_space_readonly">锁定目标空间与只读分诊</option>
                </select>
              </label>

              {newAction === "route_thread" && (
                <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                  <span>目标话题名称</span>
                  <input
                    type="text"
                    list="triage-topic-suggestions"
                    value={newTargetThread}
                    onChange={(e) => setNewTargetThread(e.target.value)}
                    placeholder="如：运维与告警排查"
                    className="ade-input text-[12px]"
                  />
                  <datalist id="triage-topic-suggestions">
                    {topicThreads.map((t) => (
                      <option key={t.id} value={t.title} />
                    ))}
                  </datalist>
                </label>
              )}

              {newAction === "spawn_with_capability" && (
                <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                  <span>目标能力画像</span>
                  <select
                    value={newTargetCapability}
                    onChange={(e) => setNewTargetCapability(e.target.value)}
                    className="ade-input text-[12px]"
                  >
                    <option value="">选择能力画像…</option>
                    {enabledCapabilities.map((c) => (
                      <option key={c.id} value={c.id}>
                        {c.name} ({c.harness_instance_id})
                      </option>
                    ))}
                  </select>
                </label>
              )}

              {newAction === "force_space_readonly" && (
                <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                  <span>锁定空间</span>
                  <select
                    value={newTargetSpace || fallbackSpace}
                    onChange={(e) => setNewTargetSpace(e.target.value)}
                    className="ade-input text-[12px]"
                  >
                    {newTargetSpace && !spaces.some((s) => s.id === newTargetSpace) && (
                      <option value={newTargetSpace}>{newTargetSpace}</option>
                    )}
                    {spaces.map((sp) => (
                      <option key={sp.id} value={sp.id}>
                        {sp.name} ({sp.id})
                      </option>
                    ))}
                  </select>
                </label>
              )}
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
              <input
                type="text"
                value={newRuleName}
                onChange={(e) => setNewRuleName(e.target.value)}
                placeholder="可选规则备注名（如：告警统一归并）"
                className="ade-input max-w-xs text-[12px]"
              />
              <div className="flex items-center gap-2">
                <Button variant="secondary" size="xs" onClick={() => setAddingRule(false)}>
                  取消
                </Button>
                <Button variant="primary" size="xs" onClick={handleAddRule}>
                  添加到规则列表
                </Button>
              </div>
            </div>
          </div>
        )}

        {rules.length === 0 ? (
          <div className="rounded-[8px] border border-dashed border-line bg-inset/40 px-4 py-4 text-center text-[12px] text-ink-3">
            暂无自定义规则。点击右上角「新增规则」可按关键词、前缀或渠道配置 0ms 固定路由。
          </div>
        ) : (
          <div className="space-y-2">
            {rules.map((r, idx) => {
              const { cond, act } = describeRule(r);
              return (
                <div
                  key={r.id}
                  className={`flex flex-wrap items-center justify-between gap-3 rounded-[8px] border border-line bg-inset/60 px-3 py-2.5 ${
                    r.enabled ? "" : "opacity-55"
                  }`}
                >
                  <div className="flex min-w-0 flex-1 items-start gap-2.5">
                    <span className="mt-0.5 flex size-5.5 shrink-0 items-center justify-center rounded-[6px] border border-line bg-surface font-mono text-[11px] text-ink-3">
                      {idx + 1}
                    </span>
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-1.5 text-[12.5px] font-medium text-ink">
                        {r.name && <ValuePill tone="neutral">{r.name}</ValuePill>}
                        <span>{cond}</span>
                      </div>
                      <div className="mt-0.5 text-[12px] text-ink-3">→ {act}</div>
                    </div>
                  </div>
                  <div className="flex items-center gap-1">
                    <Button
                      variant="quiet"
                      size="xs"
                      onClick={() =>
                        setRules((prev) =>
                          prev.map((it) => (it.id === r.id ? { ...it, enabled: !it.enabled } : it)),
                        )
                      }
                    >
                      {r.enabled ? "已启" : "已停"}
                    </Button>
                    <Button
                      variant="quiet"
                      size="xs"
                      disabled={idx === 0}
                      onClick={() => moveRule(idx, -1)}
                      title="上移优先级"
                    >
                      <ArrowUp className="size-3" />
                    </Button>
                    <Button
                      variant="quiet"
                      size="xs"
                      disabled={idx === rules.length - 1}
                      onClick={() => moveRule(idx, 1)}
                      title="下移优先级"
                    >
                      <ArrowDown className="size-3" />
                    </Button>
                    <Button
                      variant="quiet"
                      size="xs"
                      className="text-red"
                      onClick={() => setRules((prev) => prev.filter((it) => it.id !== r.id))}
                    >
                      <Trash2 className="size-3" />
                    </Button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* Sensitivity Thresholds Card */}
      <section className="ade-card space-y-3.5 p-5">
        <div className="flex items-center justify-between gap-2">
          <h3 className="text-[14px] font-semibold text-ink">② 自动分流与确认敏感度</h3>
          <ValuePill tone="neutral">可调阈值</ValuePill>
        </div>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <label className="flex flex-col gap-1 text-[12px] text-ink-2">
            <span>置信度低于多少时弹出「2 选 1 确认」</span>
            <select
              value={disambigThreshold}
              onChange={(e) => setDisambigThreshold(e.target.value)}
              className="ade-input text-[12px]"
            >
              <option value="0.55">0.55（更激进，尽量自动分流）</option>
              <option value="0.65">0.65（推荐 · 不确定就问你）</option>
              <option value="0.78">0.78（较稳健）</option>
              <option value="0.85">0.85（更保守，高频向你确认）</option>
            </select>
          </label>
          <label className="flex flex-col gap-1 text-[12px] text-ink-2">
            <span>总台连续聊同主题几轮后自动独立成话题</span>
            <select
              value={crystallizeTurns}
              onChange={(e) => setCrystallizeTurns(e.target.value)}
              className="ade-input text-[12px]"
            >
              <option value="2">2 轮（适合高频多任务）</option>
              <option value="3">3 轮（推荐）</option>
              <option value="5">5 轮（偏轻度拆分）</option>
              <option value="0">关闭自动结晶（仅手动或重活才拆）</option>
            </select>
          </label>
        </div>
      </section>

      {/* Helper Fast Model Card */}
      <section className="ade-card space-y-3.5 p-5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-[14px] font-semibold text-ink">辅助快模型（云端兼容网关 / 本地均可）</h3>
          <ValuePill tone={hasHelperReady ? "green" : "neutral"}>
            {hasHelperReady ? localModel : "未配置"}
          </ValuePill>
        </div>
        <p className="text-[12.5px] leading-relaxed text-ink-3">
          支持任何 OpenAI 兼容 <code className="font-mono">/v1/chat/completions</code> 端点。可直接接云端快模型网关（如{" "}
          <code className="font-mono">gemini-3.1-flash-lite</code>，免本地显存）；若需严格不出本机可选 LM Studio / Ollama。
        </p>

        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-[11.5px] text-ink-3">一键回填模板：</span>
          <button
            type="button"
            onClick={() => applyPreset("cloud_gateway")}
            className="rounded-[6px] border border-dashed border-line-strong px-2.5 py-1 text-[11.5px] text-ink-2 transition-colors hover:border-accent hover:bg-accent-tint/50 hover:text-accent"
          >
            OpenAI 兼容网关 · gemini-3.1-flash-lite
          </button>
          <button
            type="button"
            onClick={() => applyPreset("lmstudio")}
            className="rounded-[6px] border border-dashed border-line-strong px-2.5 py-1 text-[11.5px] text-ink-2 transition-colors hover:border-accent hover:bg-accent-tint/50 hover:text-accent"
          >
            本机 LM Studio · Qwen3.6-35B-A3B
          </button>
          <button
            type="button"
            onClick={() => applyPreset("ollama")}
            className="rounded-[6px] border border-dashed border-line-strong px-2.5 py-1 text-[11.5px] text-ink-2 transition-colors hover:border-accent hover:bg-accent-tint/50 hover:text-accent"
          >
            本机 Ollama · qwen3:4b
          </button>
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <label className="flex flex-col gap-1 text-[12px] text-ink-2">
            <span>端点地址（Base URL）</span>
            <input
              type="text"
              value={localURL}
              onChange={(e) => setLocalURL(e.target.value)}
              placeholder="https://api.example.com/v1 或 http://127.0.0.1:1234/v1"
              className="ade-input font-mono text-[12px]"
            />
          </label>
          <label className="flex flex-col gap-1 text-[12px] text-ink-2">
            <span>模型名称</span>
            <input
              type="text"
              value={localModel}
              onChange={(e) => setLocalModel(e.target.value)}
              placeholder="gemini-3.1-flash-lite / qwen3:4b"
              className="ade-input font-mono text-[12px]"
            />
          </label>
        </div>

        <label className="flex flex-col gap-1 text-[12px] text-ink-2">
          <span>API Key（加密存入 Vault，本地免密端点可留空）</span>
          <div className="flex items-center gap-2">
            <input
              type="password"
              value={localKey}
              onChange={(e) => setLocalKey(e.target.value)}
              placeholder={
                cfg?.local_key_configured
                  ? "••••••••••••••••（已加密存入 Vault，留空保持不变）"
                  : "粘贴 API Key（本地免密端点无需填写）"
              }
              className="ade-input flex-1 font-mono text-[12px]"
            />
            {cfg?.local_key_configured && (
              <Button variant="secondary" size="xs" onClick={() => void handleClearKey("local")}>
                清除
              </Button>
            )}
          </div>
        </label>
      </section>

      {/* Jev System-1 Card + Collapsed Advanced Options */}
      <section className="ade-card space-y-3.5 p-5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-[14px] font-semibold text-ink">校准分类器（TypeSafe Jev / 本地 OpenJev）</h3>
          <ValuePill tone={cfg?.jev_key_configured ? "green" : "neutral"}>
            {cfg?.jev_key_configured ? "Vault 已存 Key" : "未配置 Key"}
          </ValuePill>
        </div>
        <p className="text-[12.5px] leading-relaxed text-ink-3">
          可选增强项：配置后总台路由具备校准概率（低置信度自动给出 2 选 1 确认，减少误分流）；未配置时由上方辅助快模型或本地规则接管。
        </p>

        <label className="flex flex-col gap-1 text-[12px] text-ink-2">
          <span>Jev API Key（留空表示保持当前 Vault 密钥不变）</span>
          <div className="flex items-center gap-2">
            <input
              type="password"
              value={jevKey}
              onChange={(e) => setJevKey(e.target.value)}
              placeholder={
                cfg?.jev_key_configured
                  ? "••••••••••••••••（已加密存入 Vault）"
                  : "粘贴 TypeSafe Jev API Key"
              }
              className="ade-input flex-1 font-mono text-[12px]"
            />
            {cfg?.jev_key_configured && (
              <Button variant="secondary" size="xs" onClick={() => void handleClearKey("jev")}>
                清除
              </Button>
            )}
          </div>
        </label>

        <details className="rounded-[8px] border border-line bg-inset/50 px-3.5 py-2.5">
          <summary className="cursor-pointer text-[12px] font-medium text-ink-2 select-none">
            高级选项：自定义 Jev Endpoint · 超时上限（当前 {timeoutMS}ms）· 空间隐私策略
          </summary>
          <div className="mt-3 grid grid-cols-1 gap-3 border-t border-line/70 pt-3 sm:grid-cols-2">
            <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
              <span>Jev Endpoint URL</span>
              <input
                type="text"
                value={jevURL}
                onChange={(e) => setJevURL(e.target.value)}
                className="ade-input font-mono text-[12px]"
              />
            </label>
            <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
              <span>Jev Model</span>
              <input
                type="text"
                value={jevModel}
                onChange={(e) => setJevModel(e.target.value)}
                placeholder="jev-latest"
                className="ade-input font-mono text-[12px]"
              />
            </label>
            <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
              <span>单次分诊超时上限（毫秒）</span>
              <input
                type="number"
                min={200}
                max={30000}
                step={100}
                value={timeoutMS}
                onChange={(e) => setTimeoutMS(e.target.value)}
                className="ade-input font-mono text-[12px]"
              />
              <span className="text-[11px] text-ink-3">本地模型建议 2000–2500ms，云端代理建议 4500ms</span>
            </label>
            <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
              <span>全局分诊模式</span>
              <select
                value={mode}
                onChange={(e) => setMode(e.target.value as TriageMode)}
                className="ade-input text-[12px]"
              >
                <option value="auto">自动（Jev 优先 → 辅助模型 → 规则兜底）</option>
                <option value="jev_and_local">双引擎协同（Jev + 辅助快模型）</option>
                <option value="local_only">仅走辅助端点（跳过外部 Jev）</option>
                <option value="off">关闭模型分诊（仅 0ms 规则直达）</option>
              </select>
            </label>
            <div className="space-y-2 sm:col-span-2">
              <span className="block text-[11.5px] text-ink-3">
                按空间覆盖分诊模式（高敏空间可设为仅走辅助端点或关闭模型分诊；保存时保留全部空间配置）
              </span>
              <div className="space-y-1.5">
                {Array.from(
                  new Set([...spaces.map((s) => s.id), ...Object.keys(spaceModes)]),
                ).map((sid) => {
                  const sp = spaces.find((s) => s.id === sid);
                  const val = spaceModes[sid] || "";
                  return (
                    <div
                      key={sid}
                      className="flex flex-wrap items-center justify-between gap-2 rounded-[8px] border border-line bg-inset/45 px-3 py-1.5"
                    >
                      <span className="text-[12px] text-ink">
                        {sp ? sp.name : sid}{" "}
                        <span className="font-mono text-[11px] text-ink-3">({sid})</span>
                      </span>
                      <select
                        value={val}
                        onChange={(e) => {
                          const nextVal = e.target.value as TriageMode | "";
                          setSpaceModes((prev) => {
                            const next = { ...prev };
                            if (!nextVal) delete next[sid];
                            else next[sid] = nextVal;
                            return next;
                          });
                        }}
                        className="ade-input w-auto min-w-[200px] py-1 text-[12px]"
                      >
                        <option value="">跟随全局模式</option>
                        <option value="local_only">仅走辅助端点（跳过外部 Jev）</option>
                        <option value="off">关闭模型分诊（仅 0ms 规则）</option>
                        <option value="auto">允许自动模式</option>
                        <option value="jev_and_local">双引擎协同（Jev + 辅助模型）</option>
                      </select>
                    </div>
                  );
                })}
              </div>
            </div>
          </div>
        </details>
      </section>
    </div>
  );
}
