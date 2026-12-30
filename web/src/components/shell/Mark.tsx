import { executorArt, resolveExecutorBrand } from "@/components/brand/ProductLogo";
import { Icon, type IconName } from "@/components/look/Icon";
import type { Mark as State } from "./twigs";

const ring = <><circle className="tr" cx="5" cy="5" r="3.7" /><circle className="arc" cx="5" cy="5" r="3.7" /></>;

/** 标签上还多一种：有他没看过的新回复。 */
export type Sign = State | "fresh";

/** 角上那个小圆：在跑的转着，等他的、没做完的是一个叹号，有新回复的是一个实心点。 */
export function Badge({ state }: { state: Exclude<Sign, "" | "held"> }) {
  return state === "fresh" ? <span className="st" data-s="fresh"><svg viewBox="0 0 10 10"><circle className="d" cx="5" cy="5" r="4" /></svg></span> : state === "running" ? (
    <span className="st" data-s="running"><svg viewBox="0 0 10 10">{ring}</svg><span className="arc-tail"><svg viewBox="0 0 10 10"><circle className="arc" cx="5" cy="5" r="3.7" /></svg></span></span>
  ) : (
    <span className="st" data-s={state === "wait" ? "waiting" : "failed"}><svg viewBox="0 0 10 10"><circle className="d" cx="5" cy="5" r="4.4" /><path className="ink" d="M5 2.9v2.5M5 7.2v.1" /></svg></span>
  );
}

/** 一条对话的小图标：谁做的，角上是眼下怎么样。icon 是一件事有好几条的时候。 */
export function Mark({ harness, icon, state = "" }: { harness?: string; icon?: IconName; state?: Sign }) {
  const art = !icon && executorArt(harness), badge = state && state !== "held" ? state : undefined;
  return (
    <span className="amark" data-badge={!!badge} data-state={badge ?? "idle"}>
      <span className="logo ext" data-brand={art ? resolveExecutorBrand(harness) : undefined}>{art ? <img alt="" draggable={false} src={art} /> : <Icon name={icon ?? "term"} className="" />}</span>
      {badge && <span className="ov"><Badge state={badge} /></span>}
    </span>
  );
}
