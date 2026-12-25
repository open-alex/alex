import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { ArrowUp, Maximize2, Minimize2, Monitor, Plus, Square } from "lucide-react";
import { useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { api, type PermissionMode, type SessionInfo, type TierInEffect } from "@/api/client";
import { TextArea } from "@/components/affect/text-area-clean";
import { Tooltip } from "@/components/affect/tooltip-clean";
import { PendingAttachmentChips } from "@/components/chat/MediaAttachments";
import { ModelNodePopover } from "@/components/chat/ModelNodePopover";
import { OfferedExecutor } from "@/components/chat/OfferedExecutor";
import { BypassRiskBanner, PermissionModePicker } from "@/components/chat/PermissionModePicker";
import { WorkdirPicker } from "@/components/chat/WorkdirPicker";
import { tiersIn, whoRuns } from "@/components/models/modelUtils";
import { notSent, Unheard } from "@/components/Unheard";
import { useAttachments } from "@/lib/attachments";
import { runsOn, tierOf, useChoice, type Offer } from "@/lib/choice";
import { SendHint, sendOnEnter, useSent, useTextDraft, type Sent } from "@/lib/composer";

interface Props {
  /** 哪个输入框：写的字、附件、选好的项和没送到的话都按它存，见 lib/composer.tsx。 */
  id: string;
  /** 不带参数就是框里的那句，带着就是没送到、要再发一次的那句。 */
  onSend: (again?: Sent) => void;
  sendLabel?: string;
  placeholder: string;
  /** 现在说不了：在终端里，或者对话没读到。 */
  shut?: boolean;
  /** 没送到的现在也不能再发。 */
  stuck?: boolean;
  permission: {
    /** 不另选就是这一档。 */
    usual?: PermissionMode;
    /** 刚发出去的那句选的，对话还没换过来。 */
    sent?: PermissionMode | null;
    actual?: TierInEffect | null;
    /** 选回原来那档就等于没选。首页的话可能接到别的对话里去，那里原来是哪档不知道，所以选了就算。 */
    same?: boolean;
    /** 只管接下来这一句。 */
    once?: boolean;
    scope: string;
  };
  /** 接着的那条对话正用着的，没有就按档位挑。 */
  session?: SessionInfo | null;
  sessionNode?: string;
  /** 没绑目录的对话，设备把它的文件放在哪。 */
  workDir?: string;
  inCopy?: boolean;
  offer?: Offer | null;
  onOfferDone?: () => void;
  stop?: { settling: boolean; onStop: () => void };
  /** 框上面、没送到的话前面。 */
  above?: ReactNode;
  /** 停止和发送的左边。 */
  gauge?: (onOpenChange: (open: boolean) => void) => ReactNode;
  /** 框里最下面的一句。 */
  note?: ReactNode;
  problem?: string | null;
  /** 框下面那行的右边。 */
  foot?: ReactNode;
  inputRef?: RefObject<HTMLTextAreaElement | null>;
}

const round = "inline-flex size-[30px] shrink-0 items-center justify-center rounded-full bg-[var(--primary)] text-[var(--on-primary)] transition-transform hover:opacity-90 active:scale-95 disabled:opacity-35";

/** 一个输入框里写着什么、选着什么，照现在的选法会交给谁。样子由各页自己画。 */
export function useComposer({ id, permission, session, sessionNode, problem }: Pick<Props, "id" | "permission" | "session" | "sessionNode" | "problem">) {
  const [text, setText] = useTextDraft(id);
  const files = useAttachments(id);
  const { choice, choose, override } = useChoice(id);
  const lost = useSent(id);

  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data ?? [];
  const tiers = useQuery({ queryKey: ["tiers"], queryFn: api.tiers }).data?.tiers ?? [];
  const tierId = tierOf(choice, tiers);

  const picked = choice.permission ?? permission.sent;
  const mode = picked ?? permission.usual;
  const actual = picked ? null : permission.actual;
  // Where the owner wants to be asked, Antigravity hands over to somebody who does.
  const stays = !choice.tier && !(mode === "default" && session?.Harness === "agy") && session;
  const now = session && !choice.tier ? runsOn(session, nodes) : undefined;
  const usable = tiersIn(mode, tiers);
  const runs = whoRuns(nodes, usable, tierId, {
    harness: override.harness || (stays && stays.Harness) || "",
    node: override.node || (stays && stays.NodeID) || "",
  });
  const willHandoff = !!session && (!!choice.tier || (["node", "harness", "model", "effort"] as const).some((k) => override[k] && override[k] !== (now?.[k] || "default")));

  const cwd = choice.cwd ?? session?.CWD ?? "";
  const device = sessionNode || override.node;
  const written = text.trim().length > 0 || files.assetIds.length > 0;
  const wrong = problem ?? (lost.box && notSent(lost.box));
  return { text, setText, files, choice, choose, override, lost, nodes, usable, tierId, picked, mode, actual, stays, now, runs, willHandoff, cwd, device, written, wrong };
}

/** 对话页的输入框，首页的是 home/HomeComposer，两边用的是同一份 useComposer。这句话发去哪儿、怎么发，由页面定。 */
export function Composer({
  id, onSend, sendLabel = t`发送消息`, placeholder, shut = false, stuck = false, permission, session, sessionNode, workDir, inCopy = false,
  offer, onOfferDone, stop, above, gauge, note, problem, foot, inputRef,
}: Props) {
  const { text, setText, files, choice, choose, override, lost, nodes, usable, tierId, picked, mode, actual, stays, now, runs, willHandoff, cwd, device, written, wrong } =
    useComposer({ id, permission, session, sessionNode, problem });
  const [tall, setTall] = useState(false);
  const [warned, setWarned] = useState(false);
  const [popovers, setPopovers] = useState(0);
  const picker = useRef<HTMLInputElement>(null);
  useEffect(() => {
    setTall(false);
    setWarned(false);
  }, [id]);
  const opened = (open: boolean) => setPopovers((n) => Math.max(0, n + (open ? 1 : -1)));

  return (
    <div className="shrink-0 bg-[var(--surface)] px-5 pb-3 pt-1.5 max-md:border-t max-md:border-[var(--hairline)] max-md:px-3 max-md:pb-2.5">
      <div className="mx-auto flex max-w-[740px] flex-col gap-1.5">
        {/* Where it is the tier from before, it has been said when that was chosen. */}
        {picked === "bypass" && permission.usual !== "bypass" && !warned && popovers === 0 && (
          <BypassRiskBanner once={permission.once} onReset={() => choose({ permission: undefined })} onDismiss={() => setWarned(true)} />
        )}
        {above}
        <Unheard lost={lost.others} slowly again={stuck ? undefined : onSend} />
        <div className="alex-composer-card flex flex-col gap-2 rounded-[14px] bg-[var(--card)] px-3 pb-2 pt-2.5" data-bypass={mode === "bypass" ? "true" : undefined}>
          {offer && offer.harness !== runs.harness && (
            <OfferedExecutor
              harness={offer.harness}
              onTake={() => {
                choose({ harness: offer.harness, model: "", effort: "" });
                setText((typed) => typed || offer.said);
                onOfferDone?.();
              }}
              onDrop={() => onOfferDone?.()}
            />
          )}

          {willHandoff && (
            <div className="rounded-md bg-[var(--fill)] px-2.5 py-1 text-[11.5px] text-[var(--ink-2)]">{t`配置已变更，发送后将开启新会话并继承工作状态`}</div>
          )}

          <PendingAttachmentChips items={files.items} onRemove={(it) => files.remove([it])} />

          <div className="flex items-start gap-1.5">
            <div className="min-w-0 flex-1">
              <TextArea
                ref={inputRef}
                value={text}
                onChange={(e) => setText(e.target.value)}
                onPaste={files.onPaste}
                disabled={shut}
                placeholder={placeholder}
                minRows={tall ? 5 : 1}
                maxRows={tall ? 12 : 5}
                onKeyDown={sendOnEnter(() => onSend())}
              />
            </div>
            <Tooltip content={tall ? t`收起输入框高度` : t`展开输入框高度`} side="left">
              <button
                type="button"
                aria-label={tall ? t`收起输入框高度` : t`展开输入框高度`}
                onClick={() => setTall((v) => !v)}
                className="mt-0.5 inline-flex size-6 shrink-0 items-center justify-center rounded-md text-[var(--ink-3)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink)]"
              >
                {tall ? <Minimize2 className="size-3.5" strokeWidth={1.75} /> : <Maximize2 className="size-3.5" strokeWidth={1.75} />}
              </button>
            </Tooltip>
          </div>

          <div className="flex flex-nowrap items-end justify-between gap-2">
            <div className="flex min-w-0 flex-1 flex-wrap items-center gap-0.5">
              <input
                ref={picker}
                type="file"
                multiple
                className="hidden"
                onChange={(e) => {
                  if (e.target.files) files.add(e.target.files);
                  e.target.value = "";
                }}
              />
              <Tooltip content={t`添加附件（支持拖拽与粘贴截图）`} side="top">
                <button
                  type="button"
                  disabled={shut}
                  onClick={() => picker.current?.click()}
                  aria-label={t`添加附件`}
                  className="inline-flex size-7 shrink-0 items-center justify-center rounded-[7px] text-[var(--ink-2)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink)] disabled:opacity-45"
                >
                  <Plus className="size-4" strokeWidth={1.75} />
                </button>
              </Tooltip>
              <ModelNodePopover
                tiers={usable}
                nodes={nodes}
                selectedTierId={tierId}
                onTierChange={(tier) => choose({ tier })}
                override={override}
                onOverrideChange={choose}
                now={stays ? now : undefined}
                onOpenChange={opened}
              />
              <PermissionModePicker
                value={mode}
                actual={actual}
                onChange={(next) => {
                  choose({ permission: permission.same && next === permission.usual ? undefined : next });
                  setWarned(false);
                }}
                runs={runs}
                scope={permission.scope}
                popoverSide="top"
                onOpenChange={opened}
              />
              <SendHint />
            </div>

            <div className="flex shrink-0 items-center gap-1.5">
              {gauge?.(opened)}
              {stop && (
                <button type="button" aria-label={t`停止执行`} disabled={stop.settling} onClick={stop.onStop} className={round}>
                  <Square className="size-3" strokeWidth={1.75} fill="currentColor" />
                </button>
              )}
              {(!stop || written) && (
                <button type="button" aria-label={sendLabel} disabled={shut || !files.ready || !written} onClick={() => onSend()} className={round}>
                  <ArrowUp className="size-4" strokeWidth={1.75} />
                </button>
              )}
            </div>
          </div>

          {note}
          {wrong && <div role="alert" className="text-[12px] text-[var(--danger-fg)]">{wrong}</div>}
        </div>

        <div data-composer-meta className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-1 text-[11px] text-[var(--ink-3)]">
          <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
            {device && (
              <span className="inline-flex items-center gap-1 whitespace-nowrap">
                <Monitor className="size-3 shrink-0" strokeWidth={1.75} />
                <span>{device}</span>
              </span>
            )}
            <WorkdirPicker
              cwd={cwd}
              workDir={cwd === "." ? workDir : ""}
              onCwdChange={(next, on) => choose({
                cwd: next,
                // The directory brings its device along, and takes it away again.
                ...(!session && (on ? { node: on, cwdNode: on } : !next && override.node === choice.cwdNode && { node: "", cwdNode: "" })),
              })}
              writeIntent={!!choice.inCopy}
              onWriteIntentChange={(inCopy) => choose({ inCopy })}
              nodeName={device}
              settled={!!session}
              inCopy={inCopy && choice.cwd === undefined}
              popoverSide="top"
              compact
              onOpenChange={opened}
            />
          </div>
          {foot && <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">{foot}</div>}
        </div>
      </div>
    </div>
  );
}
