import { t } from "@lingui/core/macro";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type ExpressionSpec } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Dialog, Drawer } from "@/components/kit/dialog";
import { AreaField, FilePick, PickField, TextField } from "@/components/kit/form";
import { Flex, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Code, Facts, Row } from "@/components/kit/parts";
import { Reading } from "@/components/Unread";
import { Capabilities, fromName, Part, Past, Trouble, useDevices } from "./capability";

const EVENTS: Record<string, string> = { Plugin: t`设备插件 · 文本处理`, PreToolUse: t`MCP 调用前 · 可拦截`, PostToolUse: t`MCP 调用后 · 记录`, SessionStart: t`会话启动 · 可拦截`, Stop: t`任务结束 · 记录` };
const BLANK: ExpressionSpec = { Name: "", Event: "Plugin", Script: "text.strip().upper()" };
const KEY = ["extensions"];

/** Small scripts of the owner's that run at a moment in the work, or change a text on a device. Each has to run once before it can be turned on. */
export function Extensions() {
  const qc = useQueryClient(), q = useQuery({ queryKey: KEY, queryFn: api.extensions, gcTime: 0, retry: false }), data = q.data, at = useDevices();
  const save = useMutation({ mutationFn: api.changeExtension, onSuccess: (d) => qc.setQueryData(KEY, d) });
  const [edit, setEdit] = useState<{ n: number; open: boolean; spec: ExpressionSpec; node: string }>({ n: 0, open: false, spec: BLANK, node: "" }), [seen, setSeen] = useState(""), [open, setOpen] = useState(false), [input, setInput] = useState("alex_ping");
  const act = (Action: string, Name: string, Version = 0) => save.mutateAsync({ Revision: data!.Library.Revision, Action, Name, Version, ...(Action === "verify" ? { Input: input } : {}) });
  const run = (...args: Parameters<typeof act>) => void act(...args).catch(() => {});
  const begin = (spec = BLANK, node = "") => setEdit((v) => ({ n: v.n + 1, open: true, spec, node }));
  if (!data) return <Sec name={t`Hooks 与插件`} bare>{q.isError ? <Trouble of={q.error} /> : <Reading of={q} />}</Sec>;
  const x = data.Library.Items[seen], s = x?.Spec, where = (event: string, node: string) => event === "Plugin" ? at.name(node) : "Alex";
  return (
    <>
      <Text block size="xs" tone="soft" className="leading-5">{t`你自己的对话里生效，网页和飞书私聊都算。独立进程限时 2 秒。仅处理指定文本，不能联网、读写文件或代替审批。`}</Text>
      {!open && <Trouble of={save.error} />}
      <Capabilities kind="hooks" name={t`Hooks 与插件`} busy={save.isPending} pick={(Node, Pick) => save.mutate({ Action: "import", Node, Pick, Revision: data.Library.Revision })}
        note={t`扫描不执行原生命令。仅支持导入受限的 Starlark Hook，试运行通过后才能启用。`} acts={<Button onClick={() => begin()}>{t`导入扩展`}</Button>}
        rows={Object.values(data.Library.Items).map((it) => ({ name: it.Spec.Name, kind: `v${(it.History?.length || 0) + 1} · ${EVENTS[it.Spec.Event]}`, source: it.Origin, id: it.ScanID, location: where(it.Spec.Event, it.Node), enabled: it.Enabled,
          first: it.Verified ? undefined : t`请先试运行`, onSwitch: () => act(it.Enabled ? "disable" : "enable", it.Spec.Name), onOpen: () => { save.reset(); setSeen(it.Spec.Name); setOpen(true); } }))} />
      <Past name={t`扩展执行记录`} of={data.Log} />

      <Drawer open={open && !!x} onOpenChange={setOpen} title={seen} note={s && EVENTS[s.Event]}
        foot={x && s && <>{!x.Enabled && <Button variant="ghost" onClick={() => begin(s, x.Node)}>{t`更新扩展`}</Button>}
          <Button variant={x.Enabled || !x.Verified ? "secondary" : "primary"} disabled={save.isPending || !x.Verified} onClick={() => run(x.Enabled ? "disable" : "enable", seen)}>{x.Enabled ? t`停用扩展` : t`启用扩展`}</Button></>}>
        {x && s && <>
          <Facts col of={[[t`状态`, x.Enabled ? t`已启用` : x.Verified ? t`未启用` : t`待验证，请先试运行`], [t`版本`, "v" + ((x.History?.length || 0) + 1)], [t`事件`, s.Event], [t`安装位置`, where(s.Event, x.Node)], [t`来自`, [fromName({ source: x.Origin }), x.Origin].filter(Boolean).join(" · ")]]} />
          <Part name={t`Starlark 表达式`}><Code label={t`${seen} 的表达式`}>{s.Script}</Code></Part>
          <AreaField name={t`测试输入`} rows={1} value={input} onChange={setInput} />
          <Flex wrap><Button loading={save.isPending && save.variables.Action === "verify"} onClick={() => run("verify", seen)}>{s.Event === "Plugin" ? t`安装并试运行` : t`试运行 Hook`}</Button>
            {save.variables?.Name === seen && save.data?.Result && <Text size="xs" tone="soft" role="status" className="[overflow-wrap:anywhere]">{t`进程返回 · ${save.data.Result}`}</Text>}</Flex>
          <Trouble of={save.error} />
          {!!x.History?.length && <Sec name={t`以前的版本`}>{x.History.map((old, i) => <Row key={i} title={"v" + (i + 1)} note={<Text mono tone="soft" className="line-clamp-2">{old.Script}</Text>} control={[<Button key="back" variant="ghost" disabled={save.isPending} onClick={() => run("rollback", seen, i + 1)}>{t`回滚至 v${i + 1} 草稿`}</Button>]} />)}</Sec>}
        </>}
      </Drawer>
      <Draft key={edit.n} {...edit} onOpenChange={(to) => setEdit((v) => ({ ...v, open: to }))} revision={data.Library.Revision} devices={at.all} />
    </>
  );
}

/** Written here or taken from a file. Every change is a draft that has to run again. */
function Draft({ open, onOpenChange, revision, devices, spec: start, node: place }: { open: boolean; onOpenChange: (open: boolean) => void; revision: number; devices: ReturnType<typeof useDevices>["all"]; spec: ExpressionSpec; node: string }) {
  const qc = useQueryClient(), [spec, setSpec] = useState(start), [node, setNode] = useState(place), [file, setFile] = useState<{ Zip?: string; Config?: string }>({}), [picked, setPicked] = useState(""), [tooBig, setTooBig] = useState(false);
  const save = useMutation({ mutationFn: api.changeExtension, onSuccess: (d) => { qc.setQueryData(KEY, d); onOpenChange(false); } }), whole = !!(file.Zip || file.Config);
  const take = async ([f]: File[]) => {
    if (!f) return;
    setFile({}); setTooBig(f.size > 512 * 1024); setPicked(f.name);
    if (f.size > 512 * 1024) return;
    if (f.name.endsWith(".star")) setSpec({ ...spec, Script: await f.text() });
    else if (f.name.endsWith(".zip")) { let raw = ""; for (const n of new Uint8Array(await f.arrayBuffer())) raw += String.fromCharCode(n); setFile({ Zip: btoa(raw) }); }
    else setFile({ Config: await f.text() });
  };
  return (
    <Dialog open={open} onOpenChange={onOpenChange} hold={spec !== start || !!picked} title={start.Name ? t`更新 ${start.Name}` : t`导入扩展`} note={t`每次变更后需重新试运行和授权。`}
      foot={<><Button variant="ghost" onClick={() => onOpenChange(false)}>{t`取消`}</Button><Button variant="primary" loading={save.isPending} disabled={!whole && (!spec.Name.trim() || !spec.Script.trim())} onClick={() => save.mutate({ Revision: revision, Action: "import", Name: "", Version: 0, Spec: spec, Node: node, ...file })}>{t`保存扩展草稿`}</Button></>}>
      {!whole && <>
        <TextField name={t`扩展名`} placeholder="review" value={spec.Name} onChange={(Name) => setSpec({ ...spec, Name })} />
        <PickField name={t`事件映射`} value={spec.Event} onChange={(Event) => setSpec({ ...spec, Event, Script: Event === "Plugin" ? BLANK.Script : '"deny" if text == "alex_secret_use" else "pass"' })} of={Object.entries(EVENTS).map(([value, label]) => ({ value, label }))} />
        <AreaField name={t`Starlark 表达式`} rows={2} className="font-mono text-xs" value={spec.Script} onChange={(Script) => setSpec({ ...spec, Script })} note={t`text 为工具名、执行器名、结束状态或插件输入。Hook 只能返回 pass 或 deny。插件返回文本。`} />
      </>}
      <PickField name={t`安装位置`} value={node} onChange={setNode} of={[{ value: "", label: t`Alex · 仅 Hook` }, ...devices.map((n) => ({ value: n.id, label: n.name, note: n.online ? undefined : t`离线` }))]} />
      <Part name={t`也可选择清单替代以上表达式`}>
        <Flex wrap><FilePick label={t`选择扩展清单`} accept=".json,.zip,.star" onPick={(f) => void take(f)}>{t`选择文件`}</FilePick>{picked && <Text size="xs" tone="soft">{picked}</Text>}{whole && <Button variant="ghost" onClick={() => { setFile({}); setPicked(""); }}>{t`不用它`}</Button>}</Flex>
        <Text size="xs" tone="soft" className="leading-5">{t`支持单一 Alex JSON 清单、只含 alex-extension.json 的 ZIP、受限 .star 和 Claude 的 starlark 事件。原生命令不会执行。`}</Text>
        <Trouble of={tooBig && t`文件超过 512 KB，没有用上`} />
      </Part>
      <Trouble of={save.error} />
    </Dialog>
  );
}
