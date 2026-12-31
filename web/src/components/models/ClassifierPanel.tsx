import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowDown, ArrowUp, ChevronRight, Plus, Trash2, X } from "lucide-react";
import { useEffect, useState } from "react";
import { Link } from "wouter";
import { api, type ClassifierCandidate, type ClassifierConfig, type NodeInfo, type RouteRecord } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Select } from "@/components/affect/select-clean";
import { Switch } from "@/components/affect/switch-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { routedBy } from "@/lib/routes";
import { useAvailability } from "./availability";
import { effortLabel, effortsForSelection, formatRelativeTime, harnessDisplayName, resolveCatalog } from "./modelUtils";

/** 别的执行器做不到不带工具只答一次。 */
const ANSWERERS = ["cc", "codex"];
const JEV = "https://api.typesafe.ai/v1/systemone";

/** key 只在这里停一下，存下后页面再也拿不到它。 */
type Draft = ClassifierCandidate & { key?: string };

function reach(endpoint: string): "here" | "home" | "outside" | "" {
  let host: string;
  try {
    host = new URL(endpoint).hostname;
  } catch {
    return "";
  }
  if (host === "localhost" || /^127\./.test(host) || host === "[::1]") return "here";
  if (/^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.|169\.254\.)/.test(host) || host.endsWith(".local")) return "home";
  return "outside";
}

function candidateName(c: ClassifierCandidate): string {
  return c.endpoint ? c.model || t`没填模型` : `${harnessDisplayName(c.harness)} · ${c.model || t`默认模型`}`;
}

/** 说清楚原话会到哪里，选之前就要看到。 */
function sentTo(c: ClassifierCandidate): string {
  const what = t`你说的这句，设备的名字和标签、项目的名字，加上最近 8 条对话的标题和最后一问一答（各取开头 160 字）`;
  const commits = t`Alex 替项目提交前，你就那处改动说过的话、你说之前那段回答的末尾和改到的文件名也会发去，看你是不是要先别提交。`;
  if (!c.endpoint) return t`${what}，会发给 ${harnessDisplayName(c.harness)} 的模型服务，占用你的订阅额度。每句约 2 到 5 秒。${commits}`;
  const chats = t`有两台以上设备，或者有项目时，你在对话里说的话也会发去，问派到哪里，不带别的对话。首页的一句和这 8 条都对不上时，还会带上最多 4 条有相同字词的旧对话再问一次。${commits}`;
  switch (reach(c.endpoint)) {
    case "here":
      return t`只在 Alex 所在的这台机器上判断，原话不出去。`;
    case "home":
      return t`${what}，会发到你内网里的另一台机器。${chats}`;
    case "outside":
      return t`${what}，会发到外部服务 ${new URL(c.endpoint).hostname}。${chats}`;
    default:
      return "";
  }
}

function trialText(c: ClassifierCandidate): { text: string; tone: "success" | "warning" | "danger" | "neutral" } {
  const trial = c.trial;
  if (!trial) return { text: t`还没试过，停任务前先问你`, tone: "neutral" };
  if (trial.problem) return { text: t`没试成：${trial.problem}`, tone: "danger" };
  const score = t`${trial.of} 句对 ${trial.right} 句 · 误停 ${trial.wrong_stops} · 一般 ${trial.ms < 1000 ? t`${trial.ms} 毫秒` : t`${(trial.ms / 1000).toFixed(1)} 秒`}`;
  if (trial.wrong_stops > 0 || trial.right * 5 < trial.of * 4) return { text: t`${score}，停任务前先问你`, tone: "warning" };
  return { text: score, tone: "success" };
}

/** 模型页档位列表里的最后一行。 */
export function ClassifierRow({ nodes }: { nodes: NodeInfo[] }) {
  const q = useQuery({ queryKey: ["classifier"], queryFn: api.classifier });
  const [open, setOpen] = useState(false);
  const c = q.data;
  return (
    <div className="py-3 last:pb-0">
      <button
        type="button"
        data-tier-row="classifier"
        disabled={!c}
        onClick={() => setOpen(true)}
        className="flex w-full flex-wrap items-center justify-between gap-3 text-left transition-colors hover:bg-[var(--fill)]/50"
      >
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-[13.5px] font-semibold text-[var(--ink)]">{t`分类器`}</span>
            <Badge size="sm" tone={c?.on ? "success" : "neutral"} dot>{c?.on ? t`已开启` : t`未开启`}</Badge>
          </div>
          <div className="mt-0.5 text-[12px] text-[var(--ink-3)]">{t`听出一句话是接着哪件事、要停哪件，还是一件新事，以及要派到哪台设备、哪个项目。它只做选择，不派活。`}</div>
          <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[11.5px]">
            {(c?.candidates ?? []).map((one, i) => (
              <span key={one.id} className={`inline-flex items-center gap-1.5 rounded-md border px-2 py-1 ${i === 0 ? "border-[var(--border-strong)] bg-[var(--surface)]" : "border-[var(--border)] text-[var(--ink-3)]"}`}>
                <span className="font-medium">{i === 0 ? t`主选` : t`备#${i + 1}`}</span>
                <span className="font-mono">{candidateName(one)}</span>
              </span>
            ))}
            {q.isError && <span role="alert" className="text-[var(--danger-fg)]">{t`读不到分类器设置，请刷新重试。`}</span>}
          </div>
        </div>
        <ChevronRight className="size-4 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
      </button>
      {open && c && <ClassifierSheet config={c} nodes={nodes} onClose={() => setOpen(false)} />}
    </div>
  );
}

function ClassifierSheet({ config, nodes, onClose }: { config: ClassifierConfig; nodes: NodeInfo[]; onClose: () => void }) {
  const qc = useQueryClient();
  const [on, setOn] = useState(config.on);
  const [deskSort, setDeskSort] = useState(!!config.desk_sort);
  const [mode, setMode] = useState(config.topic_mode ?? "");
  const [list, setList] = useState<Draft[]>(config.candidates);
  const available = useAvailability(nodes);
  const blocked = list.some((c) => c.harness && available.blocked({ harness: c.harness, model: c.model }));

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const took = (next: ClassifierConfig) => {
    qc.setQueryData(["classifier"], next);
    setOn(next.on);
    setDeskSort(!!next.desk_sort);
    setMode(next.topic_mode ?? "");
    setList(next.candidates);
  };
  const store = () =>
    api.updateClassifier({
      on,
      topic_mode: mode,
      desk_sort: deskSort,
      candidates: list.map(({ endpoint, harness, model, effort }) => ({ endpoint, harness, model, effort })),
      keys: Object.fromEntries(list.flatMap((c) => (c.endpoint && c.key ? [[c.endpoint, c.key]] : []))),
    });
  const save = useMutation({ mutationFn: store, onSuccess: (next) => { took(next); onClose(); } });
  // 先存下来再试，试的就是之后要用的。
  const trial = useMutation({
    mutationFn: async ({ index, topics }: { index: number; topics?: boolean }) => {
      const saved = await store();
      took(saved);
      return api.tryClassifier(saved.candidates[index]!.id!, topics);
    },
    onSuccess: took,
  });
  const busy = save.isPending || trial.isPending;
  const failed = save.error ?? trial.error;

  const change = (i: number, patch: Partial<Draft>) =>
    setList((l) => l.map((c, k) => (k === i ? { ...c, ...patch, trial: undefined, topics: undefined, id: undefined } : c)));
  const move = (i: number, by: number) =>
    setList((l) => {
      const next = [...l];
      next.splice(i + by, 0, ...next.splice(i, 1));
      return next;
    });

  return (
    <div className="fixed inset-0 z-40 flex justify-end bg-black/30" onClick={(e) => e.target === e.currentTarget && onClose()}>
      <aside aria-label={t`分类器`} className="alex-sheet-panel flex h-full w-full max-w-[500px] flex-col border-l border-[var(--border)] bg-[var(--card)] shadow-[var(--elev-popover)]">
        <div className="flex shrink-0 items-center justify-between gap-3 border-b border-[var(--hairline)] px-5 py-3.5">
          <div className="min-w-0">
            <h2 className="m-0 text-[14.5px] font-semibold">{t`分类器`}</h2>
            <div className="text-[11.5px] text-[var(--ink-3)]">{t`按顺序用候选，前一个不可用就换下一个。`}</div>
          </div>
          <IconButton label={t`关闭抽屉`} size="sm" onClick={onClose} icon={<X className="size-4" strokeWidth={1.75} />} />
        </div>

        <div className="flex flex-1 flex-col gap-4 overflow-y-auto px-5 py-4">
          <div className="rounded-lg border border-[var(--border)] bg-[var(--surface)] px-3 py-2.5">
            <Switch
              placement="end"
              size="sm"
              label={t`开启分类器`}
              description={t`关闭时：在哪儿说都接着你一天内最后说过的那条，没有就新开；说了派到哪台也不会照着派；要停任务请点停止或发 /stop，要新开请在首页点「新开一件」，或发 /new。`}
              checked={on}
              onChange={(e) => setOn(e.target.checked)}
            />
          </div>

          {on && (deskSort || list.some((one) => reach(one.endpoint ?? "") === "here")) && (
            <Switch placement="end" size="sm" label={t`按回复整理任务清单（试用）`}
              description={t`仅用本机分类器阅读本轮问题和回复，区分等你、没做完、待你看和问答。可能漏掉需要你决定的事，不会标记完成。`}
              checked={deskSort} disabled={busy} onChange={(e) => setDeskSort(e.target.checked)} />
          )}

          {on && (mode || list.some((one) => reach(one.endpoint ?? "") === "here")) && (
            <section className="flex flex-col gap-3">
              <Switch placement="end" size="sm" label={t`建议把同一件事的对话归到一起`}
                description={t`仅用本机分类器比较同一私人入口中最多 10 条对话的标题、首句和结论。归类只影响显示。`}
                checked={!!mode} disabled={busy} onChange={(e) => setMode(e.target.checked ? "suggest" : "")} />
              {mode && <Switch placement="end" size="sm" label={t`把握高时自动归类`}
                description={config.topic_paused ? t`最近 20 次自动归类里已纠正 3 次，自动归类暂停了。现在只给建议。` : t`只有通过话题测试的本机模型才能自动归类。其他情况只给建议。`}
                checked={mode === "auto"} disabled={busy} onChange={(e) => setMode(e.target.checked ? "auto" : "suggest")} />}
            </section>
          )}

          <section className="flex flex-col gap-2.5">
            <div className="flex items-center justify-between">
              <span className="text-[12px] font-semibold text-[var(--ink-2)]">{t`候选`}</span>
              <Button variant="secondary" size="sm" icon={<Plus className="size-3.5" strokeWidth={1.75} />} onClick={() => setList((l) => [...l, { endpoint: "", model: "" }])}>{t`加一个`}</Button>
            </div>
            {list.length === 0 && <p className="m-0 text-[12.5px] text-[var(--ink-3)]">{t`还没有候选。可以填自己的本地模型、Jev，或者用 Claude、Codex 里的模型。`}</p>}
            {list.map((c, i) => (
              <CandidateCard
                key={i}
                index={i}
                last={i === list.length - 1}
                c={c}
                nodes={nodes}
                onChange={(patch) => change(i, patch)}
                onMove={(by) => move(i, by)}
                onRemove={() => setList((l) => l.filter((_, k) => k !== i))}
                onTry={() => trial.mutate({ index: i })}
                onTopics={mode && reach(c.endpoint ?? "") === "here" ? () => trial.mutate({ index: i, topics: true }) : undefined}
                trying={trial.isPending && !trial.variables.topics && trial.variables.index === i}
                tryingTopics={trial.isPending && !!trial.variables.topics && trial.variables.index === i}
                busy={busy || blocked}
              />
            ))}
          </section>

          {blocked && <p role="alert" className="m-0 text-[12px] text-[var(--attention-fg)]">{t`此候选已移除或默认模型不可用。请换一个候选，或到模型页恢复。`}</p>}
          {failed && <div role="alert" className="rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger-fg)]">{failed.message}</div>}

          <RecentRoutes list={config.recent} />
        </div>

        <div className="flex shrink-0 items-center justify-end gap-2 border-t border-[var(--hairline)] px-5 py-3">
          <Button variant="secondary" size="sm" onClick={onClose}>{t`取消`}</Button>
          <Button variant="primary" size="sm" disabled={busy || (on && blocked)} loading={save.isPending} onClick={() => save.mutate()}>{t`保存`}</Button>
        </div>
      </aside>
    </div>
  );
}

interface CardProps {
  index: number;
  last: boolean;
  c: Draft;
  nodes: NodeInfo[];
  trying: boolean;
  busy: boolean;
  onChange: (patch: Partial<Draft>) => void;
  onMove: (by: -1 | 1) => void;
  onRemove: () => void;
  onTry: () => void;
  onTopics?: () => void;
  tryingTopics: boolean;
}

function CandidateCard({ index, last, c, nodes, trying, busy, onChange, onMove, onRemove, onTry, onTopics, tryingTopics }: CardProps) {
  const byAddress = !c.harness;
  const available = useAvailability(nodes);
  const found = available.harnesses.filter((h) => ANSWERERS.includes(h));
  const harnesses = found.length > 0 ? found : ANSWERERS.filter((h) => !available.off(h));
  const cat = byAddress ? undefined : resolveCatalog(nodes, "", c.harness!);
  const n = index + 1;
  const trial = trialText(c);
  const sent = sentTo(c);
  const outside = !byAddress || reach(c.endpoint ?? "") === "outside";
  return (
    <div className="flex flex-col gap-3 rounded-xl border border-[var(--border)] bg-[var(--surface)] px-3.5 py-3" data-classifier-candidate={index}>
      <div className="flex items-center justify-between gap-2">
        <Badge size="sm" tone={index === 0 ? "info" : "neutral"}>{index === 0 ? t`主选` : t`备用 #${n}`}</Badge>
        <div className="flex items-center gap-0.5">
          <IconButton label={t`上移`} size="sm" disabled={index === 0} onClick={() => onMove(-1)} icon={<ArrowUp className="size-3.5" strokeWidth={1.75} />} />
          <IconButton label={t`下移`} size="sm" disabled={last} onClick={() => onMove(1)} icon={<ArrowDown className="size-3.5" strokeWidth={1.75} />} />
          <IconButton label={t`删除候选 #${n}`} size="sm" onClick={onRemove} icon={<Trash2 className="size-3.5" strokeWidth={1.75} />} />
        </div>
      </div>

      <SegmentedControl
        size="sm"
        fullWidth
        aria-label={t`候选 #${n} 用什么`}
        value={byAddress ? "address" : "executor"}
        onChange={(v) => onChange(v === "address" ? { harness: undefined, effort: undefined, endpoint: "", model: "" } : { harness: harnesses[0], endpoint: undefined, model: "", effort: "" })}
        options={[
          { value: "address", label: t`模型地址` },
          { value: "executor", label: t`Claude 或 Codex`, disabled: !harnesses.length },
        ]}
      />

      {byAddress ? (
        <>
          <TextField
            label={t`地址`}
            value={c.endpoint ?? ""}
            onChange={(e) => onChange({ endpoint: e.target.value, has_key: false })}
            placeholder="http://127.0.0.1:9746/v1/systemone"
            hint={t`写到接口为止，以 /v1/systemone 或 /v1/chat/completions 结尾。Jev 是 ${JEV}`}
            aria-label={t`候选 #${n} 地址`}
          />
          <TextField label={t`模型名`} value={c.model ?? ""} onChange={(e) => onChange({ model: e.target.value })} placeholder="nemotron-decision-8b" aria-label={t`候选 #${n} 模型名`} />
          <TextField
            label="Key"
            type="password"
            autoComplete="off"
            value={c.key ?? ""}
            onChange={(e) => onChange({ key: e.target.value })}
            placeholder={c.has_key ? t`已存，留空就用原来的` : t`本机模型一般不用填`}
            aria-label={t`候选 #${n} Key`}
          />
        </>
      ) : (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Select size="sm" label={t`执行器`} aria-label={t`候选 #${n} 执行器`} value={c.harness} options={harnesses.map((h) => ({ value: h, label: harnessDisplayName(h) }))} onChange={(v) => onChange({ harness: v, model: "", effort: "" })} />
          <Select
            size="sm"
            label={t`推理强度`}
            aria-label={t`候选 #${n} 推理强度`}
            value={c.effort || "default"}
            options={[{ value: "default", label: t`跟随默认` }, ...effortsForSelection(cat, c.model ?? "").map((e) => ({ value: e, label: effortLabel(e) }))]}
            onChange={(v) => onChange({ effort: v === "default" ? "" : v })}
          />
          <Select
            size="sm"
            className="sm:col-span-2"
            label={t`模型`}
            aria-label={t`候选 #${n} 模型`}
            value={c.model || "default"}
            options={[{ value: "default", label: t`跟随默认`, disabled: available.blocked({ harness: c.harness! }) }, ...(cat?.models ?? []).map((m) => ({ value: m.id, label: m.label || m.id }))]}
            onChange={(v) => onChange({ model: v === "default" ? "" : v, effort: "" })}
          />
        </div>
      )}

      {sent && <p className={`m-0 text-[12px] ${outside ? "text-[var(--attention-fg)]" : "text-[var(--ink-3)]"}`}>{sent}</p>}

      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--hairline)] pt-2.5">
        <span role="status" className="min-w-0 flex-1 text-[12px] text-[var(--ink-2)]">
          <Badge size="sm" tone={trying ? "info" : trial.tone} dot live={trying}>{trying ? t`正在试 20 句` : trial.text}</Badge>
        </span>
        <Button variant="secondary" size="sm" disabled={busy || (byAddress && (!c.endpoint || !c.model))} loading={trying} onClick={onTry}>{t`存下并试一下`}</Button>
      </div>
      {onTopics && (
        <div className="flex flex-wrap items-center gap-2">
          <span role="status" className="min-w-0 flex-1 text-[12px] text-[var(--ink-2)]">
            {tryingTopics ? t`正在用模拟对话测试话题归类` : c.topics ? (
              <>
                {t`应归 ${c.topics.same} 组，归对 ${c.topics.right} 组，误归 ${c.topics.wrong} 组`}
                {c.topics.right * 2 < c.topics.same || c.topics.wrong > 1 ? t`，只给建议` : t`，已通过`}
              </>
            ) : t`话题还没试过，只给建议`}
          </span>
          <Button variant="secondary" size="sm" disabled={busy || !c.model} loading={tryingTopics} onClick={onTopics}>{t`存下并测试话题`}</Button>
        </div>
      )}
    </div>
  );
}

const CHOICES: Record<string, string> = {
  split: t`分开做`, say: t`接着说`, say_new: t`新开一条`, stop: t`停掉`, stop_all: t`全部停下`, overall: t`看全部进度`, recap: t`说说做过哪些事`, chat: t`放进闲聊`, unclear: t`没听准要停哪件`, which: t`没说是哪件`, quote: t`没认出引用的是哪件`, dropped: t`你没发`,
};

function RecentRoutes({ list }: { list: RouteRecord[] }) {
  if (list.length === 0) return null;
  return (
    <section className="flex flex-col gap-1.5" aria-label={t`最近的判断`}>
      <span className="text-[12px] font-semibold text-[var(--ink-2)]">{t`最近的判断`}</span>
      <ul className="m-0 flex list-none flex-col divide-y divide-[var(--hairline)] p-0">
        {list.map((r) => {
          const what = `${CHOICES[r.choice] ?? r.choice}${r.title ? `「${r.title}」` : ""}`;
          const after = r.asked ? t`在等你选` : r.moved_to ? t`你改到了别处` : r.picked ? t`你选了${CHOICES[r.picked] ?? r.picked}` : "";
          return (
            <li key={r.id} className="flex flex-col gap-0.5 py-2 text-[12px]">
              <div className="flex items-baseline justify-between gap-2">
                {r.thread_id ? <Link href={`/c/${r.thread_id}`} className="min-w-0 truncate text-[var(--ink)] no-underline hover:underline">{what}</Link> : <span className="min-w-0 truncate">{what}</span>}
                <span className="shrink-0 text-[11.5px] text-[var(--ink-3)]">{formatRelativeTime(r.at)}</span>
              </div>
              <span className="text-[11.5px] text-[var(--ink-3)]">
                {[routedBy(r.by), r.sure > 0 && r.by !== "owner" && t`把握 ${Math.round(r.sure * 100)}%`, r.ms > 0 && t`${r.ms} 毫秒`, after].filter(Boolean).join(" · ")}
              </span>
              {r.skipped && <span className="text-[11.5px] text-[var(--attention-fg)]">{r.skipped}</span>}
            </li>
          );
        })}
      </ul>
    </section>
  );
}
