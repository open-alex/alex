import { useCallback, useEffect, useState } from "react";
import { Check, Copy, ExternalLink, RefreshCw, Sparkles, Unlink, UserCheck } from "lucide-react";
import {
  api,
  type FeishuSelfStatusDTO,
  type OwnerSettingsResponseDTO,
  type SpaceDTO,
} from "../../api/client";
import { formatRelativeTime } from "../../lib/format";
import { resolveDefaultSpaceId } from "../../lib/spaces";
import { Button } from "../beautifui/Button";
import { ValuePill } from "../beautifui/ValuePill";

interface OwnerProfilePanelProps {
  spaces?: SpaceDTO[];
  defaultSpaceId?: string;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
  onProfileLoaded?: (name: string) => void;
}

const COMMON_TIMEZONES = [
  "Asia/Shanghai",
  "Asia/Hong_Kong",
  "Asia/Tokyo",
  "Asia/Singapore",
  "UTC",
  "America/Los_Angeles",
  "America/New_York",
  "Europe/London",
];

export function OwnerProfilePanel({
  spaces = [],
  defaultSpaceId = "",
  onNotify,
  onProfileLoaded,
}: OwnerProfilePanelProps) {
  const initialSpace = defaultSpaceId || resolveDefaultSpaceId(spaces);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [resolvingId, setResolvingId] = useState<string | null>(null);
  const [data, setData] = useState<OwnerSettingsResponseDTO | null>(null);

  const [name, setName] = useState("");
  const [location, setLocation] = useState("");
  const [timezone, setTimezone] = useState("Asia/Shanghai");
  const [preferences, setPreferences] = useState("");
  const [activeProjects, setActiveProjects] = useState("");

  // Feishu Personal Identity OAuth state
  const [syncSpace, setSyncSpace] = useState<string>(initialSpace);
  const [feishuStatus, setFeishuStatus] = useState<FeishuSelfStatusDTO | null>(null);
  const [feishuDomain, setFeishuDomain] = useState<"feishu" | "lark">("feishu");
  const [feishuAppId, setFeishuAppId] = useState("");
  const [feishuAppSecret, setFeishuAppSecret] = useState("");
  const [feishuBusy, setFeishuBusy] = useState(false);

  const loadOwner = useCallback(async () => {
    setLoading(true);
    try {
      const resp = await api.getOwnerSettings();
      setData(resp);
      setName(resp.profile.name || "");
      setLocation(resp.profile.location || "");
      setTimezone(resp.profile.timezone || "Asia/Shanghai");
      setPreferences(resp.profile.preferences || "");
      setActiveProjects(resp.profile.active_projects || "");
      onProfileLoaded?.(resp.profile.name || "");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "加载个人档案失败");
    } finally {
      setLoading(false);
    }
  }, [onNotify, onProfileLoaded]);

  useEffect(() => {
    if (!syncSpace && initialSpace) {
      setSyncSpace(initialSpace);
    }
  }, [syncSpace, initialSpace]);

  const loadFeishuSelf = useCallback(
    async (space: string) => {
      try {
        const st = await api.getFeishuSelfStatus(space);
        setFeishuStatus(st);
        setFeishuDomain(st.domain === "lark" ? "lark" : "feishu");
        if (st.app_id) setFeishuAppId(st.app_id);
      } catch {
        setFeishuStatus(null);
      }
    },
    [],
  );

  useEffect(() => {
    void loadOwner();
  }, [loadOwner]);

  useEffect(() => {
    void loadFeishuSelf(syncSpace);
  }, [syncSpace, loadFeishuSelf]);

  const handleSave = async () => {
    setSaving(true);
    try {
      const resp = await api.updateOwnerSettings({
        name: name.trim(),
        location: location.trim(),
        timezone: timezone.trim() || "Asia/Shanghai",
        preferences,
        active_projects: activeProjects,
      });
      setData(resp);
      onProfileLoaded?.(resp.profile.name || "");
      onNotify("success", "已保存主人档案至 brain/me/profile.md（将通过各 Harness 原生静态通道注入）");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存失败");
    } finally {
      setSaving(false);
    }
  };

  const handleResolveSuggestion = async (id: string, accept: boolean) => {
    setResolvingId(id);
    try {
      const res = await api.resolveOwnerSuggestion(id, accept);
      setData(res.settings);
      setName(res.settings.profile.name || "");
      setLocation(res.settings.profile.location || "");
      setTimezone(res.settings.profile.timezone || "Asia/Shanghai");
      setPreferences(res.settings.profile.preferences || "");
      setActiveProjects(res.settings.profile.active_projects || "");
      onNotify("success", accept ? "已采纳并合并入 L0 主人档案" : "已忽略该更新建议");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "处理建议失败");
    } finally {
      setResolvingId(null);
    }
  };

  const handleConnectFeishu = async () => {
    if (!feishuAppId.trim()) {
      onNotify("error", "请先填写飞书应用 App ID");
      return;
    }
    setFeishuBusy(true);
    try {
      const res = await api.createFeishuSelfAuthURL({
        space_id: syncSpace,
        domain: feishuDomain,
        app_id: feishuAppId.trim(),
        app_secret: feishuAppSecret.trim() || undefined,
      });
      setFeishuAppSecret("");
      window.open(res.authorize_url, "_blank", "noopener,noreferrer");
      onNotify("info", "已打开飞书授权页面，请在飞书确认只读权限后返回刷新状态");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "生成飞书 OAuth 链接失败");
    } finally {
      setFeishuBusy(false);
    }
  };

  const handleSyncFeishu = async () => {
    setFeishuBusy(true);
    try {
      const res = await api.syncFeishuSelf(syncSpace);
      await loadFeishuSelf(syncSpace);
      const warnSuffix = res.warnings?.length ? `（部分权限跳过：${res.warnings.length} 项）` : "";
      onNotify("success", `已同步 ${res.synced_files.length} 份飞书上下文并更新 SAG2 索引${warnSuffix}`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "同步飞书上下文失败");
    } finally {
      setFeishuBusy(false);
    }
  };

  const handleDisconnectFeishu = async () => {
    setFeishuBusy(true);
    try {
      await api.disconnectFeishuSelf(syncSpace);
      await loadFeishuSelf(syncSpace);
      onNotify("info", `已断开 ${syncSpace} 空间的飞书个人身份连接`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "断开连接失败");
    } finally {
      setFeishuBusy(false);
    }
  };

  const pendingSuggestions = (data?.suggestions ?? []).filter((s) => s.status === "pending");

  return (
    <div key="tab-owner" className="ade-tab-enter space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3 border-b border-line pb-3.5">
        <div className="min-w-0">
          <h2 className="text-[17px] font-semibold tracking-tight text-ink">我的档案与环境上下文</h2>
          <p className="mt-1 text-[12.5px] text-ink-3">
            L0 静态内核持久化于 <code className="font-mono text-ink-2">brain/me/profile.md</code>，启动时通过各 Harness 原生指令通道投影（保证 <strong>Prompt Cache 字节级稳定</strong>）；时间/渠道/发件人等 L3 动态信息仅追加在当前消息末尾。
          </p>
        </div>
        <Button variant="primary" size="xs" disabled={saving || loading} onClick={() => void handleSave()}>
          <Check className="size-3.5" />
          {saving ? "保存中…" : "保存档案"}
        </Button>
      </div>

      {/* Pending L0 Evolution Suggestions (never mutated silently) */}
      {pendingSuggestions.length > 0 && (
        <div className="ade-card space-y-3 border border-accent/35 bg-accent-tint/25 p-4">
          <div className="flex items-center justify-between gap-2">
            <span className="flex items-center gap-1.5 text-[13px] font-semibold text-ink">
              <Sparkles className="size-3.5 text-accent" />
              待确认的画像演进建议（{pendingSuggestions.length}）
            </span>
            <span className="text-[11px] text-ink-3">话题沉降时自动提取，绝不静默覆盖你的 L0 档案</span>
          </div>
          <div className="space-y-2">
            {pendingSuggestions.map((sug) => (
              <div
                key={sug.id}
                className="flex flex-wrap items-start justify-between gap-3 rounded-[9px] border border-line bg-surface p-3"
              >
                <div className="min-w-0 flex-1 space-y-1">
                  <div className="flex items-center gap-1.5">
                    <ValuePill tone="neutral">{sug.field}</ValuePill>
                    <span className="text-[13px] font-medium text-ink">{sug.proposed_text}</span>
                  </div>
                  {sug.reason && <div className="text-[11.5px] text-ink-3">依据：{sug.reason}</div>}
                </div>
                <div className="flex shrink-0 items-center gap-1.5">
                  <Button
                    variant="primary"
                    size="xs"
                    disabled={resolvingId === sug.id}
                    onClick={() => void handleResolveSuggestion(sug.id, true)}
                  >
                    采纳合并
                  </Button>
                  <Button
                    variant="quiet"
                    size="xs"
                    disabled={resolvingId === sug.id}
                    onClick={() => void handleResolveSuggestion(sug.id, false)}
                  >
                    忽略
                  </Button>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Section 1: L0 Static Owner Kernel */}
      <div className="ade-card space-y-4 p-4">
        <div className="flex items-center justify-between gap-2">
          <h3 className="text-[13.5px] font-semibold text-ink">L0 主人基础内核</h3>
          <ValuePill tone="green">原生静态投影 · 零缓存破坏</ValuePill>
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <label className="space-y-1">
            <span className="text-[11.5px] font-medium text-ink-3">你的称呼 / 姓名</span>
            <input
              type="text"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="例如：Alice"
              className="w-full rounded-[8px] border border-line bg-inset/60 px-3 py-1.5 text-[13px] text-ink outline-none focus:border-accent"
            />
          </label>
          <label className="space-y-1">
            <span className="text-[11.5px] font-medium text-ink-3">常驻城市 / 位置</span>
            <input
              type="text"
              value={location}
              onChange={(e) => setLocation(e.target.value)}
              placeholder="例如：上海 / Tokyo / San Francisco"
              className="w-full rounded-[8px] border border-line bg-inset/60 px-3 py-1.5 text-[13px] text-ink outline-none focus:border-accent"
            />
          </label>
          <label className="space-y-1">
            <span className="text-[11.5px] font-medium text-ink-3">默认时区</span>
            <select
              value={COMMON_TIMEZONES.includes(timezone) ? timezone : "Asia/Shanghai"}
              onChange={(e) => setTimezone(e.target.value)}
              className="w-full rounded-[8px] border border-line bg-inset/60 px-2.5 py-1.5 text-[13px] text-ink outline-none focus:border-accent"
            >
              {COMMON_TIMEZONES.map((tz) => (
                <option key={tz} value={tz}>
                  {tz}
                </option>
              ))}
            </select>
          </label>
        </div>

        <label className="block space-y-1">
          <span className="text-[11.5px] font-medium text-ink-3">
            长期沟通偏好与工程红线（所有分身共享，建议控制在 1500 字内）
          </span>
          <textarea
            rows={4}
            value={preferences}
            onChange={(e) => setPreferences(e.target.value)}
            placeholder="- 沟通直接给结论与工程依据，不要空洞附和&#10;- UI 改版前先出交互设计与可预览原型"
            className="w-full rounded-[8px] border border-line bg-inset/60 px-3 py-2 font-mono text-[12.5px] leading-relaxed text-ink outline-none focus:border-accent"
          />
        </label>

        <label className="block space-y-1">
          <span className="text-[11.5px] font-medium text-ink-3">
            活跃项目目录（帮助 Agent 快速定位仓库与上下文）
          </span>
          <textarea
            rows={3}
            value={activeProjects}
            onChange={(e) => setActiveProjects(e.target.value)}
            placeholder="- Alex: 自托管个人上下文中枢与多 Harness 调度系统&#10;- Homelab: 个人服务器与推理节点集群"
            className="w-full rounded-[8px] border border-line bg-inset/60 px-3 py-2 font-mono text-[12.5px] leading-relaxed text-ink outline-none focus:border-accent"
          />
        </label>
      </div>

      {/* Section 2: Feishu Personal Identity Read-Only Context Sync */}
      <div className="ade-card space-y-3.5 p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <UserCheck className="size-4 text-accent" />
            <h3 className="text-[13.5px] font-semibold text-ink">飞书个人身份只读同步（Context Source）</h3>
          </div>
          <select
            aria-label="同步目标空间"
            value={syncSpace || initialSpace}
            onChange={(e) => setSyncSpace(e.target.value)}
            className="ade-input w-auto min-w-[168px] py-1 text-[12px]"
          >
            {syncSpace && !spaces.some((s) => s.id === syncSpace) && (
              <option value={syncSpace}>{syncSpace}</option>
            )}
            {spaces.map((sp) => (
              <option key={sp.id} value={sp.id}>
                {sp.name} ({sp.id})
              </option>
            ))}
          </select>
        </div>

        <p className="text-[12px] text-ink-3">
          以你的真实用户身份（OAuth 只读权限）拉取飞书个人档案、近期文档与未来 7 天日程摘要，物理隔离写入{" "}
          <code className="font-mono text-ink-2">brain/spaces/{syncSpace}/synced/feishu/</code> 并自动纳入 SAG2 检索，与聊天机器人 Bot 解耦。
        </p>

        {feishuStatus?.connected ? (
          <div className="space-y-2.5 rounded-[9px] border border-green/35 bg-green-tint/20 p-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="space-y-0.5">
                <div className="text-[13px] font-semibold text-ink">
                  已连接：{feishuStatus.user_name || "飞书用户"}{" "}
                  {feishuStatus.user_email && (
                    <span className="font-mono text-[11.5px] font-normal text-ink-3">
                      ({feishuStatus.user_email})
                    </span>
                  )}
                </div>
                <div className="text-[11.5px] text-ink-3">
                  {feishuStatus.last_sync_at
                    ? `上次同步：${formatRelativeTime(feishuStatus.last_sync_at)}`
                    : "尚未同步"}
                  {feishuStatus.last_sync_note ? ` · ${feishuStatus.last_sync_note}` : ""}
                </div>
              </div>
              <div className="flex items-center gap-1.5">
                <Button
                  variant="secondary"
                  size="xs"
                  disabled={feishuBusy}
                  onClick={() => void handleSyncFeishu()}
                >
                  <RefreshCw className={`size-3.5 ${feishuBusy ? "animate-spin" : ""}`} />
                  立即同步
                </Button>
                <Button
                  variant="quiet"
                  size="xs"
                  disabled={feishuBusy}
                  onClick={() => void handleDisconnectFeishu()}
                >
                  <Unlink className="size-3.5" />
                  断开
                </Button>
              </div>
            </div>
            {feishuStatus.synced_files.length > 0 && (
              <div className="flex flex-wrap gap-1.5 pt-0.5">
                {feishuStatus.synced_files.map((f) => (
                  <span
                    key={f}
                    className="rounded-[6px] border border-line bg-surface px-2 py-0.5 font-mono text-[11px] text-ink-2"
                  >
                    {f}
                  </span>
                ))}
              </div>
            )}
          </div>
        ) : (
          <div className="space-y-3 rounded-[9px] border border-line bg-inset/45 p-3">
            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
              <label className="space-y-1">
                <span className="text-[11px] text-ink-3">平台</span>
                <select
                  value={feishuDomain}
                  onChange={(e) => setFeishuDomain(e.target.value === "lark" ? "lark" : "feishu")}
                  className="w-full rounded-[7px] border border-line bg-surface px-2.5 py-1.5 text-[12.5px] text-ink outline-none"
                >
                  <option value="feishu">飞书（中国版）</option>
                  <option value="lark">Lark（国际版）</option>
                </select>
              </label>
              <label className="space-y-1">
                <span className="text-[11px] text-ink-3">应用 App ID</span>
                <input
                  type="text"
                  value={feishuAppId}
                  onChange={(e) => setFeishuAppId(e.target.value)}
                  placeholder="cli_xxxxxxxx"
                  className="w-full rounded-[7px] border border-line bg-surface px-2.5 py-1.5 font-mono text-[12px] text-ink outline-none"
                />
              </label>
              <label className="space-y-1">
                <span className="text-[11px] text-ink-3">
                  App Secret{feishuStatus?.app_id_configured ? "（已加密保存，留空沿用）" : ""}
                </span>
                <input
                  type="password"
                  value={feishuAppSecret}
                  onChange={(e) => setFeishuAppSecret(e.target.value)}
                  placeholder="Vault 加密存储"
                  className="w-full rounded-[7px] border border-line bg-surface px-2.5 py-1.5 font-mono text-[12px] text-ink outline-none"
                />
              </label>
            </div>
            {feishuStatus?.callback_url && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-[7px] border border-line bg-surface px-2.5 py-1.5 text-[11px] text-ink-3">
                <span className="truncate font-mono">
                  飞书开放平台重定向 URL：{feishuStatus.callback_url}
                </span>
                <button
                  type="button"
                  onClick={() => {
                    void navigator.clipboard.writeText(feishuStatus.callback_url || "");
                    onNotify("info", "已复制 OAuth 回调地址");
                  }}
                  className="inline-flex shrink-0 items-center gap-1 text-accent hover:underline"
                >
                  <Copy className="size-3" />
                  复制
                </button>
              </div>
            )}
            <div className="flex justify-end">
              <Button
                variant="secondary"
                size="xs"
                disabled={feishuBusy || !feishuAppId.trim()}
                onClick={() => void handleConnectFeishu()}
              >
                <ExternalLink className="size-3.5" />
                授权连接飞书个人身份
              </Button>
            </div>
          </div>
        )}
      </div>

      {/* Section 3: L0 Static vs L3 Tail Injection Preview */}
      <details className="ade-card p-4" open>
        <summary className="cursor-pointer select-none text-[13px] font-semibold text-ink">
          实时注入预览（L0 静态通道 + L3 消息尾注）
        </summary>
        <div className="mt-3 grid grid-cols-1 gap-3 md:grid-cols-2">
          <div className="space-y-1.5">
            <div className="text-[11px] font-medium text-ink-3">
              L0 Static（Harness 原生投影 · claude/agy/codex 缓存友好）
            </div>
            <pre className="max-h-56 overflow-auto rounded-[8px] border border-line bg-inset/60 p-3 font-mono text-[11px] leading-relaxed whitespace-pre-wrap text-ink-2">
              {data?.l0_preview || "（尚未填写主人档案）"}
            </pre>
          </div>
          <div className="space-y-1.5">
            <div className="text-[11px] font-medium text-ink-3">
              L3 Ephemeral Tail（追加到每轮用户消息尾部，不污染前缀）
            </div>
            <pre className="max-h-56 overflow-auto rounded-[8px] border border-line bg-inset/60 p-3 font-mono text-[11px] leading-relaxed whitespace-pre-wrap text-ink-2">
              {data?.l3_preview || "[Turn Context: ...]"}
            </pre>
          </div>
        </div>
      </details>
    </div>
  );
}
