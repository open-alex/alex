import { useEffect, useLayoutEffect, useRef, useSyncExternalStore, type CSSProperties } from "react";
import { Icon } from "@/components/look/Icon";
import { play } from "./motion";
import { Button } from "@/components/kit/button";

interface Said {
  /** 第几条。一样的话连着说两遍，也是两条。 */
  n: number;
  text: string;
  act?: { name: string; run: () => void };
  bad?: boolean;
}
let said: Said | undefined, count = 0;
const listeners = new Set<() => void>();
const say = (next?: Said) => {
  said = next;
  listeners.forEach((changed) => changed());
};
const watch = (changed: () => void) => {
  listeners.add(changed);
  return () => listeners.delete(changed);
};

/** 收走这一条。收着的时候又来了新的，新的留下。 */
const drop = (old: Said) => said === old && say();

/** 说一声刚才做了什么，能撤的带着一个按钮。一次只有一条，新的顶掉旧的。 */
export const toast = (text: string, more: Omit<Said, "text" | "n"> = {}) => say({ n: ++count, text, ...more });

export function Toasts() {
  const now = useSyncExternalStore(watch, () => said);
  return <div className="toast-host" aria-live="polite" style={now && beside()}><div className="hm-toasts">{now && <One key={now.n} said={now} />}</div></div>;
}

/** 有输入框的页面，写在输入框上面，不挡着它。抽屉开着时输入框在它底下，写在上边，不压着正要按的那一行。 */
function beside(): CSSProperties | undefined {
  if (document.querySelector(".rsheet[data-open=true]")) return;
  const box = (document.querySelector("main [data-on] .dock-in") ?? document.querySelector("main .dock-in"))?.getBoundingClientRect();
  return box && { top: "auto", bottom: innerHeight - box.top + 12, left: box.left, right: "auto", width: box.width };
}

function One({ said }: { said: Said }) {
  const box = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    play(box.current!, [{ opacity: 0, transform: "translateY(10px) scale(.98)" }, { opacity: 1, transform: "none" }], { duration: 260 });
  }, []);
  useEffect(() => {
    const timer = window.setTimeout(() => {
      const out = box.current && play(box.current, [{ opacity: 1 }, { opacity: 0, transform: "translateY(6px)" }], { duration: 200, fill: "forwards" });
      if (out) out.onfinish = () => drop(said);
      else drop(said);
    }, said.act || said.bad ? 6000 : 2600);
    return () => window.clearTimeout(timer);
  }, [said]);
  return (
    <div ref={box} className="toast">
      <div className="toast-inner">
        <span className="toast-ic"><Icon name={said.bad ? "x" : "check"} className="" /></span>
        <span className="toast-msg">{said.text}</span>
        {said.act && <Button size="xs" className="hm-toast-act" onClick={() => {
          drop(said);
          said.act!.run();
        }}>{said.act.name}</Button>}
      </div>
    </div>
  );
}
