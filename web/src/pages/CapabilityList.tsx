import { t } from "@lingui/core/macro";
import { useState, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  Blocks,
  Search,
  ScanLine,
  ShieldCheck,
  ChevronRight,
} from "lucide-react";
import { api, type DiscoveryEntry } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { Switch } from "@/components/affect/switch-clean";

type Managed = {
  plugin?: boolean;
  name: string;
  source: string;
  location: string;
  id: string;
  title: ReactNode;
  enabled: boolean;
  partial?: boolean;
  disabled?: string;
  onSwitch: () => void;
  detail: ReactNode;
};
type Props = {
  kind: "mcp" | "hooks";
  rows: Managed[];
  pending: boolean;
  pick: (node: string, id: string) => void;
};
type Found = DiscoveryEntry & { node: string; location: string };
const sources = { market: t`插件市场`, builtin: t`内置`, scan: t`扫描发现`, manual: t`手动导入` };
function Origin({
  type,
  where,
}: {
  type: keyof typeof sources;
  where: string;
}) {
  return (
    <div className="cap-origin">
      <span data-source={type}>
        {type === "builtin" ? (
          <Blocks size={13} />
        ) : type === "scan" ? (
          <Search size={13} />
        ) : null}
        {sources[type]}
      </span>
      <small>{where}</small>
    </div>
  );
}
export function CapabilityList({ kind, rows, pending, pick }: Props) {
  const mcp = kind === "mcp";
  const { data: nodes } = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const [open, setOpen] = useState(false);
  const [node, setNode] = useState("");
  const [origin, setOrigin] = useState("");
  const [status, setStatus] = useState("");
  const [text, setText] = useState("");
  const [confirm, setConfirm] = useState<Managed>();
  const selected = confirm;
  const scan = useMutation({
    mutationFn: async (id: string) => {
      const results = await Promise.all(
        (nodes ?? [])
          .filter((n) => !id || n.ID === id)
          .map(async (n) => {
            const items: Found[] = [];
            const issues: string[] = [];
            try {
              if (n.Status !== "online") throw new Error(t`设备离线`);
              const res = await api.discover(n.ID, kind);
              for (const it of res.Items ?? [])
                items.push({ ...it, node: n.ID, location: n.Name });
              for (const issue of res.Issues ?? [])
                issues.push(n.Name + " · " + issue);
            } catch (e) {
              issues.push(
                n.Name + " · " + (e instanceof Error ? e.message : t`读取失败`),
              );
            }
            return { items, issues };
          }),
      );
      return {
        items: results.flatMap((r) => r.items),
        issues: results.flatMap((r) => r.issues),
        total: results.length,
      };
    },
    onSuccess: () => {
      setOpen(false);
      setOrigin("");
      setText("");
      setStatus("");
    },
  });
  const discoveries = (scan.data?.items ?? []).filter(
    (x) => !rows.some((r) => r.id === x.ID && r.location === x.location),
  );
  const match = (where: string, mode: string, value: string) =>
    (!origin || origin === where) &&
    (!status || status === mode) &&
    value.toLowerCase().includes(text.toLowerCase().trim());
  const builtin = mcp
    ? [
        "Alex MCP",
        t`会话工具桥接`,
        "Codex · Claude Code",
        t`在支持并接入 Alex 工具的会话中按需加载。权限由当前会话和工具审批决定。`,
      ]
    : [
        "UserPromptSubmit",
        t`补充本轮上下文`,
        "Claude Code",
        t`只在支持的私有上下文请求中按需加载，不会读取个人 Hooks。`,
      ];
  const showBuiltin = match("builtin", "system", builtin.join(" "));
  const installed = rows.filter((r) =>
    match(
      r.plugin ? "market" : r.source ? "scan" : "manual",
      r.enabled ? "on" : r.disabled ? "draft" : "off",
      [r.name, r.location, r.source].join(" "),
    ),
  );
  const found = discoveries.filter((r) =>
    match(
      "scan",
      r.Reason ? "unsupported" : "new",
      [r.Name, r.location, r.Source, r.Kind].join(" "),
    ),
  );
  const count = rows.filter((r) => r.enabled).length;
  const drafts = rows.filter((r) => !!r.disabled).length;
  const available = discoveries.filter((r) => !r.Reason).length;
  const countText = [
    t`已启用 ${count}`,
    t`未启用 ${rows.length - count - drafts}`,
    drafts ? t`待配置 ${drafts}` : "",
    available ? t`待导入 ${available}` : "",
    discoveries.length > available
      ? t`仅查看 ${discoveries.length - available}`
      : "",
    t`系统管理 1`,
  ]
    .filter(Boolean)
    .join(" · ");
  return (
    <div className="cap-list" data-capabilities>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-[13px] text-[var(--ink-2)]">{countText}</span>
        <Button
          variant="secondary"
          size="sm"
          icon={<ScanLine size={15} />}
          disabled={!nodes?.length || scan.isPending || pending}
          onClick={() => setOpen(true)}
        >{t`扫描设备`}</Button>
      </div>
      <div className="cap-filters">
        <input
          className="ws-input"
          type="search"
          aria-label={t`搜索名称或设备`}
          placeholder={t`搜索名称或设备`}
          value={text}
          onChange={(e) => setText(e.target.value)}
        />
        <select
          className="ws-input"
          aria-label={t`筛选来源`}
          value={origin}
          onChange={(e) => setOrigin(e.target.value)}
        >
          <option value="">{t`全部来源`}</option>
          {Object.entries(sources).filter(([key]) => mcp || key !== "market").map(([key, label]) => (
            <option key={key} value={key}>
              {label}
            </option>
          ))}
        </select>
        <select
          className="ws-input"
          aria-label={t`筛选状态`}
          value={status}
          onChange={(e) => setStatus(e.target.value)}
        >
          <option value="">{t`全部状态`}</option>
          <option value="on">{t`已启用`}</option>
          <option value="off">{t`未启用`}</option>
          <option value="draft">{t`待配置`}</option>
          <option value="new">{t`待导入`}</option>
          <option value="unsupported">{t`仅查看`}</option>
          <option value="system">{t`系统管理`}</option>
        </select>
      </div>
      {scan.data && (
        <div className="cap-note">{t`扫描 ${scan.data.total} 台设备，发现 ${scan.data.items.length} 项配置。未自动授权。`}{scan.data.issues.map((issue, i) => (
            <p key={i}>{issue}</p>
          ))}
        </div>
      )}
      <div className="cap-grid cap-head">
        <span>{t`名称与用途`}</span>
        <span>{t`来源`}</span>
        <span>{t`状态`}</span>
        <span>{t`操作`}</span>
      </div>
      {showBuiltin && (
        <details>
          <summary className="cap-grid">
            <div>
              <b>{builtin[0]}</b>
              <small>{builtin[1]}</small>
            </div>
            <Origin type="builtin" where={t`适用端 · ${builtin[2]}`} />
            <span className="cap-state system">{t`按需启用`}</span>
            <span className="cap-last">{t`系统管理`}</span>
          </summary>
          <p className="cap-note">{builtin[3]}</p>
        </details>
      )}
      {installed.map((r) => (
        <div data-installed key={r.name} className="cap-installed">
          <details>
            <summary className="cap-grid">
              <div className="cap-name">
                <ChevronRight size={15} />
                <div>
                  {r.title}
                  {r.disabled && <small>{t`未启用 · ${r.disabled}`}</small>}
                </div>
              </div>
              <Origin
                type={r.plugin ? "market" : r.source ? "scan" : "manual"}
                where={[r.location, r.source].filter(Boolean).join(" · ")}
              />
              <span className="cap-state" data-on={r.enabled}>
                {r.partial
                  ? t`部分启用`
                  : r.enabled
                    ? t`已启用`
                    : r.disabled
                      ? mcp
                        ? t`待授权`
                        : t`待验证`
                      : t`未启用`}
              </span>
            </summary>
            <div className="cap-body">
              <p className="pt-2 text-[12px] text-[var(--ink-2)]">
                {r.plugin ? t`插件市场` : r.source ? t`已从扫描结果导入` : t`已手动导入`}
              </p>
              {r.detail}
            </div>
          </details>
          <div className="cap-toggle">
            <Switch
              aria-label={t`${r.name} 启用状态`}
              checked={r.enabled}
              disabled={pending || !!r.disabled}
              onChange={() => setConfirm(r)}
            />
          </div>
        </div>
      ))}
      {found.map((r) => (
        <div data-discovered key={r.node + r.ID} className="cap-grid">
          <div>
            <b>{r.Name}</b>
            <small>{r.Kind}</small>
            {r.Reason && <small>{r.Reason}</small>}
          </div>
          <Origin
            type="scan"
            where={r.location + " · " + r.Source + " · " + r.File}
          />
          <span className="cap-state">{r.Reason ? t`仅查看` : t`待导入`}</span>
          <div className="cap-last">
            {r.Reason ? (
              t`不支持`
            ) : rows.some((x) => x.name === r.Name) ? (
              t`名称冲突`
            ) : (
              <Button
                size="sm"
                variant="secondary"
                disabled={pending}
                onClick={() => pick(r.node, r.ID)}
              >{t`导入草稿`}</Button>
            )}
          </div>
        </div>
      ))}
      {!showBuiltin && !installed.length && !found.length && (
        <p className="my-8 text-center text-[var(--ink-2)]">{t`没有匹配的配置。`}<button
            className="underline"
            onClick={() => {
              setOrigin("");
              setStatus("");
              setText("");
            }}
          >{t`清空筛选`}</button>
        </p>
      )}
      <div className="cap-note flex gap-2">
        <ShieldCheck className="shrink-0" size={16} />
        {mcp
          ? t`导入后先检查工具并逐项授权。暂停连接会保留授权并停止调用和知识引用。`
          : t`扫描不执行原生命令。仅支持导入受限的 Starlark Hook，试运行通过后才能启用。`}
      </div>
      <Dialog
        title={t`扫描设备`}
        open={open}
        onOpenChange={setOpen}
        footer={
          <Button
            disabled={scan.isPending || !nodes?.length}
            onClick={() => scan.mutate(node)}
          >{t`开始扫描`}</Button>
        }
      >
        <p className="mb-3 text-sm">
          {t`${mcp
            ? t`一次查找已配置的连接。同名且配置相同的服务合并显示。`
            : t`一次查找已配置的 Hook。相同事件和脚本合并显示。`}只返回名称、来源和可导入状态。不会连接服务或执行脚本。`}</p>
        <select
          className="ws-input w-full"
          aria-label={t`扫描范围`}
          value={node}
          onChange={(e) => setNode(e.target.value)}
        >
          <option value="">{t`全部设备`}</option>
          {nodes?.map((n) => (
            <option key={n.ID} value={n.ID}>
              {n.Name}
            </option>
          ))}
        </select>
      </Dialog>
      <Dialog
        title={selected?.enabled ? t`停用配置` : t`启用配置`}
        open={!!selected}
        onOpenChange={(v) => {
          if (!v) setConfirm(undefined);
        }}
        footer={
          <div className="flex gap-2">
            <Button variant="secondary" onClick={() => setConfirm(undefined)}>{t`取消`}</Button>
            <Button
              disabled={pending}
              onClick={() => {
                selected?.onSwitch();
                setConfirm(undefined);
              }}
            >
              {selected?.enabled ? t`确认停用` : t`确认启用`}
            </Button>
          </div>
        }
      >
        {selected && (
          <>
            <strong>{selected.name}</strong>
            <p>
              {selected.location} · {selected.source || t`手动导入`}
            </p>
            <p className="mt-3">
              {mcp
                ? t`影响该服务已授权的工具和已同步知识，不会新增授权。`
                : t`影响主助理在你自己对话里的后续执行。仅使用已试运行的版本。`}
            </p>
          </>
        )}
      </Dialog>
    </div>
  );
}
