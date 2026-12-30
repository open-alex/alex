import { t } from "@lingui/core/macro";
import { useLayoutEffect, useRef, useState } from "react";
import { Head, Note } from "@/components/look/Menu";
import { Icon } from "@/components/look/Icon";
import type { Found, useMention } from "./useMention";

export const MENTION_LIST = "mention-list";
export const mentionRow = (i: number) => `${MENTION_LIST}-${i}`;
export const mentionIcon = { thread: "chat", project: "folder", device: "monitor" } as const;

const about = (it: Found) =>
  it.kind === "device" ? (it.of.Status === "online" ? t`在线` : t`离线`)
  : it.kind === "project" ? it.of.description
  : [it.of.project?.name, new Date(it.of.UpdatedAt).toLocaleDateString(undefined, { month: "numeric", day: "numeric" })].filter(Boolean).join(" · ");

/** 打 @ 或 # 时挨着输入框浮出来的一列。焦点一直留在输入框里，手机键盘也不收。 */
export function MentionList({ of }: { of: ReturnType<typeof useMention> }) {
  const box = useRef<HTMLDivElement>(null);
  const { at, found, now, looking } = of;
  const [room, setRoom] = useState(340);
  useLayoutEffect(() => {
    const fit = () => setRoom(Math.max(120, Math.min(340, box.current!.parentElement!.getBoundingClientRect().top - (window.visualViewport?.offsetTop ?? 0) - 16)));
    fit();
    window.visualViewport?.addEventListener("resize", fit);
    return () => window.visualViewport?.removeEventListener("resize", fit);
  }, []);
  useLayoutEffect(() => {
    box.current!.querySelector("[aria-selected=true]")?.scrollIntoView({ block: "nearest" });
  }, [now, found.length]);
  const heads = { thread: t`会话`, project: t`项目`, device: t`设备` };
  return (
    <div ref={box} id={MENTION_LIST} role="listbox" aria-label={at?.sign === "#" ? t`点名会话` : t`点名会话、项目或设备`} className="pop hm-menu wide" data-side="top" data-align="start" data-mention-list
      style={{ position: "absolute", left: 0, bottom: "calc(100% + 8px)", maxHeight: room, zIndex: 5 }} onMouseDown={(e) => e.preventDefault()}>
      {(["thread", "project", "device"] as const).map((kind) => found.some((it) => it.kind === kind) && (
        <div key={kind} role="group" aria-label={heads[kind]}>
          <Head>{heads[kind]}</Head>
          {found.map((it, i) => it.kind === kind && (
            <button key={it.id} id={mentionRow(i)} type="button" role="option" aria-selected={i === now} tabIndex={-1} className="mi opt" data-mention={kind}
              onMouseMove={() => i !== now && of.setOn(i)} onClick={() => of.pick(it)}>
              <span className="mi-icon-slot"><Icon name={mentionIcon[kind]} /></span>
              <span className="ot"><b className="ell">{it.label}</b>{about(it) && <small className="ell">{about(it)}</small>}</span>
            </button>
          ))}
        </div>
      ))}
      {!found.length && <Note>{looking ? t`正在找…` : t`没有找到`}</Note>}
    </div>
  );
}
