import { MilestoneEvidence } from "@/components/MilestoneEvidence";
import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, CircleAlert, CircleDot } from "lucide-react";
import { useRef, useState, type KeyboardEvent } from "react";
import { Link } from "wouter";
import { api, type WorkResult } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { Issue } from "@/components/MissionActions";
import { productState } from "@/components/Products";
import { isUnread, Unread } from "@/components/Unread";
import { useGoOn } from "@/lib/useGoOn";
import { waitTime } from "@/lib/workStatus";
import { ProductView } from "./ProductView";
import { kindOf, past, resultState } from "./ResultRow";

/** 从产物自己的状态说出还差什么，不另外猜。 */
function left(r: WorkResult) {
  const out: string[] = [];
  if (r.state === "owner" && r.detail) out.push(r.detail);
  for (const p of r.products.filter((p) => !past(p))) {
    if ((p.state === "failed" || p.state === "held") && r.state !== "failed") continue; // 后面那次已经接着处理了
    if (["queued", "checking", "failed", "held", "draft"].includes(p.state)) out.push(`${p.title}：${productState(p).text}`);
    else if (p.state === "committed" && r.products.some((o) => o.version)) out.push(t`${p.title}：已提交，没有上线记录`);
  }
  return out;
}

/** 一件事项：成了没有，做出了什么，靠不靠得住，还剩什么，在哪条对话里做的。 */
export function ResultDetail({ id }: { id: string }) {
  const q = useQuery({ queryKey: ["result", id], queryFn: () => api.result(id) });
  if (isUnread(q)) return <Unread of={q} />;
  if (!q.data) return <p role="status">{t`正在加载…`}</p>;
  return <Detail key={id} result={q.data} />;
}

function Detail({ result: r }: { result: WorkResult }) {
  const qc = useQueryClient(), goOn = useGoOn();
  const refresh = () => ["results", "result"].forEach((key) => void qc.invalidateQueries({ queryKey: [key] }));
  // 按做出来的先后排，状态变了也不换位置。
  const list = [...r.products].sort((a, b) => Number(past(a)) - Number(past(b)) || Date.parse(a.at) - Date.parse(b.at) || (a.id < b.id ? -1 : 1));
  const [picked, setPicked] = useState(list[0]?.id);
  const at = list.find((p) => p.id === picked) ?? list[0];
  const [wants, setWants] = useState<string>();
  const [name, setName] = useState<string>();
  const [told, setTold] = useState("");
  const tabs = useRef<HTMLDivElement>(null);
  const change = useMutation({ mutationFn: (c: Parameters<typeof api.changeResult>[1]) => api.changeResult(r.id, c), onSuccess: () => { setName(undefined); refresh(); } });
  // 改哪件产物，就送到做它的那条对话。
  const thread = at?.thread_id ?? r.thread_id;
  const send = useMutation({
    mutationFn: () => goOn(thread, t`「${r.title}」里的「${at?.title ?? r.title}」要改：${wants!.trim()}`),
    onSuccess: () => { setWants(undefined); setTold(t`已送到原来的对话，改好以后这里会跟着变`); refresh(); },
  });
  const state = resultState(r), now = list.filter((p) => !past(p));
  const checked = [...new Set(now.flatMap((p) => p.checked || []))], unchecked = [...new Set(now.flatMap((p) => p.unchecked || []))], rest = left(r);
  const walk = (e: KeyboardEvent) => {
    const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key];
    const next = step && list[list.indexOf(at!) + step];
    if (!next) return;
    e.preventDefault();
    setPicked(next.id);
    tabs.current?.querySelector<HTMLElement>(`[data-product="${next.id}"]`)?.focus();
  };
  return (
    <article className="res" data-result-page={r.id}>
      <header className="res-head">
        <div>
          <h2>{r.title}</h2>
          {r.summary && <p className="res-sum">{r.summary}</p>}
          <p className="res-now"><span className="res-state" data-tone={state.tone}>{state.text}</span>{r.detail && r.state !== "done" && <span>{r.detail}</span>}<time dateTime={r.changed_at}>{waitTime(r.changed_at)}</time></p>
        </div>
        <div className="res-acts">
          {r.closed ? <Button variant="secondary" loading={change.isPending} onClick={() => change.mutate({ closed: "" })}>{t`重新打开`}</Button>
            : <Button variant="secondary" aria-expanded={wants !== undefined} onClick={() => setWants(wants === undefined ? "" : undefined)}>{t`还要改`}</Button>}
        </div>
      </header>
      <Issue error={change.error} />
      {told && <p role="status" className="res-note">{told}</p>}
      {wants !== undefined && (
        <div className="res-want">
          <TextArea aria-label={t`哪里要改`} autoFocus minRows={2} maxRows={8} value={wants} onChange={(e) => setWants(e.target.value)} placeholder={at ? t`「${at.title}」哪里不对，直接说` : t`哪里不对，直接说`} />
          <div><span>{t`会送到做它的那条对话，接着改`}</span><Button disabled={!wants.trim()} loading={send.isPending} onClick={() => send.mutate()}>{t`发送`}</Button></div>
          <Issue error={send.error} />
        </div>
      )}
      {at ? (
        <>
          <div ref={tabs} className="res-tiles" role="tablist" aria-label={t`做出了什么`} onKeyDown={walk}>
            {list.map((p) => {
              const { Icon } = kindOf(p), its = productState(p);
              return (
                <button key={p.id} type="button" role="tab" title={p.title} className="res-tile" aria-selected={p === at} tabIndex={p === at ? 0 : -1} data-product={p.id} data-past={past(p) || undefined} onClick={() => setPicked(p.id)}>
                  <Icon size={16} aria-hidden /><span><b>{p.title}</b><span className="res-state" data-tone={its.tone} title={p.known ? t`Alex 查到的` : t`执行器说的`}>{its.text}</span></span>
                </button>
              );
            })}
          </div>
          <ProductView key={at.id} product={at} />
        </>
      ) : <p className="res-note">{t`还没有做出东西。`}{r.mission_id && <>{" "}<Link href={"/missions/" + r.mission_id}>{t`去安排`}</Link></>}</p>}
      <div className="res-two">
        <section>
          <h3>{t`靠得住吗`}</h3>
          <MilestoneEvidence view={r.standards} />
          <ul>
            {checked.map((x) => <li key={x} data-tone="good"><Check size={15} aria-hidden />{x}</li>)}
            {unchecked.map((x) => <li key={x} data-tone="his"><CircleAlert size={15} aria-hidden />{t`没验证：${x}`}</li>)}
            {!r.standards && checked.length + unchecked.length === 0 && <li>{t`没有写验证过什么`}</li>}
          </ul>
        </section>
        <section>
          <h3>{t`还剩什么`}</h3>
          <ul>{rest.length ? rest.map((x) => <li key={x}><CircleDot size={15} aria-hidden />{x}</li>) : <li>{r.standards?.missing?.length ? t`仍有完成标准缺少证据` : t`没有了`}</li>}</ul>
        </section>
      </div>
      {r.said && <section className="res-said"><h3>{t`你说的`}</h3><p>{r.said}</p></section>}
      <footer className="res-from">
        {r.threads.length > 0 && <p>{t`在这里做的`}{" "}{r.threads.map((x) => <Link key={x.id} href={"/c/" + x.id}>{x.title || t`没有标题`}</Link>)}</p>}
        {!!r.beside?.length && <p>{t`同一条对话还做了`}{" "}{r.beside.map((x) => <Link key={x.id} href={"/results/" + x.id}>{x.title}</Link>)}</p>}
        <p className="res-word">
          <button type="button" onClick={() => setName(r.title)}>{t`改名`}</button>
          {!r.closed && r.state !== "doing" && <button type="button" onClick={() => change.mutate({ closed: "done" })}>{t`算做完`}</button>}
          {r.closed !== "dropped" && <button type="button" onClick={() => change.mutate({ closed: "dropped" })}>{t`不要了`}</button>}
        </p>
      </footer>
      <Dialog open={name !== undefined} onOpenChange={(v) => !v && setName(undefined)} title={t`改名`} footer={<Button disabled={!name?.trim()} loading={change.isPending} onClick={() => change.mutate({ title: name!.trim() })}>{t`保存`}</Button>}>
        <TextField aria-label={t`事项名称`} maxLength={60} value={name ?? ""} onChange={(e) => setName(e.target.value)} />
      </Dialog>
    </article>
  );
}
