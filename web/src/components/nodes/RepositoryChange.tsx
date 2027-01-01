import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { api, type RepositoryStanding } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Confirm, Dialog } from "@/components/kit/dialog";
import { Checkbox, Find, TextField } from "@/components/kit/form";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Row, Rows } from "@/components/kit/parts";
import { toast } from "@/components/shell/Toast";
import { locale } from "@/i18n";
import type { Repository } from "./repositories";

export type Place = Repository["Locations"][number];
export type RepositoryTask = { do: "branch" | "move" | "delete"; place: Place } | { do: "tidy"; places: Place[] };
type Looked = Awaited<ReturnType<typeof api.changeRepository>>;

const dirOf = (path: string) => path.split("/").pop() || path;
const own = (l: Pick<Place, "Path" | "Main">) => l.Path === l.Main || !l.Main;
const look = (l: Place, to: "look" | "branches" = "look") => api.changeRepository({ Node: l.Node, Do: to, Path: l.Path });
const useLook = (l: Place, to?: "branches") => useQuery({ queryKey: ["repositoryStanding", l.Node, l.Path, to], queryFn: () => look(l, to), retry: false, gcTime: 0, staleTime: 0, refetchOnWindowFocus: false });

/** 为什么现在删不了。 */
function held({ Standing: s, Use: u }: Looked) {
  return u.Busy ? t`有对话正在这里做事，等它做完或先停下它` : u.Projects?.length ? t`项目「${u.Projects.join(t`、`)}」在用，先从项目里解除关联`
    : s.Worktrees?.length ? t`还有 ${s.Worktrees.length} 个工作树挂在它下面，先删掉它们` : "";
}
/** 删掉会牵连什么。没有就是干净的。 */
const losses = ({ Standing: s, Use: u }: Looked) => [
  s.Changed > 0 && t`${s.Changed} 个文件没提交`,
  s.Unpushed > 0 && (own(s) ? t`${s.Unpushed} 个提交只在这里，没推到远端` : t`${s.Unpushed} 个提交不在任何分支上`),
  s.Stashes > 0 && t`${s.Stashes} 份暂存（stash）`,
  (s.Inside?.length ?? 0) > 0 && t`里面还有 ${s.Inside!.length} 个别的仓库`,
  u.Talks > 0 && t`${u.Talks} 条对话在这里做过，删掉后它们接不下去`,
].filter((it) => it !== false);
const gone = (s: RepositoryStanding) => [s.Trash ? t`已移进废纸篓：${s.Trash}` : t`已删除工作树`, s.Kept && t`提交留在分支 ${s.Kept}`].filter(Boolean).join(t`，`);

export function RepositoryTasks({ task, close, changed }: { task: RepositoryTask; close: () => void; changed: (away: Place[]) => void }) {
  if (task.do === "tidy") return <Tidy places={task.places} close={close} changed={changed} />;
  const rest = { place: task.place, close, changed };
  return task.do === "branch" ? <Branch {...rest} /> : task.do === "move" ? <Move {...rest} /> : <Delete {...rest} />;
}
/** changed: 清单变了，away 是已经不在原处的。 */
type Props = { place: Place; close: () => void; changed: (away: Place[]) => void };

function Delete({ place, close, changed }: Props) {
  const at = useLook(place), got = at.data, stop = got ? held(got) : "", all = got ? losses(got) : [], trash = own(place) || !!got && (got.Standing.Changed > 0 || !!got.Standing.Inside?.length);
  return (
    <Confirm open onOpenChange={(to) => { if (!to) close(); }} danger title={own(place) ? t`删除「${dirOf(place.Path)}」？` : t`删除工作树「${dirOf(place.Path)}」？`} yes={t`删除`} ready={!!got && !stop && !at.isFetching}
      note={<span className="wrap-anywhere">{place.Name} · {place.Path}</span>}
      onYes={async () => {
        try {
          const { Standing } = await api.changeRepository({ Node: place.Node, Do: "delete", Path: place.Path, Seen: got!.Standing.Seen });
          toast(gone(Standing));
          changed([place]);
        } catch (err) { void at.refetch(); throw err; }
      }}>
      {at.error ? <Text block role="alert" tone="bad">{at.error.message}</Text> : !got ? <Text block tone="soft" role="status">{t`正在核对有没有没保存的东西…`}</Text> : stop ? <Text block tone="warn">{stop}</Text> : (
        <Stack className="gap-2">
          {all.length ? <Stack as="ul" className="list-disc gap-1 pl-5">{all.map((it) => <li key={it}><Text tone="warn">{it}</Text></li>)}</Stack> : <Text block>{own(place) ? t`改动都已提交，也都推到了远端。` : t`没有没提交的改动，提交都在仓库里。`}</Text>}
          <Text block tone="soft">{trash ? t`整个目录移进这台设备的废纸篓，清空之前都能找回。` : t`工作树直接删掉，不进废纸篓；没交给 Git 的依赖、构建产物和 .env 一起删。分支和提交保留。`}{!own(place) && got.Standing.Unpushed > 0 && t`那些提交会先留成一个 kept/ 开头的分支。`}</Text>
        </Stack>
      )}
    </Confirm>
  );
}

function Move({ place, close, changed }: Props) {
  const at = useLook(place), [to, setTo] = useState(place.Path), [busy, setBusy] = useState(false), [failed, fail] = useState("");
  const use = at.data?.Use, stop = use?.Busy ? t`有对话正在这里做事，等它做完或先停下它` : use?.Projects?.length ? t`项目「${use.Projects.join(t`、`)}」在用，先从项目里解除关联` : "";
  const ready = !!at.data && !stop && !!to.trim() && to.trim() !== place.Path;
  const go = async () => {
    if (!ready || busy) return;
    setBusy(true); fail("");
    try {
      const { Standing } = await api.changeRepository({ Node: place.Node, Do: "move", Path: place.Path, To: to.trim() });
      toast(t`已移到 ${Standing.Path}`);
      changed([place]);
      close();
    } catch (err) { fail(err instanceof Error ? err.message : String(err)); setBusy(false); }
  };
  return (
    <Dialog open hold onOpenChange={(open) => { if (!open && !busy) close(); }} title={t`改名或移动「${dirOf(place.Path)}」`} note={t`在「${place.Name}」上改。挂在它下面的工作树会一起接好。`}
      foot={<><Button variant="ghost" disabled={busy} onClick={close}>{t`取消`}</Button><Button variant="primary" loading={busy} disabled={!ready} onClick={go}>{t`移动`}</Button></>}>
      <TextField name={t`新的位置`} note={t`填完整路径；只填名字就留在原来的目录里`} value={to} onChange={setTo} spellCheck={false} disabled={busy} onKeyDown={(e) => { if (e.key === "Enter" && !e.nativeEvent.isComposing) void go(); }} />
      {stop && <Text block tone="warn">{stop}</Text>}
      {!stop && !!use?.Talks && <Text block tone="warn">{t`${use.Talks} 条对话在这里做过，移走后它们接不下去`}</Text>}
      {(failed || at.error) && <Text block role="alert" tone="bad">{failed || at.error!.message}</Text>}
    </Dialog>
  );
}

function Branch({ place, close, changed }: Props) {
  const at = useLook(place, "branches"), [filter, setFilter] = useState(""), [busy, setBusy] = useState(""), [failed, fail] = useState("");
  const now = at.data?.Standing, all = (now?.Branches ?? []).filter((b) => b.toLowerCase().includes(filter.trim().toLowerCase()));
  const go = async (to: string) => {
    if (busy) return;
    setBusy(to); fail("");
    try {
      const { Standing } = await api.changeRepository({ Node: place.Node, Do: "branch", Path: place.Path, To: to });
      toast(t`已切到 ${Standing.Branch}`);
      changed([]);
      close();
    } catch (err) { fail(err instanceof Error ? err.message : String(err)); setBusy(""); }
  };
  return (
    <Dialog open onOpenChange={(open) => { if (!open && !busy) close(); }} title={t`切换分支`} note={<span className="wrap-anywhere">{place.Name} · {place.Path}</span>}>
      <Find grow hint={t`搜索分支`} placeholder={t`搜分支`} value={filter} onChange={setFilter} />
      {!!now?.Changed && <Text block tone="warn">{t`${now.Changed} 个文件没提交，会带到新分支；和新分支冲突时 Git 会拒绝切换。`}</Text>}
      {(failed || at.error) && <Text block role="alert" tone="bad">{failed || at.error!.message}</Text>}
      {!at.data && !at.error && <Text block tone="soft" role="status">{t`正在读取分支…`}</Text>}
      {now && <div className="px-3"><Rows label={t`分支`}>
        {all.slice(0, 100).map((b) => <Row key={b} title={b} value={b === now.Branch ? t`当前` : b === busy ? t`正在切换…` : undefined} onOpen={b === now.Branch || busy ? undefined : () => void go(b)} />)}
      </Rows></div>}
      {now && !all.length && <Text block tone="soft">{t`没有匹配的分支`}</Text>}
      {all.length > 100 && <Text block size="xs" tone="soft">{t`还有 ${all.length - 100} 个，搜名字来找`}</Text>}
    </Dialog>
  );
}

/** 一次核对并删掉多个工作树。默认一个都不选：干净不等于没人在用。 */
function Tidy({ places, close, changed }: { places: Place[]; close: () => void; changed: Props["changed"] }) {
  const [found, setFound] = useState<Record<string, Looked | string>>({}), [chosen, choose] = useState<Set<string>>(new Set()), [left, setLeft] = useState(places), [asking, ask] = useState(false), [busy, setBusy] = useState(""), [failed, setFailed] = useState<Record<string, string>>({});
  const list = useRef(places), key = (l: Place) => l.Node + "\n" + l.Path;
  useEffect(() => {
    let over = false;
    const todo = [...list.current];
    const worker = async () => {
      for (let l = todo.shift(); l && !over; l = todo.shift()) {
        const at = l, got = await look(at).catch((err: unknown) => err instanceof Error ? err.message : String(err));
        if (!over) setFound((was) => ({ ...was, [key(at)]: got }));
      }
    };
    for (let n = 0; n < 4; n++) void worker();
    return () => { over = true; };
  }, []);
  const free = (l: Place) => { const got = found[key(l)]; return !!got && typeof got !== "string" && !held(got); };
  const clean = left.filter((l) => free(l) && !losses(found[key(l)] as Looked).length), seen = left.filter((l) => found[key(l)]).length, picked = left.filter((l) => chosen.has(key(l)));
  const risky = picked.filter((l) => !clean.includes(l)).length;
  const go = async () => {
    for (const l of picked) {
      setBusy(key(l));
      try {
        await api.changeRepository({ Node: l.Node, Do: "delete", Path: l.Path, Seen: (found[key(l)] as Looked).Standing.Seen });
        setLeft((was) => was.filter((it) => it !== l));
        choose((was) => { const next = new Set(was); next.delete(key(l)); return next; });
      } catch (err) { setFailed((was) => ({ ...was, [key(l)]: err instanceof Error ? err.message : String(err) })); }
    }
    setBusy("");
  };
  const note = (l: Place) => {
    const got = found[key(l)], bad = failed[key(l)] || (typeof got === "string" ? got : "");
    const last = typeof got === "object" && got.Standing.At ? t`最后提交 ${new Date(got.Standing.At * 1000).toLocaleDateString(locale)}` : "";
    const state = bad ? <Text size="xs" tone="bad">{bad}</Text> : typeof got !== "object" ? t`正在核对…` : held(got) ? <Text size="xs" tone="warn">{held(got)}</Text> : losses(got).length ? <Text size="xs" tone="warn">{losses(got).join(" · ")}</Text> : t`干净`;
    return <Text size="xs" tone="soft" className="wrap-anywhere">{[l.Name, l.Branch, last].filter(Boolean).join(" · ")} · {state}</Text>;
  };
  const finish = () => { const away = list.current.filter((l) => !left.includes(l)); if (away.length) changed(away); close(); };
  return (
    <>
      <Dialog open size="lg" hold onOpenChange={(open) => { if (!open && !busy) finish(); }} title={t`清理工作树`} note={t`干净的直接删，分支和提交都保留；有没提交改动的移进废纸篓。干净不代表没人在用，请自己挑。`}
        foot={<><Text size="xs" tone="soft" role="status">{busy ? t`正在删除，还剩 ${picked.length} 个` : seen < left.length ? t`核对了 ${seen} / ${left.length}` : t`${left.length} 个工作树，${clean.length} 个干净`}</Text><Grow /><Button variant="ghost" disabled={!!busy} onClick={finish}>{t`关闭`}</Button><Button variant="destructive" loading={!!busy} disabled={!picked.length} onClick={() => ask(true)}>{picked.length ? t`删除 ${picked.length} 个` : t`删除`}</Button></>}>
        <Flex><Button disabled={!clean.length || !!busy} onClick={() => choose(new Set(clean.map(key)))}>{t`选中干净的 ${clean.length} 个`}</Button>{!!picked.length && <Button variant="ghost" disabled={!!busy} onClick={() => choose(new Set())}>{t`全不选`}</Button>}</Flex>
        {left.length ? <div className="px-3"><Rows label={t`附加工作树`}>
          {left.map((l) => <Row key={key(l)} hooks={{ "data-tidy": l.Path }} title={dirOf(l.Path)} note={note(l)}
            lead={<Checkbox label={t`选择 ${dirOf(l.Path)}`} disabled={!free(l) || !!busy} checked={chosen.has(key(l))} onChange={() => choose((was) => { const next = new Set(was); if (!next.delete(key(l))) next.add(key(l)); return next; })} />} />)}
        </Rows></div> : <Text block tone="soft">{t`都清理完了`}</Text>}
      </Dialog>
      <Confirm open={asking} onOpenChange={ask} danger title={t`删除选中的 ${picked.length} 个工作树？`} yes={t`确认删除`}
        note={risky ? t`其中 ${risky} 个不干净：没提交的改动随目录移进废纸篓，没有分支的提交留成 kept/ 开头的分支。其余直接删掉。` : t`都是干净的，直接删掉，不进废纸篓。没交给 Git 的依赖、构建产物和 .env 一起删。`}
        onYes={() => { void go(); }} />
    </>
  );
}
