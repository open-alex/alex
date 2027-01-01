import { t } from "@lingui/core/macro";
import { Layers } from "lucide-react";
import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, type ManagedSkill, type SkillSource } from "@/api/client";
import { Button, Go } from "@/components/kit/button";
import { Dialog, Drawer } from "@/components/kit/dialog";
import { AreaField, ChipsField, FilePick, PickField, Switch, SwitchField } from "@/components/kit/form";
import { Flex, Prose, Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Code, Facts, Fold, Glyph, Row, Tag } from "@/components/kit/parts";
import { Reading } from "@/components/Unread";
import { locale } from "@/i18n";
import { Part, Trouble, useDevices } from "./capability";

type Act = "enable" | "disable" | "rollback";
type Way = "file" | "folder" | "device";
const Files = ({ of }: { of: Record<string, string> }) => <Stack className="gap-1">{Object.entries(of).map(([path, text]) => <Fold key={path} name={path}><Code label={path}>{text}</Code></Fold>)}</Stack>;
const written = (it: ManagedSkill) => "---\nname: " + it.name + "\ndescription: " + JSON.stringify(it.description) + "\n---\n\n" + it.content;
const useChange = () => {
  const qc = useQueryClient();
  return useMutation({ mutationFn: api.changeSkill, onSuccess: (d) => qc.setQueryData(["managedSkills"], d) });
};

/** What Alex knows how to do, and which devices can take it along. */
export function Skills() {
  const at = useDevices(), lib = at.data, items = lib?.library.items ?? [];
  const [seen, setSeen] = useState(""), [open, setOpen] = useState(false), item = items.find((s) => s.name === seen);
  const [input, setInput] = useState<{ n: number; way: Way; item?: ManagedSkill }>({ n: 0, way: "file" }), [adding, setAdding] = useState(false);
  const [change, setChange] = useState<{ n: number; act: Act; item?: ManagedSkill }>({ n: 0, act: "enable" }), [changing, setChanging] = useState(false);
  const add = (way: Way, of?: ManagedSkill) => { setInput((v) => ({ n: v.n + 1, way, item: of })); setAdding(true); };
  const turn = (act: Act, of: ManagedSkill) => { setChange((v) => ({ n: v.n + 1, act, item: of })); setChanging(true); };
  const files = Object.keys(item?.files ?? {}).length;
  return (
    <>
      <Sec name={t`技能`} note={t`用在网页和你的飞书私聊里`} acts={<><Button variant="ghost" disabled={!lib} onClick={() => add("device")}>{t`从设备扫描`}</Button><Button disabled={!lib} onClick={() => add("file")}>{t`导入技能`}</Button></>}>
        {lib ? items.length ? items.map((s) => (
          <Row key={s.name} hooks={{ "data-skill": s.name }} lead={<Glyph><Layers /></Glyph>} title={s.name} note={s.description} value={<Tag tone={s.enabled ? "good" : "faint"} value={1}>{s.enabled ? t`已启用` : t`未启用`}</Tag>} onOpen={() => { setSeen(s.name); setOpen(true); }}
            control={[<Switch key="on" label={t`${s.name} 启用状态`} checked={s.enabled} onChange={() => turn(s.enabled ? "disable" : "enable", s)} />]} />
        )) : <Row title={<Text tone="soft">{t`尚未导入技能。导入后需单独启用。`}</Text>} /> : at.isError ? <Trouble of={at.error} /> : <Reading of={at} />}
      </Sec>
      {lib && <Sec name={t`设备`} note={t`${lib.nodes.filter((n) => n.files || n.text).length}/${lib.nodes.length} 能用带资源文件的技能`}>
        {lib.nodes.map((n) => <Row key={n.id} title={n.name} note={n.receipt && t`${new Date(n.receipt.at).toLocaleString(locale)} 放好 · ${n.receipt.harness} · ${n.receipt.names.join(t`、`) || t`无自定义技能`}`}
          value={!n.online ? t`离线` : n.files && n.text ? t`可按文件或只读文本读取` : n.files ? t`可按文件读取` : n.text ? t`可按只读文本读取` : t`只能用纯文字的技能`} />)}
      </Sec>}
      {lib && <Text block size="xs" tone="soft" className="-mt-4 leading-5">{t`受管设备可按文件读取，也可单独允许将资源以只读文本交给模型。时间是技能放好的时间，不代表模型用过。技能库版本 ${lib.digest.slice(0, 12)}。`}</Text>}

      <Drawer open={open && !!item} onOpenChange={setOpen} title={item?.name} note={item?.description}
        foot={item && <>
          {item.plugin ? <Go to="/settings?section=market">{t`插件市场`}</Go> : <Button variant="ghost" onClick={() => add("file", item)}>{t`替换版本`}</Button>}
          {!!item.history?.length && <Button variant="ghost" onClick={() => turn("rollback", item)}>{t`历史版本`}</Button>}
          <Button variant={item.enabled ? "secondary" : "primary"} onClick={() => turn(item.enabled ? "disable" : "enable", item)}>{item.enabled ? t`撤销授权` : t`启用技能`}</Button>
        </>}>
        {item && <>
          <Facts col of={[[t`版本`, "v" + item.revision], [t`状态`, item.enabled ? t`已启用` : t`未启用`], [t`资源`, files ? t`${files} 个资源文件` : t`没有，只有说明`],
            [t`怎么读`, item.enabled && !!files && (item.read_as_text ? t`允许随说明发送只读文本` : item.can_read_as_text ? t`只按文件读取。要允许发送只读文本，请撤销后重新启用。` : t`含脚本或超过文本长度限制，只按文件读取。`)],
            [t`来自`, item.local_node && t`引用插件目录，仅限安装设备` + " · " + at.name(item.local_node)]].map(([k, v]) => [k, v || undefined] as [string, string | undefined])} />
          <Part name={t`说明`}><Code label={t`说明`}>{item.content}</Code></Part>
          {!!files && <Part name={t`资源文件`}><Files of={item.files!} /></Part>}
        </>}
      </Drawer>
      {lib && <Import key={"i" + input.n} {...input} open={adding} onOpenChange={setAdding} revision={lib.library.revision} nodes={lib.nodes} />}
      {lib && <Change key={"c" + change.n} {...change} open={changing} onOpenChange={setChanging} revision={lib.library.revision} nodes={lib.nodes} />}
    </>
  );
}

type Nodes = NonNullable<ReturnType<typeof useDevices>["data"]>["nodes"];
type Shown = { open: boolean; onOpenChange: (open: boolean) => void; revision: number; nodes: Nodes; item?: ManagedSkill };
/** Takes a skill from a file, a folder or a device. It is kept as a draft: nothing uses it until it is turned on. */
function Import({ open, onOpenChange, revision, nodes, item, way: start }: Shown & { way: Way }) {
  const [way, setWay] = useState(start), [md, setMd] = useState(item ? written(item) : ""), [files, setFiles] = useState<Record<string, string>>(item?.files ?? {}), [picked, setPicked] = useState("");
  const [warning, setWarning] = useState(""), [node, setNode] = useState(""), [sources, setSources] = useState<SkillSource[]>([]), save = useChange();
  const preview = useMutation({
    mutationFn: api.skillPreview, onError: (e) => setWarning(e.message),
    onSuccess: (r) => {
      if (r.sources) { setSources(r.sources); setWarning(r.sources.length ? "" : t`该设备没有可导入的技能。`); }
      else if (r.markdown) { setMd(r.markdown); setFiles(r.skill?.files ?? {}); setWarning(""); }
    },
  });
  const file = async ([f]: File[]) => {
    if (!f) return;
    setPicked(f.name);
    if (f.name.toLowerCase().endsWith(".zip")) {
      if (f.size > 1 << 20) return setWarning(t`ZIP 超过 1 MiB`);
      const reader = new FileReader();
      reader.onload = () => preview.mutate({ zip: String(reader.result).split(",")[1] });
      reader.onerror = () => setWarning(t`读取 ZIP 失败`);
      return reader.readAsDataURL(f);
    }
    if (f.size > 36000) return setWarning(t`文件太大，请只选择技能说明。`);
    try { setFiles({}); setMd(await f.text()); setWarning(""); } catch { setWarning(t`文件读取失败`); }
  };
  const folder = async (all: File[]) => {
    setPicked(all[0]?.webkitRelativePath.split("/")[0] ?? "");
    if (all.length > 65 || all.reduce((sum, f) => sum + f.size, 0) > 290000) return setWarning(t`目录超过文件或容量限制`);
    try {
      const loaded: Record<string, string> = {};
      for (const f of all) {
        const name = f.webkitRelativePath.split("/").slice(1).join("/");
        if (!/^(SKILL[.]md|(references|assets|templates|scripts)\/.+)$/.test(name)) throw new Error(t`出现不支持的目录`);
        loaded[name] = new TextDecoder("utf-8", { fatal: true }).decode(await f.arrayBuffer());
      }
      preview.mutate({ files: loaded });
    } catch { setWarning(t`请选择仅含技能说明和受支持文本资源的目录。`); }
  };
  const turn = (to: Way) => { setWay(to); setPicked(""); setWarning(""); }, n = Object.keys(files).length;
  return (
    <Dialog size="lg" hold={!!md.trim()} open={open} onOpenChange={(to) => !save.isPending && onOpenChange(to)} title={item ? t`替换技能` : t`导入技能`} note={t`仅读取文本资源，不自动运行脚本。先存成草稿，启用后才会用上。`}
      foot={<><Button variant="ghost" disabled={save.isPending} onClick={() => onOpenChange(false)}>{t`取消`}</Button>
        <Button variant="primary" loading={save.isPending} disabled={!md.trim() || preview.isPending || !!warning} onClick={() => save.mutate({ action: item ? "replace" : "import", read_as_text: false, name: item?.name, revision, markdown: md, files, version: undefined }, { onSuccess: () => onOpenChange(false) })}>{t`保存技能草稿`}</Button></>}>
      <ChipsField name={t`从哪里来`} value={way} onChange={turn} of={[{ value: "file", label: t`文件` }, { value: "folder", label: t`目录` }, { value: "device", label: t`设备` }]} />
      {way === "file" && <Flex wrap><FilePick label={t`选择技能文件`} accept=".md,.zip,text/markdown" onPick={(f) => void file(f)}>{t`选择文件`}</FilePick><Text size="xs" tone="soft">{picked || t`SKILL.md，或固定版本的 Git ZIP`}</Text></Flex>}
      {way === "folder" && <Flex wrap><FilePick label={t`选择技能目录`} multiple {...{ webkitdirectory: "" }} onPick={(f) => void folder(f)}>{t`选择技能目录`}</FilePick><Text size="xs" tone="soft">{picked || t`SKILL.md 和 references、assets、templates、scripts`}</Text></Flex>}
      {way === "device" && <>
        <PickField name={t`在线设备`} placeholder={t`选择已授权设备`} value={node || undefined} onChange={(v) => { setNode(v); setSources([]); setWarning(""); }} of={nodes.filter((d) => d.online && d.managed).map((d) => ({ value: d.id, label: d.name }))} />
        <Flex><Button disabled={!node} loading={preview.isPending} onClick={() => preview.mutate({ node })}>{t`扫描已授权目录`}</Button></Flex>
        {!!sources.length && <Sec name={t`扫到的技能`}>{sources.map((s) => <Row key={s.source + s.skill} title={s.skill} note={s.source + " · " + s.revision.slice(0, 8)} control={[<Button key="use" disabled={preview.isPending} onClick={() => { setPicked(s.skill); preview.mutate({ node, query: s }); }}>{picked === s.skill && !preview.isPending ? t`已选` : t`选用`}</Button>]} />)}</Sec>}
      </>}
      <AreaField name={t`技能原文`} rows={8} className="font-mono text-xs" value={md} onChange={(v) => { setWarning(""); setMd(v); }} placeholder={t`---\nname: daily-review\ndescription: 复盘一天的交付\n---\n先核对验收记录。`} />
      {!!n && <Part name={t`${n} 个资源文件`}><Files of={files} /></Part>}
      <Trouble of={warning || save.error} />
    </Dialog>
  );
}

/** Turns one on, takes it back, or goes back to an earlier version. Each shows what it is about before it happens. */
function Change({ open, onOpenChange, revision, nodes, item, act }: Shown & { act: Act }) {
  const [reads, setReads] = useState(false), [version, setVersion] = useState("1"), save = useChange();
  const files = item?.files ?? {}, cannot = act === "enable" && Object.keys(files).length ? nodes.filter((n) => !n.files && !(n.text && reads)).map((n) => n.name).join(t`、`) : "";
  const words = { enable: [t`启用 ${item?.name ?? ""}？`, t`主助理 · 默认人格。群聊不可用。下一轮生效，不会修改个人 CLI 配置。`, t`确认启用`], disable: [t`撤销 ${item?.name ?? ""} 的授权？`, t`下一轮起不再带它，已有对话记录保留。`, t`确认撤销`], rollback: [t`回滚 ${item?.name ?? ""}`, t`退回的版本先存成草稿，要重新启用。`, t`回滚为草稿`] }[act];
  return (
    <Dialog open={open} onOpenChange={(to) => !save.isPending && onOpenChange(to)} title={words[0]} note={words[1]}
      foot={<><Button variant="ghost" disabled={save.isPending} onClick={() => onOpenChange(false)}>{t`取消`}</Button>
        <Button variant="primary" loading={save.isPending} onClick={() => save.mutate({ action: act, read_as_text: act === "enable" && reads, name: item?.name, revision, version: act === "rollback" ? Number(version) : undefined }, { onSuccess: () => onOpenChange(false) })}>{words[2]}</Button></>}>
      {act === "rollback" && <PickField name={t`版本`} value={version} onChange={setVersion} of={(item?.history ?? []).map((_, i) => ({ value: String(i + 1), label: "v" + (i + 1) }))} />}
      {act === "enable" && item?.can_read_as_text && <>
        <SwitchField name={t`允许随说明发送只读文本`} note={t`受管的 Claude 和 Pi 会收到下列资源的完整文本。总计最多 128 KiB，含脚本的技能只按文件读取。`} checked={reads} onChange={setReads} />
        <Files of={files} />
      </>}
      {cannot && <Text block size="xs" tone="warn" role="note" className="leading-5">{t`这个技能带着资源文件，${cannot} 上用不了。派到那里的对话照常进行，只是不带它。`}</Text>}
      {act !== "disable" && <Part name={t`说明`}><Prose><Text className="whitespace-pre-wrap [overflow-wrap:anywhere]">{act === "rollback" ? item?.history?.[Number(version) - 1]?.content : item?.content}</Text></Prose></Part>}
      <Trouble of={save.error} />
    </Dialog>
  );
}
