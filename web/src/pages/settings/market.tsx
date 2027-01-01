import { t } from "@lingui/core/macro";
import { Package, Store } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { reqJSON, webHeaders } from "@/api/client";
import { Button, Go, Spinner } from "@/components/kit/button";
import { Confirm, Dialog, Drawer } from "@/components/kit/dialog";
import { Find, PickField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Notice, Sec } from "@/components/kit/page";
import { Code, Facts, Glyph, Row, Tag } from "@/components/kit/parts";
import { Reading } from "@/components/Unread";
import { Part, Trouble, useDevices } from "./capability";

type Service = { Name: string; Remote: boolean; Unpinned: boolean; Unsupported: boolean; Endpoint: { command: string; args: string[] | null; url: string }; RootEnv: Record<string, string> | null; Sensitive: Record<string, boolean> | null; Variables: Record<string, string> | null };
type Installation = {
  URL: string; Node: string; Entry: string; Skills: string[] | null; LocalSkills: string[] | null; SkillIssues: Record<string, string> | null;
  Package: { Key: string; SHA: string; MarketSHA: string; Review: string; Name: string; Version: string; Files: Record<string, string>; Services: Service[] | null; Skipped: string[] | null };
};
type Entry = { ID: string; Name: string; Description: string; Kind: string; Reason: string; Version: string; Source: string };
type Site = { URL: string; Disabled: boolean; Access: Record<string, string> };
type State = { Revision: number; Sites: Site[]; Retired?: Record<string, { Node: string; Name: string }>; Installed: Record<string, Installation>; Connected: Record<string, string>; Entries: Entry[] | null; MarketSHA: string; Preview: Installation | null };
const PATH = "/api/v1/settings/market", KEY = ["pluginMarket"];

const access = (code: string) => code === "" ? t`可访问` : code === "missing" ? t`可访问，没有清单` : code === "fetch" ? t`拉取失败，请检查地址、网络和设备的 Git 凭据` : code === "storage" ? t`设备无法写入插件目录` : code === "invalid" ? t`市场清单无效` : t`设备离线、版本不兼容或连接超时`;
const skipped = (why: string) => why === "files" ? t`文件无法读取、编码无效或超出大小限制` : why === "conflict" ? t`技能重名或技能库已满` : t`技能格式不支持、资源无效或包含敏感信息`;
const same = (a: Installation, b: Installation) => a.Node === b.Node && a.URL === b.URL && a.Entry === b.Entry;
const short = (url: string) => url.replace(/^https?:[/][/]/, "").replace(/[.]git$/, "");

/** Where plugins come from, and those that are on a device. Installing only keeps the files: its skills stay off and its services wait for a yes. */
export function Market() {
  const qc = useQueryClient(), q = useQuery({ queryKey: KEY, queryFn: () => reqJSON<State>(PATH, { headers: webHeaders, cache: "no-store" }), gcTime: 0, retry: false, refetchOnWindowFocus: false }), data = q.data;
  const at = useDevices(), [choice, choose] = useState(""), [busy, setBusy] = useState(""), [wrong, setWrong] = useState("");
  const [adding, setAdding] = useState(false), [address, setAddress] = useState(""), [look, setLook] = useState<{ url: string; from: "site" | "installed" }>({ url: "", from: "site" }), [looking, setLooking] = useState(false), [words, setWords] = useState("");
  const [seen, setSeen] = useState(""), [open, setOpen] = useState(false), [asking, setAsking] = useState<{ open: boolean; title: string; note: string; yes: string; do?: () => Promise<unknown> }>({ open: false, title: "", note: "", yes: "" });
  // The device the Hub runs on comes first: it has the same version as this page, so it can do this.
  const node = choice || at.all.find((n) => n.name === "local" && n.online)?.id || at.all.find((n) => n.online)?.id || at.all[0]?.id || "";
  const installed = Object.values(data?.Installed ?? {}), item = installed.find((i) => i.Package.Key === seen), preview = data?.Preview, before = preview ? installed.find((i) => same(i, preview)) : undefined;
  const off = (url: string) => data?.Sites.find((s) => s.URL === url)?.Disabled;
  const act = async (Action: string, URL: string, extra: Record<string, unknown> = {}) => {
    setBusy(Action + URL); setWrong("");
    try {
      qc.setQueryData(KEY, await reqJSON<State>(PATH, { method: "POST", headers: webHeaders, body: JSON.stringify({ Revision: data!.Revision, Action, URL, Node: node, ...extra }) }));
      if (["install", "uninstall", "consent"].includes(Action)) { void qc.invalidateQueries({ queryKey: ["managedSkills"] }); void qc.invalidateQueries({ queryKey: ["connectors"] }); }
    } catch (e) { setWrong((e as Error).message); throw e; } finally { setBusy(""); }
  };
  const run = (...args: Parameters<typeof act>) => act(...args).then(() => true, () => false);
  const ask = (title: string, note: string, yes: string, go: () => Promise<unknown>) => setAsking({ open: true, title, note, yes, do: go });
  const forget = () => data && qc.setQueryData(KEY, { ...data, Preview: null, Entries: null, MarketSHA: "" });
  const browse = (url: string) => { forget(); setWords(""); setLook({ url, from: "site" }); setLooking(true); void run("browse", url); };
  const check = (it: Installation) => { forget(); setLook({ url: it.URL, from: "installed" }); setLooking(true); void run("preview", it.URL, { Node: it.Node, Entry: it.Entry }); };
  const remove = (it: Installation) => ask(t`卸载 ${it.Package.Name}？`, t`卸载并删除插件文件、技能、连接和凭据？`, t`卸载插件`, async () => { await act("uninstall", it.URL, { Node: it.Node, Entry: it.Entry }); setOpen(false); });
  const waits = (it: Installation) => (it.Package.Services ?? []).filter((s) => !s.Unsupported && data?.Connected[s.Name] !== it.Package.Key).length;
  if (!data) return <Sec name={t`插件市场`} bare>{q.isError ? <Trouble of={q.error} /> : <Reading of={q} />}</Sec>;
  const site = data.Sites.find((s) => s.URL === look.url), entries = (data.Entries ?? []).filter((e) => (e.Name + " " + e.Description).toLowerCase().includes(words.trim().toLowerCase())), mine = !!preview && (look.from === "installed" || preview.URL === look.url);
  return (
    <>
      {Object.entries(data.Retired ?? {}).map(([id, it]) => (
        <Notice key={id} tone="bad" title={`${at.name(it.Node)} · ${it.Name}`} act={<Flex>
          <Button loading={busy === "cleanup"} onClick={() => void run("cleanup", "", { Entry: id })}>{t`重试`}</Button>
          {at.data && !at.all.some((n) => n.id === it.Node) && <Button variant="ghost" disabled={!!busy} onClick={() => ask(t`清除提示？`, t`设备已解绑。清除提示后，设备上的文件仍需手动删除。继续吗？`, t`清除`, () => act("dismiss", "", { Entry: id }))}>{t`清除提示`}</Button>}
        </Flex>}>{t`设备未能删除插件文件，请检查设备后重试`}</Notice>
      ))}
      {!looking && !open && !adding && !asking.open && <Trouble of={wrong || at.error} />}
      {!!installed.length && <Sec name={t`已安装的插件`}>
        {installed.map((it) => {
          const n = waits(it);
          return <Row key={it.Package.Key} hooks={{ "data-plugin": it.Package.Name }} lead={<Glyph><Package /></Glyph>} title={<>{it.Package.Name} <Text tone="faint" size="xs">{it.Package.Version}</Text></>} note={`${at.name(it.Node)} · ${short(it.URL)}`} onOpen={() => { setWrong(""); setSeen(it.Package.Key); setOpen(true); }} opens={it.Package.Name}
            value={n ? <Tag tone="warn">{t`${n} 个服务等你同意`}</Tag> : <Tag tone="good" value={1}>{t`已安装`}</Tag>} control={[<Button key="up" variant="ghost" disabled={!!busy || off(it.URL)} onClick={() => check(it)}>{t`检查更新`}</Button>]} />;
        })}
      </Sec>}
      <Sec name={t`插件市场`} note={t`安装只保存文件，技能默认关闭`} acts={<Button onClick={() => { setWrong(""); setAdding(true); }}>{t`添加市场`}</Button>}>
        <PickField name={t`安装设备`} note={t`使用所选设备的 Git 凭据读取市场。`} value={node} disabled={!!busy} onChange={(v) => { choose(v); forget(); }} of={at.all.map((n) => ({ value: n.id, label: n.name, note: n.online ? undefined : t`离线` }))} />
        {data.Sites.map((s, i) => {
          const seenOn = Object.entries(s.Access), bad = seenOn.some(([, code]) => code && code !== "missing");
          return <Row key={s.URL} hooks={{ "data-site": s.URL }} lead={<Glyph><Store /></Glyph>} title={i === 0 ? t`官方市场` : short(s.URL)} note={[i === 0 && short(s.URL), ...(seenOn.length ? seenOn.map(([id, code]) => at.name(id) + " " + access(code)) : [t`还没有浏览过`])].filter(Boolean).join(" · ")}
            value={s.Disabled ? <Tag tone="faint">{t`已停用`}</Tag> : bad ? <Tag tone="bad">{t`打不开`}</Tag> : undefined}
            control={[<Button key="see" disabled={!node || !!busy || s.Disabled} onClick={() => browse(s.URL)}>{t`浏览市场`}</Button>]}
            menu={[{ label: s.Disabled ? t`启用市场` : t`停用市场`, disabled: !!busy, onSelect: () => void run("toggle", s.URL) }, i !== 0 && { label: t`删除市场`, danger: true, divider: true, disabled: !!busy, onSelect: () => void run("delete", s.URL) }]} />;
        })}
      </Sec>

      <Dialog size="sm" open={adding} onOpenChange={setAdding} hold={!!address} title={t`添加市场`} note={t`填一个 Git 地址。添加后再浏览，不会自动安装。`}
        foot={<><Button variant="ghost" onClick={() => setAdding(false)}>{t`取消`}</Button><Button variant="primary" loading={busy.startsWith("add")} disabled={!address.trim()} onClick={async () => { if (await run("add", address.trim())) { setAddress(""); setAdding(false); } }}>{t`添加`}</Button></>}>
        <TextField name={t`市场 Git 地址`} placeholder="https://github.com/…" value={address} onChange={setAddress} /><Trouble of={wrong} />
      </Dialog>

      <Dialog size="lg" open={looking} onOpenChange={setLooking} title={mine ? `${preview.Package.Name} ${preview.Package.Version}` : look.from === "installed" ? t`检查更新` : site === data.Sites[0] ? t`官方市场` : short(look.url)}
        note={mine ? t`装到 ${at.name(preview.Node)}。${before ? t`更新后须重新启用技能、同意启动并授权工具。` : t`安装只保存文件，技能默认关闭，服务等你同意才启动。`}` : t`从 ${at.name(node)} 读取`}
        foot={mine && <>{look.from === "site" && <Button variant="ghost" disabled={!!busy} onClick={() => qc.setQueryData(KEY, { ...data, Preview: null })}>{t`回到清单`}</Button>}
          {before?.Package.Key === preview.Package.Key ? <Button onClick={() => setLooking(false)}>{t`好`}</Button>
            : <Button variant="primary" loading={busy.startsWith("install")} onClick={async () => { if (await run("install", preview.URL, { Entry: preview.Entry, Node: preview.Node, Review: preview.Package.Review, MarketSHA: preview.Package.MarketSHA, SHA: preview.Package.SHA })) setLooking(false); }}>{before ? t`确认更新` : t`安装插件`}</Button>}</>}>
        <Trouble of={wrong} />
        {mine ? <>
          {before?.Package.Key === preview.Package.Key ? <Text>{t`已是最新版本`}</Text> : before && <Changes before={before.Package.Files} after={preview.Package.Files} />}
          <Summary of={preview} />
          {before?.Package.Key !== preview.Package.Key && preview.Package.Services?.map((s, i) => <Launch key={i} of={s} />)}
        </> : busy ? <Flex className="min-h-24 justify-center"><Spinner /><Text size="xs" tone="soft" role="status">{t`正在处理…`}</Text></Flex>
          : data.MarketSHA ? <>
            {(data.Entries?.length ?? 0) > 8 && <Find grow hint={t`找插件`} value={words} onChange={setWords} />}
            <Sec name={t`清单`} note={t`${data.Entries?.length ?? 0} 个插件`}>
              {entries.map((e, i) => <Row key={e.ID + i} hooks={{ "data-entry": e.Name }} title={<>{e.Name} <Text tone="faint" size="xs">{e.Version}</Text></>} note={[e.Description || `${e.Kind} ${e.Source}`, e.Reason && (e.Reason === "kind" ? t`暂不支持此来源类型` : t`来源地址或路径无效，或包含凭据`)].filter(Boolean).join(" · ")}
                control={e.Reason ? undefined : [<Button key="see" disabled={!!busy} onClick={() => void run("preview", look.url, { Entry: e.ID, MarketSHA: data.MarketSHA })}>{t`查看插件`}</Button>]} />)}
              {!entries.length && <Row title={<Text tone="soft">{data.Entries?.length ? t`没有匹配的插件` : t`清单中没有插件`}</Text>} />}
            </Sec>
          </> : site && !wrong && <Text tone="soft">{access(site.Access[node] ?? "offline")}</Text>}
      </Dialog>

      <Drawer wide open={open && !!item} onOpenChange={setOpen} title={item?.Package.Name} note={item && `${at.name(item.Node)} · ${short(item.URL)}`}
        foot={item && <><Button variant="ghost" disabled={!!busy} onClick={() => remove(item)}>{t`卸载插件`}</Button><Button disabled={!!busy || off(item.URL)} onClick={() => { setOpen(false); check(item); }}>{t`检查更新`}</Button></>}>
        {item && <>
          <Trouble of={wrong} /><Summary of={item} />
          {item.Package.Services?.map((s, i) => (
            <Launch key={i} of={s}>{s.Unsupported ? null : data.Connected[s.Name] === item.Package.Key ? <Flex><Go variant="secondary" to="/settings?section=mcp">{t`前往 MCP 服务检查并授权工具`}</Go></Flex>
              : <Consent of={s} disabled={!!busy || !!off(item.URL)} onYes={(Values) => void run("consent", item.URL, { Node: item.Node, Entry: item.Entry, Review: item.Package.Review, Service: s.Name, Values })} />}</Launch>
          ))}
        </>}
      </Drawer>
      <Confirm danger open={asking.open} onOpenChange={(to) => setAsking((v) => ({ ...v, open: to }))} title={asking.title} note={asking.note} yes={asking.yes} onYes={async () => { await asking.do?.(); }} />
    </>
  );
}

const Summary = ({ of: it }: { of: Installation }) => (
  <Facts col of={[
    [t`版本`, it.Package.Version], [t`插件提交`, <Text key="sha" mono>{it.Package.SHA}</Text>], [t`市场提交`, <Text key="msha" mono>{it.Package.MarketSHA}</Text>],
    [t`技能`, it.Skills?.length ? <Flex key="skills" wrap className="gap-x-3"><Text size="xs">{it.Skills.join(t`、`)}</Text><Go size="xs" to="/settings?section=skills">{t`去启用`}</Go></Flex> : undefined],
    [t`仅限安装设备`, it.LocalSkills?.length ? it.LocalSkills.join(t`、`) + " · " + t`引用插件目录，只能在安装设备上使用` : undefined],
    [t`已跳过技能`, Object.keys(it.SkillIssues ?? {}).length ? <Stack key="issues">{Object.entries(it.SkillIssues!).map(([name, why]) => <Text key={name} size="xs">{name} · {skipped(why)}</Text>)}</Stack> : undefined],
    [t`未加载`, it.Package.Skipped?.join(t`、`)],
  ]} />
);

function Changes({ before: a, after: b }: { before: Record<string, string>; after: Record<string, string> }) {
  const names = [...new Set([...Object.keys(a), ...Object.keys(b)])].filter((n) => a[n] !== b[n]);
  return <Part name={t`变更`}><Code label={t`变更`}>{names.map((n) => `${!(n in a) ? t`新增` : !(n in b) ? t`删除` : t`修改`} · ${n}`).join("\n") || t`插件文件没有变化`}</Code></Part>;
}

/** What a service would start or reach, to be read before it is allowed. */
const Launch = ({ of: s, children }: { of: Service; children?: ReactNode }) => {
  const env = Object.entries({ ...s.Variables, ...s.RootEnv });
  return (
    <Sec bare name={s.Name} note={"MCP"}>
      <Stack className="gap-2">
        {s.Remote && <Text size="xs" tone="warn">{t`远程服务，会向该地址发送请求`}</Text>}
        {s.Unpinned && <Text size="xs" tone="warn">{t`未固定版本，启动时可能下载并运行新代码`}</Text>}
        {s.Unsupported ? <Text size="xs" tone="bad">{t`不支持此启动配置，请检查地址、参数和环境变量引用`}</Text>
          : <Code label={t`${s.Name} 的启动配置`}>{[s.Endpoint.url || [s.Endpoint.command, ...(s.Endpoint.args ?? [])].map((a) => JSON.stringify(a)).join(" "), ...env.map(([k, v]) => `${k} ← ${v}`)].join("\n")}</Code>}
        {children}
      </Stack>
    </Sec>
  );
};
/** The values it needs, kept encrypted by the Hub and given to that process alone. They are gone from the page once sent. */
function Consent({ of: s, disabled, onYes }: { of: Service; disabled: boolean; onYes: (values: Record<string, string>) => void }) {
  const needs = [...new Set(Object.values(s.Variables ?? {}))], [values, setValues] = useState<Record<string, string>>({});
  const secret = (k: string) => !s.Sensitive || Object.entries(s.Variables ?? {}).some(([env, input]) => input === k && s.Sensitive?.[env]);
  return (
    <>
      {!!s.Endpoint.command && <Text block size="xs" tone="soft" className="leading-5">{t`检查时会以设备用户身份运行此命令。敏感配置由 Hub 加密保存，仅传给该进程。`}</Text>}
      {needs.map((k) => <TextField key={k} name={k} type={secret(k) ? "password" : "text"} autoComplete="new-password" value={values[k] ?? ""} onChange={(v) => setValues((all) => ({ ...all, [k]: v }))} />)}
      <Flex><Button disabled={disabled || needs.some((k) => !values[k])} onClick={() => { const given = values; setValues({}); onYes(given); }}>{s.Remote ? t`同意连接` : t`同意启动`}</Button></Flex>
    </>
  );
}
