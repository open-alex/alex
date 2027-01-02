import { t } from "@lingui/core/macro";
import { Blocks, Plug, ScanLine, ScanSearch, Webhook } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { api, type DiscoveryEntry } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Confirm, Dialog } from "@/components/kit/dialog";
import { Find, Pick, PickField, Switch } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { Filter, Labeled, Sec } from "@/components/kit/page";
import { Glyph, Row, Tag, type Tone } from "@/components/kit/parts";

/** The devices as these four tabs know them: online, and what they can take. */
export const useDevices = () => {
  const q = useQuery({ queryKey: ["managedSkills"], queryFn: api.managedSkills, retry: false, gcTime: 0, refetchOnWindowFocus: false }), all = q.data?.nodes ?? [];
  return { ...q, all, name: (id?: string) => all.find((n) => n.id === id)?.name || id || "Alex" };
};
export const Trouble = ({ of }: { of?: { message: string } | string | null | false }) => of ? <Text block size="xs" tone="bad" role="alert" className="leading-5 [overflow-wrap:anywhere]">{typeof of === "string" ? of : of.message}</Text> : null;
/** What was done here before, the newest first as the Hub gives it. */
export const Past = ({ name, of }: { name: string; of?: string[] | null }) => !!of?.length && <Sec name={name}>{of.map((line, i) => <Row key={i} title={<Text size="xs" tone="soft" className="[overflow-wrap:anywhere]">{line}</Text>} />)}</Sec>;

/** A connection or an extension that is kept here. */
export interface Kept {
  name: string;
  /** What kind it is, before where it comes from */
  kind: string;
  plugin?: boolean;
  source: string;
  location: string;
  /** What the scan calls it, so it is not listed twice */
  id: string;
  enabled: boolean;
  partial?: boolean;
  /** What has to be done before it can be turned on */
  first?: string;
  onSwitch: () => Promise<unknown>;
  onOpen: () => void;
}
type Found = DiscoveryEntry & { node: string; location: string };
type From = "market" | "builtin" | "scan" | "manual";
const FROM: Record<From, string> = { market: t`插件市场`, builtin: t`内置`, scan: t`扫描发现`, manual: t`手动导入` };
export const from = (it: Where): From => it.plugin ? "market" : it.source ? "scan" : "manual";
type Where = { plugin?: boolean; source: string };
export const fromName = (it: Where) => FROM[from(it)];

/** What is connected or hooked in, what Alex has of its own, and what a scan of the devices found. */
export function Capabilities({ kind, rows, busy, pick, name, note, acts }: { kind: "mcp" | "hooks"; rows: Kept[]; busy: boolean; pick: (node: string, id: string) => void; name: string; note: ReactNode; acts: ReactNode }) {
  const mcp = kind === "mcp", nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data;
  const [open, setOpen] = useState(false), [node, setNode] = useState(""), [origin, setOrigin] = useState(""), [status, setStatus] = useState(""), [words, setWords] = useState("");
  const [turning, setTurning] = useState<Kept>(), [asking, setAsking] = useState(false);
  const clear = () => { setOrigin(""); setStatus(""); setWords(""); };
  const scan = useMutation({
    mutationFn: async (id: string) => {
      const each = await Promise.all((nodes ?? []).filter((n) => !id || n.ID === id).map(async (n) => {
        try {
          if (n.Status !== "online") throw new Error(t`设备离线`);
          const res = await api.discover(n.ID, kind);
          return { items: (res.Items ?? []).map((it): Found => ({ ...it, node: n.ID, location: n.Name })), issues: (res.Issues ?? []).map((it) => n.Name + " · " + it) };
        } catch (e) { return { items: [], issues: [n.Name + " · " + (e instanceof Error ? e.message : t`读取失败`)] }; }
      }));
      return { items: each.flatMap((r) => r.items), issues: each.flatMap((r) => r.issues), total: each.length };
    },
    // 不占着窗口等，扫到的列在下面。
    onMutate: () => setOpen(false),
    onSuccess: clear,
  });
  const unknown = (scan.data?.items ?? []).filter((x) => !rows.some((r) => r.id === x.ID && r.location === x.location));
  const match = (where: From, mode: string, value: string) => (!origin || origin === where) && (!status || status === mode) && value.toLowerCase().includes(words.toLowerCase().trim());
  const own = mcp
    ? { name: "Alex MCP", what: t`会话工具桥接`, on: t`Codex、Claude Code`, more: t`在支持并接入 Alex 工具的会话中按需加载。权限由当前会话和工具审批决定。` }
    : { name: "UserPromptSubmit", what: t`补充本轮上下文`, on: "Claude Code", more: t`只在支持的私有上下文请求中按需加载，不会读取个人 Hooks。` };
  const showOwn = match("builtin", "system", Object.values(own).join(" "));
  const kept = rows.filter((r) => match(from(r), r.enabled ? "on" : r.first ? "draft" : "off", [r.name, r.location, r.source].join(" ")));
  const found = unknown.filter((r) => match("scan", r.Reason ? "unsupported" : "new", [r.Name, r.location, r.Source, r.Kind].join(" ")));
  const state = (r: Kept): [Tone, string] => r.partial ? ["good", t`部分启用`] : r.enabled ? ["good", t`已启用`] : r.first ? ["warn", mcp ? t`待授权` : t`待验证`] : ["faint", t`未启用`];
  return (
    <>
      <Sec name={name} acts={<>
        <Filter n={[origin, status, words.trim()].filter(Boolean).length} onClear={clear}>
          <Find grow hint={t`按名称或来源找`} value={words} onChange={setWords} />
          <Labeled name={t`来源`}><Pick label={t`筛选来源`} value={origin} onChange={setOrigin} of={[{ value: "", label: t`全部来源` }, ...Object.entries(FROM).map(([value, label]) => ({ value, label }))]} /></Labeled>
          <Labeled name={t`状态`}><Pick label={t`筛选状态`} value={status} onChange={setStatus} of={[{ value: "", label: t`全部状态` }, { value: "on", label: t`已启用` }, { value: "off", label: t`未启用` }, { value: "draft", label: mcp ? t`待授权` : t`待验证` }, { value: "new", label: t`待导入` }, { value: "unsupported", label: t`仅查看` }, { value: "system", label: t`系统管理` }]} /></Labeled>
        </Filter>
        <Button variant="ghost" icon={<ScanLine />} disabled={!nodes?.length || busy} loading={scan.isPending} onClick={() => setOpen(true)}>{t`扫描设备`}</Button>{acts}
      </>}>
        {kept.map((r) => {
          const [tone, word] = state(r);
          return <Row key={r.name} hooks={{ "data-installed": r.name }} lead={<Glyph>{mcp ? <Plug /> : <Webhook />}</Glyph>} title={r.name} note={[r.kind, fromName(r), r.location, r.first].filter(Boolean).join(" · ")} value={<Tag tone={tone} value={r.partial ? .5 : 1}>{word}</Tag>} onOpen={r.onOpen}
            control={[<Switch key="on" label={t`${r.name} 启用状态`} checked={r.enabled} disabled={busy || !!r.first} onChange={() => { setTurning(r); setAsking(true); }} />]} />;
        })}
        {showOwn && <Row hooks={{ "data-builtin": true }} lead={<Glyph><Blocks /></Glyph>} title={own.name} note={t`${own.what} · 内置 · ${own.on}。${own.more}`} value={t`按需启用`} />}
        {!showOwn && !kept.length && <Row title={<Text tone="soft">{t`没有匹配的配置。`}</Text>} control={[<Button key="all" variant="ghost" onClick={clear}>{t`清空筛选`}</Button>]} />}
      </Sec>
      <Text block size="xs" tone="soft" className="-mt-4 leading-5">{note}</Text>
      {scan.data && <Sec name={t`扫描结果`} note={t`扫描 ${scan.data.total} 台设备，发现 ${scan.data.items.length} 项配置。未自动授权。`} acts={<Button variant="ghost" onClick={() => scan.reset()}>{t`收起`}</Button>}>
        {found.map((r) => <Row key={r.node + r.ID} hooks={{ "data-discovered": r.Name }} lead={<Glyph><ScanSearch /></Glyph>} title={r.Name} note={[r.Kind, r.location, r.Source, r.File, r.Reason].filter(Boolean).join(" · ")}
          value={r.Reason ? t`仅查看` : rows.some((x) => x.name === r.Name) ? t`名称冲突` : t`待导入`}
          control={r.Reason || rows.some((x) => x.name === r.Name) ? undefined : [<Button key="in" disabled={busy} onClick={() => pick(r.node, r.ID)}>{t`导入草稿`}</Button>]} />)}
        {!found.length && <Row title={<Text tone="soft">{unknown.length ? t`没有匹配的配置。` : t`没有还没导入的`}</Text>} />}
        {scan.data.issues.map((it, i) => <Row key={i} title={<Text size="xs" tone="soft">{it}</Text>} />)}
      </Sec>}
      <Dialog size="sm" title={t`扫描设备`} note={(mcp ? t`找已经配好的连接，同名且配置相同的合并显示。` : t`找已经配好的 Hook，相同事件和脚本合并显示。`) + t`只读名称、来源和能不能导入，不连接服务，也不执行脚本。`} open={open} onOpenChange={setOpen}
        foot={<Button variant="primary" loading={scan.isPending} disabled={!nodes?.length} onClick={() => scan.mutate(node)}>{t`开始扫描`}</Button>}>
        <PickField name={t`扫描范围`} value={node} onChange={setNode} of={[{ value: "", label: t`全部设备` }, ...(nodes ?? []).map((n) => ({ value: n.ID, label: n.Name, note: n.Status === "online" ? undefined : t`离线` }))]} />
      </Dialog>
      <Confirm open={asking} onOpenChange={setAsking} title={turning?.enabled ? t`停用 ${turning.name}？` : t`启用 ${turning?.name ?? ""}？`} yes={turning?.enabled ? t`确认停用` : t`确认启用`} onYes={async () => { await turning?.onSwitch(); }}
        note={mcp ? t`影响该服务已授权的工具和已同步知识，不会新增授权。` : t`影响主助理在你自己对话里的后续执行。仅使用已试运行的版本。`} />
    </>
  );
}

/** One thing under its name, within a drawer. */
export const Part = ({ name, children }: { name: ReactNode; children: ReactNode }) => <Stack className="gap-1.5"><Text size="xs" tone="soft">{name}</Text>{children}</Stack>;
