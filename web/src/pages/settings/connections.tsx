import { t } from "@lingui/core/macro";
import { Wrench } from "lucide-react";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Connections as Held } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Confirm, Dialog, Drawer } from "@/components/kit/dialog";
import { AreaField, ChipsField, PickField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Code, Facts, Fold, Tag } from "@/components/kit/parts";
import { Reading } from "@/components/Unread";
import { Capabilities, fromName, Past, Trouble, useDevices } from "./capability";

type Item = Held["Items"][string];
type Tool = NonNullable<Item["Tools"]>[number];

/** Services whose tools Alex may call, each tool allowed one by one. */
export function Connections() {
  const qc = useQueryClient(), q = useQuery({ queryKey: ["connectors"], queryFn: api.connectors, gcTime: 0, retry: false }), data = q.data, at = useDevices();
  const save = useMutation({ mutationFn: api.changeConnector, onSuccess: (d) => qc.setQueryData(["connectors"], d) });
  const [adding, setAdding] = useState({ n: 0, open: false }), [seen, setSeen] = useState(""), [open, setOpen] = useState(false), [removing, setRemoving] = useState(false);
  const act = (Action: string, Name: string, more: Record<string, string | boolean> = {}) => save.mutateAsync({ Action, Name, Tool: "", Revision: data!.Revision, ...more });
  const run = (...args: Parameters<typeof act>) => void act(...args).catch(() => {});
  const item = data?.Items[seen], granted = (c: Item) => Object.keys(c.Allowed).length;
  if (!data) return <Sec name={t`MCP 服务`} bare>{q.isError ? <Trouble of={q.error} /> : <Reading of={q} />}</Sec>;
  return (
    <>
      <Stack className="gap-2">
        <Text block size="xs" tone="soft" className="leading-5">{t`Claude Code 和 Codex 能按需查找已授权的工具，agy 和 Pi 暂不支持。群聊只能用你在对应机器人档案里另选的只读工具。`}</Text>
        {!open && <Trouble of={save.error} />}
      </Stack>
      <Capabilities kind="mcp" name={t`MCP 服务`} busy={save.isPending} pick={(Node, Pick) => save.mutate({ Action: "import", Node, Pick, Revision: data.Revision })}
        note={t`导入后先检查工具并逐项授权。暂停连接会保留授权并停止调用和知识引用。`}
        acts={<Button onClick={() => setAdding((v) => ({ n: v.n + 1, open: true }))}>{t`导入 MCP`}</Button>}
        rows={Object.values(data.Items).map((c) => {
          const name = c.Ref.Name, n = granted(c);
          return { name, kind: t`${c.Ref.Kind} · ${n} 项授权`, source: c.Origin, plugin: !!c.Plugin, id: c.ScanID, location: at.name(c.Node), enabled: !c.Paused && n > 0, partial: !c.Paused && n > 0 && n < (c.Tools?.length ?? 0),
            first: n ? undefined : c.Tools?.length ? t`请先授权工具` : t`待检查工具`, onSwitch: () => act(c.Paused ? "resume" : "pause", name), onOpen: () => { save.reset(); setSeen(name); setOpen(true); } };
        })} />
      <Past name={t`操作记录`} of={data.History} />

      <Drawer wide open={open && !!item} onOpenChange={setOpen} title={seen} note={t`请核对每个工具的说明和参数。你标为只读的工具直接运行，会改东西的每次都要你在网页批准。`}
        foot={item && <><Button variant="ghost" disabled={save.isPending} onClick={() => setRemoving(true)}>{t`移除连接`}</Button>
          <Button variant={item.Tools?.length ? "secondary" : "primary"} loading={save.isPending && save.variables.Action === "inspect"} onClick={() => run("inspect", seen)}>{item.Ref.Kind === "stdio" ? t`启动并检查工具` : t`连接并检查工具`}</Button></>}>
        {item && <>
          <Facts col of={[[t`执行位置`, at.name(item.Node)], [t`方式`, item.Ref.Kind], [t`来自`, [fromName({ plugin: !!item.Plugin, source: item.Origin }), item.Origin].filter(Boolean).join(" · ")], [t`配置摘要`, <Text key="pin" mono>{item.Ref.Pin.slice(0, 12)}</Text>]]} />
          <Trouble of={save.error} />
          <Sec bare name={t`工具`} note={item.Tools?.length ? t`${item.Tools.length} 个，已授权 ${granted(item)} 个` : undefined}>
            {item.Tools?.length ? <Stack className="gap-1">{item.Tools.map((tool) => <OneTool key={tool.Name + tool.Digest} tool={tool} of={item} busy={save.isPending} run={run} />)}</Stack>
              : <Text size="xs" tone="soft">{t`还没有检查过。检查时才会连接这个服务。`}</Text>}
          </Sec>
        </>}
      </Drawer>
      <Confirm danger open={removing} onOpenChange={setRemoving} title={t`移除 ${seen}？`} note={t`移除连接并清除该连接的知识快照？`} yes={t`移除连接`} onYes={async () => { await act("remove", seen); setOpen(false); }} />
      <Add key={adding.n} open={adding.open} onOpenChange={(to) => setAdding((v) => ({ ...v, open: to }))} revision={data.Revision} devices={at.all} />
    </>
  );
}

/** What it says it does, what it takes, and what the owner allows. Its own word that it only reads is not trusted. */
function OneTool({ tool, of: c, busy, run }: { tool: Tool; of: Item; busy: boolean; run: (action: string, name: string, more?: Record<string, string | boolean>) => void }) {
  const [mode, setMode] = useState<"write" | "read">("write"), name = c.Ref.Name, allowed = c.Allowed[tool.Name], reads = c.Reads[tool.Name], source = c.Sources[tool.Name];
  return (
    <Fold name={<><Wrench />{tool.Name}</>} note={allowed ? <Tag tone="good" value={1}>{reads ? t`已授权 · 只读` : t`已授权 · 会改东西`}</Tag> : t`未授权`}>
      <Stack className="gap-3 pt-1 pb-4 md:pl-6" role="group" aria-label={tool.Name}>
        <Text block size="xs" tone="soft" className="leading-5 whitespace-pre-wrap [overflow-wrap:anywhere]">{tool.Description == null ? t`请重新检查工具，核对说明和参数后再授权。若仍看不到说明，请更新执行端。` : tool.Description || t`服务没有提供说明`}</Text>
        <Code label={t`${tool.Name} 的参数`}>{JSON.stringify(tool.Schema, null, 2)}</Code>
        <Text size="xs" tone="faint">{tool.ReadOnly ? t`服务声明只读，仅供参考` : t`服务说它可能写入`} · {tool.Digest.slice(0, 8)}{source && " · " + t`已同步修订 ${source.Revision.slice(0, 12)}`}</Text>
        {allowed ? <Flex wrap>
          {reads && <Button disabled={busy || c.Paused} onClick={() => run("sync", name, { Tool: tool.Name })}>{t`调用并同步知识`}</Button>}
          <Button variant="ghost" disabled={busy} onClick={() => run("revoke", name, { Tool: tool.Name })}>{t`撤权并清除知识`}</Button>
        </Flex> : tool.Description != null && <>
          <ChipsField name={t`调用权限`} value={mode} onChange={setMode} disabled={busy} of={[{ value: "write", label: t`会改东西，每次问我` }, { value: "read", label: t`只读，直接运行` }]} />
          <Flex><Button variant="primary" disabled={busy} onClick={() => run("grant", name, { Tool: tool.Name, Digest: tool.Digest, ReadOnly: mode === "read" })}>{t`授权此工具`}</Button></Flex>
        </>}
      </Stack>
    </Fold>
  );
}

/** A draft of a connection. Only its name, kind and digest are kept, and nothing is connected yet. */
function Add({ open, onOpenChange, revision, devices }: { open: boolean; onOpenChange: (open: boolean) => void; revision: number; devices: ReturnType<typeof useDevices>["all"] }) {
  const qc = useQueryClient(), [way, setWay] = useState<"form" | "text">("form"), [node, setNode] = useState(""), [name, setName] = useState(""), [address, setAddress] = useState(""), [config, setConfig] = useState(""), [wrong, setWrong] = useState("");
  const save = useMutation({ mutationFn: api.changeConnector, onSuccess: (d) => { qc.setQueryData(["connectors"], d); onOpenChange(false); } });
  const keep = () => {
    let Config = config;
    if (way === "form") {
      try { const url = new URL(address.trim()); if (url.username || url.password || url.search || url.hash) throw new Error(); } catch { return setWrong(t`请填写完整服务地址，不要带账号、密码、查询串或片段。`); }
      Config = JSON.stringify({ mcpServers: { [name.trim()]: { url: address.trim() } } });
    }
    save.mutate({ Action: "import", Name: "", Tool: "", Revision: revision, Config, Node: node });
  };
  return (
    <Dialog open={open} onOpenChange={onOpenChange} hold={!!(config || address || name)} title={t`导入 MCP`} note={t`只保存名称、类型和配置摘要。保存草稿不会连接或执行。`}
      foot={<><Button variant="ghost" onClick={() => onOpenChange(false)}>{t`取消`}</Button><Button variant="primary" loading={save.isPending} disabled={way === "form" ? !name.trim() || !address.trim() : !config.trim()} onClick={keep}>{t`保存连接草稿`}</Button></>}>
      <ChipsField name={t`怎么填`} value={way} onChange={setWay} of={[{ value: "form", label: t`服务名和地址` }, { value: "text", label: t`粘贴 JSON 或 TOML` }]} />
      {way === "form" ? <>
        <TextField name={t`MCP 服务名`} value={name} placeholder="docs" onChange={setName} />
        <TextField name={t`MCP 服务地址`} type="url" value={address} error={wrong} placeholder="https://example.org/mcp" onChange={(v) => { setAddress(v); setWrong(""); }} />
      </> : <AreaField name={t`MCP 配置`} rows={5} className="font-mono text-xs" note={t`一次一个服务。密钥改用环境变量名，stdio 使用绝对程序路径。`} placeholder={'{"mcpServers":{"docs":{"url":"https://example.org/mcp"}}}'} value={config} onChange={setConfig} />}
      <PickField name={t`执行位置`} label={t`MCP 执行位置`} value={node} onChange={setNode} note={t`执行端须在自己的 connectors.json 中按服务名授权相同配置。`} of={[{ value: "", label: t`Alex · 仅 HTTP` }, ...devices.map((n) => ({ value: n.id, label: n.name, note: n.online ? undefined : t`离线` }))]} />
      <Trouble of={save.error} />
    </Dialog>
  );
}
