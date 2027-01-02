import { t } from "@lingui/core/macro";
import { createRoot } from "react-dom/client";
import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { ArrowUp, ArrowUpRight, Folder, LockKeyhole, CalendarDays, Check, ChevronDown, CircleCheck, Copy, FileDiff, Highlighter, Link2, MessageSquare, MessageSquarePlus, RefreshCw, Reply, Share2, X } from "lucide-react";
import { owner, request, type Plan, type Note, type Link } from "./api";
import { Document, locate, selection, useMarks } from "./Document";
import "../styles/tokens.css";
import "../styles/skin.css";
import "./style.css";

const date = (at: number) => new Date(at * 1000).toLocaleDateString(document.documentElement.lang, { year: "numeric", month: "short", day: "numeric" });
const timestamp = (at: number) => new Date(at * 1000).toLocaleString(document.documentElement.lang, {
  year: "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false,
});
const mode = (writable: boolean) => writable ? t`可标注` : t`只读`;

function Share({ plan, refresh }: { plan: Plan; refresh: () => Promise<void> }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [days, setDays] = useState(7);
  const [writable, setWritable] = useState(false);
  const [created, setCreated] = useState<{ url: string; link: Link }>();
  const [copied, setCopied] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  async function change(link?: Link) {
    setBusy(true);
    setFailed(false);
    try {
      if (link) {
        await request({ action: "revoke", link: link.id });
        if (created?.link.id === link.id) setCreated(undefined);
      } else {
        const result = await request<{ url: string; link: Link }>({ action: "share", days, writable, version: plan.version });
        setCreated({ url: new URL(result.url, location.origin).href, link: result.link });
        setCopied(false);
      }
      await refresh();
    } catch { setFailed(true); }
    finally { setBusy(false); }
  }
  return <>
    <button className="primary" onClick={() => dialog.current?.showModal()}><Share2/>{t`分享`}</button>
    <dialog className="share" ref={dialog} aria-label={t`分享此版本`}>
      <div className="row"><span className="share-symbol"><Link2/></span>
        <strong>{t`分享此版本`}</strong><span className="version">V{plan.version}</span><div className="spacer"/>
        <button className="icon" aria-label={t`关闭`} onClick={() => dialog.current?.close()}><X/></button></div>
      <p aria-live="polite">{writable
        ? t`任何拿到链接的人都能免登录标注，昵称未经验证。只分享这一版及该链接下的讨论。`
        : t`任何拿到链接的人都能免登录阅读这一版，无法留言或查看其他版本。`}</p>
      <div className="permissions">
        <label>{t`链接权限`}
        <select disabled={busy} aria-label={t`链接权限`} value={String(writable)} onChange={e => {setWritable(e.target.value === "true");setCreated(undefined);}}>
          <option value="false">{mode(false)}</option><option value="true">{mode(true)}</option>
        </select></label>
        <label>{t`有效期`}
        <select disabled={busy} aria-label={t`有效期`} value={days} onChange={e => {setDays(+e.target.value);setCreated(undefined);}}>
          {[1, 3, 7, 30].map(n => <option value={n} key={n}>{t`${n} 天`}</option>)}
        </select></label>
      </div>
      {!created && <button className="primary generate" disabled={busy} onClick={() => void change()}><Link2/>{t`生成链接`}</button>}
      {created && <><div className="row output">
        <input readOnly aria-label={t`分享链接`} value={created.url} onFocus={e => e.target.select()}/>
        <button className="primary" onClick={async () => {
          try { await navigator.clipboard.writeText(created.url); setCopied(true); }
          catch { dialog.current?.querySelector("input")?.select(); }
        }}>{copied ? <Check/> : <Copy/>}{copied ? t`已复制` : t`复制`}</button></div>
        <small>{t`请现在复制。刷新后无法再次查看完整链接。`}</small></>}
      {failed && <p role="alert">{t`操作未完成，请刷新核对。`}</p>}
      {plan.links?.map(l => <div className="row link" key={l.id}>
        <span><b>V{l.version} · {mode(l.writable)}</b> <small>#{l.id.slice(-5)}</small><br/><small>{date(l.expires)} {t`到期`}</small></span>
        <button className="revoke" disabled={busy} onClick={() => void change(l)}>{t`撤销链接`}</button>
      </div>)}
    </dialog>
  </>;
}

function Comment({ note }: { note: Note }) {
  const name = note.owner ? t`方案作者` : note.author;
  return <div className="comment">
    <div className="byline">
      <span className="avatar" data-owner={note.owner} aria-hidden>{note.owner ? "A" : Array.from(name)[0]}</span>
      <bdi>{name}</bdi>
      {note.private && <small className="private"><LockKeyhole/>{t`私有评论`}</small>}
      {!note.owner && <small>{t`未验证`}</small>}
      <time title={date(note.created)}>{new Date(note.created * 1000).toLocaleTimeString(document.documentElement.lang, {hour:"2-digit", minute:"2-digit", hour12:false})}</time>
    </div>
    <p>{note.body}</p>
  </div>;
}

function Reader({ initial }: { initial: Plan }) {
  const [plan, setPlan] = useState(initial);
  const readingPosition = useRef(0);
  const [writing, setWriting] = useState(false);
  const [active, setActive] = useState("");
  const [before, setBefore] = useState<Plan>();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const article = useRef<HTMLElement>(null);
  const panel = useRef<HTMLElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const [mark, setMark] = useState<{ quote: string; anchor: number }>();
  const [picked, setPicked] = useState<typeof mark>();
  const [parent, setParent] = useState<Note>();
  const [author, setAuthor] = useState("");
  const [body, setBody] = useState("");
  const roots = plan.notes.filter(n => !n.parent);
  const replies = new Map<string, Note[]>();
  for (const n of plan.notes) {
    if (!n.parent) continue;
    if (!replies.has(n.parent)) replies.set(n.parent, []);
    replies.get(n.parent)!.push(n);
  }
  const writable = owner || plan.writable;
  const source = plan.thread && "/c/" + encodeURIComponent(plan.thread) +
    (plan.message ? "?reply=" + encodeURIComponent(plan.message) : "");
  const rememberPosition = useCallback(() => {
    if (panel.current && panel.current.getBoundingClientRect().top > 100) readingPosition.current = window.scrollY;
  }, []);
  const reveal = useCallback((note?: Note) => {
    rememberPosition();
    if (note) setActive(note.id);
    const target = note ? document.getElementById("comment-" + note.id) : panel.current;
    target?.focus({ preventScroll: true });
    target?.scrollIntoView({ block: note ? "center" : "start" });
  }, [rememberPosition]);
  function returnToText() {
    article.current?.focus({ preventScroll: true });
    window.scrollTo(0, readingPosition.current);
  }
  useMarks(article, plan.notes, active, reveal);
  useEffect(() => {
    document.title = plan.title + " · Alex";
    if (!writable) return;
    const update = () => setPicked(article.current ? selection(article.current) : undefined);
    document.addEventListener("selectionchange", update);
    return () => document.removeEventListener("selectionchange", update);
  }, [writable, plan.title]);

  function compose(reply?: Note, quote?: typeof mark) {
    setWriting(true);
    setMark(quote);
    setParent(reply);
    if (quote || !panel.current || panel.current.getBoundingClientRect().top >= innerHeight) rememberPosition();
    setPicked(undefined);
    window.getSelection()?.removeAllRanges();
    requestAnimationFrame(() => {
      panel.current?.scrollIntoView({ block: "start" });
      const first = !owner && !author.trim() ? panel.current?.querySelector("input") : field.current;
      first?.focus({ preventScroll: true });
    });
  }
  async function refresh(version = plan.version) {
    const updated = await request<Plan>(undefined, owner ? version : undefined);
    if (parent && updated.notes.some(n => n.id === parent.id && n.resolved)) {
      setParent(undefined);
      setWriting(false);
    }
    setPlan(updated);
    if (version !== plan.version) { readingPosition.current = 0; setWriting(false); setActive(""); setParent(undefined); setBody(""); setBefore(undefined); window.scrollTo(0, 0); }
  }
  async function run(op: () => Promise<void>) {
    setPending(true);
    setError("");
    try { await op(); }
    catch (e) {
      setError(e instanceof Error && e.message === "429" ? t`留言过多，请稍后再试。` : t`操作未完成，请检查链接是否有效并刷新。`);
    } finally { setPending(false); }
  }
  function send(e: FormEvent) {
    e.preventDefault();
    void run(async () => {
      if (owner) {
        await request(parent ? { action: "reply", note: parent.id, body }
          : { action: "comment", version: plan.version, ...mark, body });
      } else {
        await request({ parent: parent?.id, ...mark, author, body });
      }
      setBody(""); setMark(undefined); setParent(undefined); setWriting(false);
      await refresh();
    });
  }
  function jump(n: Note) {
    const range = article.current && locate(article.current, n);
    if (!range) { setError(t`无法定位，请核对引用原文。`); return; }
    let node = range.startContainer.parentElement;
    while (node && node !== article.current) {
      if (node instanceof HTMLDetailsElement) node.open = true;
      node = node.parentElement;
    }
    article.current?.focus({ preventScroll: true });
    setActive(n.id);
    requestAnimationFrame(() => {
      window.scrollBy({ top: range.getBoundingClientRect().top - innerHeight / 3, behavior: "instant" });
    });
  }

  const discussion = <aside id="discussion" tabIndex={-1} ref={panel} aria-label={t`评论`}>
    <div className="row panel-title">
      <strong>{t`评论`}</strong><span className="count">{roots.length}</span><div className="spacer"/>
      <button className="icon" disabled={pending} aria-label={t`刷新讨论`} onClick={() => void run(() => refresh())}><RefreshCw/></button>
      <button className="return" onClick={returnToText}><ArrowUp/>{t`返回正文`}</button>
    </div>
    {writable && !writing && <button className="write" onClick={() => compose()}><MessageSquarePlus/>{t`添加评论`}</button>}
    {writing && (writable || parent) && <form onSubmit={send}>
      {owner && <small className="audience">{!parent || parent.private
        ? <><LockKeyhole/>{t`仅本人和当前对话的 Agent 可见`}</>
        : <><Link2/>{t`本条回复对同一链接的访客可见`}</>}</small>}
      {!owner && <input aria-label={t`昵称`} placeholder={t`昵称（未验证）`} required maxLength={32} value={author} onChange={e => setAuthor(e.target.value)}/>}
      {(mark || parent) && <div className="quote">{mark?.quote || parent?.body}</div>}
      <textarea ref={field} aria-label={t`意见`} placeholder={parent ? t`回复这条意见` : t`选中文字标注，或直接留言`} required maxLength={2000} value={body} onChange={e => setBody(e.target.value)}/>
      <div className="row">
        <button type="button" onClick={() => {setWriting(false); setMark(undefined); setBody(""); setParent(undefined);}}>{t`取消`}</button>
        <button className="primary" disabled={!body.trim() || (!owner && !author.trim()) || pending}>{parent ? t`提交回复` : t`提交评论`}</button>
      </div>
    </form>}
    {!roots.length && !writing && <div className="no-notes"><MessageSquare/><small>{writable ? t`选中文字标注，或直接留言` : t`还没有讨论`}</small></div>}
    {roots.map(n => <section tabIndex={-1} id={"comment-" + n.id} key={n.id} data-active={active === n.id} data-resolved={n.resolved}>
      {n.resolved && <small className="resolved"><CircleCheck/>{t`已解决`}</small>}
      {n.quote && <button className="quote" onClick={() => jump(n)}>{n.quote}</button>}
      <Comment note={n}/>
      {replies.get(n.id)?.map(r => <Comment key={r.id} note={r}/>)}
      <div className="actions">
        {!n.resolved && (owner || writable) && <button onClick={() => compose(n)}><Reply/>{t`回复`}</button>}
        {owner && <button disabled={pending} onClick={() => void run(async () => {
          await request({ action: "resolve", note: n.id, resolved: !n.resolved });
          if (n.id === parent?.id) {setParent(undefined); setWriting(false);}
          await refresh();
        })}><CircleCheck/>{n.resolved ? t`重新打开` : t`标为解决`}</button>}
      </div>
    </section>)}
  </aside>;
  const alert = error && <button className="alert" role="alert" onClick={() => setError("")}>{error}<X/></button>;
  return <>
    <header>
      <strong className="brand"><svg viewBox="0 0 32 32" aria-hidden><rect width="32" height="32" rx="9" fill="currentColor"/><path d="M8 24 15 8h2l7 16m-13-5h10" fill="none" strokeLinecap="round" strokeWidth="2.5"/></svg>Alex</strong>
      <span className="divider"/>
      <span className="doc-type">{t`方案评审`}</span>
      {owner ? <div className="version choose"><select aria-label={t`版本`} value={plan.version} disabled={pending} onChange={e => void run(() => refresh(+e.target.value))}>
        {Array.from({ length: plan.latest }, (_, i) => <option key={i} value={plan.latest - i}>V{plan.latest - i}</option>)}
      </select><ChevronDown/></div> : <span className="version">V{plan.version}</span>}
      <div className="spacer"/>
      <button className="discuss" aria-controls="discussion" onClick={() => reveal()}><MessageSquare/>{t`评论`}<span className="count">{roots.length}</span></button>
      {owner && <Share key={plan.version} plan={plan} refresh={() => refresh()}/>}
    </header>
    {alert}
    <main>
      <div className="title">
        <h1>{plan.title}</h1>
        <div className="metadata">
          <span><CalendarDays/>{timestamp(plan.created)}</span>
          {owner && plan.project && <span className="project"><Folder/>{plan.project}</span>}
          {owner ? <a className="source" href={source} title={plan.thread_title || t`回到对话`}>
            <span>{t`原会话`}</span><bdi>{plan.thread_title || t`回到对话`}</bdi><ArrowUpRight/>
          </a> : <span>{mode(writable)}</span>}
          {writable && <button className="quick-comment" onClick={() => compose()}><MessageSquarePlus/>{t`写评论`}</button>}
          {owner && plan.version > 1 && <button disabled={pending} onClick={() => void run(async () => setBefore(before ? undefined : await request<Plan>(undefined, plan.version - 1)))}>
            <FileDiff/>{before ? t`收起对比` : t`对比上一版`}
          </button>}
        </div>
        {before && <Changes old={before.content} current={plan.content}/>}
      </div>
      <Document key={plan.version} article={article} content={plan.content} layout={plan.layout}/>
      {writable && picked && <button className="primary annotate" onPointerDown={e => e.preventDefault()} onClick={() => compose(undefined, picked)}><Highlighter/>{t`标注选段`}</button>}
      {discussion}
    </main>
  </>;
}

// Trim equal edges, keeping the full changed passage and preserving line order.
function Changes({ old, current }: { old: string; current: string }) {
  const a = old.split("\n"), b = current.split("\n");
  let start = 0, end = 0;
  const count = Math.min(a.length, b.length);
  while (start < count && a[start] === b[start]) start++;
  while (end < count - start && a.at(-end-1) === b.at(-end-1)) end++;
  return <pre className="changes"><del>{a.slice(start, a.length-end).join("\n")}</del><ins>{b.slice(start, b.length-end).join("\n")}</ins></pre>;
}

const root = createRoot(document.getElementById("root")!);
request<Plan>().then(plan => root.render(<Reader initial={plan}/>)).catch(() => {
  root.render(<div className="empty"><h1>Alex</h1>{owner ? t`无法打开方案，请重新登录或检查地址。` : t`链接无效、已撤销或已过期。`}</div>);
});
