import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Check,
  Copy,
  ExternalLink,
  MessageSquare,
  PanelLeft,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Send,
  Shield,
  Square,
  Trash2,
  X,
} from "lucide-react";
import {
  api,
  type AccessTokenDTO,
  type CapabilityProfileDTO,
  type ChannelFieldSpecDTO,
  type ChannelInstanceDTO,
  type ChannelMaskDTO,
  type ChannelPluginDTO,
  type ChannelWizardSessionDTO,
  type HubSettingsDTO,
  type NodeDTO,
  type SessionDTO,
  type SpaceDTO,
  type ThreadDTO,
} from "../api/client";
import { findSpaceById, getSpaceToneStyle, resolveDefaultSpaceId } from "../lib/spaces";
import { TimersPanel } from "../components/settings/AgentsTimersPanel";
import { ChannelMasksPanel } from "../components/settings/ChannelMasksPanel";
import { CapabilitiesPanel } from "../components/settings/CapabilitiesPanel";
import { OwnerProfilePanel } from "../components/settings/OwnerProfilePanel";
import { MediaSettingsPanel } from "../components/settings/MediaSettingsPanel";
import {
  TriageSettingsPanel,
  computeTriageSummary,
  type TriageStatusSummary,
} from "../components/settings/TriageSettingsPanel";
import { formatRelativeTime } from "../lib/format";
import { SlidingTabs } from "../components/ade/SlidingTabs";
import { SourceGlyph } from "../components/ade/SourceBadge";
import { Button } from "../components/beautifui/Button";
import { ValuePill } from "../components/beautifui/ValuePill";

interface SettingsViewProps {
  spaces?: SpaceDTO[];
  defaultSpaceId?: string;
  nodes: NodeDTO[];
  threads: ThreadDTO[];
  showSidebarToggle?: boolean;
  onExpandSidebar?: () => void;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
  onChannelsChanged: (instances: ChannelInstanceDTO[], plugins: ChannelPluginDTO[]) => void;
  onSpaceUpdated?: (updated: SpaceDTO) => void;
  onSessionInvalidated: () => void;
}

type SettingsTab =
  | "owner"
  | "triage"
  | "media"
  | "channels"
  | "masks"
  | "capabilities"
  | "timers"
  | "tokens"
  | "general";
type AddMode = "wizard" | "manual" | "external";

function readInitialTab(): SettingsTab {
  try {
    const t = new URLSearchParams(window.location.search).get("tab");
    if (
      t === "owner" ||
      t === "triage" ||
      t === "media" ||
      t === "channels" ||
      t === "masks" ||
      t === "capabilities" ||
      t === "timers" ||
      t === "tokens" ||
      t === "general"
    ) {
      return t;
    }
  } catch {
    // ignore
  }
  return "owner";
}

function maskID(val: unknown): string {
  if (typeof val !== "string") return "";
  const s = val.trim();
  if (s.length <= 12) return s;
  return `${s.slice(0, 8)}…${s.slice(-4)}`;
}

function cfgStr(cfg: Record<string, unknown>, key: string): string {
  const v = cfg[key];
  return typeof v === "string" ? v.trim() : "";
}

function cfgBool(cfg: Record<string, unknown>, key: string, fallback: boolean): boolean {
  const v = cfg[key];
  if (typeof v === "boolean") return v;
  if (typeof v === "string") {
    if (v.toLowerCase() === "true") return true;
    if (v.toLowerCase() === "false") return false;
  }
  return fallback;
}

function tokenStatus(t: AccessTokenDTO): { label: string; tone: "green" | "red" | "orange"; inactive: boolean } {
  if (t.revoked_at) return { label: "revoked", tone: "red", inactive: true };
  if (t.expires_at && Date.parse(t.expires_at) < Date.now()) {
    return { label: "expired", tone: "orange", inactive: true };
  }
  return { label: "active", tone: "green", inactive: false };
}

function instanceStatusMeta(status: ChannelInstanceDTO["status"]): {
  label: string;
  tone: "green" | "orange" | "red" | "neutral";
} {
  switch (status) {
    case "connected":
      return { label: "在线", tone: "green" };
    case "starting":
      return { label: "启动中", tone: "orange" };
    case "error":
      return { label: "连接异常", tone: "red" };
    default:
      return { label: "已停用", tone: "neutral" };
  }
}

export default function SettingsView({
  spaces = [],
  defaultSpaceId = "",
  nodes,
  threads,
  showSidebarToggle = false,
  onExpandSidebar,
  onNotify,
  onChannelsChanged,
  onSpaceUpdated,
  onSessionInvalidated,
}: SettingsViewProps) {
  const fallbackSpace = defaultSpaceId || resolveDefaultSpaceId(spaces);
  const [tab, setTab] = useState<SettingsTab>(readInitialTab);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  const [triageSummary, setTriageSummary] = useState<TriageStatusSummary>({
    tone: "amber",
    label: "加载中",
  });
  const [timersCount, setTimersCount] = useState<number>(0);

  // Sync sub-tab query parameter cleanly while inside Settings.
  useEffect(() => {
    try {
      const url = new URL(window.location.href);
      if (url.searchParams.get("s") === "settings") {
        if (tab === "triage") url.searchParams.delete("tab");
        else url.searchParams.set("tab", tab);
        window.history.replaceState(null, "", url.pathname + url.search + url.hash);
      }
    } catch {
      // ignore
    }
  }, [tab]);

  const copyText = async (key: string, value: string, label = "已复制") => {
    try {
      await navigator.clipboard.writeText(value);
      setCopiedKey(key);
      onNotify("success", label);
      window.setTimeout(() => setCopiedKey((cur) => (cur === key ? null : cur)), 1800);
    } catch {
      onNotify("error", "复制失败，请手动选中文本复制");
    }
  };

  // ---------------- CHANNELS STATE ----------------
  const [plugins, setPlugins] = useState<ChannelPluginDTO[]>([]);
  const [instances, setInstances] = useState<ChannelInstanceDTO[]>([]);
  const [loadingChannels, setLoadingChannels] = useState(false);
  const [busyInstanceId, setBusyInstanceId] = useState<string | null>(null);
  const [externalReveal, setExternalReveal] = useState<{
    name: string;
    token: string;
    command: string;
  } | null>(null);

  // Modal state for adding / editing an instance
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<ChannelInstanceDTO | null>(null);
  const [selectedPluginId, setSelectedPluginId] = useState("feishu");
  const [addMode, setAddMode] = useState<AddMode>("wizard");
  const [displayName, setDisplayName] = useState("");
  const [channelMaskId, setChannelMaskId] = useState("");
  const [autoEnable, setAutoEnable] = useState(true);
  const [masks, setMasks] = useState<ChannelMaskDTO[]>([]);
  const [loadingMasks, setLoadingMasks] = useState(false);
  const [capabilities, setCapabilities] = useState<CapabilityProfileDTO[]>([]);
  const [loadingCapabilities, setLoadingCapabilities] = useState(false);

  const loadMasks = useCallback(async () => {
    setLoadingMasks(true);
    try {
      const list = await api.listChannelMasks();
      setMasks(list);
    } catch {
      // keep existing state on transient error
    } finally {
      setLoadingMasks(false);
    }
  }, []);

  const loadCapabilities = useCallback(async () => {
    setLoadingCapabilities(true);
    try {
      const list = await api.listCapabilities();
      setCapabilities(list);
    } catch {
      // keep existing state on transient error
    } finally {
      setLoadingCapabilities(false);
    }
  }, []);

  useEffect(() => {
    void loadMasks();
    void loadCapabilities();
  }, [loadMasks, loadCapabilities]);
  const [formConfig, setFormConfig] = useState<Record<string, unknown>>({});
  const [formSecrets, setFormSecrets] = useState<Record<string, string>>({});
  const [savingChannel, setSavingChannel] = useState(false);

  // One-click registration wizard state
  const [wizardBotName, setWizardBotName] = useState("Alex");
  const [wizardSession, setWizardSession] = useState<ChannelWizardSessionDTO | null>(null);
  const [wizardStarting, setWizardStarting] = useState(false);
  const [wizardStatusText, setWizardStatusText] = useState("");
  const wizardPollingRef = useRef(false);

  const activePlugin = useMemo(
    () => plugins.find((p) => p.id === selectedPluginId) ?? plugins[0] ?? null,
    [plugins, selectedPluginId],
  );

  const loadChannels = useCallback(async () => {
    setLoadingChannels(true);
    try {
      const [plugs, insts] = await Promise.all([
        api.listChannelPlugins(),
        api.listChannelInstances(),
      ]);
      setPlugins(plugs);
      setInstances(insts);
      onChannelsChanged(insts, plugs);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "加载渠道配置失败");
    } finally {
      setLoadingChannels(false);
    }
  }, [onChannelsChanged, onNotify]);

  // ---------------- TOKENS & SESSIONS STATE ----------------
  const [tokens, setTokens] = useState<AccessTokenDTO[]>([]);
  const [sessions, setSessions] = useState<SessionDTO[]>([]);
  const [showEphemeral, setShowEphemeral] = useState(false);
  const [newTokName, setNewTokName] = useState("");
  const [newTokScope, setNewTokScope] = useState("api:full");
  const [newTokTTL, setNewTokTTL] = useState("2592000");
  const [creatingTok, setCreatingTok] = useState(false);
  const [revealedToken, setRevealedToken] = useState<{ name: string; token: string } | null>(null);
  const [revokingOthers, setRevokingOthers] = useState(false);

  const loadTokensAndSessions = useCallback(async () => {
    try {
      const [toks, sess] = await Promise.all([
        api.listAccessTokens(showEphemeral),
        api.listAuthSessions(false),
      ]);
      setTokens(toks);
      setSessions(sess);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "加载令牌列表失败");
    }
  }, [showEphemeral, onNotify]);

  // ---------------- GENERAL SETTINGS STATE ----------------
  const [hubSettings, setHubSettings] = useState<HubSettingsDTO | null>(null);
  const [publicWebURL, setPublicWebURL] = useState("");
  const [maxRunUSD, setMaxRunUSD] = useState("");
  const [maxMatterUSD, setMaxMatterUSD] = useState("");
  const [maxDailyUSD, setMaxDailyUSD] = useState("");
  const [savingSettings, setSavingSettings] = useState(false);

  const loadHubSettings = useCallback(async () => {
    try {
      const s = await api.getHubSettings();
      setHubSettings(s);
      setPublicWebURL(s.public_web_url || "");
      setMaxRunUSD(String(s.max_run_cost_usd));
      setMaxMatterUSD(String(s.max_matter_cost_usd));
      setMaxDailyUSD(String(s.max_daily_cost_usd));
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "加载 Hub 设置失败");
    }
  }, [onNotify]);

  // Hydrate all sidebar health summaries once on Settings mount.
  useEffect(() => {
    void loadChannels();
    void loadHubSettings();
    void loadTokensAndSessions();
    void api
      .getTriageSettings()
      .then((cfg) => setTriageSummary(computeTriageSummary(cfg)))
      .catch(() => {});
    void api
      .listScheduledTimers()
      .then((list) => setTimersCount(list.length))
      .catch(() => {});
  }, [loadChannels, loadHubSettings, loadTokensAndSessions]);

  useEffect(() => {
    if (tab === "channels") void loadChannels();
    if (tab === "tokens") void loadTokensAndSessions();
    if (tab === "general") void loadHubSettings();
  }, [tab, loadChannels, loadTokensAndSessions, loadHubSettings]);

  // Close modal on Escape
  useEffect(() => {
    if (!modalOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setModalOpen(false);
        setWizardSession(null);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [modalOpen]);

  // Poll active one-click registration wizard session while modal is open
  useEffect(() => {
    if (!modalOpen || !wizardSession || editing || addMode !== "wizard") return;
    const intervalMs = Math.max(wizardSession.interval_sec || 3, 3) * 1000;
    const timer = window.setInterval(() => {
      if (wizardPollingRef.current) return;
      wizardPollingRef.current = true;
      void api
        .pollChannelWizard(wizardSession.plugin_id, wizardSession.session_id, {
          display_name: displayName.trim() || undefined,
          enabled: autoEnable,
          config: formConfig,
        })
        .then(async (res) => {
          if (res.message) setWizardStatusText(res.message);
          if (res.status === "completed") {
            setWizardSession(null);
            setModalOpen(false);
            onNotify(
              "success",
              `已创建并接入机器人 ${res.instance?.display_name || res.bot_name || ""}`,
            );
            await loadChannels();
          } else if (res.status === "expired" || res.status === "error") {
            setWizardSession(null);
            onNotify("error", res.message || "一键创建未完成，请重试");
          }
        })
        .catch((err) => {
          setWizardStatusText(err instanceof Error ? err.message : "轮询失败");
        })
        .finally(() => {
          wizardPollingRef.current = false;
        });
    }, intervalMs);
    return () => {
      window.clearInterval(timer);
      wizardPollingRef.current = false;
    };
  }, [
    modalOpen,
    wizardSession,
    editing,
    addMode,
    displayName,
    wizardBotName,
    autoEnable,
    formConfig,
    loadChannels,
    onNotify,
  ]);

  const buildDefaults = (plug: ChannelPluginDTO | null): Record<string, unknown> => {
    const out: Record<string, unknown> = {};
    if (!plug) return out;
    for (const f of plug.fields) {
      if (f.kind === "secret") continue;
      if (f.kind === "bool") out[f.key] = f.default === "true";
      else if (f.default) out[f.key] = f.default;
    }
    return out;
  };

  const openAddModal = (pluginId = "feishu") => {
    const plug = plugins.find((p) => p.id === pluginId) ?? plugins[0] ?? null;
    setEditing(null);
    setSelectedPluginId(plug?.id ?? pluginId);
    setAddMode(plug?.supports_wizard ? "wizard" : "manual");
    const suggestedIndex = instances.filter((i) => i.plugin_id === (plug?.id ?? pluginId)).length + 1;
    setDisplayName("");
    setChannelMaskId("");
    setWizardBotName(suggestedIndex === 1 ? "Alex" : `Alex ${suggestedIndex}`);
    setAutoEnable(true);
    setFormConfig({ ...buildDefaults(plug), default_space_id: fallbackSpace });
    setFormSecrets({});
    setWizardSession(null);
    setWizardStatusText("");
    setModalOpen(true);
  };

  const openEditModal = (inst: ChannelInstanceDTO) => {
    const plug = plugins.find((p) => p.id === inst.plugin_id) ?? null;
    setEditing(inst);
    setSelectedPluginId(inst.plugin_id);
    setAddMode(inst.mode === "external" ? "external" : "manual");
    setDisplayName(inst.display_name);
    setChannelMaskId(inst.mask_id ?? "");
    setAutoEnable(inst.enabled);
    const merged = { ...buildDefaults(plug), ...(inst.config ?? {}) };
    if (typeof merged.default_space_id !== "string" || !merged.default_space_id.trim()) {
      merged.default_space_id = fallbackSpace;
    }
    setFormConfig(merged);
    setFormSecrets({});
    setWizardSession(null);
    setWizardStatusText("");
    setModalOpen(true);
  };

  const handleStartWizard = async () => {
    if (!activePlugin || wizardStarting) return;
    setWizardStarting(true);
    setWizardStatusText("");
    try {
      const sess = await api.startChannelWizard(
        activePlugin.id,
        wizardBotName.trim() || displayName.trim() || "Alex",
      );
      setWizardSession(sess);
      setWizardStatusText("链接已生成，请在飞书 App 打开确认；页面会自动检测并保存加密密钥…");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "生成创建链接失败");
    } finally {
      setWizardStarting(false);
    }
  };

  const handleSaveChannel = async () => {
    if (savingChannel) return;
    const nonEmptySecrets: Record<string, string> = {};
    for (const [k, v] of Object.entries(formSecrets)) {
      if (v.trim()) nonEmptySecrets[k] = v.trim();
    }
    setSavingChannel(true);
    try {
      if (editing) {
        const updated = await api.updateChannelInstance(editing.id, {
          display_name: displayName.trim(),
          mask_id: channelMaskId,
          mode: addMode === "external" ? "external" : "managed",
          enabled: autoEnable,
          config: formConfig,
          secrets: Object.keys(nonEmptySecrets).length > 0 ? nonEmptySecrets : undefined,
        });
        onNotify("success", `已更新渠道实例 ${updated.display_name}`);
      } else {
        const res = await api.createChannelInstance({
          plugin_id: selectedPluginId,
          display_name: displayName.trim() || undefined,
          mask_id: channelMaskId || undefined,
          mode: addMode === "external" ? "external" : "managed",
          enabled: autoEnable,
          config: formConfig,
          secrets: Object.keys(nonEmptySecrets).length > 0 ? nonEmptySecrets : undefined,
        });
        if (res.external_hub_token && res.external_command) {
          setExternalReveal({
            name: res.instance.display_name,
            token: res.external_hub_token,
            command: res.external_command,
          });
        }
        onNotify("success", `已创建渠道实例 ${res.instance.display_name}`);
      }
      setModalOpen(false);
      setWizardSession(null);
      await loadChannels();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存渠道实例失败");
    } finally {
      setSavingChannel(false);
    }
  };

  const handleToggleInstance = async (inst: ChannelInstanceDTO) => {
    setBusyInstanceId(inst.id);
    try {
      if (inst.enabled && inst.status !== "stopped") {
        await api.stopChannelInstance(inst.id);
        onNotify("info", `已停用 ${inst.display_name}`);
      } else {
        await api.startChannelInstance(inst.id);
        onNotify("success", `已启动 ${inst.display_name}`);
      }
      await loadChannels();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "切换状态失败");
    } finally {
      setBusyInstanceId(null);
    }
  };

  const handleTestInstance = async (inst: ChannelInstanceDTO) => {
    setBusyInstanceId(inst.id);
    try {
      const res = await api.testChannelInstance(inst.id, true);
      onNotify(res.ok ? "success" : "error", res.detail);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "测试失败");
    } finally {
      setBusyInstanceId(null);
    }
  };

  const handleDeleteInstance = async (inst: ChannelInstanceDTO) => {
    const ok = window.confirm(
      `确认删除渠道实例「${inst.display_name}」(${inst.source_channel})？\n将同时停止运行、清除 Vault 中的加密密钥并吊销其专属 Hub Token。`,
    );
    if (!ok) return;
    setBusyInstanceId(inst.id);
    try {
      await api.deleteChannelInstance(inst.id);
      onNotify("info", `已删除 ${inst.display_name} 并吊销其令牌`);
      await loadChannels();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "删除失败");
    } finally {
      setBusyInstanceId(null);
    }
  };

  // ---------------- TOKEN HANDLERS ----------------
  const handleCreateToken = async () => {
    if (!newTokName.trim() || creatingTok) return;
    setCreatingTok(true);
    try {
      const ttl = Number.parseInt(newTokTTL, 10) || 0;
      const res = await api.createAccessToken({
        name: newTokName.trim(),
        scopes: [newTokScope],
        ttl_seconds: ttl,
      });
      setRevealedToken({ name: res.metadata.name, token: res.token });
      setNewTokName("");
      onNotify("success", `已签发令牌 ${res.metadata.name}`);
      await loadTokensAndSessions();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "创建令牌失败");
    } finally {
      setCreatingTok(false);
    }
  };

  const handleRevokeToken = async (tok: AccessTokenDTO) => {
    const msg = tok.is_current
      ? `警告：「${tok.name}」是你当前登录使用的令牌！\n撤销后将同时注销 ${tok.active_sessions} 个关联浏览器会话并立即退出登录。`
      : `确认撤销令牌「${tok.name}」？\n将同时级联注销 ${tok.active_sessions} 个关联浏览器会话并断开在线 SSE 流。`;
    if (!window.confirm(msg)) return;
    try {
      const res = await api.revokeAccessToken(tok.id);
      if (tok.is_current) {
        onNotify("info", "当前令牌已撤销，正在退出登录…");
        onSessionInvalidated();
        return;
      }
      onNotify("info", `已撤销 ${tok.name}（级联注销 ${res.revoked_sessions} 个会话）`);
      await loadTokensAndSessions();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "撤销令牌失败");
    }
  };

  const handleRevokeSession = async (sess: SessionDTO) => {
    const msg = sess.is_current
      ? "确认退出当前浏览器会话？"
      : `确认注销该缓存会话（${sess.token_name || "legacy"} / ${sess.client_ip || "-"}）？`;
    if (!window.confirm(msg)) return;
    try {
      await api.revokeAuthSession(sess.id);
      if (sess.is_current) {
        onSessionInvalidated();
        return;
      }
      onNotify("info", "已注销该浏览器会话");
      await loadTokensAndSessions();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "注销会话失败");
    }
  };

  const handleRevokeOtherSessions = async () => {
    const others = sessions.filter((s) => !s.is_current).length;
    if (others === 0) {
      onNotify("info", "没有其它活跃浏览器会话");
      return;
    }
    if (!window.confirm(`确认一次性注销除当前设备外的全部 ${others} 个缓存浏览器会话？`)) return;
    setRevokingOthers(true);
    try {
      const res = await api.revokeAllAuthSessions(true);
      onNotify("info", `已注销 ${res.revoked_sessions} 个其它会话`);
      await loadTokensAndSessions();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "批量注销失败");
    } finally {
      setRevokingOthers(false);
    }
  };

  // ---------------- GENERAL HANDLERS ----------------
  const handleSaveSettings = async () => {
    if (!hubSettings || savingSettings) return;
    const r = Number.parseFloat(maxRunUSD);
    const m = Number.parseFloat(maxMatterUSD);
    const d = Number.parseFloat(maxDailyUSD);
    if ([r, m, d].some((n) => !Number.isFinite(n) || n < 0)) {
      onNotify("error", "预算上限必须为大于等于 0 的数字");
      return;
    }
    setSavingSettings(true);
    try {
      const updated = await api.updateHubSettings({
        public_web_url: publicWebURL.trim(),
        max_run_cost_usd: r,
        max_matter_cost_usd: m,
        max_daily_cost_usd: d,
      });
      setHubSettings(updated);
      setPublicWebURL(updated.public_web_url || "");
      onNotify("success", "已保存 Hub 设置并持久化至 config.toml");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存设置失败");
    } finally {
      setSavingSettings(false);
    }
  };

  const credentialFields = useMemo(
    () =>
      (activePlugin?.fields ?? []).filter((f) =>
        ["brand", "app_id", "app_secret", "owner_open_id"].includes(f.key),
      ),
    [activePlugin],
  );
  const routingFields = useMemo(
    () =>
      (activePlugin?.fields ?? []).filter(
        (f) => !["brand", "app_id", "app_secret", "owner_open_id"].includes(f.key),
      ),
    [activePlugin],
  );

  const renderField = (field: ChannelFieldSpecDTO) => {
    if (field.kind === "bool") {
      const checked = cfgBool(formConfig, field.key, field.default === "true");
      return (
        <label
          key={field.key}
          className="flex cursor-pointer items-center gap-2 text-[12px] text-ink-2 select-none"
        >
          <input
            type="checkbox"
            checked={checked}
            onChange={(e) => setFormConfig((prev) => ({ ...prev, [field.key]: e.target.checked }))}
            className="accent-[var(--accent)]"
          />
          <span>{field.label}</span>
        </label>
      );
    }
    if (field.kind === "select") {
      const val = cfgStr(formConfig, field.key) || field.default || "";
      return (
        <label key={field.key} className="flex flex-col gap-1 text-[11.5px] text-ink-3">
          <span>{field.label}</span>
          <select
            value={val}
            onChange={(e) => setFormConfig((prev) => ({ ...prev, [field.key]: e.target.value }))}
            className="ade-input text-[12.5px]"
          >
            {(field.options ?? []).map((opt) => (
              <option key={opt.value} value={opt.value}>
                {opt.label}
              </option>
            ))}
          </select>
        </label>
      );
    }
    if (field.kind === "secret") {
      const alreadySet = editing?.configured_secrets?.includes(field.key) ?? false;
      return (
        <label key={field.key} className="flex flex-col gap-1 text-[11.5px] text-ink-3">
          <span className="flex items-center justify-between gap-2">
            <span>{field.label}</span>
            {alreadySet && <ValuePill tone="green">已加密保存</ValuePill>}
          </span>
          <input
            type="password"
            value={formSecrets[field.key] ?? ""}
            onChange={(e) =>
              setFormSecrets((prev) => ({ ...prev, [field.key]: e.target.value }))
            }
            placeholder={alreadySet ? "留空保持现有密钥不变" : field.placeholder || ""}
            className="ade-input font-mono text-[12.5px]"
          />
        </label>
      );
    }
    const val = cfgStr(formConfig, field.key);
    return (
      <label key={field.key} className="flex flex-col gap-1 text-[11.5px] text-ink-3">
        <span>{field.label}</span>
        <input
          type="text"
          value={val}
          onChange={(e) => setFormConfig((prev) => ({ ...prev, [field.key]: e.target.value }))}
          placeholder={field.placeholder || field.default || ""}
          className="ade-input font-mono text-[12.5px]"
        />
      </label>
    );
  };

  const onlineChannelCount = useMemo(
    () => instances.filter((i) => i.status === "connected").length,
    [instances],
  );
  const maskById = useMemo(() => {
    const map = new Map<string, ChannelMaskDTO>();
    for (const m of masks) {
      map.set(m.id, m);
    }
    return map;
  }, [masks]);

  const activeBudgetCount = hubSettings
    ? [hubSettings.max_run_cost_usd, hubSettings.max_matter_cost_usd, hubSettings.max_daily_cost_usd]
        .filter((value) => value > 0).length
    : 0;

  const navGroups: Array<{
    title: string;
    items: Array<{
      id: SettingsTab;
      label: string;
      dot: "green" | "amber" | "muted";
      meta: string;
    }>;
  }> = [
    {
      title: "我与总台",
      items: [
        {
          id: "owner",
          label: "我的档案与环境",
          dot: "green",
          meta: "L0 · 飞书",
        },
        {
          id: "triage",
          label: "总台分诊与规则",
          dot: triageSummary.tone,
          meta: triageSummary.label,
        },
        {
          id: "media",
          label: "语音与多媒体",
          dot: "muted",
          meta: "STT",
        },
        {
          id: "masks",
          label: "对外角色",
          dot: "green",
          meta: masks.length > 0 ? `default + ${masks.length}` : "仅 default",
        },
        {
          id: "capabilities",
          label: "模型与派工规则",
          dot: capabilities.some((c) => c.online_nodes.length > 0) ? "green" : "muted",
          meta: `${capabilities.filter((c) => c.enabled).length} 条`,
        },
        {
          id: "timers",
          label: "定时唤醒",
          dot: timersCount > 0 ? "green" : "muted",
          meta: timersCount > 0 ? `${timersCount} 运行` : "0 休眠",
        },
      ],
    },
    {
      title: "外部机器人",
      items: [
        {
          id: "channels",
          label: "机器人渠道",
          dot: onlineChannelCount > 0 ? "green" : instances.length > 0 ? "amber" : "muted",
          meta: `${instances.length} Bot`,
        },
      ],
    },
    {
      title: "安全与系统",
      items: [
        {
          id: "tokens",
          label: "令牌与会话",
          dot: sessions.length > 0 ? "green" : "muted",
          meta: `${sessions.length} 会话`,
        },
        {
          id: "general",
          label: "通用与费用预算",
          dot: activeBudgetCount ? "green" : "muted",
          meta: !hubSettings ? "—" : activeBudgetCount ? `已启用 ${activeBudgetCount} 项` : "默认预算已关",
        },
      ],
    },
  ];

  return (
    <div className="flex h-full flex-col bg-surface md:flex-row dark:bg-canvas">
      {/* Left 3-Domain Settings Sidebar */}
      <aside className="shrink-0 border-b border-line bg-inset/45 px-3 py-3 md:w-[236px] md:overflow-y-auto md:border-r md:border-b-0 md:px-3 md:py-5">
        <div className="mb-3 flex items-center justify-between border-b border-line px-2 pb-2.5">
          <div className="flex items-center gap-2">
            {showSidebarToggle && onExpandSidebar && (
              <button
                type="button"
                title="展开侧栏 (⌘B)"
                aria-label="展开侧栏"
                onClick={onExpandSidebar}
                className="inline-flex size-7 items-center justify-center rounded-[7px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
              >
                <PanelLeft className="size-4" />
              </button>
            )}
            <h1 className="text-[14px] font-semibold text-ink">系统设置</h1>
          </div>
          <span className="text-[11px] text-ink-3">3 域 · 7 项</span>
        </div>

        <nav aria-label="设置导航" className="space-y-3 md:space-y-4">
          {navGroups.map((group) => (
            <div key={group.title} className="space-y-1">
              <div className="px-2.5 text-[11px] font-semibold tracking-wider text-ink-3">
                {group.title}
              </div>
              <div className="flex flex-wrap gap-1.5 md:flex-col md:gap-0.5">
                {group.items.map((item) => {
                  const active = tab === item.id;
                  const dotClass =
                    item.dot === "green"
                      ? "bg-green"
                      : item.dot === "amber"
                        ? "bg-orange"
                        : "bg-ink-3/50";
                  return (
                    <button
                      key={item.id}
                      type="button"
                      onClick={() => setTab(item.id)}
                      className={`flex items-center justify-between gap-2 rounded-[8px] border px-2.5 py-1.5 text-left text-[12.5px] transition-colors md:w-full md:py-2 md:text-[13px] ${
                        active
                          ? "border-accent/35 bg-accent-tint/65 font-semibold text-ink md:border-transparent"
                          : "border-line bg-surface/60 text-ink-2 hover:bg-hover/60 hover:text-ink md:border-transparent md:bg-transparent"
                      }`}
                    >
                      <span className="flex min-w-0 items-center gap-2">
                        <span className={`size-1.5 shrink-0 rounded-full ${dotClass}`} />
                        <span className="truncate">{item.label}</span>
                      </span>
                      <span className="shrink-0 text-[11px] tabular-nums text-ink-3">
                        {item.meta}
                      </span>
                    </button>
                  );
                })}
              </div>
            </div>
          ))}
        </nav>
      </aside>

      {/* Main Focused Settings Reading/Config Column */}
      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-8 sm:py-7">
        <div className="ade-view-enter mx-auto w-full max-w-[820px] space-y-5 pb-8">
          {tab === "owner" && (
            <OwnerProfilePanel
              spaces={spaces}
              defaultSpaceId={fallbackSpace}
              onNotify={onNotify}
            />
          )}

          {tab === "triage" && (
            <TriageSettingsPanel
              spaces={spaces}
              defaultSpaceId={fallbackSpace}
              capabilities={capabilities}
              channels={instances}
              threads={threads}
              onNotify={onNotify}
              onSummaryChange={setTriageSummary}
            />
          )}

          {tab === "media" && <MediaSettingsPanel onNotify={onNotify} />}

          {/* SECTION: BOT CHANNELS (CLEAN BOT LIST WITHOUT PROTOCOL PLUGIN CLUTTER) */}
          {tab === "channels" && (
            <div key="tab-channels" className="ade-tab-enter space-y-5">
              <div className="flex flex-wrap items-end justify-between gap-3 border-b border-line pb-3.5">
                <div className="min-w-0">
                  <h2 className="text-[17px] font-semibold tracking-tight text-ink">机器人渠道</h2>
                  <p className="mt-1 text-[12.5px] text-ink-3">
                    管理你接入的所有外部聊天机器人（Bot）。<strong>每个 Bot 绑定 1 位接待分身</strong>，你发的消息会带上「平台 · 渠道 · 发件人」徽标汇总到总台。
                  </p>
                </div>
                <div className="flex items-center gap-2">
                  <Button
                    variant="secondary"
                    size="xs"
                    disabled={loadingChannels}
                    onClick={() => void loadChannels()}
                  >
                    <RefreshCw className={`size-3.5 ${loadingChannels ? "animate-spin" : ""}`} />
                    刷新
                  </Button>
                  <Button variant="primary" size="xs" onClick={() => openAddModal(plugins[0]?.id || "feishu")}>
                    <Plus className="size-3.5" />
                    添加机器人
                  </Button>
                </div>
              </div>

              {externalReveal && (
                <div className="ade-card space-y-2.5 border border-green/40 bg-green-tint/40 p-4">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[12.5px] font-semibold text-green">
                      外置实例「{externalReveal.name}」专属启动命令（Token 仅展示这一次）
                    </span>
                    <Button variant="quiet" size="xs" onClick={() => setExternalReveal(null)}>
                      关闭
                    </Button>
                  </div>
                  <div className="flex items-start gap-2 rounded-control bg-surface p-2.5 shadow-hairline">
                    <pre className="min-w-0 flex-1 overflow-x-auto font-mono text-[11.5px] text-ink">
                      {externalReveal.command}
                    </pre>
                    <Button
                      variant="primary"
                      size="xs"
                      onClick={() =>
                        void copyText("ext-cmd", externalReveal.command, "已复制启动命令")
                      }
                    >
                      {copiedKey === "ext-cmd" ? (
                        <Check className="size-3" />
                      ) : (
                        <Copy className="size-3" />
                      )}
                      复制
                    </Button>
                  </div>
                </div>
              )}

              {instances.length === 0 ? (
                <div className="ade-card flex flex-col items-center justify-center gap-2.5 px-6 py-12 text-center">
                  <MessageSquare className="size-7 text-ink-3" />
                  <p className="text-[13.5px] font-medium text-ink">尚未接入任何渠道 Bot</p>
                  <p className="max-w-md text-[12.5px] text-ink-3">
                    点击右上角「添加渠道 Bot」，支持一键链接创建或手动填写飞书 / Lark 凭证，可同时托管个人与企业多个机器人。
                  </p>
                  <Button variant="primary" size="sm" onClick={() => openAddModal("feishu")}>
                    <Plus className="size-3.5" />
                    添加飞书 / Lark Bot
                  </Button>
                </div>
              ) : (
                <div className="space-y-3">
                  {instances.map((inst) => {
                    const st = instanceStatusMeta(inst.status);
                    const cfg = inst.config ?? {};
                    const appID = cfgStr(cfg, "app_id");
                    const space = cfgStr(cfg, "default_space_id") || fallbackSpace;
                    const spaceObj = findSpaceById(spaces, space);
                    const spaceTone = getSpaceToneStyle(spaceObj?.tone);
                    const showProc = cfgBool(cfg, "show_process", false);
                    const recvUnbound = cfgBool(cfg, "receive_unbound_gates", false);
                    const busy = busyInstanceId === inst.id;

                    const boundMask = inst.mask_id ? maskById.get(inst.mask_id) : undefined;
                    const channelShort = inst.display_name.includes("·")
                      ? inst.display_name.split("·")[0].trim()
                      : inst.display_name;

                    return (
                      <div key={inst.id} className="ade-card space-y-3 p-4">
                        <div className="flex flex-wrap items-start justify-between gap-3">
                          <div className="flex min-w-0 items-start gap-3">
                            <span className="flex size-9 shrink-0 flex-col items-center justify-center rounded-[9px] bg-accent-tint/70 text-[10px] font-bold tracking-wider text-accent">
                              <SourceGlyph
                                channel={inst.source_channel}
                                iconUrl={inst.icon_url}
                                className="size-4.5"
                              />
                            </span>
                            <div className="min-w-0 space-y-1">
                              <div className="flex flex-wrap items-center gap-1.5">
                                <span className="truncate text-[14px] font-semibold text-ink">
                                  {inst.display_name}
                                </span>
                                <ValuePill tone="accent">
                                  {inst.plugin_id === "feishu" ? "飞书机器人" : `${inst.plugin_id} Bot`}
                                </ValuePill>
                                <ValuePill tone={st.tone}>{st.label}</ValuePill>
                                {inst.mode === "external" && (
                                  <ValuePill tone="orange">外置自托管</ValuePill>
                                )}
                                {space && (
                                  <span
                                    className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium ${spaceTone.pillClass}`}
                                  >
                                    <span className={`size-1.5 rounded-full ${spaceTone.dotClass}`} />
                                    <span>{spaceObj?.name || space}</span>
                                  </span>
                                )}
                              </div>
                              <div className="text-[11.5px] text-ink-3">
                                已绑定 {inst.binding_count} 个会话 · {showProc ? "过程卡折叠展示" : "静默直出"}
                                {recvUnbound ? " · 接收未绑定审批通知" : ""}
                              </div>
                            </div>
                          </div>

                          <div className="flex flex-wrap items-center gap-1.5">
                            {inst.mode === "managed" && (
                              <>
                                <Button
                                  variant="secondary"
                                  size="xs"
                                  disabled={busy}
                                  onClick={() => void handleTestInstance(inst)}
                                >
                                  <Send className="size-3" />
                                  发测试卡
                                </Button>
                                <Button
                                  variant="secondary"
                                  size="xs"
                                  disabled={busy}
                                  onClick={() => void handleToggleInstance(inst)}
                                >
                                  {inst.enabled && inst.status !== "stopped" ? (
                                    <>
                                      <Square className="size-3" />
                                      停用
                                    </>
                                  ) : (
                                    <>
                                      <Play className="size-3" />
                                      启动
                                    </>
                                  )}
                                </Button>
                              </>
                            )}
                            <Button
                              variant="quiet"
                              size="xs"
                              disabled={busy}
                              onClick={() => openEditModal(inst)}
                            >
                              <Pencil className="size-3" />
                              编辑
                            </Button>
                            <Button
                              variant="quiet"
                              size="xs"
                              className="text-red"
                              disabled={busy}
                              onClick={() => void handleDeleteInstance(inst)}
                            >
                              <Trash2 className="size-3" />
                              删除
                            </Button>
                          </div>
                        </div>

                        <div className="flex flex-wrap items-center gap-1.5 rounded-[8px] bg-inset/75 px-3 py-2 text-[12px] text-ink-2">
                          <span>
                            总台显示来源：
                            <strong className="ml-1 font-medium text-ink">
                              {inst.plugin_id === "feishu" ? "飞书" : inst.plugin_id} · {channelShort} · 发件人
                            </strong>
                          </span>
                          <span className="text-ink-3">→</span>
                          <span>
                            空间 <code className="font-mono text-ink">{space}</code>
                          </span>
                          <span className="text-ink-3">→</span>
                          <span>
                            角色{" "}
                            <strong className="font-semibold text-ink">
                              {boundMask?.display_name || inst.mask_id || "default"}
                            </strong>
                          </span>
                        </div>

                        {inst.last_error && (
                          <p className="rounded-control bg-red-tint px-3 py-1.5 text-[12px] text-red">
                            {inst.last_error}
                          </p>
                        )}

                        <details className="text-[11.5px] text-ink-3">
                          <summary className="cursor-pointer select-none hover:text-ink-2">
                            凭证与实例详情（已加密字段：
                            {inst.configured_secrets.length > 0
                              ? inst.configured_secrets.join(", ")
                              : "无"}
                            ）
                          </summary>
                          <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 rounded-control bg-inset px-3 py-2 font-mono text-[11px] text-ink-2">
                            <span>id: {inst.id}</span>
                            <span>source: {inst.source_channel}</span>
                            {appID && <span>app_id: {appID}</span>}
                            {cfgStr(cfg, "owner_open_id") && (
                              <span>owner: {cfgStr(cfg, "owner_open_id")}</span>
                            )}
                            {inst.hub_token_id && (
                              <span>token_id: {maskID(inst.hub_token_id)}</span>
                            )}
                            <span>
                              state: bridges/{inst.plugin_id}/{inst.instance_key}/state
                            </span>
                            {inst.last_heartbeat_at && (
                              <span>heartbeat: {formatRelativeTime(inst.last_heartbeat_at)}</span>
                            )}
                          </div>
                        </details>
                      </div>
                    );
                  })}
                </div>
              )}

              <p className="px-1 text-[12px] text-ink-3">
                底层协议驱动已内置（
                {plugins.map((p) => `${p.name} v${p.version}`).join(" / ") || "Feishu / Lark"}
                ），点击右上角「+ 添加机器人」直接选择平台接入，无需在此单独管理插件。
              </p>
            </div>
          )}

          {tab === "masks" && (
            <ChannelMasksPanel
              spaces={spaces}
              defaultSpaceId={fallbackSpace}
              masks={masks}
              capabilities={capabilities}
              channels={instances}
              loading={loadingMasks}
              onRefresh={loadMasks}
              onChannelUpdated={(updated) => {
                const next = instances.map((it) => (it.id === updated.id ? updated : it));
                setInstances(next);
                onChannelsChanged(next, plugins);
              }}
              onOpenOwnerProfile={() => setTab("owner")}
              onNotify={onNotify}
            />
          )}

          {tab === "capabilities" && (
            <CapabilitiesPanel
              spaces={spaces}
              defaultSpaceId={fallbackSpace}
              capabilities={capabilities}
              nodes={nodes}
              loading={loadingCapabilities}
              onRefresh={loadCapabilities}
              onSpaceUpdated={onSpaceUpdated}
              onNotify={onNotify}
            />
          )}

          {tab === "timers" && (
            <TimersPanel
              threads={threads}
              onNotify={onNotify}
              onTimersCountChange={setTimersCount}
            />
          )}

          {/* SECTION: TOKENS & SESSIONS */}
          {tab === "tokens" && (
            <div key="tab-tokens" className="ade-tab-enter space-y-5">
              <div className="border-b border-line pb-3.5">
                <h2 className="text-[17px] font-semibold tracking-tight text-ink">
                  令牌与会话
                </h2>
                <p className="mt-1 text-[12.5px] text-ink-3">
                  管理已登录的浏览器设备会话与长期 API 访问令牌（库内仅存不可逆哈希；撤销任意令牌会级联注销关联会话并断开在线 SSE 流）。
                </p>
              </div>

              {revealedToken && (
                <div className="ade-card space-y-2 border border-green/40 bg-green-tint/40 p-4">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[12.5px] font-semibold text-green">
                      新令牌「{revealedToken.name}」已签发（明文仅展示这一次）
                    </span>
                    <Button variant="quiet" size="xs" onClick={() => setRevealedToken(null)}>
                      关闭
                    </Button>
                  </div>
                  <div className="flex items-center gap-2 rounded-control bg-surface px-3 py-2 shadow-hairline">
                    <code className="min-w-0 flex-1 break-all font-mono text-[12px] text-ink">
                      {revealedToken.token}
                    </code>
                    <Button
                      variant="primary"
                      size="xs"
                      onClick={() => void copyText("new-tok", revealedToken.token, "已复制令牌")}
                    >
                      {copiedKey === "new-tok" ? (
                        <Check className="size-3" />
                      ) : (
                        <Copy className="size-3" />
                      )}
                      复制
                    </Button>
                  </div>
                </div>
              )}

              <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-[320px_minmax(0,1fr)]">
                <div className="ade-card space-y-3 p-4">
                  <h3 className="text-[13.5px] font-semibold text-ink">创建访问令牌</h3>
                  <p className="text-[12px] text-ink-3">
                    建议为上班浏览器、手机分别建独立令牌，撤销时互不影响。
                  </p>
                  <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                    <span>名称</span>
                    <input
                      type="text"
                      value={newTokName}
                      onChange={(e) => setNewTokName(e.target.value)}
                      placeholder="例如：work-chrome、iphone-safari"
                      className="ade-input text-[12.5px]"
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                    <span>权限范围</span>
                    <select
                      value={newTokScope}
                      onChange={(e) => setNewTokScope(e.target.value)}
                      className="ade-input text-[12px]"
                    >
                      <option value="api:full">api:full — Web 登录与完整 API（推荐）</option>
                      <option value="events:ingest">events:ingest — 仅事件/告警入站</option>
                      <option value="mcp:external_safe">mcp:external_safe — 对外只读 MCP</option>
                    </select>
                  </label>
                  <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                    <span>有效期</span>
                    <select
                      value={newTokTTL}
                      onChange={(e) => setNewTokTTL(e.target.value)}
                      className="ade-input text-[12px]"
                    >
                      <option value="0">永不过期（直到手动撤销）</option>
                      <option value="604800">7 天</option>
                      <option value="2592000">30 天</option>
                      <option value="7776000">90 天</option>
                    </select>
                  </label>
                  <Button
                    variant="primary"
                    size="sm"
                    className="w-full"
                    disabled={!newTokName.trim() || creatingTok}
                    onClick={() => void handleCreateToken()}
                  >
                    {creatingTok ? "签发中…" : "生成 Token"}
                  </Button>
                </div>

                <div className="min-w-0 space-y-4">
                  <div className="ade-card overflow-hidden">
                    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-2.5">
                      <span className="text-[13px] font-semibold text-ink">
                        Access Tokens <ValuePill tone="neutral">{tokens.length}</ValuePill>
                      </span>
                      <label className="flex cursor-pointer items-center gap-1.5 text-[11.5px] text-ink-3 select-none">
                        <input
                          type="checkbox"
                          checked={showEphemeral}
                          onChange={(e) => setShowEphemeral(e.target.checked)}
                          className="accent-[var(--accent)]"
                        />
                        显示临时 run-mcp 令牌
                      </label>
                    </div>
                    {tokens.length === 0 ? (
                      <p className="p-6 text-center text-[12.5px] text-ink-3">暂无令牌记录。</p>
                    ) : (
                      <div className="divide-y divide-line">
                        {tokens.map((t) => {
                          const st = tokenStatus(t);
                          return (
                            <div
                              key={t.id}
                              className={`flex flex-wrap items-start justify-between gap-3 px-4 py-3 ${
                                st.inactive ? "opacity-55" : ""
                              }`}
                            >
                              <div className="min-w-0 space-y-1">
                                <div className="flex flex-wrap items-center gap-1.5">
                                  <span className="truncate text-[13px] font-semibold text-ink">
                                    {t.name}
                                  </span>
                                  <ValuePill tone={st.tone}>{st.label}</ValuePill>
                                  {t.is_current && <ValuePill tone="accent">当前登录</ValuePill>}
                                  {t.scopes.map((sc) => (
                                    <span
                                      key={sc}
                                      className="rounded-control bg-inset px-1.5 py-0.5 font-mono text-[10.5px] text-ink-2"
                                    >
                                      {sc}
                                    </span>
                                  ))}
                                </div>
                                <div className="flex flex-wrap gap-x-3 gap-y-0.5 text-[11.5px] text-ink-3">
                                  <span className="font-mono">{maskID(t.id)}</span>
                                  <span>创建于 {formatRelativeTime(t.created_at)}</span>
                                  {t.expires_at && (
                                    <span>过期：{new Date(t.expires_at).toLocaleDateString()}</span>
                                  )}
                                  {t.active_sessions > 0 && (
                                    <span className="text-ink-2">
                                      {t.active_sessions} 个活跃会话
                                    </span>
                                  )}
                                </div>
                              </div>
                              {!st.inactive && (
                                <Button
                                  variant="quiet"
                                  size="xs"
                                  className="text-red"
                                  onClick={() => void handleRevokeToken(t)}
                                >
                                  撤销
                                </Button>
                              )}
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </div>

                  <div className="ade-card overflow-hidden">
                    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-4 py-2.5">
                      <span className="text-[13px] font-semibold text-ink">
                        已缓存浏览器会话 <ValuePill tone="neutral">{sessions.length}</ValuePill>
                      </span>
                      <Button
                        variant="quiet"
                        size="xs"
                        className="text-red"
                        disabled={revokingOthers || sessions.filter((s) => !s.is_current).length === 0}
                        onClick={() => void handleRevokeOtherSessions()}
                      >
                        {revokingOthers ? "注销中…" : "注销其它全部"}
                      </Button>
                    </div>
                    {sessions.length === 0 ? (
                      <p className="p-6 text-center text-[12.5px] text-ink-3">暂无活跃会话。</p>
                    ) : (
                      <div className="divide-y divide-line">
                        {sessions.map((s) => (
                          <div
                            key={s.id}
                            className="flex flex-wrap items-start justify-between gap-3 px-4 py-2.5"
                          >
                            <div className="min-w-0 space-y-0.5">
                              <div className="flex flex-wrap items-center gap-1.5">
                                <span className="max-w-xs truncate text-[12.5px] font-medium text-ink">
                                  {s.user_agent || "Browser session"}
                                </span>
                                {s.is_current && <ValuePill tone="accent">当前设备</ValuePill>}
                                <ValuePill tone={s.token_name ? "neutral" : "orange"}>
                                  {s.token_name || "legacy"}
                                </ValuePill>
                              </div>
                              <div className="flex flex-wrap gap-x-3 gap-y-0.5 text-[11px] text-ink-3">
                                <span className="font-mono">{s.client_ip || "-"}</span>
                                <span>登录于 {formatRelativeTime(s.created_at)}</span>
                                <span>到期：{new Date(s.expires_at).toLocaleDateString()}</span>
                              </div>
                            </div>
                            <Button
                              variant="quiet"
                              size="xs"
                              className="text-red"
                              onClick={() => void handleRevokeSession(s)}
                            >
                              {s.is_current ? "退出" : "注销"}
                            </Button>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
                </div>
              </div>
            </div>
          )}

          {/* SECTION: GENERAL & BUDGET GUARDRAILS */}
          {tab === "general" && (
            <div key="tab-general" className="ade-tab-enter space-y-5">
              <div className="border-b border-line pb-3.5">
                <h2 className="text-[17px] font-semibold tracking-tight text-ink">
                  通用与费用预算
                </h2>
                <p className="mt-1 text-[12.5px] text-ink-3">
                  配置对外访问地址和费用上限。保存后立即生效。
                </p>
              </div>
              <div className="ade-card space-y-4 p-5">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                    <span>对外 Web 地址（渠道卡片「查看详情」默认前缀）</span>
                    <input
                      type="url"
                      value={publicWebURL}
                      onChange={(e) => setPublicWebURL(e.target.value)}
                      placeholder="https://alex.example.com"
                      className="ade-input font-mono text-[12.5px]"
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                    <span>监听地址（只读，需改 config.toml 重启）</span>
                    <input
                      type="text"
                      value={hubSettings?.listen_addr ?? "—"}
                      disabled
                      className="ade-input font-mono text-[12.5px] opacity-65"
                    />
                  </label>
                </div>

                <p className="text-[12.5px] leading-relaxed text-ink-2">
                  订阅用户可保留默认值 0。每项填 0 关闭，填正数启用，超出上限时会暂停相关执行或阻止派发。
                  关闭后仍统计用量，服务商额度和单独设置的事项预算仍然有效。
                </p>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                    <span>单次运行上限 (USD)</span>
                    <input
                      type="number"
                      min="0"
                      step="0.5"
                      value={maxRunUSD}
                      onChange={(e) => setMaxRunUSD(e.target.value)}
                      className="ade-input font-mono text-[12.5px]"
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                    <span>每个事项的默认上限 (USD)</span>
                    <input
                      type="number"
                      min="0"
                      step="1"
                      value={maxMatterUSD}
                      onChange={(e) => setMaxMatterUSD(e.target.value)}
                      className="ade-input font-mono text-[12.5px]"
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                    <span>每日总上限 (USD，UTC)</span>
                    <input
                      type="number"
                      min="0"
                      step="5"
                      value={maxDailyUSD}
                      onChange={(e) => setMaxDailyUSD(e.target.value)}
                      className="ade-input font-mono text-[12.5px]"
                    />
                  </label>
                </div>

                <div className="flex flex-wrap items-center gap-3 rounded-control bg-inset px-3.5 py-2.5 text-[12px] text-ink-2">
                  <Shield className="size-3.5 text-ink-3" />
                  <span>
                    Secure Cookie:{" "}
                    <ValuePill tone={hubSettings?.secure_cookie ? "green" : "orange"}>
                      {hubSettings?.secure_cookie ? "已启用" : "未启用"}
                    </ValuePill>
                  </span>
                  <span>
                    /metrics 鉴权:{" "}
                    <ValuePill tone={hubSettings?.metrics_auth_enabled ? "green" : "neutral"}>
                      {hubSettings?.metrics_auth_enabled ? "Token 强制" : "仅回环直连"}
                    </ValuePill>
                  </span>
                  <span>
                    Trusted Proxies:{" "}
                    <strong className="font-mono">{hubSettings?.trusted_proxy_count ?? 0}</strong>
                  </span>
                  <span>
                    stdio MCP:{" "}
                    <strong className="font-mono">
                      {hubSettings?.allow_stdio_mcp ? "on" : "off"}
                    </strong>
                  </span>
                </div>

                <div>
                  <Button
                    variant="primary"
                    size="sm"
                    disabled={!hubSettings || savingSettings}
                    onClick={() => void handleSaveSettings()}
                  >
                    {savingSettings ? "保存中…" : "保存设置"}
                  </Button>
                </div>
              </div>
            </div>
          )}
        </div>
      </div>

      {/* ADD / EDIT CHANNEL INSTANCE MODAL */}
      {modalOpen && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/55 p-4 backdrop-blur-[2px]"
          onClick={(e) => {
            if (e.target === e.currentTarget) {
              setModalOpen(false);
              setWizardSession(null);
            }
          }}
        >
          <div className="ade-card flex max-h-[90dvh] w-full max-w-xl flex-col overflow-hidden">
            <div className="flex items-start justify-between gap-3 border-b border-line px-5 py-3.5">
              <div>
                <h2 className="text-[14px] font-semibold text-ink">
                  {editing
                    ? `编辑渠道实例 · ${editing.display_name}`
                    : `添加 ${activePlugin?.name || selectedPluginId} 实例`}
                </h2>
                <p className="mt-0.5 text-[11.5px] text-ink-3">
                  每个实例隔离保存凭证、会话绑定与专属可撤销 Hub Token。
                </p>
              </div>
              <button
                type="button"
                aria-label="关闭弹窗"
                onClick={() => {
                  setModalOpen(false);
                  setWizardSession(null);
                }}
                className="inline-flex size-7 items-center justify-center rounded-control text-ink-3 hover:bg-hover hover:text-ink"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5">
              {!editing && (
                <SlidingTabs
                  ariaLabel="Onboarding mode"
                  variant="segmented"
                  value={addMode}
                  onChange={(m) => {
                    setAddMode(m);
                    setWizardSession(null);
                  }}
                  items={[
                    ...(activePlugin?.supports_wizard
                      ? [{ id: "wizard" as const, label: "一键链接创建" }]
                      : []),
                    { id: "manual" as const, label: "手动填凭证" },
                    { id: "external" as const, label: "远端外置 Bridge" },
                  ]}
                />
              )}

              <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                <span>显示名称（可选，留空自动获取）</span>
                <input
                  type="text"
                  value={displayName}
                  onChange={(e) => setDisplayName(e.target.value)}
                  placeholder={
                    addMode === "external"
                      ? "外置模式留空将使用默认编号"
                      : "留空自动读取机器人名称"
                  }
                  className="ade-input text-[12.5px]"
                />
              </label>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                  <span>1. 归属空间</span>
                  <select
                    value={cfgStr(formConfig, "default_space_id") || fallbackSpace}
                    onChange={(e) =>
                      setFormConfig((prev) => ({ ...prev, default_space_id: e.target.value }))
                    }
                    className="ade-input text-[12.5px]"
                  >
                    {cfgStr(formConfig, "default_space_id") &&
                      !spaces.some((s) => s.id === cfgStr(formConfig, "default_space_id")) && (
                        <option value={cfgStr(formConfig, "default_space_id")}>
                          {cfgStr(formConfig, "default_space_id")}
                        </option>
                      )}
                    {spaces.map((sp) => (
                      <option key={sp.id} value={sp.id}>
                        {sp.name} ({sp.id})
                      </option>
                    ))}
                  </select>
                </label>

                <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                  <span>2. 对外角色（全局可复用）</span>
                  <select
                    value={channelMaskId}
                    onChange={(e) => setChannelMaskId(e.target.value)}
                    className="ade-input text-[12.5px]"
                  >
                    <option value="">default</option>
                    {masks.map((m) => (
                      <option key={m.id} value={m.id}>
                        {m.display_name} ({m.id} · {m.visibility})
                      </option>
                    ))}
                  </select>
                </label>
              </div>

              {addMode === "wizard" && !editing && (
                <div className="space-y-3 rounded-card border border-dashed border-line-strong bg-inset p-4">
                  <div className="flex flex-wrap items-end gap-2">
                    <label className="flex min-w-0 flex-1 flex-col gap-1 text-[11.5px] text-ink-3">
                      <span>预填机器人名称</span>
                      <input
                        type="text"
                        value={wizardBotName}
                        onChange={(e) => setWizardBotName(e.target.value)}
                        placeholder="Alex"
                        className="ade-input text-[12.5px]"
                      />
                    </label>
                    <Button
                      variant="primary"
                      size="sm"
                      disabled={wizardStarting}
                      onClick={() => void handleStartWizard()}
                    >
                      {wizardStarting
                        ? "生成中…"
                        : wizardSession
                          ? "重新生成链接"
                          : "生成创建链接"}
                    </Button>
                  </div>
                  <p className="text-[11.5px] text-ink-3">
                    自动预填长连接事件与卡片回调权限。确认后 App Secret 在服务端直接加密写入 Vault，不会回传浏览器。
                  </p>
                  {wizardSession && (
                    <div className="space-y-2 rounded-control bg-surface p-3 shadow-hairline">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="text-[11.5px] font-medium text-ink">
                          确认码：
                          <code className="ml-1 font-mono">{wizardSession.user_code || "—"}</code>
                        </span>
                        <div className="flex items-center gap-1.5">
                          <Button
                            variant="secondary"
                            size="xs"
                            onClick={() =>
                              void copyText("wiz-url", wizardSession.create_url, "已复制创建链接")
                            }
                          >
                            <Copy className="size-3" />
                            复制链接
                          </Button>
                          <a
                            href={wizardSession.create_url}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="inline-flex h-7 items-center gap-1 rounded-full bg-ink px-2.5 text-[12px] text-canvas hover:opacity-90"
                          >
                            <ExternalLink className="size-3" />
                            打开飞书创建
                          </a>
                        </div>
                      </div>
                      <p className="text-[11.5px] text-accent-ink">{wizardStatusText}</p>
                    </div>
                  )}
                </div>
              )}

              {addMode === "manual" && (
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  {credentialFields.map((f) => renderField(f))}
                </div>
              )}

              {addMode === "external" && (
                <div className="space-y-1.5 rounded-card border border-dashed border-line-strong bg-inset p-3.5 text-[12px] text-ink-2">
                  <p className="font-medium text-ink">远端外置自托管模式</p>
                  <p className="text-[11.5px] text-ink-3">
                    适合在受限网络或独立主机运行 Bridge 并出站连回当前 Hub。点击保存后将一次性签发该实例专属的 Hub Token 与启动命令。
                  </p>
                </div>
              )}

              <details open className="space-y-2.5">
                <summary className="cursor-pointer text-[12px] font-medium text-ink-2 select-none">
                  默认路由与对话行为
                </summary>
                <div className="mt-2.5 space-y-3">
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    {routingFields
                      .filter((f) => f.kind !== "bool" && f.key !== "default_space_id")
                      .map((f) => renderField(f))}
                  </div>
                  <div className="space-y-2 pt-0.5">
                    {routingFields.filter((f) => f.kind === "bool").map((f) => renderField(f))}
                    <label className="flex cursor-pointer items-center gap-2 text-[12px] text-ink-2 select-none">
                      <input
                        type="checkbox"
                        checked={autoEnable}
                        onChange={(e) => setAutoEnable(e.target.checked)}
                        className="accent-[var(--accent)]"
                      />
                      <span>保存后立即启用（Hub 重启时自动拉起）</span>
                    </label>
                  </div>
                </div>
              </details>
            </div>

            <div className="flex items-center justify-end gap-2 border-t border-line px-5 py-3">
              <Button
                variant="secondary"
                size="xs"
                onClick={() => {
                  setModalOpen(false);
                  setWizardSession(null);
                }}
              >
                {addMode === "wizard" && !editing ? "关闭" : "取消"}
              </Button>
              {(addMode !== "wizard" || editing) && (
                <Button
                  variant="primary"
                  size="xs"
                  disabled={savingChannel}
                  onClick={() => void handleSaveChannel()}
                >
                  {savingChannel ? "保存中…" : editing ? "保存更改" : "保存并创建"}
                </Button>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
