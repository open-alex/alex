import { language } from "@/i18n";
import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertTriangle,
  ArrowLeft,
  Check,
  CheckCircle2,
  Copy,
  ExternalLink,
  Plus,
  RefreshCw,
  Send,
  Trash2,
} from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { PrivateNoticesSwitch } from "./PrivateNoticesSwitch";
import { useUnavailableTiers } from "@/components/models/availability";
import { PageHead } from "@/components/shell/PageHead";
import { isUnread, Unread } from "@/components/Unread";
import {
  api,
  type FeishuConfig,
  type FeishuRegisterPollResponse,
  type FeishuRegisterStartResponse,
  type FeishuTestResponse,
} from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { CodeBlock } from "@/components/affect/code-block-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Select } from "@/components/affect/select-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { ChannelLogo } from "@/components/brand/ProductLogo";
import { OwnerMissing, maskSecretId } from "./FeishuAccess";
import { FeishuScan } from "./FeishuScan";
import { PersonalFeishu } from "./PersonalFeishu";
import { Groups } from "./Groups";
import { useProfiles } from "./ProfilesPage";

type ChannelsView = "auto" | "empty" | "qr-form" | "qr-wait" | "qr-done" | "qr-expired" | "manual" | "connected";

const RECOMMENDED_SCOPES = [
  "im:message",
  "im:message:send_as_bot",
  "im:message:readonly",
  "im:message.p2p_msg:readonly",
  "im:message.reactions:read",
  "im:message.group_at_msg:readonly",
  "im:message.group_msg",
  "im:chat:read",
  "im:chat.members:bot_access",
  "im:resource",
  "cardkit:card:write",
];

const RECOMMENDED_EVENTS = [
  "im.message.receive_v1",
  "im.message.recalled_v1",
  "im.message.reaction.created_v1",
  "im.chat.member.bot.added_v1",
  "im.chat.member.bot.deleted_v1",
  "im.chat.disbanded_v1",
  "card.action.trigger",
];

function formatCountdown(expiresAtIso: string, nowMs: number): string {
  const diffSec = Math.max(0, Math.floor((Date.parse(expiresAtIso) - nowMs) / 1000));
  const m = String(Math.floor(diffSec / 60)).padStart(2, "0");
  const s = String(diffSec % 60).padStart(2, "0");
  return `${m}:${s}`;
}

export function ChannelsPage() {
  const qc = useQueryClient();
  const statusQ = useQuery({ queryKey: ["feishu", "status"], queryFn: api.feishuStatus, refetchInterval: 5000 });
  const configQ = useQuery({ queryKey: ["feishu", "config"], queryFn: api.feishuConfig });
  const tiersQ = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });
  const moreBots = useProfiles().data?.some((p) => p.enabled && p.bot);

  const status = statusQ.data;
  const savedCfg = configQ.data;
  const configured = Boolean(status?.configured);

  const [viewMode, setViewMode] = useState<ChannelsView>("auto");
  const [notice, setNotice] = useState<{ tone: "ok" | "err" | "info"; text: string } | null>(null);

  // QR wizard state
  const [regBrand, setRegBrand] = useState<"feishu" | "lark">("feishu");
  const [regBotName, setRegBotName] = useState(t`Alex 助理`);
  const [regSession, setRegSession] = useState<FeishuRegisterStartResponse | null>(null);
  const [regResult, setRegResult] = useState<{
    app_id?: string;
    owner_open_id?: string;
    brand?: string;
    display_name?: string;
    running?: boolean;
    last_error?: string;
  } | null>(null);
  const [regEndReason, setRegEndReason] = useState<"expired" | "denied">("expired");
  const [pollIntervalSec, setPollIntervalSec] = useState(5);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [copiedLink, setCopiedLink] = useState(false);

  // Manual / edit form state
  const [manualBrand, setManualBrand] = useState<"feishu" | "lark">("feishu");
  const [manualName, setManualName] = useState(t`Alex 助理`);
  const [manualAppID, setManualAppID] = useState("");
  const [manualSecret, setManualSecret] = useState("");
  const [manualOwner, setManualOwner] = useState("");
  const [manualTier, setManualTier] = useState("workhorse");
  const [manualWindow, setManualWindow] = useState("10");
  const [manualShowProcess, setManualShowProcess] = useState(false);
  const [manualMode, setManualMode] = useState<"ws" | "lark_cli" | "http">("ws");
  const [manualBaseURL, setManualBaseURL] = useState("");
  const [testResult, setTestResult] = useState<FeishuTestResponse | null>(null);
  const [confirmUnbind, setConfirmUnbind] = useState(false);

  // Connected inline quick-settings state
  const [quickWindow, setQuickWindow] = useState("10");
  const [quickTier, setQuickTier] = useState("workhorse");
  const [quickShowProcess, setQuickShowProcess] = useState(false);
  const [quickDirty, setQuickDirty] = useState(false);
  const validWindow = (value: string) => Number.isSafeInteger(Number(value)) && Number(value) > 0;
  const manualReady = manualMode === "ws"
    ? !!manualAppID.trim() && (!!manualSecret.trim() || !!savedCfg?.has_app_secret)
    : manualMode !== "http" || /^https?:\/\/\S+$/.test(manualBaseURL.trim());

  useEffect(() => {
    if (!savedCfg || quickDirty) return;
    setQuickWindow(String(savedCfg.context_window ?? 10));
    setQuickTier(savedCfg.default_tier || "workhorse");
    setQuickShowProcess(savedCfg.show_process ?? false);
  }, [savedCfg, quickDirty]);

  const effectiveView: ChannelsView = useMemo(() => {
    if (viewMode !== "auto") return viewMode;
    return configured ? "connected" : "empty";
  }, [viewMode, configured]);

  const disabledTiers = useUnavailableTiers(tiersQ.data?.tiers ?? []);
  const tierOptions = useMemo(() => {
    const list = tiersQ.data?.tiers ?? [];
    if (list.length === 0) return [{ value: "workhorse", label: language === "en" ? t`日常主力 (workhorse)` : t`日常主力` }];
    return list.map((t) => ({ value: t.id, label: language === "en" ? `${t.name} (${t.id})` : t.name, disabled: disabledTiers.has(t.id) }));
  }, [tiersQ.data, disabledTiers]);

  const scopesJSON = status?.scopes_json || JSON.stringify({ scopes: { tenant: RECOMMENDED_SCOPES, user: [] } }, null, 2);

  const openManualWithSaved = () => {
    setTestResult(null);
    setManualBrand(savedCfg?.brand === "lark" ? "lark" : "feishu");
    setManualName(savedCfg?.display_name || t`Alex 助理`);
    setManualAppID(savedCfg?.app_id || "");
    setManualSecret("");
    setManualOwner(savedCfg?.owner_open_id || "");
    setManualTier(savedCfg?.default_tier || "workhorse");
    setManualWindow(String(savedCfg?.context_window ?? 10));
    setManualShowProcess(savedCfg?.show_process ?? false);
    setManualMode((savedCfg?.mode === "lark_cli" || savedCfg?.mode === "http") ? savedCfg.mode : "ws");
    setManualBaseURL(savedCfg?.base_url || "");
    setViewMode("manual");
  };

  const invalidateAll = () => {
    void qc.invalidateQueries({ queryKey: ["feishu"] });
  };
  const [adding, setAdding] = useState(false);
  const [added] = useState(() => (done?: FeishuRegisterPollResponse) => {
    setAdding(false);
    if (!done) return;
    const left = done.lacks?.join(" ");
    setNotice(left ? { tone: "err", text: t`你确认了，但飞书还没给这些：${left}。过一会儿再看，还缺就到飞书开发者后台加。` } : { tone: "ok", text: t`补好了，机器人还是这一个。` });
    invalidateAll();
  });

  const startRegMut = useMutation({
    mutationFn: () => api.startFeishuRegister({ bot_name: regBotName.trim() || t`Alex 助理`, brand: regBrand }),
    onSuccess: (res) => {
      setNotice(null);
      setRegSession(res);
      setRegResult(null);
      setPollIntervalSec(Math.max(2, res.interval_sec || 5));
      setNowMs(Date.now());
      setViewMode("qr-wait");
    },
    onError: (err: Error) => {
      setNotice({ tone: "err", text: err.message });
    },
  });

  // Countdown tick while waiting for QR confirmation
  useEffect(() => {
    if (effectiveView !== "qr-wait" || !regSession) return;
    const expires = Date.parse(regSession.expires_at);
    const t = window.setInterval(() => {
      const now = Date.now();
      setNowMs(now);
      if (now >= expires) {
        setRegEndReason("expired");
        setViewMode("qr-expired");
      }
    }, 1000);
    return () => window.clearInterval(t);
  }, [effectiveView, regSession]);

  // Automatic non-blocking RFC 8628 poll loop
  useEffect(() => {
    if (effectiveView !== "qr-wait" || !regSession?.session_id) return;
    let cancelled = false;
    let polling = false;
    const sid = regSession.session_id;
    const tick = async () => {
      if (polling || cancelled) return;
      polling = true;
      try {
        const res = await api.pollFeishuRegister(sid);
        if (cancelled) return;
        if (res.status === "completed") {
          setRegResult(res);
          setViewMode("qr-done");
          invalidateAll();
        } else if (res.status === "expired" || res.status === "denied") {
          setRegEndReason(res.status === "denied" ? "denied" : "expired");
          setViewMode("qr-expired");
        } else if (res.interval_sec && res.interval_sec > pollIntervalSec) {
          setPollIntervalSec(res.interval_sec);
        }
      } catch {
        // Transient network hiccup — keep polling until expiry
      } finally {
        polling = false;
      }
    };
    const timer = window.setInterval(() => {
      void tick();
    }, Math.max(2, pollIntervalSec) * 1000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [effectiveView, regSession?.session_id, pollIntervalSec]); // eslint-disable-line react-hooks/exhaustive-deps

  const testConnMut = useMutation({
    mutationFn: () =>
      api.testFeishuConnection({
        brand: manualBrand,
        app_id: manualAppID.trim() || undefined,
        app_secret: manualSecret.trim() || undefined,
      }),
    onSuccess: (res) => setTestResult(res),
    onError: (err: Error) =>
      setTestResult({ ok: false, brand: manualBrand, error: err.message, hint: t`请检查网络，或查看 Alex 的日志。` }),
  });

  const saveManualMut = useMutation({
    mutationFn: () => {
      // Feishu numbers the same person differently in every app, and lark-cli
      // brings its own. The sandbox has no accounts, but without one filled in
      // it answers everybody.
      const staleOwner =
        manualMode !== "http" &&
        (manualAppID.trim() !== (savedCfg?.app_id ?? "") || manualMode !== savedCfg?.mode) &&
        manualOwner.trim() === savedCfg?.owner_open_id;
      const payload: FeishuConfig & { app_secret?: string; start_now?: boolean } = {
        allowed_chat_ids: savedCfg?.allowed_chat_ids,
        bot_open_id: manualAppID.trim() === savedCfg?.app_id ? savedCfg.bot_open_id : undefined,
        enabled: true,
        mode: manualMode,
        brand: manualBrand,
        display_name: manualName.trim() || t`Alex 助理`,
        app_id: manualAppID.trim(),
        owner_open_id: staleOwner ? "" : manualOwner.trim(),
        base_url: manualMode === "http" ? manualBaseURL.trim() : "",
        context_window: Number(manualWindow),
        default_tier: manualTier || "workhorse",
        show_process: manualShowProcess,
        app_secret: manualSecret.trim() || undefined,
        start_now: true,
      };
      return api.updateFeishuConfig(payload);
    },
    onSuccess: (saved) => {
      qc.setQueryData(["feishu", "config"], saved);
      setManualSecret("");
      setQuickDirty(false);
      setNotice({ tone: "ok", text: t`渠道配置已保存，监听已启动。` });
      setViewMode("connected");
      invalidateAll();
    },
    onError: (err: Error) => setNotice({ tone: "err", text: err.message }),
  });

  const saveQuickMut = useMutation({
    mutationFn: () => {
      if (!savedCfg) throw new Error(t`请等待渠道配置加载完成`);
      return api.updateFeishuConfig({
        ...savedCfg,
        context_window: Number(quickWindow),
        default_tier: quickTier || "workhorse",
        show_process: quickShowProcess,
      });
    },
    onSuccess: (saved) => {
      qc.setQueryData(["feishu", "config"], saved);
      setQuickDirty(false);
      setNotice({ tone: "ok", text: t`已更新消息展示模式、带上几条消息和默认档位。` });
      invalidateAll();
    },
    onError: (err: Error) => setNotice({ tone: "err", text: err.message }),
  });

  const toggleRunMut = useMutation({
    mutationFn: (running: boolean) => (running ? api.stopFeishu() : api.startFeishu()),
    onSuccess: (st) => {
      invalidateAll();
      setNotice({
        tone: st.last_error ? "err" : "ok",
        text: st.running ? t`已启动监听。` : t`已停止监听。`,
      });
    },
    onError: (err: Error) => setNotice({ tone: "err", text: err.message }),
  });

  const testMsgMut = useMutation({
    mutationFn: api.sendFeishuTestMessage,
    onSuccess: () => setNotice({ tone: "ok", text: t`测试卡片已发到你的飞书。` }),
    onError: (err: Error) => setNotice({ tone: "err", text: err.message }),
  });

  const unbindMut = useMutation({
    mutationFn: api.unbindFeishu,
    onSuccess: () => {
      setConfirmUnbind(false);
      setQuickDirty(false);
      setNotice({ tone: "info", text: t`已解绑飞书机器人，保存的密钥也已删除。` });
      setViewMode("empty");
      invalidateAll();
    },
    onError: (err: Error) => setNotice({ tone: "err", text: err.message }),
  });

  const topBadge = status?.last_error
    ? { tone: "danger" as const, label: t`连接异常` }
    : status?.needs_owner
      ? { tone: "warning" as const, label: t`没填你的账号` }
      : status?.running
        ? { tone: "success" as const, label: t`运行中` }
        : configured
          ? { tone: "warning" as const, label: t`已停止` }
          : { tone: "neutral" as const, label: status ? t`未接入` : "—" };

  return (
    <div className="flex h-full min-h-0 flex-col">
      <PageHead path="/channels" note={<Badge size="sm" tone={topBadge.tone} dot>
          {topBadge.label}
        </Badge>}>
        {configured ? (
          <Button
            size="sm"
            variant="secondary"
            icon={<Plus className="size-3.5" strokeWidth={1.75} />}
            onClick={() => setViewMode("qr-form")}
          >
            <span className="hidden sm:inline">{t`重新扫码接入`}</span>
            <span className="sm:hidden">{t`重绑`}</span>
          </Button>
        ) : (
          <Button
            size="sm"
            variant="primary"
            icon={<Plus className="size-3.5" strokeWidth={1.75} />}
            onClick={() => setViewMode("qr-form")}
          >{t`接入飞书 / Lark`}</Button>
        )}
      </PageHead>

      <div className="page-body">
        <div className="mx-auto flex max-w-[960px] flex-col gap-5">
          <PersonalFeishu />
          {notice && (
            <div
              role="status"
              className={`flex items-start justify-between gap-3 rounded-xl border px-4 py-2.5 text-[12.5px] ${
                notice.tone === "ok"
                  ? "border-[var(--success)]/30 bg-[var(--success-soft)] text-[var(--success-fg)]"
                  : notice.tone === "err"
                    ? "border-[var(--danger)]/35 bg-[var(--danger-soft)] text-[var(--danger-fg)]"
                    : "border-[var(--border)] bg-[var(--sunken)] text-[var(--ink-2)]"
              }`}
            >
              <span>{notice.text}</span>
              <button
                type="button"
                className="shrink-0 text-[11.5px] opacity-80 hover:opacity-100"
                onClick={() => setNotice(null)}
              >{t`关闭`}</button>
            </div>
          )}

          {isUnread(statusQ) && <Unread of={statusQ} />}
          {statusQ.isLoading && viewMode === "auto" ? (
            <div className="flex items-center gap-2 py-8 text-[13px] text-[var(--ink-3)]">
              <Spinner size={14} />{" "}{t`正在读取渠道状态…`}</div>
          ) : null}

          {/* 1. Empty Channel Directory */}
          {status && effectiveView === "empty" && (
            <Card>
              <CardHeader
                title={t`连接消息渠道`}
                description={t`在手机上派活、审批、看进展。不需要公网域名，也不用内网穿透。`}
                action={<Badge size="sm" tone="info">{t`密钥加密保存`}</Badge>}
              />
              <CardContent className="flex flex-col gap-3">
                <div className="flex flex-col gap-3 rounded-xl border border-[var(--border)] bg-[var(--card)] p-4 sm:flex-row sm:items-center sm:justify-between">
                  <div className="flex min-w-0 flex-1 items-start gap-3 sm:items-center">
                    <ChannelLogo channel="feishu" size="lg" variant="tile" />
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-[14px] font-semibold">{t`飞书 / Lark 机器人`}</span>
                        <Badge size="sm" tone="success">{t`推荐`}</Badge>
                      </div>
                      <p className="mt-0.5 text-[12.5px] text-[var(--ink-3)]">{t`扫码就能建好机器人，权限一起配好 · 不用另装软件 · 密钥加密保存在 Alex 所在的电脑上`}</p>
                    </div>
                  </div>
                  <div className="flex shrink-0 flex-wrap gap-2">
                    <Button size="sm" variant="secondary" onClick={openManualWithSaved}>{t`手动填写凭证`}</Button>
                    <Button size="sm" variant="primary" onClick={() => setViewMode("qr-form")}>{t`一键扫码接入`}</Button>
                  </div>
                </div>

                <div className="flex items-center justify-between gap-3 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-4 opacity-65">
                  <div className="flex min-w-0 flex-1 items-center gap-3">
                    <span className="inline-flex size-9 shrink-0 items-center justify-center rounded-[9px] border border-[var(--border)] bg-[var(--sunken)] font-mono text-[11px] text-[var(--ink-3)]">
                      SL
                    </span>
                    <div className="min-w-0">
                      <div className="text-[13.5px] font-semibold">Slack</div>
                      <div className="text-[12px] text-[var(--ink-3)]">{t`不需要公网地址`}</div>
                    </div>
                  </div>
                  <Badge size="sm" className="shrink-0">{t`后续支持`}</Badge>
                </div>

                <div className="flex items-center justify-between gap-3 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-4 opacity-65">
                  <div className="flex min-w-0 flex-1 items-center gap-3">
                    <span className="inline-flex size-9 shrink-0 items-center justify-center rounded-[9px] border border-[var(--border)] bg-[var(--sunken)] font-mono text-[11px] text-[var(--ink-3)]">
                      WH
                    </span>
                    <div className="min-w-0">
                      <div className="text-[13.5px] font-semibold">{t`通用 Webhook / 自定义渠道`}</div>
                      <div className="text-[12px] text-[var(--ink-3)]">{t`和其他系统互发消息`}</div>
                    </div>
                  </div>
                  <Badge size="sm" className="shrink-0">{t`后续支持`}</Badge>
                </div>
              </CardContent>
            </Card>
          )}

          {/* 2. QR Wizard Step 1: Form */}
          {effectiveView === "qr-form" && (
            <Card>
              <CardHeader
                icon={<ChannelLogo channel="feishu" size="md" variant="tile" />}
                title={t`接入飞书 / Lark 机器人`}
                description={t`在手机或桌面飞书里确认一次，Alex 自动创建机器人，只申请需要的权限，然后连上。`}
                action={
                  <Button
                    size="sm"
                    variant="ghost"
                    icon={<ArrowLeft className="size-3.5" strokeWidth={1.75} />}
                    onClick={() => setViewMode(configured ? "connected" : "empty")}
                  >{t`返回`}</Button>
                }
              />
              <CardContent className="flex flex-col gap-4">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <button
                    type="button"
                    onClick={() => setViewMode("qr-form")}
                    className="flex flex-col gap-1 rounded-xl border border-[var(--primary)] bg-[var(--card)] p-3.5 text-left"
                  >
                    <span className="text-[13px] font-semibold">{t`扫码 / 一键创建（推荐）`}</span>
                    <span className="text-[12px] text-[var(--ink-3)]">{t`不用手动复制密钥，绑定你本人的飞书账号`}</span>
                  </button>
                  <button
                    type="button"
                    onClick={openManualWithSaved}
                    className="flex flex-col gap-1 rounded-xl border border-[var(--border)] bg-[var(--surface)] p-3.5 text-left transition-colors hover:border-[var(--border-strong)]"
                  >
                    <span className="text-[13px] font-semibold">{t`手动接入已有应用`}</span>
                    <span className="text-[12px] text-[var(--ink-3)]">{t`已有自建应用，填写 App ID / App Secret`}</span>
                  </button>
                </div>

                <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                  <div className="flex flex-col gap-1.5">
                    <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`账号区域`}</label>
                    <SegmentedControl
                      size="sm"
                      fullWidth
                      value={regBrand}
                      onChange={(v) => setRegBrand(v === "lark" ? "lark" : "feishu")}
                      options={[
                        { value: "feishu", label: t`飞书国内版` },
                        { value: "lark", label: t`Lark 国际版` },
                      ]}
                    />
                    <span className="text-[11.5px] text-[var(--ink-3)]">{t`扫码后若租户所属区域不同，会自动切换对应域名。`}</span>
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`机器人显示名称`}</label>
                    <TextField
                      value={regBotName}
                      onChange={(e) => setRegBotName(e.target.value)}
                      maxLength={32}
                      placeholder={t`Alex 助理`}
                      aria-label={t`机器人显示名称`}
                    />
                    <span className="text-[11.5px] text-[var(--ink-3)]">{t`群聊与私聊里展示的名称，之后可在开放平台修改。`}</span>
                  </div>
                </div>

                <details className="rounded-xl border border-[var(--hairline)] bg-[var(--surface)] px-3.5 py-2.5 text-[12px]">
                  <summary className="cursor-pointer font-medium text-[var(--ink-2)]">{t`将自动申请哪些最小权限与事件？`}</summary>
                  <div className="mt-2.5 flex flex-col gap-2 text-[var(--ink-2)]">
                    <div className="flex flex-wrap gap-1.5">
                      {RECOMMENDED_SCOPES.map((s) => (
                        <code key={s} className="rounded border border-[var(--border)] bg-[var(--card)] px-1.5 py-0.5 font-mono text-[11px]">
                          {s}
                        </code>
                      ))}
                    </div>
                    <div className="flex flex-wrap gap-1.5">
                      {RECOMMENDED_EVENTS.map((e) => (
                        <code key={e} className="rounded border border-[var(--border)] bg-[var(--card)] px-1.5 py-0.5 font-mono text-[11px]">
                          {e}
                        </code>
                      ))}
                    </div>
                  </div>
                </details>

                <details className="rounded-xl border border-[var(--hairline)] bg-[var(--surface)] px-3.5 py-2.5 text-[12px]">
                  <summary className="cursor-pointer font-medium text-[var(--ink-2)]">{t`高级 / 开发者接入（lark_cli / HTTP 沙箱兼容）`}</summary>
                  <div className="mt-2 flex flex-wrap items-center justify-between gap-2 text-[var(--ink-3)]">
                    <span>{t`保留用于本地开发或 G23–G28 Mock 沙箱；可在手动配置页切换接入模式。`}</span>
                    <Button size="sm" variant="secondary" onClick={openManualWithSaved}>{t`前往手动/高级配置`}</Button>
                  </div>
                </details>

                <div className="flex flex-col items-start gap-3 border-t border-[var(--hairline)] pt-3 sm:flex-row sm:items-center sm:justify-between">
                  <span className="text-[12px] text-[var(--ink-3)]">{t`App Secret 加密保存在 Alex 所在的电脑上，不再显示，也不会交给执行器。`}</span>
                  <Button
                    variant="primary"
                    loading={startRegMut.isPending}
                    disabled={startRegMut.isPending}
                    onClick={() => startRegMut.mutate()}
                  >{t`生成扫码与确认链接`}</Button>
                </div>
              </CardContent>
            </Card>
          )}

          {/* 3. QR Wizard Step 2: Waiting */}
          {effectiveView === "qr-wait" && regSession && (
            <Card>
              <CardHeader
                icon={<ChannelLogo channel="feishu" size="md" variant="tile" />}
                title={t`等待你在${regSession.brand === "lark" ? " Lark " : t`飞书`}中确认创建`}
                description={t`手机扫码或点桌面直达按钮都可以，确认后本页自动进入下一步。`}
                action={
                  <Badge size="sm" tone="info" icon={<Spinner size={11} />}>{t`正在自动轮询`}</Badge>
                }
              />
              <CardContent className="flex flex-col gap-5">
                <div className="grid grid-cols-1 items-center gap-6 md:grid-cols-[204px_minmax(0,1fr)]">
                  <div className="mx-auto flex flex-col items-center gap-2 rounded-xl border border-[var(--border-strong)] bg-white p-3">
                    <div
                      className="size-[168px] [&>svg]:size-full"
                      // Safe: generated strictly server-side by rsc.io/qr from RFC 8628 URL.
                      dangerouslySetInnerHTML={{ __html: regSession.qr_svg }}
                    />
                    <span className="font-mono text-[10.5px] text-[#6b6b6b]">{t`手机扫码一键创建`}</span>
                  </div>

                  <div className="flex min-w-0 flex-col gap-3 text-[13px] text-[var(--ink-2)]">
                    <ol className="m-0 flex list-decimal flex-col gap-1.5 pl-5">
                      <li><Trans><strong>手机端</strong>：打开飞书 / Lark App 扫左侧二维码并确认创建。</Trans></li>
                      <li><Trans><strong>桌面端</strong>：也可以直接点下方「在飞书打开确认」。</Trans></li>
                      <li>{t`确认后自动填好 App ID、App Secret 和你的账号，并连上飞书。`}</li>
                    </ol>

                    <div className="flex flex-wrap items-center gap-2 pt-1">
                      <a
                        href={regSession.create_url}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-[var(--primary)] px-3.5 text-[12.5px] font-medium text-[var(--on-primary)] no-underline hover:bg-[var(--primary-hover)]"
                      >
                        <span>{t`在${regSession.brand === "lark" ? " Lark " : t`飞书`}打开确认`}</span>
                        <ExternalLink className="size-3.5" strokeWidth={1.75} />
                      </a>
                      <Button
                        size="sm"
                        variant="secondary"
                        icon={copiedLink ? <Check className="size-3.5" strokeWidth={1.75} /> : <Copy className="size-3.5" strokeWidth={1.75} />}
                        onClick={() => {
                          void navigator.clipboard?.writeText(regSession.create_url).then(() => {
                            setCopiedLink(true);
                            window.setTimeout(() => setCopiedLink(false), 1500);
                          });
                        }}
                      >
                        {copiedLink ? t`已复制链接` : t`复制链接`}
                      </Button>
                    </div>

                    <div className="flex flex-wrap gap-x-5 gap-y-1 text-[12px] text-[var(--ink-3)]">
                      {regSession.user_code && (
                        <span><Trans>
                          确认码：<strong className="font-mono text-[var(--ink)]">{regSession.user_code}</strong>
                        </Trans></span>
                      )}
                      <span><Trans>
                        有效期剩余：<strong className="font-mono tabular-nums text-[var(--ink)]">{formatCountdown(regSession.expires_at, nowMs)}</strong>
                      </Trans></span>
                      <span className="font-mono">{regSession.domain}</span>
                    </div>
                  </div>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--hairline)] pt-3">
                  <Button size="sm" variant="ghost" onClick={() => setViewMode("qr-form")}>{t`← 返回上一步`}</Button>
                  <Button size="sm" variant="secondary" onClick={openManualWithSaved}>{t`扫不了码？改用手动填写`}</Button>
                </div>
              </CardContent>
            </Card>
          )}

          {/* 4. QR Done */}
          {effectiveView === "qr-done" && (
            <Card>
              <CardHeader
                icon={<ChannelLogo channel="feishu" size="md" variant="tile" />}
                title={t`「${regResult?.display_name || t`Alex 助理`}」已创建并接入`}
                description={t`密钥已加密保存，正在连接飞书。`}
                action={
                  <Badge size="sm" tone={regResult?.last_error ? "danger" : "success"} dot>
                    {regResult?.last_error ? t`需排查` : t`已启动`}
                  </Badge>
                }
              />
              <CardContent className="flex flex-col gap-4">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="rounded-lg border border-[var(--hairline)] bg-[var(--surface)] px-3.5 py-2.5">
                    <div className="text-[11px] text-[var(--ink-3)]">App ID</div>
                    <div className="mt-0.5 font-mono text-[12.5px] font-medium">{maskSecretId(regResult?.app_id)}</div>
                  </div>
                  <div className="rounded-lg border border-[var(--hairline)] bg-[var(--surface)] px-3.5 py-2.5">
                    <div className="text-[11px] text-[var(--ink-3)]">{t`你的飞书账号（OpenID）`}</div>
                    <div className="mt-0.5 font-mono text-[12.5px] font-medium">{maskSecretId(regResult?.owner_open_id)}</div>
                  </div>
                </div>
                <div className="flex items-start gap-2.5 rounded-xl border border-[var(--success)]/30 bg-[var(--success-soft)] px-4 py-3 text-[12.5px]">
                  <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-[var(--success-fg)]" strokeWidth={1.75} />
                  <div>
                    <div className="font-semibold text-[var(--success-fg)]">{t`下一步：发第一条消息验证`}</div>
                    <div className="mt-0.5 text-[var(--ink-2)]"><Trans>
                      打开飞书搜索机器人发一句「你好」，它只回答你本人。拉进群后默认不回答：先在群里 <code className="font-mono">@机器人</code> 一次，再到渠道管理里打开那个群。
                    </Trans></div>
                  </div>
                </div>
                <div className="flex flex-wrap items-center justify-end gap-2 border-t border-[var(--hairline)] pt-3">
                  <span className="mr-auto text-[11.5px] text-[var(--ink-3)]">{t`测试会私聊你一张卡片`}</span>
                  <Button
                    size="sm"
                    variant="secondary"
                    icon={<Send className="size-3.5" strokeWidth={1.75} />}
                    loading={testMsgMut.isPending}
                    onClick={() => testMsgMut.mutate()}
                  >{t`发送测试消息`}</Button>
                  <Button size="sm" variant="primary" onClick={() => setViewMode("connected")}>{t`前往渠道管理`}</Button>
                </div>
              </CardContent>
            </Card>
          )}

          {/* 5. QR Expired / Denied */}
          {effectiveView === "qr-expired" && (
            <Card>
              <CardHeader
                icon={<ChannelLogo channel="feishu" size="md" variant="tile" />}
                title={regEndReason === "denied" ? t`已取消或拒绝创建` : t`确认链接已过期`}
                description={t`飞书一次性创建链接默认 10 分钟有效，未确认不会创建应用或写入凭证。`}
                action={<Badge size="sm" tone="warning" dot>{t`未完成`}</Badge>}
              />
              <CardContent className="flex flex-wrap items-center justify-end gap-2">
                <Button size="sm" variant="secondary" onClick={openManualWithSaved}>{t`改用手动填写`}</Button>
                <Button
                  size="sm"
                  variant="primary"
                  loading={startRegMut.isPending}
                  onClick={() => startRegMut.mutate()}
                >{t`重新生成二维码`}</Button>
              </CardContent>
            </Card>
          )}

          {/* 6. Manual 3-Step Setup */}
          {effectiveView === "manual" && (
            <Card>
              <CardHeader
                icon={<ChannelLogo channel="feishu" size="md" variant="tile" />}
                title={t`手动接入已有飞书 / Lark 应用`}
                description={t`按下面 3 步在开放平台配好后，填写凭证并测试连接。`}
                action={
                  <Button size="sm" variant="ghost" onClick={() => setViewMode("qr-form")}>{t`← 改用一键扫码`}</Button>
                }
              />
              <CardContent className="flex flex-col gap-4">
                <div className="flex gap-3 rounded-xl border border-[var(--hairline)] bg-[var(--surface)] p-4">
                  <span className="inline-flex size-5.5 shrink-0 items-center justify-center rounded-full bg-[var(--primary)] text-[11.5px] font-semibold text-[var(--on-primary)]">
                    1
                  </span>
                  <div className="flex min-w-0 flex-1 flex-col gap-2">
                    <div className="text-[13px] font-semibold">{t`新建企业自建应用并开启「机器人」能力`}</div>
                    <div className="text-[12.5px] text-[var(--ink-3)]">{t`打开开放平台控制台创建应用，在「添加应用能力」里启用「机器人」。`}</div>
                    <div className="flex flex-wrap gap-2">
                      <a
                        href="https://open.feishu.cn/app"
                        target="_blank"
                        rel="noopener noreferrer"
                        className="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border)] bg-[var(--card)] px-2.5 text-[12px] text-[var(--ink)] no-underline hover:bg-[var(--fill)]"
                      >{t`打开飞书开放平台`}{" "}<ExternalLink className="size-3" strokeWidth={1.75} />
                      </a>
                      <a
                        href="https://open.larksuite.com/app"
                        target="_blank"
                        rel="noopener noreferrer"
                        className="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border)] bg-[var(--card)] px-2.5 text-[12px] text-[var(--ink)] no-underline hover:bg-[var(--fill)]"
                      >{t`打开 Lark 控制台`}{" "}<ExternalLink className="size-3" strokeWidth={1.75} />
                      </a>
                    </div>
                  </div>
                </div>

                <div className="flex gap-3 rounded-xl border border-[var(--hairline)] bg-[var(--surface)] p-4">
                  <span className="inline-flex size-5.5 shrink-0 items-center justify-center rounded-full bg-[var(--primary)] text-[11.5px] font-semibold text-[var(--on-primary)]">
                    2
                  </span>
                  <div className="flex min-w-0 flex-1 flex-col gap-2">
                    <div className="text-[13px] font-semibold">{t`批量导入最小权限，事件订阅选「长连接接收」`}</div>
                    <div className="text-[12.5px] text-[var(--ink-3)]"><Trans>
                      在「权限管理 → 批量导入/导出」粘贴下方 JSON；在「事件与回调」选择<strong>使用长连接接收事件</strong>（无需填 Webhook URL），订阅 <code className="font-mono">im.message.receive_v1</code> 与 <code className="font-mono">im.message.recalled_v1</code>，最后<strong>创建版本并发布</strong>。
                    </Trans></div>
                    <p className="m-0 text-[12.5px] text-[var(--ink-2)] [overflow-wrap:anywhere]">
                      {t`要让 Alex 收到私聊里的 OK，请开通 im:message.reactions:read 并订阅 im.message.reaction.created_v1。点 OK 不会批准操作，审批请用卡片上的按钮。`}
                    </p>
                    <CodeBlock code={scopesJSON} language="json" filename="scopes.json" wrap maxHeight={210} />
                  </div>
                </div>

                <div className="flex gap-3 rounded-xl border border-[var(--hairline)] bg-[var(--surface)] p-4">
                  <span className="inline-flex size-5.5 shrink-0 items-center justify-center rounded-full bg-[var(--primary)] text-[11.5px] font-semibold text-[var(--on-primary)]">
                    3
                  </span>
                  <div className="flex min-w-0 flex-1 flex-col gap-3">
                    <div className="text-[13px] font-semibold">{t`填写凭证并测试连接`}</div>

                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="flex flex-col gap-1">
                        <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`账号区域`}</label>
                        <SegmentedControl
                          size="sm"
                          fullWidth
                          value={manualBrand}
                          onChange={(v) => setManualBrand(v === "lark" ? "lark" : "feishu")}
                          options={[
                            { value: "feishu", label: t`飞书国内版` },
                            { value: "lark", label: t`Lark 国际版` },
                          ]}
                        />
                      </div>
                      <div className="flex flex-col gap-1">
                        <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`显示名称`}</label>
                        <TextField value={manualName} onChange={(e) => setManualName(e.target.value)} aria-label={t`机器人名称`} />
                      </div>
                    </div>

                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="flex flex-col gap-1">
                        <label className="text-[12px] font-medium text-[var(--ink-2)]">App ID</label>
                        <TextField
                          className="font-mono"
                          value={manualAppID}
                          onChange={(e) => setManualAppID(e.target.value)}
                          placeholder="cli_a1b2c3d4e5f6"
                          aria-label="App ID"
                        />
                      </div>
                      <div className="flex flex-col gap-1">
                        <label className="text-[12px] font-medium text-[var(--ink-2)]">App Secret</label>
                        <TextField
                          type="password"
                          className="font-mono"
                          value={manualSecret}
                          onChange={(e) => setManualSecret(e.target.value)}
                          placeholder={savedCfg?.has_app_secret ? t`已加密保存，留空就不改` : t`输入后加密保存`}
                          aria-label="App Secret"
                        />
                      </div>
                    </div>

                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="flex flex-col gap-1">
                        <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`你的飞书账号（OpenID）`}</label>
                        <TextField
                          className="font-mono"
                          value={manualOwner}
                          onChange={(e) => setManualOwner(e.target.value)}
                          placeholder={t`ou_xxx（只听这个账号的）`}
                          aria-label={t`你的飞书账号（OpenID）`}
                        />
                        {!manualOwner.trim() && manualMode !== "http" && (
                          <span className="text-[11.5px] text-[var(--attention-fg)]">{t`不填的话机器人谁都不理。不知道编号就先保存，再私聊机器人一句，回渠道页点「这是我」。`}</span>
                        )}
                      </div>
                      <div className="flex flex-col gap-1">
                        <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`默认执行档位`}</label>
                        <Select
                          size="sm"
                          value={manualTier}
                          options={tierOptions}
                          onChange={setManualTier}
                          aria-label={t`飞书默认档位`}
                        />
                        {disabledTiers.has(manualTier) && <span className="text-[12px] text-[var(--attention-fg)]">{t`默认档位的候选已移除，请恢复或更换候选。`}</span>}
                      </div>
                    </div>

                    <div className="flex flex-col gap-1.5">
                      <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`消息展示模式`}</label>
                      <SegmentedControl
                        size="sm"
                        fullWidth
                        value={manualShowProcess ? "true" : "false"}
                        onChange={(v) => setManualShowProcess(v === "true")}
                        options={[
                          { value: "true", label: t`流式过程卡片` },
                          { value: "false", label: t`简洁结果卡片` },
                        ]}
                      />
                      <span className="text-[11.5px] text-[var(--ink-3)]">
                        {manualShowProcess ? t`边做边更新卡片，步骤可以展开，也能中途停下` : t`做的时候用表情示意，做完发一张卡片`}{" · "}
                        <Trans>也可在飞书私聊发送 <code className="font-mono">/process on</code> 或 <code className="font-mono">/process off</code> 随时切换</Trans>
                      </span>
                    </div>

                    <details className="rounded-lg border border-[var(--hairline)] bg-[var(--card)] px-3 py-2 text-[12px]">
                      <summary className="cursor-pointer font-medium text-[var(--ink-2)]">{t`高级：接入模式`}</summary>
                      <div className="mt-2.5 grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <div className="flex flex-col gap-1">
                          <label className="text-[11.5px] text-[var(--ink-3)]">{t`运行模式`}</label>
                          <Select
                            size="sm"
                            aria-label={t`运行模式`}
                            value={manualMode}
                            onChange={(v) => setManualMode(v as "ws" | "lark_cli" | "http")}
                            options={[
                              { value: "ws", label: t`ws（推荐：原生 OpenLark 长连接）` },
                              { value: "lark_cli", label: t`lark_cli（复用本机 CLI）` },
                              { value: "http", label: t`http（Mock / OpenAPI 沙箱）` },
                            ]}
                          />
                        </div>
                        {manualMode === "http" && (
                          <div className="flex flex-col gap-1">
                            <label className="text-[11.5px] text-[var(--ink-3)]">Sandbox Base URL</label>
                            <TextField
                              value={manualBaseURL}
                              onChange={(e) => setManualBaseURL(e.target.value)}
                              placeholder="http://127.0.0.1:19000"
                            />
                          </div>
                        )}
                        <div className="flex flex-col gap-1">
                          <label className="text-[11.5px] text-[var(--ink-3)]">{t`群里 @ 它时带上最近几条消息`}</label>
                          <TextField
                            type="number"
                            value={manualWindow}
                            error={!validWindow(manualWindow) && t`请填正整数`}
                            onChange={(e) => setManualWindow(e.target.value)}
                          />
                        </div>
                      </div>
                    </details>

                    {testResult && (
                      <div
                        className={`rounded-xl border px-3.5 py-2.5 text-[12.5px] ${
                          testResult.ok
                            ? "border-[var(--success)]/30 bg-[var(--success-soft)] text-[var(--success-fg)]"
                            : "border-[var(--danger)]/35 bg-[var(--danger-soft)] text-[var(--danger-fg)]"
                        }`}
                      >
                        {testResult.ok ? (
                          <div>
                            <div className="font-semibold">{t`测试连接通过`}</div>
                            <div className="mt-0.5 text-[var(--ink-2)]">{t`已识别 Bot：`}<strong>{testResult.bot_name || t`飞书机器人`}</strong>
                              {testResult.bot_open_id && (
                                <span className="ml-1 font-mono text-[11.5px]">({testResult.bot_open_id})</span>
                              )}
                            </div>
                          </div>
                        ) : (
                          <div>
                            <div className="font-semibold">{t`测试未通过${testResult.code ? ` (code ${testResult.code})` : ""}：`}{testResult.error}
                            </div>
                            {testResult.hint && <div className="mt-0.5 text-[var(--ink-2)]">{testResult.hint}</div>}
                          </div>
                        )}
                      </div>
                    )}

                    <div>
                      <Button
                        size="sm"
                        variant="secondary"
                        loading={testConnMut.isPending}
                        onClick={() => testConnMut.mutate()}
                      >{t`测试连接`}</Button>
                    </div>
                  </div>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--hairline)] pt-3">
                  <Button size="sm" variant="ghost" onClick={() => setViewMode(configured ? "connected" : "empty")}>{t`取消`}</Button>
                  <Button
                    variant="primary"
                    loading={saveManualMut.isPending}
                    disabled={!savedCfg || disabledTiers.has(manualTier) || saveManualMut.isPending || !manualReady || !validWindow(manualWindow)}
                    onClick={() => saveManualMut.mutate()}
                  >
                    {t`保存并启动`}
                  </Button>
                </div>
              </CardContent>
            </Card>
          )}

          {/* 7. Connected Management + Fault Banner */}
          {effectiveView === "connected" && status && (
            <>
              {(status.needs_owner || status.refused_dm) && (
                <OwnerMissing status={status} groupsOpen={!!savedCfg?.allowed_chat_ids?.length} onEdit={openManualWithSaved} />
              )}
              {status.last_error && (
                <div className="flex flex-col gap-3 rounded-xl border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-4 py-3 text-[12.5px] sm:flex-row sm:items-start">
                  <div className="flex min-w-0 flex-1 items-start gap-3">
                    <AlertTriangle className="mt-0.5 size-4 shrink-0 text-[var(--danger-fg)]" strokeWidth={1.75} />
                    <div className="min-w-0 flex-1">
                      <div className="font-semibold text-[var(--danger-fg)]">{t`飞书连接异常，需要排查或重连`}</div>
                      <div className="mt-0.5 text-[var(--ink-2)]">{t`请确认开放平台已开启「使用长连接接收事件」并发布包含所需权限的版本。`}</div>
                      <details className="mt-2">
                        <summary className="cursor-pointer text-[11.5px] text-[var(--ink-3)]">{t`查看原始诊断`}</summary>
                        <div className="mt-1.5">
                          <CodeBlock code={status.last_error} language="text" filename="feishu-ws.log" wrap maxHeight={140} />
                        </div>
                      </details>
                    </div>
                  </div>
                  <div className="flex shrink-0 flex-wrap gap-2">
                    <Button
                      size="sm"
                      variant="primary"
                      icon={<RefreshCw className="size-3.5" strokeWidth={1.75} />}
                      loading={toggleRunMut.isPending}
                      onClick={() => toggleRunMut.mutate(false)}
                    >{t`立即重连`}</Button>
                    <Button size="sm" variant="secondary" onClick={openManualWithSaved}>{t`修复向导`}</Button>
                  </div>
                </div>
              )}

              <Card>
                <div className="grid grid-cols-[auto_1fr] gap-x-2.5 gap-y-2 border-b border-[var(--hairline)] px-[18px] py-3.5 sm:flex sm:items-start sm:justify-between sm:gap-3">
                  <div className="contents sm:flex sm:min-w-0 sm:flex-1 sm:items-start sm:gap-2.5">
                    <div className="shrink-0">
                      <ChannelLogo channel="feishu" size="md" variant="tile" />
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="text-[14px] font-semibold leading-[1.35] text-[var(--ink)]">
                        {status.display_name || t`Alex 飞书机器人`}
                      </div>
                      <div className="mt-0.5 text-[12px] leading-[1.45] text-[var(--ink-3)]">
                        {t`密钥加密保存在 Alex 所在的电脑上`}
                      </div>
                    </div>
                  </div>
                  <div className="col-start-2 flex shrink-0 flex-wrap items-center gap-2 sm:col-start-auto sm:pt-0.5">
                    <Badge size="sm" tone={status.running ? "success" : status.last_error ? "danger" : "neutral"} dot>
                      {status.running ? t`运行中` : status.last_error ? t`连接异常` : t`已停止`}
                    </Badge>
                    <Badge size="sm">{status.brand === "lark" ? t`Lark 国际版` : t`飞书国内版`}</Badge>
                  </div>
                </div>
                <CardContent className="flex flex-col gap-4">
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="rounded-lg border border-[var(--hairline)] bg-[var(--surface)] px-3.5 py-2.5">
                      <div className="text-[11px] text-[var(--ink-3)]">App ID</div>
                      <div className="mt-0.5 font-mono text-[12.5px] font-medium">{maskSecretId(status.app_id)}</div>
                    </div>
                    <div className="rounded-lg border border-[var(--hairline)] bg-[var(--surface)] px-3.5 py-2.5">
                      <div className="text-[11px] text-[var(--ink-3)]">{t`你的飞书账号（OpenID）`}</div>
                      <div className="mt-0.5 font-mono text-[12.5px] font-medium">{maskSecretId(status.owner_open_id)}</div>
                    </div>
                  </div>

                  <Groups nameless={status.nameless} />

                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="flex flex-col gap-1">
                      <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`群里 @ 它时带上最近几条消息`}</label>
                      <TextField
                        type="number"
                        value={quickWindow}
                        error={!validWindow(quickWindow) && t`请填正整数`}
                        onChange={(e) => {
                          setQuickDirty(true);
                          setQuickWindow(e.target.value);
                        }}
                        aria-label={t`群里 @ 它时带上最近几条消息`}
                      />
                    </div>
                    <div className="flex flex-col gap-1">
                      <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`默认执行档位`}</label>
                      <Select
                        size="sm"
                        value={quickTier}
                        options={tierOptions}
                        onChange={(v) => {
                          setQuickDirty(true);
                          setQuickTier(v);
                        }}
                        aria-label={t`飞书默认执行档位`}
                      />
                      {disabledTiers.has(quickTier) && <span className="text-[12px] text-[var(--attention-fg)]">{t`默认档位的候选已移除，请恢复或更换候选。`}</span>}
                    </div>
                    <div className="flex flex-col gap-1.5 sm:col-span-2">
                      <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`消息展示模式`}</label>
                      <div className="flex flex-col gap-1.5 sm:flex-row sm:items-center sm:gap-3">
                        <div className="w-full sm:w-[260px] sm:shrink-0">
                          <SegmentedControl
                            size="sm"
                            fullWidth
                            value={quickShowProcess ? "true" : "false"}
                            onChange={(v) => {
                              setQuickDirty(true);
                              setQuickShowProcess(v === "true");
                            }}
                            options={[
                              { value: "true", label: t`流式过程卡片` },
                              { value: "false", label: t`简洁结果卡片` },
                            ]}
                          />
                        </div>
                        <span className="text-[11.5px] text-[var(--ink-3)]">
                          {quickShowProcess ? t`边做边更新卡片，步骤可以展开，也能中途停下` : t`做的时候用表情示意，做完发一张卡片`}{" · "}
                          <Trans>也可在飞书私聊发送 <code className="font-mono">/process on</code> 或 <code className="font-mono">/process off</code> 随时切换</Trans>
                        </span>
                      </div>
                    </div>
                  </div>

                  <PrivateNoticesSwitch />

                  {(adding || !!status.lacks?.length) && (
                    <section aria-label={t`补权限`} className="flex flex-col gap-3 border-t border-[var(--hairline)] pt-3">
                      {adding ? (
                        <FeishuScan again begin={() => api.startFeishuRegister({ again: true })} ask={api.pollFeishuRegister} onEnd={added} />
                      ) : (
                        <>
                          <p className="m-0 text-[12.5px] leading-relaxed text-[var(--ink-2)]" title={status.lacks?.join("\n")}>
                            {t`这个机器人建得早，比现在新建的少 ${status.lacks?.length ?? 0} 项权限。群里后来才补上的 @、有人撤回消息、它被拉进群，这些它可能收不到。`}
                          </p>
                          {status.lacks?.some((item) => item === "im:message.reactions:read" || item === "im.message.reaction.created_v1") && (
                            <p className="m-0 text-[12.5px] text-[var(--ink-2)] [overflow-wrap:anywhere]">
                              {t`私聊里的 OK 还收不到。请补齐表情读取权限和事件订阅。点 OK 不会批准操作。`}
                            </p>
                          )}
                          <Button className="self-start" size="sm" variant="secondary" onClick={() => setAdding(true)}>{t`补权限`}</Button>
                        </>
                      )}
                    </section>
                  )}

                  <div className="flex flex-col gap-2 border-t border-[var(--hairline)] pt-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap gap-2">
                        <Button
                          size="sm"
                          variant="secondary"
                          icon={<Send className="size-3.5" strokeWidth={1.75} />}
                          loading={testMsgMut.isPending}
                          onClick={() => testMsgMut.mutate()}
                        >{t`发送测试消息`}</Button>
                        <Button
                          size="sm"
                          variant="secondary"
                          loading={toggleRunMut.isPending}
                          onClick={() => toggleRunMut.mutate(status.running)}
                        >
                          {status.running ? t`停止监听` : t`启动监听`}
                        </Button>
                        {quickDirty && (
                          <Button
                            size="sm"
                            variant="primary"
                            loading={saveQuickMut.isPending}
                            disabled={!savedCfg || disabledTiers.has(quickTier) || saveQuickMut.isPending || !validWindow(quickWindow)}
                            onClick={() => saveQuickMut.mutate()}
                          >{t`保存设置`}</Button>
                        )}
                      </div>

                      <div className="flex flex-wrap items-center gap-2">
                        <Button size="sm" variant="secondary" onClick={openManualWithSaved}>{t`编辑配置`}</Button>
                        {confirmUnbind ? (
                          <>
                            <Button size="sm" variant="ghost" onClick={() => setConfirmUnbind(false)}>{t`取消`}</Button>
                            <Button
                              size="sm"
                              variant="destructive"
                              icon={<Trash2 className="size-3.5" strokeWidth={1.75} />}
                              loading={unbindMut.isPending}
                              onClick={() => unbindMut.mutate()}
                            >{t`确认解绑`}</Button>
                          </>
                        ) : (
                          <Button size="sm" variant="ghost" onClick={() => setConfirmUnbind(true)}>{t`解绑`}</Button>
                        )}
                      </div>
                    </div>
                    <span className="text-[11.5px] text-[var(--ink-3)]">{t`「发送测试消息」会私聊你一张卡片。`}</span>
                    {moreBots && <span className="text-[11.5px] text-[var(--ink-3)]">{t`停止监听或解绑以后，其他档案绑定的机器人也一起断开。`}</span>}
                  </div>
                </CardContent>
              </Card>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
