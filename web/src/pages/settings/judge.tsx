import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type ClassifierCandidate, type ClassifierConfig, type NodeInfo, type RouteRecord } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { Chips, PickField, SwitchField, TextField } from "@/components/kit/form";
import { Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Fold, Row, Rows, Tag, type Tone } from "@/components/kit/parts";
import { useAvailability } from "@/components/models/availability";
import { effortLabel, effortsForSelection, formatRelativeTime, harnessDisplayName, resolveCatalog } from "@/components/models/modelUtils";
import { Reading } from "@/components/Unread";
import { CHOICES, routeExplanation, routedBy } from "@/lib/routes";
import { Trouble } from "./capability";

/** No other executor can answer once without tools. */
const ANSWERERS = ["cc", "codex"], JEV = "https://api.typesafe.ai/v1/systemone", SHOWN = 5;
/** The key stays here only until it is saved. After that the page can never read it again. */
type Draft = ClassifierCandidate & { key?: string };

function reach(endpoint = ""): "here" | "home" | "outside" | "" {
  let host: string;
  try { host = new URL(endpoint).hostname; } catch { return ""; }
  if (host === "localhost" || /^127\./.test(host) || host === "[::1]") return "here";
  return /^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.|169\.254\.)/.test(host) || host.endsWith(".local") ? "home" : "outside";
}
const nameOf = (c: ClassifierCandidate) => c.endpoint ? c.model || t`没填模型` : `${harnessDisplayName(c.harness)} · ${c.model || t`默认模型`}`;
function where(c: ClassifierCandidate) {
  const at = reach(c.endpoint);
  return !c.endpoint ? t`占用订阅额度` : at === "here" ? t`只在本机判断` : at === "home" ? t`在你内网的另一台机器上` : at ? t`发到 ${new URL(c.endpoint).hostname}` : c.endpoint;
}
/** Where the owner's own words go. It is to be seen before the choice is made. */
function sentTo(c: ClassifierCandidate) {
  const what = t`你说的这句，设备的名字和标签、项目的名字，加上最近 8 条对话的标题和最后一问一答（各取开头 160 字）`;
  const commits = t`Alex 替项目提交前，你就那处改动说过的话、你说之前那段回答的末尾和改到的文件名也会发去，看你是不是要先别提交。`;
  if (!c.endpoint) return t`${what}，会发给 ${harnessDisplayName(c.harness)} 的模型服务，占用你的订阅额度。每句约 2 到 5 秒。${commits}`;
  const chats = t`有两台以上设备，或者有项目时，你在对话里说的话也会发去，问派到哪里，不带别的对话。首页的一句和这 8 条都对不上时，还会带上最多 4 条有相同字词的旧对话再问一次。${commits}`, at = reach(c.endpoint);
  return at === "here" ? t`只在 Alex 所在的这台机器上判断，原话不出去。` : at === "home" ? t`${what}，会发到你内网里的另一台机器。${chats}` : at ? t`${what}，会发到外部服务 ${new URL(c.endpoint).hostname}。${chats}` : "";
}
function trialOf({ trial }: ClassifierCandidate): [Tone, string] {
  if (!trial) return ["faint", t`还没试过，停任务前先问你`];
  if (trial.problem) return ["bad", t`没试成：${trial.problem}`];
  const score = t`${trial.of} 句对 ${trial.right} 句 · 误停 ${trial.wrong_stops} · 一般 ${trial.ms < 1000 ? t`${trial.ms} 毫秒` : t`${(trial.ms / 1000).toFixed(1)} 秒`}`;
  return trial.wrong_stops > 0 || trial.right * 5 < trial.of * 4 ? ["warn", t`${score}，停任务前先问你`] : ["good", score];
}
const topicsOf = ({ topics: it }: ClassifierCandidate) => it ? t`应归 ${it.same} 组，归对 ${it.right} 组，误归 ${it.wrong} 组` + (it.right * 2 < it.same || it.wrong > 1 ? t`，只给建议` : t`，已通过`) : t`话题还没试过，只给建议`;

/** What hears which matter a sentence belongs to. It only chooses, it does no work. */
export function Judge() {
  const q = useQuery({ queryKey: ["classifier"], queryFn: api.classifier }), devices = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const wait = [q, devices].find((it) => !it.data);
  return wait ? <Sec name={t`分类器`} bare><Reading of={wait} /></Sec> : <Judging now={q.data!} nodes={devices.data!} />;
}

function Judging({ now, nodes }: { now: ClassifierConfig; nodes: NodeInfo[] }) {
  const qc = useQueryClient(), available = useAvailability(nodes), list = now.candidates;
  const [draft, setDraft] = useState<{ at: number; c: Draft }>(), [open, setOpen] = useState(false);
  const took = (next: ClassifierConfig) => qc.setQueryData(["classifier"], next);
  const store = (next: Partial<ClassifierConfig> & { candidates?: Draft[] }) => {
    const all = { ...now, ...next }, candidates: Draft[] = all.candidates;
    return api.updateClassifier({
      on: all.on, topic_mode: all.topic_mode ?? "", desk_sort: !!all.desk_sort,
      candidates: candidates.map(({ endpoint, harness, model, effort }) => ({ endpoint, harness, model, effort })),
      keys: Object.fromEntries(candidates.flatMap((c) => (c.endpoint && c.key ? [[c.endpoint, c.key]] : []))),
    });
  };
  const save = useMutation({ mutationFn: store, onSuccess: took });
  // It is saved before it is tried, so what is tried is what will be used.
  const trial = useMutation({
    mutationFn: async ({ at, topics, candidates }: { at: number; topics?: boolean; candidates?: Draft[] }) => {
      const saved = candidates ? await store({ candidates }) : now;
      if (candidates) { took(saved); setDraft({ at, c: saved.candidates[at]! }); }
      return api.tryClassifier(saved.candidates[at]!.id!, topics);
    },
    onSuccess: (next, { at, candidates }) => { took(next); if (candidates) setDraft({ at, c: next.candidates[at]! }); },
  });
  const busy = save.isPending || trial.isPending, trying = (at: number, topics = false) => trial.isPending && trial.variables.at === at && !!trial.variables.topics === topics;
  const gone = (c: Draft) => !!c.harness && available.blocked({ harness: c.harness, model: c.model }), local = list.flatMap((c, at) => (reach(c.endpoint) === "here" ? [{ c, at }] : []));
  const edit = (at: number, c: Draft) => { save.reset(); trial.reset(); setDraft({ at, c }); setOpen(true); };
  const withDraft = () => { const next: Draft[] = [...list]; next[draft!.at] = draft!.c; return next; };
  const move = (at: number, by: number) => { const next = [...list]; next.splice(at + by, 0, ...next.splice(at, 1)); save.mutate({ candidates: next }); };
  const first = !now.on ? t`先开启分类器` : !local.length ? t`要有一个在本机判断的候选` : "", failed = save.error ?? trial.error;
  return (
    <>
      <Stack className="gap-1">
        <Sec name={t`分类器`} note={t`听出一句话是接着哪件事、要停哪件，还是一件新事，该派到哪里。它只做选择，不派活`}>
          <SwitchField name={t`开启分类器`} checked={now.on} disabled={busy || (!now.on && !list.length)} onChange={(on) => save.mutate({ on })}
            note={now.on ? t`听不准、或者试的时候误停过，停任务前先问你。` : list.length ? t`关着的时候，你说的都接着一天内最后说过的那条，没有就新开。要停任务请点停止或发 /stop，要新开请点「新开一件」或发 /new。` : t`先加一个候选，再开启。`} />
        </Sec>
        {!open && <Trouble of={failed} />}
      </Stack>
      <Sec name={t`候选`} note={t`从上往下用，前一个用不了就换下一个`} acts={<Button disabled={busy} onClick={() => edit(list.length, { endpoint: "", model: "" })}>{t`加一个`}</Button>}>
        {list.map((c, i) => {
          const [tone, word] = trialOf(c), name = nameOf(c);
          return <Row key={c.id ?? i} hooks={{ "data-classifier-candidate": i }} title={name} opens={t`编辑 ${name}`} onOpen={() => edit(i, c)} note={[i ? t`备用 #${i + 1}` : t`主选`, where(c), word].join(" · ")}
            value={gone(c) ? <Tag tone="warn">{t`已移除`}</Tag> : <Tag tone={trying(i) ? "live" : tone}>{trying(i) ? t`正在试 20 句` : c.trial?.problem ? t`没试成` : !c.trial ? t`没试过` : tone === "good" ? t`可用` : t`会先问你`}</Tag>}
            control={[<Button key="try" disabled={busy || gone(c)} loading={trying(i)} onClick={() => trial.mutate({ at: i })}>{t`试一下`}</Button>]}
            menu={[{ label: t`上移`, disabled: busy || !i, onSelect: () => move(i, -1) }, { label: t`下移`, disabled: busy || i === list.length - 1, onSelect: () => move(i, 1) },
              { label: t`删除候选`, danger: true, divider: true, disabled: busy || (now.on && list.length === 1), note: now.on && list.length === 1 ? t`先关掉分类器` : undefined, onSelect: () => save.mutate({ candidates: list.filter((_, k) => k !== i) }) }]} />;
        })}
        {!list.length && <Row title={<Text tone="soft">{t`还没有候选。可以填自己的本地模型、Jev，或者用 Claude、Codex 里的模型。`}</Text>} />}
      </Sec>
      <Sec name={t`顺带做的`} note={first || t`都只在本机判断`}>
        <SwitchField name={t`按回复整理任务清单`} label={t`按回复整理任务清单（试用）`} note={t`试用中。读这一轮的问题和回复，分出等你、没做完、待你看和问答。可能漏掉要你决定的事，不会标记完成。`} checked={!!now.desk_sort} disabled={busy || (!!first && !now.desk_sort)} onChange={(desk_sort) => save.mutate({ desk_sort })} />
        <SwitchField name={t`建议把同一件事的对话归到一起`} note={t`比较同一入口里最多 10 条对话的标题、首句和结论。归类只影响显示。`} checked={!!now.topic_mode} disabled={busy || (!!first && !now.topic_mode)} onChange={(on) => save.mutate({ topic_mode: on ? "suggest" : "" })} />
        {!!now.topic_mode && <SwitchField name={t`把握高时自动归类`} note={now.topic_paused ? t`最近 20 次自动归类里已纠正 3 次，自动归类暂停了。现在只给建议。` : t`只有通过话题测试的本机模型才能自动归类。其他情况只给建议。`} checked={now.topic_mode === "auto"} disabled={busy} onChange={(on) => save.mutate({ topic_mode: on ? "auto" : "suggest" })} />}
        {!!now.topic_mode && local.map(({ c, at }) => <Row key={at} title={t`话题测试`} note={`${nameOf(c)} · ${trying(at, true) ? t`正在用模拟对话测试话题归类` : topicsOf(c)}`} control={[<Button key="try" aria-label={t`测试话题 ${nameOf(c)}`} disabled={busy} loading={trying(at, true)} onClick={() => trial.mutate({ at, topics: true })}>{t`测试话题`}</Button>]} />)}
      </Sec>
      {!!now.recent.length && <Sec name={t`最近的判断`}>{now.recent.slice(0, SHOWN).map((r) => <Judged key={r.id} of={r} />)}</Sec>}
      {now.recent.length > SHOWN && <Stack className="-mt-4"><Fold name={t`更早的判断`} note={String(now.recent.length - SHOWN)}><Stack className="px-3"><Rows label={t`更早的判断`}>{now.recent.slice(SHOWN).map((r) => <Judged key={r.id} of={r} />)}</Rows></Stack></Fold></Stack>}
      {draft && <Candidate open={open} onClose={() => setOpen(false)} at={draft.at} c={draft.c} nodes={nodes} blocked={gone(draft.c)} onChange={(patch) => setDraft({ at: draft.at, c: { ...draft.c, ...patch, trial: undefined, topics: undefined, id: undefined } })}
        busy={busy} trying={trying(draft.at)} failed={failed} onSave={() => save.mutate({ candidates: withDraft() }, { onSuccess: () => setOpen(false) })} onTry={() => trial.mutate({ at: draft.at, candidates: withDraft() })} saving={save.isPending} />}
    </>
  );
}

function Candidate({ open, onClose, at, c, nodes, blocked, onChange, busy, trying, saving, failed, onSave, onTry }: { open: boolean; onClose: () => void; at: number; c: Draft; nodes: NodeInfo[]; blocked: boolean; onChange: (patch: Partial<Draft>) => void; busy: boolean; trying: boolean; saving: boolean; failed: Error | null; onSave: () => void; onTry: () => void }) {
  const available = useAvailability(nodes), found = available.harnesses.filter((h) => ANSWERERS.includes(h)), harnesses = found.length ? found : ANSWERERS.filter((h) => !available.off(h));
  const n = at + 1, cat = c.harness ? resolveCatalog(nodes, "", c.harness) : undefined, [tone, word] = trialOf(c), sent = sentTo(c), unfit = busy || blocked || (!c.harness && (!c.endpoint?.trim() || !c.model?.trim()));
  return (
    <Dialog hold open={open} onOpenChange={(to) => !to && !busy && onClose()} title={at ? t`备用 #${n}` : t`主选`} note={t`填一个模型地址，或者用 Claude、Codex 里的模型。`}
      foot={<><Button disabled={unfit} loading={trying} onClick={onTry}>{t`存下并试一下`}</Button><Button variant="primary" disabled={unfit} loading={saving} onClick={onSave}>{t`保存`}</Button></>}>
      <Chips wide label={t`候选 #${n} 用什么`} value={c.harness ? "executor" : "address"} disabled={busy} onChange={(to) => onChange(to === "address" ? { harness: undefined, effort: undefined, endpoint: "", model: "" } : { harness: harnesses[0], endpoint: undefined, model: "", effort: "", key: undefined })}
        of={[{ value: "address", label: t`模型地址` }, { value: "executor", label: t`Claude 或 Codex`, disabled: !harnesses.length }]} />
      {c.harness ? <>
        <PickField name={t`执行器`} label={t`候选 #${n} 执行器`} value={c.harness} onChange={(harness) => onChange({ harness, model: "", effort: "" })} of={harnesses.map((h) => ({ value: h, label: harnessDisplayName(h) }))} />
        <PickField name={t`模型`} label={t`候选 #${n} 模型`} value={c.model ?? ""} onChange={(model) => onChange({ model, effort: "" })} of={[{ value: "", label: t`跟随默认`, disabled: available.blocked({ harness: c.harness }) }, ...(cat?.models ?? []).map((m) => ({ value: m.id, label: m.label || m.id }))]} />
        <PickField name={t`推理强度`} label={t`候选 #${n} 推理强度`} value={c.effort ?? ""} onChange={(effort) => onChange({ effort })} of={[{ value: "", label: t`跟随默认` }, ...effortsForSelection(cat, c.model ?? "").map((e) => ({ value: e, label: effortLabel(e) }))]} />
      </> : <>
        <TextField name={t`地址`} aria-label={t`候选 #${n} 地址`} value={c.endpoint ?? ""} onChange={(endpoint) => onChange({ endpoint, has_key: false })} placeholder="http://127.0.0.1:9746/v1/systemone" note={t`写到接口为止，以 /v1/systemone 或 /v1/chat/completions 结尾。Jev 是 ${JEV}`} />
        <TextField name={t`模型名`} aria-label={t`候选 #${n} 模型名`} value={c.model ?? ""} onChange={(model) => onChange({ model })} placeholder="nemotron-decision-8b" />
        <TextField name="Key" aria-label={t`候选 #${n} Key`} type="password" value={c.key ?? ""} onChange={(key) => onChange({ key })} placeholder={c.has_key ? t`已存，留空就用原来的` : t`本机模型一般不用填`} />
      </>}
      {sent && <Text block size="xs" tone={c.harness || reach(c.endpoint) === "outside" ? "warn" : "soft"} className="leading-5">{sent}</Text>}
      {blocked && <Text block size="xs" tone="warn" role="alert">{t`此候选已移除或默认模型不可用。请换一个候选，或到「执行器与目录」恢复。`}</Text>}
      <Text block size="xs" role="status"><Tag tone={trying ? "live" : tone}>{trying ? t`正在试 20 句` : word}</Tag></Text>
      <Trouble of={failed} />
    </Dialog>
  );
}

function Judged({ of: r }: { of: RouteRecord }) {
  const what = `${CHOICES[r.choice] ?? r.choice}${r.title ? `「${r.title}」` : ""}`, after = r.asked ? t`在等你选` : r.moved_to ? t`你改到了别处` : r.picked ? t`你选了${CHOICES[r.picked] ?? r.picked}` : "";
  const why = r.classification ? [routeExplanation(r), after] : [routedBy(r.by), r.sure > 0 && r.by !== "owner" && t`把握 ${Math.round(r.sure * 100)}%`, r.ms > 0 && t`${r.ms} 毫秒`, after];
  return <Row title={what} to={r.thread_id ? `/c/${r.thread_id}` : undefined} note={<Text size="xs" tone="soft">{why.filter(Boolean).join(" · ")}{r.skipped && <Text size="xs" tone="warn">{" · "}{r.skipped}</Text>}</Text>} value={formatRelativeTime(r.at)} />;
}
