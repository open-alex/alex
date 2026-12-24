import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useLayoutEffect, useMemo, useRef, useState } from "react";

const FOLD = 320;
// 上百万字排一遍要好几秒。这么长的，折着时只画看得见的开头。
const HUGE = 20_000;
const PEEK = 4_000;

/** 很长的原话先露出开头，展开就是全文。搜索跳到它时直接展开。 */
export function FoldedText({ text, jumpedTo }: { text: string; jumpedTo: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  const [height, setHeight] = useState(0);
  const [chosen, setChosen] = useState<boolean>();
  const open = chosen ?? jumpedTo;
  const long = height > FOLD * 1.5;
  const count = useMemo(() => [...text].length.toLocaleString(locale), [text]);

  // 第一次露面之前就量好、折好。晚一步才折，搜索刚跳到的那句话就被挤走了。
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    setHeight(el.scrollHeight);
    const observer = new ResizeObserver(() => setHeight(el.scrollHeight));
    observer.observe(el.firstElementChild!);
    return () => observer.disconnect();
  }, []);
  // 收起后还停在这句话上，不会一下子落到后面的内容里。
  useLayoutEffect(() => {
    if (chosen === false) box.current?.parentElement?.scrollIntoView({ block: "nearest" });
  }, [chosen]);

  return (
    <>
      <div
        ref={box}
        data-folded={long && !open ? "" : undefined}
        style={long ? { maxHeight: open ? height : FOLD } : undefined}
        className={"overflow-hidden " +
          (chosen ? "transition-[max-height] duration-200 ease-out motion-reduce:transition-none " : "") +
          (long && !open ? "[mask-image:linear-gradient(to_bottom,#000_calc(100%-56px),transparent)]" : "")}
      >
        <div className="whitespace-pre-wrap [overflow-wrap:anywhere]">{!open && text.length > HUGE ? text.slice(0, PEEK) : text}</div>
      </div>
      {long && (
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setChosen(!open)}
          className="mt-1.5 text-[12px] text-[var(--ink-2)] underline underline-offset-2 hover:text-[var(--ink)]"
        >
          {open ? t`收起` : t`展开全文，共 ${count} 字`}
        </button>
      )}
    </>
  );
}
