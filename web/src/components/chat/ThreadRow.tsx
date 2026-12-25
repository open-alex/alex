import { t } from "@lingui/core/macro";
import { Archive, ArchiveRestore, Check, Copy, MoreHorizontal, Pencil, Plus, Terminal, type LucideIcon } from "lucide-react";
import { memo, useRef, useState } from "react";
import { Link } from "wouter";
import type { ThreadInfo } from "@/api/client";
import { Popover } from "@/components/affect/popover-clean";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import type { Activity } from "./threadActivity";
import { formatRelativeShort } from "./chatUtils";

export interface RowActions {
  select: () => void;
  newChat: () => void;
  detach: (id: string) => void;
  /** null 是不改了。 */
  rename: (id: string, title: string | null) => void;
  startRename: (id: string) => void;
  archive: (id: string, away: boolean) => void;
}

interface Props {
  thread: ThreadInfo;
  activity: Activity;
  active: boolean;
  /** 归档或取回已经点了，还没回来。 */
  leaving: boolean;
  naming: boolean;
  added: number;
  removed: number;
  archived: boolean;
  on: RowActions;
}

export const deviceOf = (th: ThreadInfo) => (th.latest_session?.node_name || th.latest_session?.node_id || "").trim();

const dots = {
  doing: { label: () => t`运行中`, look: "animate-pulse bg-[var(--working)]" },
  waiting_approval: { label: () => t`待审批`, look: "bg-[var(--attention)]" },
  outcome_unknown: { label: () => t`已中断`, look: "bg-[var(--ink-3)]" },
};

export const ThreadRow = memo(
  function ThreadRow({ thread, activity, active, leaving, naming, added, removed, archived, on }: Props) {
    const [menuOpen, setMenuOpen] = useState(false);
    const [copied, setCopied] = useState(false);
    const moreRef = useRef<HTMLButtonElement | null>(null);
    const { title } = activity;
    const { group } = thread;
    const note = [group && (group.name ? t`群「${group.name}」` : t`群里`), group?.by, activity.note].filter(Boolean).join(" · ");
    const device = deviceOf(thread);
    const dot = thread.Status === "running" && !activity.held ? dots.doing : dots[thread.Status as keyof typeof dots];
    const canDetach = !!thread.latest_session?.session_id && ![thread.latest_session.status, thread.Status].includes("detached_external");

    const entry = (Icon: LucideIcon, label: string, run: () => void, stay = false) => (
      <button
        type="button"
        onClick={() => {
          if (!stay) setMenuOpen(false);
          run();
        }}
        className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[var(--ink)] hover:bg-[var(--fill)]"
      >
        <Icon className={`size-3.5 ${stay && copied ? "text-[var(--success-fg)]" : "text-[var(--ink-3)]"}`} strokeWidth={1.75} />
        <span>{label}</span>
      </button>
    );
    const copy = () =>
      void navigator.clipboard?.writeText(thread.ID).then(() => {
        setCopied(true);
        window.setTimeout(() => {
          setCopied(false);
          setMenuOpen(false);
        }, 650);
      });

    const lines = (
      <>
        <div className="flex min-w-0 items-center gap-[7px]">
          <span className="relative flex size-[15px] shrink-0 items-center justify-center">
            <ExecutorLogo executor={thread.latest_session?.harness} size="sm" variant="glyph" />
            {dot && (
              <span
                aria-label={dot.label()}
                className={`absolute -right-[2px] -bottom-[2px] size-[6px] rounded-full ring-[1.5px] ${dot.look} ${active ? "ring-[var(--fill-strong)]" : "ring-[var(--surface-l2)]"}`}
              />
            )}
          </span>
          {naming ? (
            <NameField title={title} done={(next) => on.rename(thread.ID, next)} />
          ) : (
            <span
              className={`min-w-0 flex-1 truncate text-[12.5px] leading-[1.35] pointer-coarse:pr-6 ${active || thread.Unread ? "font-medium text-[var(--ink)]" : "font-[450] text-[var(--ink)]/90"}`}
              title={title}
            >
              {title}
            </span>
          )}
        </div>
        <div className="flex items-center justify-between gap-1.5 pl-[22px] text-[10.5px] tabular-nums text-[var(--ink-3)]">
          <span className="min-w-0 truncate" title={note + " · " + (device || t`默认设备`)}>
            {note}
            {device && " · " + device}
          </span>
          <span className="flex shrink-0 items-center gap-1.5">
            {(added > 0 || removed > 0) && (
              <span className="flex shrink-0 items-center gap-1 font-mono text-[10.5px]">
                <span className="text-[var(--success-fg)]">+{added}</span>
                <span className="text-[var(--danger-fg)]">-{removed}</span>
              </span>
            )}
            {thread.Unread && <span role="img" aria-label={t`有没看过的消息`} title={t`有没看过的消息`} className="size-[7px] shrink-0 rounded-full bg-[var(--primary)]" />}
            <span>{formatRelativeShort(thread.UpdatedAt || thread.CreatedAt)}</span>
          </span>
        </div>
      </>
    );
    const box = "flex min-w-0 flex-1 flex-col gap-[3px] px-2 py-[7px] text-[var(--ink)] no-underline";

    return (
      <div
        data-thread-row
        className={`group relative flex items-center rounded-[8px] transition-[background-color,opacity] ${active ? "bg-[var(--fill-strong)]" : "hover:bg-[var(--fill)]"} ${leaving ? "opacity-40" : ""}`}
      >
        {naming ? (
          <div className={box}>{lines}</div>
        ) : (
          <Link href={`/c/${thread.ID}`} onClick={on.select} className={box}>
            {lines}
          </Link>
        )}

        {!naming && (
          <button
            ref={moreRef}
            type="button"
            aria-label={t`对话操作`}
            aria-haspopup="menu"
            aria-expanded={menuOpen}
            onClick={() => setMenuOpen((v) => !v)}
            className={`absolute top-1.5 right-1 size-6 shrink-0 items-center justify-center rounded-[6px] text-[var(--ink-3)] hover:bg-[var(--fill-strong)] hover:text-[var(--ink)] ${
              menuOpen ? "inline-flex bg-[var(--fill-strong)]" : "hidden bg-[var(--surface-l2)]/90 group-focus-within:inline-flex group-hover:inline-flex pointer-coarse:inline-flex pointer-coarse:bg-transparent"
            }`}
          >
            <MoreHorizontal className="size-3.5" strokeWidth={1.75} />
          </button>
        )}

        {menuOpen && (
          <Popover open onClose={() => setMenuOpen(false)} anchor={moreRef} side="bottom" align="end" width={176}>
            <div className="flex flex-col gap-0.5 p-1.5 text-[12.5px]" data-thread-menu>
              {entry(Pencil, t`改名`, () => on.startRename(thread.ID))}
              {archived
                ? entry(ArchiveRestore, t`取回`, () => on.archive(thread.ID, false))
                : entry(Archive, t`归档`, () => on.archive(thread.ID, true))}
              {entry(Plus, t`新建对话`, on.newChat)}
              {entry(copied ? Check : Copy, copied ? t`已复制 ID` : t`复制对话 ID`, copy, true)}
              {canDetach && entry(Terminal, t`终端接管`, () => on.detach(thread.ID))}
            </div>
          </Popover>
        )}
      </div>
    );
  },
  (a, b) =>
    (Object.keys(b) as (keyof Props)[]).every((k) => a[k] === b[k] || k === "activity") &&
    a.activity.title === b.activity.title && a.activity.note === b.activity.note && a.activity.held === b.activity.held,
);

function NameField({ title, done }: { title: string; done: (title: string | null) => void }) {
  const over = useRef(false);
  const end = (next: string | null) => {
    if (over.current) return;
    over.current = true;
    done(next?.trim() && next.trim() !== title ? next.trim() : null);
  };
  return (
    <input
      autoFocus
      aria-label={t`对话名字`}
      defaultValue={title}
      maxLength={200}
      onFocus={(e) => e.target.select()}
      onBlur={(e) => end(e.target.value)}
      onKeyDown={(e) => {
        if (e.key === "Escape") end(null);
        if (e.key === "Enter" && !e.nativeEvent.isComposing) end(e.currentTarget.value);
      }}
      className="-mx-1 h-[17px] min-w-0 flex-1 rounded-[4px] bg-[var(--card)] px-1 text-[12.5px] leading-[1.35] text-[var(--ink)] outline outline-1 outline-[var(--border-strong)]"
    />
  );
}
