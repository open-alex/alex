import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type MouseEvent, type ReactNode } from "react";
import { api, type ModelOption, type SessionInfo } from "@/api/client";
import { ModelPicker, type PickerModel } from "@/components/affect/model-picker";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { formatBytes } from "@/components/chat/MediaAttachments";
import { useComposer, type Box } from "@/components/chat/useComposer";
import { MENTION_LIST, mentionIcon, MentionList, mentionRow } from "@/components/chat/MentionList";
import { useDirs } from "@/components/chat/useDirs";
import { typingAside } from "@/lib/aside";
import { useMention } from "@/components/chat/useMention";
import { useRunner } from "@/components/chat/useRunner";
import { Spin } from "@/components/look/Fold";
import { Icon, type IconName } from "@/components/look/Icon";
import { useKeyboard } from "@/components/chat/useKeyboard";
import { usePhone } from "@/components/look/Look";
import { Head, Item, Line, Menu, Note } from "@/components/look/Menu";
import { useModelEditor } from "@/components/models/ModelDefaults";
import { harnessUsable, modelSupport, supportText, effortShort, effortsForSelection, harnessDisplayName, listedAs } from "@/components/models/modelUtils";
import { EMPTY_OVERRIDE, goOn, type Offer, type Quoted } from "@/lib/choice";
import { HostChoices } from "./HostChoices";
import { drop, sendOnEnter } from "@/lib/composer";
import { matchHarnessMatrix, nameInEffect, permissionTiers, tierName, tierNote } from "@/lib/permission";
import { Button } from "@/components/kit/button";

/** 能接着说的一条，能引用的一句。 */
export type Recent = { id: string; title: string };
export type Citable = Quoted & { at: string };
type Choose = Parameters<ReturnType<typeof useComposer>["choose"]>[0];

type Kind = "perm" | "full" | "proj" | "dest" | "exec" | "tier" | "model" | "cite" | "opts";
const tones = { default: ["ask", "calm", "lock"], auto: ["auto", "accent", "checks"], bypass: ["full", "danger", "bolt"], plan: ["ask", "calm", "lock"] } as const;
/** 思考强度的四个颜色。 */
const shade = (effort: string) => (["none", "minimal", "low"].includes(effort) ? "low" : effort === "medium" ? "medium" : effort === "high" ? "high" : "xhigh");
const Logo = ({ of }: { of: string }) => <span className="logo ext"><ExecutorLogo executor={of} size="xs" variant="glyph" /></span>;
const lastOf = (dir: string) => dir.split("/").filter(Boolean).at(-1) ?? dir;

interface Props extends Pick<Box, "id" | "permission" | "problem"> {
  onSend: () => void;
  sendLabel?: string;
  placeholder: string | { full: string; compact: string };
  /** 首页才有：这句归到哪件。 */
  into?: {
    /** 有分类器，去哪条由 Alex 判断。 */
    judges: boolean;
    /** 没有分类器时，现在说的会接着哪条。 */
    goesOn?: Recent;
    /** 正只看着一件事，接着的是它。 */
    only?: boolean;
    /** 认准的续话直达，其余交给总台。 */
    desk?: boolean;
    recent: Recent[];
  };
  /** 点开的一条对话，从哪儿接着说。还没说过话的也给，里面是空的。 */
  talk?: {
    session?: SessionInfo | null;
    /** 它在哪台设备上。 */
    node?: string;
    /** 没绑目录的对话，设备把它的文件放在哪。 */
    workDir?: string;
    inCopy?: boolean;
    /** 现在说不了：在终端里，或者对话没读到。 */
    shut?: boolean;
    /** Read the visible text of the last confirmed, manually sent request. */
    previous?: () => string;
    stop?: { settling: boolean; onStop: () => void };
    /** 这里能用 /side，写了就会叫它。 */
    onSide?: () => void;
  };
  /** 这句是说给总台的，可以插队。 */
  cutsIn?: boolean;
  citable: Citable[];
  /** 正有文件拖在上面。 */
  over: boolean;
  /** 没有设备连着，先放着。 */
  away: boolean;
  offer?: Offer | null;
  onOfferDone: () => void;
  /** 输入框上面的：手机上那一条，对话里的几句提醒。 */
  above?: ReactNode;
}

/** 输入框，首页和点开的对话是同一个。桌面一排按钮，手机没在写就收成一行，别的选项在加号里。这句话发去哪儿、怎么发，由页面定。 */
export function Composer({ id, onSend, sendLabel = t`发送`, placeholder, permission, into: home, talk, cutsIn = false, citable, over, away, offer, onOfferDone, above, problem }: Props) {
  const phone = usePhone();
  const { session, shut = false, stop } = talk ?? {};
  const c = useComposer({ id, permission, session, sessionNode: talk?.node, problem });
  const { text, setText, files, choice, choose, override, nodes, usable, tierId, actual, stays, runs, willHandoff, wrong, written } = c;
  const now = stays ? c.now : undefined;
  const mode = c.mode;
  const { activeTier, isOverridden, onlineNodes, harnesses, effectiveNode, effectiveHarness, effectiveModel, runner, catalog, defaultModel, efforts, effectiveEffort } =
    useRunner({ tiers: usable, nodes, harnesses: c.available.harnesses, selectedTierId: tierId, override, now });
  const defaults = useModelEditor();
  const main = c.tiers.find(tier => tier.is_default);
  const primary = main?.daily ?? main?.candidates[0];
  const [choosingDefaultHost, showDefaultHosts] = useState(false);
  const changedDefault = session?.FollowsDefault && !choice.tier && !override.harness && !override.model && primary &&
    (session.Harness !== primary.harness || session.Model !== (primary.model || ""));
  const switchHere = (name: string) => {
    if (!primary) return;
    choose({ node: name, harness: primary.harness, model: primary.model || "default", effort: primary.effort || "default", useDefault: true });
    showDefaultHosts(false);
  };
  const supports = nodes.filter(n => primary && n.Status === "online" && modelSupport(n, primary) !== "no" &&
    n.Harnesses?.some(h => h.Harness === primary.harness && harnessUsable(h)) && !c.available.blocked({ ...primary, allowed_node_ids: [n.ID] }));
  const target = { harness: effectiveHarness, allowed_node_ids: effectiveNode === "auto" ? undefined : [effectiveNode] };
  const noChoice = !now && !override.harness && !override.model && activeTier?.candidates.length === 0;
  const blocked = noChoice || !effectiveHarness || c.available.blocked({ ...target, model: effectiveModel });
  const cannotPick = (id: string) => !effectiveHarness || c.available.blocked({ ...target, model: id });
  const noDefault = c.available.blocked(target);
  const submit = () => { if (!blocked) onSend(); };
  const capabilities = useQuery({ queryKey: ["capabilities"], queryFn: api.capabilities, staleTime: 60_000 }).data;
  const matrix = matchHarnessMatrix(capabilities, runs.harness);
  const talks = useQuery({ queryKey: ["threads"], queryFn: api.threads }).data;
  /** 那条对话最近是谁在做，菜单里画它的标志。 */
  const faceOf = (thread: string) => {
    const harness = talks?.find((x) => x.ID === thread)?.latest_session?.harness;
    return harness ? <Logo of={harness} /> : "chat";
  };
  const [menu, setMenu] = useState<{ kind: Kind; open: boolean }>({ kind: "perm", open: false });
  const anchor = useRef<HTMLElement | null>(null);
  const picker = useRef<HTMLInputElement>(null);
  const editor = useRef<HTMLTextAreaElement>(null);
  const quote = choice.quote;
  const mention = useMention({ editor, text, setText, choice, choose, nodes, here: session?.ThreadID });
  /** 打了斜杠，还没打完。回车、Tab 补全，接着写要问的。 */
  const command = !!talk?.onSide && typingAside(text);
  const complete = () => {
    setText("/side ");
    editor.current?.focus();
  };
  const commandKeys = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (!command || e.nativeEvent.isComposing || e.shiftKey || (e.key !== "Enter" && e.key !== "Tab")) return false;
    e.preventDefault();
    complete();
    return true;
  };
  const sendKeys = (e: KeyboardEvent<HTMLTextAreaElement>) => mention.onKeyDown(e) || commandKeys(e) || sendOnEnter(submit, restore)(e);
  const previous = talk?.previous;
  const restore = previous && !shut && mode && mode !== "plan" && actual?.mode !== "plan" &&
    !over && !quote && !files.items.length && !text && !menu.open ? () => setText(previous()) : undefined;

  const close = () => setMenu((was) => ({ ...was, open: false }));
  const go = (kind: Kind) => setMenu({ kind, open: true });
  const press = (kind: Kind) => (e: MouseEvent<HTMLElement>) => {
    const same = menu.open && anchor.current === e.currentTarget;
    anchor.current = e.currentTarget;
    if (same) close();
    else go(kind);
  };
  const pick = (next: Choose) => {
    choose(next);
    close();
  };
  // 从别处按了「引用」「改了重发」，接着就是写。手机上弹出键盘会把看着的那句顶走，等他自己点。
  const cited = quote?.id;
  const was = useRef(cited);
  useEffect(() => {
    if (cited && cited !== was.current && !phone) editor.current?.focus();
    was.current = cited;
  }, [cited, phone]);

  /** 归到哪件：他点名的，引用的那句所在的，没选就由 Alex 判断或者接着刚才那条。 */
  const into = choice.into?.title;
  const auto = home?.desk && !home.only ? t`交给总台` : home?.judges ? t`自动归类` : home?.goesOn ? t`接着《${home.goesOn.title}》` : t`新开一件`;
  const dest = into ? t`接着《${into}》` : choice.direct ? t`新开一件` : quote ? t`接着《${quote.thread.title}》` : auto;
  // 点了名去别的对话的，不归总台管，也就没有插队。
  const urgent = cutsIn && session?.Harness !== "cc" && !choice.into && !choice.direct && !quote;
  const urgentTitle = t`尝试插话，不支持时继续排队，不会停下当前轮`;
  // 没有自己的目录的对话，存着的是一个点。
  const cwd = c.cwd === "." ? "" : c.cwd;
  const moving = !!session && !!override.node && override.node !== talk?.node;
  const mapping = moving && !!cwd && choice.cwdNode !== override.node;
  const inCopy = !moving && !!talk?.inCopy && choice.cwd === undefined;
  const refused = c.lost.box?.text === text ? c.lost.box.hostChoice : undefined;
  const needsHost = !!session && !!effectiveHarness && (!runner || runner.Status !== "ready") && !!nodes.length && !!willHandoff;
  const nextHost = needsHost ? t`待选设备` : effectiveNode;
  const beforeDir = session?.CWD && session.CWD !== "." ? lastOf(session.CWD) : t`未绑定目录`;
  const before = [harnessDisplayName(session?.Harness), talk?.node, talk?.inCopy ? t`${beforeDir} 的副本` : beforeDir].join(" · ");
  const dir = mapping ? t`待核对同仓目录` : !cwd ? (session ? t`未绑定目录` : t`不绑定目录`) : inCopy ? t`${lastOf(cwd)} 的副本` : lastOf(cwd);
  /** 从项目里新开的，还没说话。说了就在那个项目里了，不用再写。 */
  const filed = session || choice.into ? undefined : choice.filed;
  const project = !filed ? dir : !cwd || dir.toLowerCase() === filed.name.toLowerCase() ? filed.name : `${filed.name} · ${dir}`;
  const unfile = { filed: undefined, cwd: undefined, node: override.node === choice.cwdNode ? "" : override.node, cwdNode: "", inCopy: false };
  const doer = [(override.harness || now) && harnessDisplayName(effectiveHarness), needsHost ? nextHost : override.node || now?.node].filter(Boolean).join(" · ") || t`自动`;
  const model = now ? (effectiveModel && effectiveModel !== "default" ? effectiveModel : t`默认模型`) : override.model || activeTier?.name;
  /** 选的就是它现在用着的，等于没选。 */
  const unless = (to: string, was?: string) => (now && to === was ? "" : to);
  /** 只把这一项放开，它会用哪个。 */
  const usually = (part: "model" | "effort") => (now ? goOn(now, { ...override, [part]: "" }, nodes, activeTier)[part] : "");
  const takeMode = (to: (typeof permissionTiers)[number]["id"]) => pick({ permission: permission.same && to === permission.usual ? undefined : to });
  const degraded = !!actual || (!!mode && !!tierNote(matrix, mode)?.degraded);
  // The chip describes the same receipt as its label. Keep the requested
  // tier for the checked menu item and for dispatching the next message.
  const [perm, tone, permIcon] = !mode ? ["pending", "calm", "lock"] as const
    : actual?.unconfirmed ? ["unconfirmed", "calm", "shield"] as const
    : actual && !actual.mode ? ["device", "calm", "monitor"] as const
    : tones[actual?.mode || mode];

  const chip = (kind: Kind, icon: ReactNode, name: string, label: string, more: Record<string, unknown> = {}) => (
    <button type="button" className={"chip" + (more.cls ? ` ${more.cls}` : "")} disabled={!!more.off} aria-haspopup="menu" aria-expanded={menu.open && menu.kind === kind} aria-label={t`${name}：${label}`} title={(more.title as string) ?? t`${name}：${label}`}
      onClick={press(kind)} {...Object.fromEntries(Object.entries(more).filter(([k]) => k.startsWith("data-")))}>
      {icon}<span className="lbl-opt">{label}</span>{more.dot ? <span role="img" aria-label={t`和选的不完全一样`} className="companion-panel-dot" data-s="wait" /> : null}<Icon name="down" className="xs" />
    </button>
  );
  const permChip = chip("perm", <Icon name={permIcon} />, t`权限`, mode ? nameInEffect(mode, actual) : t`加载中…`, { off: !mode, cls: "perm-chip hm-perm", "data-perm": perm, "data-tone": tone, "data-perm-trigger": "", "data-always": (mode && mode !== "auto") || !!actual || undefined, dot: degraded });
  const send = (
    <>
      {stop && <button type="button" className="send" aria-label={t`停止执行`} title={t`停止执行`} disabled={stop.settling} onClick={stop.onStop}><Icon name="stop" /></button>}
      {(!stop || written) && (
        <button type="button" className="send morph" aria-label={sendLabel} title={away ? t`先放着，连上就发` : phone ? sendLabel : t`回车发送，Shift+回车换行`} disabled={shut || blocked || !files.ready || !written} onClick={submit}>
          <span className="sg"><Icon name="up" /><Icon name="play" className="" /></span>
        </button>
      )}
    </>
  );
  const [tall, setTall] = useState(false);
  useEffect(() => setTall(false), [id]);

  // 手机上，读消息时只占一行。完全放开、询问、只读和实际权限变化始终可见。
  const [focused, setFocused] = useState(false);
  const expanded = phone && (focused || !!text.trim() || !!quote || files.items.length > 0);
  // 原生占位和读屏保留送达条件及对话名称。只有手机空框收起时，才显示短提示。
  const hint = over ? t`松开就加进来，单个不超过 32 MB` : typeof placeholder === "string" ? placeholder : placeholder.full;
  const compactHint = phone && !expanded && !over && !text && typeof placeholder !== "string" ? placeholder.compact : undefined;
  useKeyboard(editor, phone, focused);
  // 键盘已打开时，运行转为等待批准也可能让占位多出一行。
  const height = useTall(editor, text || (expanded ? hint : ""), expanded);

  /** 手机上选过的，写成一片一片，点叉就恢复。 */
  const chosen: (readonly [string, string, Choose?])[] = !phone ? [] : [
    ...(filed || choice.cwd ? [["proj", t`项目 ${project}`, unfile] as const] : []),
    ...(choice.inCopy ? [["copy", t`在副本里改`, { inCopy: false }] as const] : []),
    ...(into || choice.direct ? [["dest", dest, { into: undefined, direct: false }] as const] : home?.only && !quote ? [["dest", dest] as const] : []),
    ...(urgent && choice.urgent ? [["urgent", t`插话`, { urgent: false }] as const] : []),
    ...(override.harness ? [["exec", harnessDisplayName(override.harness), { harness: "", model: "", effort: "" }] as const] : []),
    ...(override.node ? [["dev", override.node, { node: "", confirmedHost: false, ...(choice.cwdNode && { cwd: undefined, cwdNode: undefined }) }] as const] : []),
    ...(choice.tier ? [["tier", activeTier?.name ?? "", { tier: "" }] as const] : []),
    ...(override.model ? [["model", override.model, { model: "" }] as const] : []),
    ...(override.effort ? [["effort", effortShort(override.effort), { effort: "" }] as const] : []),
  ];
  const holding = files.items.some((it) => it.error) ? t`没传上的附件不会悄悄丢掉，移除它才能发送。` : files.items.some((it) => it.uploading) ? t`附件传完就能发送。` : "";

  return (
    <div className="dock companion-composer-dock">
      <div className="dock-in">
        {above}
        {defaults.receipt}
        {defaults.dialog(nodes)}
        {changedDefault && primary && session && <div className="hm-note break-words" data-default-changed>
          {t`默认模型已改为 ${primary.model || harnessDisplayName(primary.harness)}。这条仍用 ${session.Model || harnessDisplayName(session.Harness)}。切换会新开执行器会话，带上摘要。`}{" "}
          <button type="button" className="font-medium underline" onClick={() => {
            const here = supports.find(n => n.ID === session.NodeID);
            if (here) switchHere(here.Name);
            else showDefaultHosts(true);
          }}>{t`这条也切换`}</button>
          {choosingDefaultHost && <div className="flex flex-wrap gap-3 py-2">
            {supports.length ? t`请先选择支持默认模型的设备` : t`暂时没有支持默认模型的在线设备`}
            {supports.map(n => <button type="button" key={n.ID} className="underline" onClick={() => switchHere(n.Name)}>{n.Name}</button>)}
            <button type="button" className="underline" onClick={() => showDefaultHosts(false)}>{t`取消`}</button>
          </div>}
        </div>}
        {choice.useDefault && <button type="button" className="hm-note underline" onClick={() => choose(EMPTY_OVERRIDE)}>{t`取消这次切换`}</button>}
        <div className="hm-extra">
          {blocked && <p role="alert" data-unavailable-choice className="hm-note hm-warn">
            {noChoice ? t`这一档的候选都已移除，请换一档或手选执行器和模型。` : t`当前执行器或模型不可用，请换一个或到设置里恢复。`}
          </p>}
          {refused && <HostChoices conflict={refused} disabled={shut || !files.ready || !written} cancel={() => {
            drop(c.lost.box!.number);
            choose({ ...EMPTY_OVERRIDE, tier: "", cwd: undefined, cwdNode: undefined, confirmedHost: false });
          }} pick={(next, browse) => {
            choose({ ...next, useDefault: choice.useDefault });
            if (!browse) return onSend();
            drop(c.lost.box!.number);
            anchor.current = editor.current;
            go("proj");
          }} />}
          {!refused && !blocked && willHandoff && <div className="hm-note" data-will-move>
            <div>{t`当前 ${before}`}</div>
            <div>{t`下次`} {harnessDisplayName(effectiveHarness)} · {nextHost} · {dir} · {model}{effectiveEffort && " · " + effortShort(effectiveEffort)}</div>
            {needsHost ? t`这台设备无法使用所选执行器，发送时需先选设备。` : t`配置已变更，切换会话时带上摘要。`}
          </div>}
          {offer && !c.available.blocked({ harness: offer.harness }) && offer.harness !== runs.harness && <Offered offer={offer} onDrop={onOfferDone} onTake={() => {
            choose({ harness: offer.harness, model: "", effort: "" });
            setText((typed) => typed || offer.said);
            onOfferDone();
          }} />}
          {quote && (
            <div className="companion-quote-bar" data-quoting>
              <span className="companion-quote-bar-accent" />
              <span className="companion-quote-bar-copy"><b>{t`引用${quote.who}`}</b><span className="ell">{quote.text}</span></span>
              <button type="button" className="ibtn sm" aria-label={t`去掉引用`} onClick={() => choose({ quote: undefined })}><Icon name="x" className="xs" /></button>
            </div>
          )}
          {files.items.length + chosen.length + mention.there.length > 0 && (
            <div className="hm-files is-draft" data-pending-attachments={files.items.length ? "" : undefined}>
              {files.items.map((it) => {
                const picture = it.previewUrl ?? (it.assetId && it.file.type.startsWith("image/") && it.file.type !== "image/svg+xml" ? api.assetInlineUrl(it.assetId) : "");
                return (
                  <span key={it.localId} className={"hm-file" + (it.error ? " is-bad" : "")}>
                    {it.uploading ? <Spin /> : picture ? <img src={picture} alt={it.file.name} /> : <Icon name={it.file.type.startsWith("image/") ? "image" : "file"} className="xs" />}
                    <span className="ell" title={it.file.name}>{it.file.name}</span>
                    <span className="hm-sub">{it.error ?? (it.uploading ? t`上传中…` : formatBytes(it.file.size))}</span>
                    <button type="button" aria-label={t`移除 ${it.file.name}`} onClick={() => files.remove([it])}><Icon name="x" className="xs" /></button>
                  </span>
                );
              })}
              {mention.there.map((m) => (
                <span key={m.name} className="hm-file" data-mentioned={m.kind}>
                  <Icon name={mentionIcon[m.kind]} className="xs" />
                  <span className="ell" title={m.name.slice(1)}>{m.name.slice(1)}</span>
                  <button type="button" aria-label={t`去掉 ${m.name}`} onClick={() => mention.remove(m)}><Icon name="x" className="xs" /></button>
                </span>
              ))}
              {chosen.map(([key, name, back]) => (
                <span key={key} className="hm-file" data-chosen={key}><span className="ell">{name}</span>{back && <button type="button" aria-label={t`${name}，恢复原样`} onClick={() => choose(back)}><Icon name="x" className="xs" /></button>}</span>
              ))}
              {holding && <p role="status" className="hm-sub">{holding}</p>}
            </div>
          )}
        </div>
        <div className={"composer" + (phone ? " companion-composer" : "") + (over ? " is-drag" : "") + (tall ? " is-tall" : "")} data-compact={phone ? "auto" : "off"} data-expanded={expanded || undefined} data-perm={perm} data-has={!!text.trim()} data-bypass={perm === "full" || undefined} style={{ position: "relative" }}>
          {phone && <span className="composer-surface" aria-hidden="true" />}
          {mention.at && <MentionList of={mention} />}
          {command && (
            <div role="listbox" aria-label={t`命令`} className="pop hm-menu wide" data-side="top" data-align="start" data-command-list style={{ position: "absolute", left: 0, bottom: "calc(100% + 8px)", zIndex: 5 }} onMouseDown={(e) => e.preventDefault()}>
              <button type="button" role="option" aria-selected tabIndex={-1} className="mi opt" onClick={complete}>
                <span className="mi-icon-slot"><Icon name="branch" /></span>
                <span className="ot"><b className="ell">/side</b><small className="ell">{t`带着前面的内容另外问一句，不打断这条`}</small></span>
              </button>
            </div>
          )}
          <div className="composer-editor-wrap">
            <textarea ref={editor} rows={1} className="composer-editor" style={{ height }} value={text} disabled={shut}
              placeholder={hint} aria-label={typeof placeholder === "string" ? undefined : hint}
              spellCheck={false} enterKeyHint={phone ? "enter" : "send"} data-empty={!text.trim()}
              aria-keyshortcuts={restore ? "ArrowUp" : undefined}
              aria-autocomplete="list" aria-controls={mention.at ? MENTION_LIST : undefined} aria-activedescendant={mention.at && mention.found.length ? mentionRow(mention.now) : undefined}
              onCompositionEnd={mention.onCompositionEnd} onSelect={mention.onSelect}
              onChange={(e) => { setText(e.target.value); mention.onChange(e); }} onPaste={files.onPaste} onKeyDown={sendKeys} onFocus={() => setFocused(true)} onBlur={() => { mention.close(); window.setTimeout(() => setFocused(document.activeElement === editor.current), 90); }} />
            {compactHint && <span data-rest-hint="" aria-hidden="true">{compactHint}</span>}
            {talk && !phone && <button type="button" className="ibtn sm hm-tall" aria-label={tall ? t`收起输入框高度` : t`展开输入框高度`} title={tall ? t`收起输入框高度` : t`展开输入框高度`} onClick={() => setTall(!tall)}><Icon name={tall ? "down" : "up"} className="xs" /></button>}
          </div>
          <div className="cbar" data-mobile={phone || undefined}>
            <div className="l">
              <input ref={picker} type="file" multiple hidden onChange={(e) => {
                if (e.target.files) files.add(e.target.files);
                e.target.value = "";
              }} />
              {phone
                ? <button type="button" className="chip icon" data-composer-add="" aria-haspopup="menu" aria-expanded={menu.open && menu.kind === "opts"} aria-label={t`附件、引用和其他选项`} title={t`附件、引用和其他选项`} onClick={press("opts")}><Icon name="plus" /></button>
                : (
                  <>
                    <button type="button" className="chip icon" aria-label={t`添加附件`} title={t`添加附件（支持拖拽与粘贴截图）`} disabled={shut} onClick={() => picker.current?.click()}><Icon name="plus" /></button>
                    <button type="button" className="chip icon mention-toggle" aria-haspopup="menu" aria-expanded={menu.open && menu.kind === "cite"} aria-label={t`引用`} title={t`引用一条回答`} onClick={press("cite")}><Icon name="at" /></button>
                    {permChip}
                    {chip("proj", <Icon name="folder" />, t`项目`, project, { title: filed ? [t`新对话归到「${filed.name}」`, cwd].filter(Boolean).join(" · ") : inCopy ? t`工作区是 ${cwd} 的副本` : cwd || (talk?.workDir ? t`当前工作目录: ${talk.workDir}` : t`选它在哪个目录里做`), "data-workdir-trigger": "" })}
                    {home && chip("dest", <Icon name="branch" />, t`归到哪件`, dest, { "data-auto-route-toggle": "" })}
                    {urgent && <button type="button" className="chip icon" data-cut-in aria-label={t`插话`} aria-pressed={!!choice.urgent} title={urgentTitle} onClick={() => choose({ urgent: !choice.urgent })}><Icon name="bolt" /></button>}
                  </>
                )}
            </div>
            <div className="r">
              {phone ? permChip : (
                <>
                  {chip("exec", <span className="amark">{override.harness || now ? <Logo of={effectiveHarness} /> : <Icon name="sparkles" />}</span>, t`执行器`, doer, { cls: "prof", "data-model-node-trigger": "", "data-plain": doer === t`自动` || undefined, title: t`设备：${effectiveNode} · 执行器：${harnessDisplayName(effectiveHarness)}` })}
                  <button type="button" className="chip model" aria-haspopup="dialog" aria-expanded={menu.open && (menu.kind === "tier" || menu.kind === "model")} data-tier-trigger onClick={press("model")}
                    aria-label={now ? t`模型 ${effectiveModel || defaultModel}，思考 ${effortShort(effectiveEffort)}` : t`档位：${activeTier?.name ?? ""}，模型 ${effectiveModel || defaultModel}，思考 ${effortShort(effectiveEffort)}`} title={t`档位、模型和思考强度`}>
                    <span className="mn">{model}</span>
                    {effectiveEffort && <span className="ef" data-tier={shade(effectiveEffort)}><span className="ef-dot" /><span className="ef-txt">{effortShort(effectiveEffort)}</span></span>}
                    <Icon name="down" className="xs" />
                  </button>
                </>
              )}
              {send}
            </div>
          </div>
        </div>
        {wrong && !refused && <p role="alert" className="hm-note hm-bad">{wrong}</p>}
      </div>
      {sheet()}
    </div>
  );

  /** 一次只开一张，下一层换成另一张。 */
  function sheet() {
    const { kind, open } = menu;
    const frame = { open, onClose: close, anchor };
    const pointItem = <Item icon="at" name={t`点名会话、项目或设备`} sub={t`直接打 @ 也行，打 # 只找会话`} disabled={shut} onPick={() => { close(); mention.begin(); }} />;
    // 点开的对话里没有「自动」可以选回去，要一个能都放开的。
    const again = session && (isOverridden || !!choice.tier) && <><Line /><Item icon="undo" name={t`重置`} sub={t`接着用这条对话现在的`} onPick={() => pick({ tier: "", ...EMPTY_OVERRIDE })} /></>;
    if (kind === "perm" && mode)
      return (
        <Menu key={kind} {...frame} title={t`权限`} wide>
          <div data-perm-popover>
            {c.mode === "plan" && <Note><span data-perm-plan>{t`这条对话现在只读，不改文件。选一档之后才会动手。`}</span></Note>}
            {runs.limits.map((why) => <Note key={why}><span className="hm-warn">{why}</span></Note>)}
            {permissionTiers.map((tier) => {
              const does = tierNote(matrix, tier.id);
              const restriction = tier.id === "auto" && runs.autoLimit;
              return <Item key={tier.id} data-perm-option={tier.id} icon={tones[tier.id][2] as IconName} name={tier.name} on={tier.id === mode} tone={tier.id === "bypass" ? "danger" : undefined}
                sub={<span className={restriction || does?.degraded ? "hm-warn" : undefined}>{restriction || does?.note || tier.text}</span>} onPick={() => (tier.id === "bypass" && mode !== "bypass" ? go("full") : takeMode(tier.id))} />;
            })}
            <Note foot>{permission.scope}{runs.harness && ` · ${matrix?.label || harnessDisplayName(runs.harness)}`}</Note>
          </div>
        </Menu>
      );
    if (kind === "full" && mode)
      return (
        <Menu key={kind} {...frame} title={t`完全放开`} wide>
          <div data-bypass-banner>
            <Note>{home
              ? t`新开或手动选中的对话会记住这一档，自动归到旧对话时只管这一句。改文件、跑命令、联网都不再问你，也不再检查。它能动整台设备，不只是当前目录。托管项目不会自动检查和交付，可以在对话里让它检查并提交。`
              : t`这条对话改文件、跑命令、联网都不再问你，也不再检查，直到你换回来。它能动整台设备，不只是当前目录。托管项目不会自动检查和交付，可以在对话里让它检查并提交。`}</Note>
            <Item icon="bolt" tone="danger" name={t`这条对话完全放开`} onPick={() => takeMode("bypass")} />
            <Item icon={tones[mode][2]} data-first name={t`还是用${tierName(mode)}`} onPick={close} />
          </div>
        </Menu>
      );
    if (kind === "proj")
      return <Project key={kind} frame={frame} cwd={mapping ? "" : cwd} device={c.device || ""} settled={!!session}
        workDir={cwd || moving || choice.cwd !== undefined ? "" : talk?.workDir} copied={inCopy} inCopy={!!choice.inCopy}
        filed={filed?.name} onUnfile={() => pick(unfile)} onCopy={(inCopy) => choose({ inCopy })}
        onPick={(dir, on) => pick(session ? {
          cwd: dir === cwd && choice.cwd === undefined && !moving ? undefined : dir,
          cwdNode: dir ? c.device : undefined, inCopy: false,
        } : {
          cwd: dir,
          // 目录带着它的设备，去掉目录时一起去掉。
          ...(on ? { node: on, cwdNode: on } : !dir && override.node === choice.cwdNode && { node: "", cwdNode: "" }),
        })} />;
    if (kind === "dest" && home)
      return (
        <Menu key={kind} {...frame} title={t`归到哪件`}>
          {home.desk && !home.only ? <Item icon="sparkles" name={t`交给总台`} sub={home.judges ? t`认准的续话直达原对话，其他交给总台` : t`由它答，或者派出去再跟到底`} on={!into && !choice.direct && !quote} onPick={() => pick({ into: undefined, direct: false, quote: undefined })} />
            : home.judges ? <Item icon="sparkles" name={t`自动归类`} sub={t`接着哪件，还是新开，由 Alex 判断`} on={!into && !choice.direct && !quote} onPick={() => pick({ into: undefined, direct: false, quote: undefined })} />
            : home.goesOn && <Item icon="sparkles" name={t`接着《${home.goesOn.title}》`} sub={home.only ? t`你在这件事里最后说的是这条` : t`你一天内最后说的是这条`} on={!into && !choice.direct && !quote} onPick={() => pick({ into: undefined, direct: false, quote: undefined })} />}
          {quote && <Item icon="reply" name={t`接着《${quote.thread.title}》`} sub={t`引用的那句在这条里`} on={!into && !choice.direct} onPick={() => pick({ into: undefined, direct: false })} />}
          <Item icon="plus" name={t`新开一件`} on={!into && (!!choice.direct || (!home.desk && !home.judges && !home.goesOn && !quote))} onPick={() => pick({ into: undefined, direct: true })} />
          {home.recent.length > 0 && <Line />}
          {home.recent.map((r) => <Item key={r.id} icon={faceOf(r.id)} name={t`接着《${r.title}》`} on={choice.into?.id === r.id} onPick={() => pick({ into: { id: r.id, title: r.title }, direct: false })} />)}
        </Menu>
      );
    if (kind === "exec")
      return (
        <Menu key={kind} {...frame} title={t`谁来做`}>
          {now && <Note>{t`换了以后，前面的要点和附件会带过去`}</Note>}
          <div role="group" aria-label={t`谁来做`}>
            {!now && <Item icon="sparkles" name={t`自动`} sub={t`按档位里排好的顺序`} on={!override.harness} onPick={() => pick({ harness: "", model: "", effort: "" })} />}
            {harnesses.map((h) => <Item key={h} icon={<Logo of={h} />} name={harnessDisplayName(h)} on={(override.harness || now?.harness) === h} onPick={() => pick({ harness: unless(h, now?.harness), model: "", effort: "" })} />)}
          </div>
          <Head>{t`在哪台设备上`}</Head>
          <div role="group" aria-label={t`在哪台设备上`}>
            {!now?.node && <Item icon="sparkles" name={t`自动`} on={!override.node} onPick={() => pick({ node: "" })} />}
            {now?.node && !onlineNodes.some((n) => n.Name === now.node) && <Item icon="monitor" name={now.node} on={!override.node} onPick={() => pick({ node: "" })} />}
            {onlineNodes.map((n) => <Item key={n.ID} icon="monitor" name={n.Name} on={(override.node || now?.node) === n.Name} onPick={() => pick({ node: n.Name, confirmedHost: false, ...(choice.cwdNode && choice.cwdNode !== n.Name && { cwd: undefined, cwdNode: undefined }) })} />)}
          </div>
          {again}
        </Menu>
      );
    if (kind === "tier")
      return (
        <Menu key={kind} {...frame} title={t`档位`}>
          <div role="group" aria-label={t`档位`}>
            {usable.filter((tier) => tier.candidates.length > 0).map((tier) => <Item key={tier.id} icon="target" name={tier.is_default ? t`${tier.name} · 默认` : tier.name} sub={tier.description} on={!now && tier.id === activeTier?.id} onPick={() => pick({ tier: tier.id, harness: "", node: override.node || now?.node, model: "", effort: "" })} />)}
          </div>
          {again}
        </Menu>
      );
    if (kind === "model")
      return (
        <Model key={kind} frame={frame} blocked={cannotPick} noDefault={noDefault} models={(catalog?.models ?? []).map(m => override.node || now?.node || nodes.length < 2 ? m : {
          ...m, description: [supportText(nodes, { harness: effectiveHarness, model: m.id }), m.description].filter(Boolean).join(" · "),
        })} refused={runner?.Capabilities?.refused_models ?? []} usual={defaultModel} value={!now ? override.model : effectiveModel === "default" ? "" : effectiveModel}
          source={[harnessDisplayName(effectiveHarness), override.node || now?.node].filter(Boolean).join(" · ")}
          efforts={efforts} effort={now ? effectiveEffort : override.effort} onEffort={(to) => choose({ effort: to ? unless(to, usually("effort")) : now ? unless("default", usually("effort")) : "" })}
          onPick={(to) => {
            const id = now ? unless(to || "default", usually("model")) : to;
            // A catalog ID belongs to its executor. A later fallback must not
            // take this model with it. Choosing a tier clears the whole pair.
            pick({
              model: id && id !== "default" ? { id, harness: effectiveHarness } : id,
              effort: effortsForSelection(catalog, to).includes(override.effort) ? override.effort : "",
            });
          }}>
          {main && <Item icon="sparkles" name={t`更换默认模型`} value={primary?.model} onPick={() => { close(); defaults.edit(main); }} />}
          {!phone && <Item icon="target" name={t`档位`} value={activeTier?.name} onPick={() => go("tier")} />}
          {again}
        </Model>
      );
    if (kind === "cite")
      return (
        <Menu key={kind} {...frame} title={t`引用`} wide>
          {pointItem}
          <Line />
          {citable.map(({ at, ...it }) => <Item key={it.id} icon={faceOf(it.thread.id)} name={it.text} sub={`${it.who} · ${ago(at)}`} onPick={() => pick({ quote: it })} />)}
          {!citable.length && <Note>{t`还没有能引用的`}</Note>}
        </Menu>
      );
    return (
      <Menu key={kind} {...frame} title={t`附件、引用和其他选项`} bare>
        <Item icon="file" name={t`添加附件`} onPick={() => {
          close();
          picker.current?.click();
        }} />
        {pointItem}
        <Item icon="reply" name={t`引用一条回答`} onPick={() => go("cite")} />
        <Line />
        <Item icon="folder" name={t`项目`} value={project} onPick={() => go("proj")} />
        {home && <Item icon="branch" name={t`归到哪件`} value={dest} onPick={() => go("dest")} />}
        {urgent && <Item icon="bolt" name={t`插话`} sub={urgentTitle} on={!!choice.urgent} onPick={() => pick({ urgent: !choice.urgent })} />}
        <Item icon="monitor" name={t`执行器和设备`} value={doer} onPick={() => go("exec")} />
        <Item icon="target" name={t`档位`} value={activeTier?.name} onPick={() => go("tier")} />
        <Item icon="suites" name={t`模型和思考强度`} value={[now ? model : override.model || t`默认`, override.effort && effortShort(override.effort)].filter(Boolean).join(" · ")} onPick={() => go("model")} />
        <Item icon={permIcon} name={t`权限`} disabled={!mode} value={mode ? nameInEffect(mode, actual) : t`加载中…`} onPick={() => go("perm")} />
      </Menu>
    );
  }
}

type Frame = Pick<Parameters<typeof Menu>[0], "open" | "onClose" | "anchor">;

/** 能搜，也能直接写。回车就用写着的。 */
function Seek({ value, onChange, label, placeholder, onEnter }: { value: string; onChange: (v: string) => void; label: string; placeholder: string; onEnter: () => void }) {
  return (
    <div className="input-wrap hm-seek">
      <Icon name="search" className="xs" />
      <input value={value} aria-label={label} placeholder={placeholder} onChange={(e) => onChange(e.target.value)} onKeyDown={(e) => {
        if (e.key !== "Enter" || e.nativeEvent.isComposing) return;
        e.preventDefault();
        onEnter();
      }} />
      {value && <button type="button" className="ibtn sm" aria-label={t`清除搜索`} onClick={() => onChange("")}><Icon name="x" className="xs" /></button>}
    </div>
  );
}

/** 在哪个目录里做。能选用过的和已知的仓库，也能写一个。 */
function Project({ frame, cwd, device, settled, workDir, copied, inCopy, filed, onUnfile, onCopy, onPick }: {
  frame: Frame;
  cwd: string;
  device: string;
  /** 已经在一台设备上做着的，只列那台上的。 */
  settled: boolean;
  /** 没绑目录的对话，文件放在哪。 */
  workDir?: string;
  /** 这条对话正改在它的副本里。 */
  copied: boolean;
  inCopy: boolean;
  /** 新开的这条会列在哪个项目下面。 */
  filed?: string;
  onUnfile: () => void;
  onCopy: (on: boolean) => void;
  onPick: (dir: string, device?: string) => void;
}) {
  const [typed, setTyped] = useState(cwd);
  const { dirs, found, isPicked, several } = useDirs({ open: frame.open, cwd, path: cwd, settled, nodeName: device, typed });
  const groups = [["used", t`最近用过`, 5], ["known", t`已知仓库`, 40]] as const;
  return (
    <Menu {...frame} title={t`项目`} role="dialog" wide>
      <div data-workdir-popover>
        <Note>{workDir ? <span data-work-dir>{t`这条对话的文件放在：`}<span className="hm-path">{workDir}</span></span> : t`不绑定也可直接对话、查状态或做摘要。`}</Note>
        {filed && <><Item icon="folder" name={t`新对话归到「${filed}」`} sub={t`点一下就不归`} on onPick={onUnfile} /><Line /></>}
        <Seek value={typed} onChange={setTyped} label={t`自定义 Workdir 路径`} placeholder={t`输入绝对或 ~/ 路径，回车确认…`} onEnter={() => onPick(typed.trim())} />
        <Item icon="x" name={t`不绑定目录`} on={!cwd} onPick={() => onPick("")} />
        {cwd && !dirs.some(isPicked) && <Item icon="folder" name={lastOf(cwd)} sub={cwd} on onPick={frame.onClose} />}
        {groups.map(([from, name, most]) => {
          const list = found.filter((d) => d.from === from).slice(0, most);
          return list.length > 0 && (
            <div key={from} role="radiogroup" aria-label={name}>
              <Head>{name}</Head>
              {list.map((d) => <Item key={d.device + d.dir} icon="folder" name={lastOf(d.dir)} title={d.dir} sub={several && d.device ? `${d.device} · ${d.dir}` : d.dir} on={isPicked(d)} onPick={() => onPick(d.dir, d.device)} />)}
            </div>
          );
        })}
        <Line />
        <Item icon="copy" role="checkbox" disabled={copied} name={copied ? t`这条对话在副本里工作，结束使用副本后才回到原目录` : t`在副本里改，原目录保持不变`} on={inCopy || copied} onPick={() => onCopy(!inCopy)} />
      </div>
    </Menu>
  );
}

/** 一个执行器的模型和它支持的思考强度：能搜，能填目录里没有的。上次被账号拒绝的排在最后，照样能再选。成本和速度没有设备报过，不写。 */
function Model({ frame, models, refused, usual, value, onPick, blocked, noDefault, source, efforts, effort, onEffort, children }: {
  frame: Frame;
  models: ModelOption[];
  refused: string[];
  usual: string;
  value: string;
  onPick: (model: string) => void;
  blocked: (id: string) => boolean;
  noDefault: boolean;
  /** 这份清单是谁的。 */
  source: string;
  efforts: string[];
  effort: string;
  onEffort: (effort: string) => void;
  children?: ReactNode;
}) {
  const phone = usePhone();
  const [search, setSearch] = useState("");
  const typed = search.trim();
  const chosen = value && listedAs(models, value)?.id || value;
  const shown = models.filter((m) => [m.id, m.label, ...(m.names ?? [])].join(" ").toLowerCase().includes(typed.toLowerCase())).sort((a, b) => Number(refused.includes(a.id)) - Number(refused.includes(b.id)));
  const own = [value, typed].filter((id, i, all) => id && !blocked(id) && all.indexOf(id) === i && !models.some((m) => m.id === id || m.names?.includes(id)) && (id !== value || chosen === value));
  const row = (id: string, name: string, description?: string): PickerModel => (refused.includes(id) ? { id, name, description: t`上次用不了`, warn: true } : { id, name, description });
  const rows = [
    ...(noDefault ? [] : [row("", t`默认 (${usual})`, t`由档位里排好的顺序决定`)]),
    ...own.map((id) => row(id, value === id ? id : t`使用自定义: ${id}`)),
    ...shown.map((m) => row(m.id, m.id, [m.is_default && t`默认`, m.description].filter(Boolean).join(" · "))),
  ];
  const wrong = !!typed && blocked(typed);
  return (
    <Menu {...frame} title={t`模型和思考强度`} role="dialog" wide>
      <ModelPicker models={rows} value={chosen} onPick={onPick} search={search} onSearch={setSearch}
        suggested={wrong ? undefined : !typed ? chosen : shown.length === 1 ? shown[0]!.id : typed}
        notice={wrong ? t`这个模型已移除，请换一个或到设置里恢复。` : undefined}
        efforts={["", ...efforts].map((id) => ({ id, label: effortShort(id) }))} effort={effort} onEffort={onEffort}
        source={source} typeFirst={!phone}>
        {children}
      </ModelPicker>
    </Menu>
  );
}

/** 话里像是点了另一个执行器的名，但没把握：没有换，换不换由本人点。 */
function Offered({ offer, onTake, onDrop }: { offer: Offer; onTake: () => void; onDrop: () => void }) {
  const name = harnessDisplayName(offer.harness);
  return (
    <div data-offered-executor className="companion-quote-bar">
      <span className="companion-quote-bar-copy"><span>{t`刚才那句没有换执行器。是想让 ${name} 来做吗？`}</span></span>
      <Button size="xs" onClick={onTake}>{t`改用 ${name}`}</Button>
      <button type="button" className="ibtn sm" aria-label={t`不用换`} title={t`不用换`} onClick={onDrop}><Icon name="x" className="xs" /></button>
    </div>
  );
}

function ago(at: string) {
  const min = Math.floor((Date.now() - Date.parse(at)) / 60_000);
  return min < 1 ? t`刚刚` : min < 60 ? t`${min} 分钟前` : min < 1440 ? t`${Math.floor(min / 60)} 小时前` : t`${Math.floor(min / 1440)} 天前`;
}

/** 写几行就长几行，到头了在里面滚，上限由样式定。量的时候外面那一层先定住，不让上面的对话跟着动。 */
function useTall(editor: { current: HTMLTextAreaElement | null }, text: string, expanded: boolean) {
  const [tall, setTall] = useState<number>();
  useLayoutEffect(() => {
    const el = editor.current!, wrap = el.parentElement!;
    const measure = () => {
      wrap.style.height = `${wrap.offsetHeight}px`;
      const was = el.style.height;
      el.style.height = "0px";
      const height = el.scrollHeight;
      el.style.height = was;
      wrap.style.height = "";
      setTall(height);
    };
    measure();
    let width = el.clientWidth;
    const seen = new ResizeObserver(() => {
      if (el.clientWidth === width) return;
      width = el.clientWidth;
      measure();
    });
    seen.observe(el);
    return () => seen.disconnect();
  }, [editor, text, expanded]);
  return tall;
}
