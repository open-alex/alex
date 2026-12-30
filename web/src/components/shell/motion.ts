import { Component, type ReactNode } from "react";
import { reducedMotion } from "@/lib/motion";

const OUT = "cubic-bezier(.22,1,.36,1)";

/** 动一下。他关掉动效的时候不动，直接是最后的样子。 */
export const play = (el: Element, frames: Keyframe[], options: KeyframeAnimationOptions) =>
  reducedMotion() ? undefined : el.animate(frames, { easing: OUT, ...options });

/** 滑着的那个动画叫这个 */
export const SLIDE = "slide";
type Found = Iterable<readonly [string, HTMLElement]>;

interface Props {
  /** 先后的记号，变了才滑 */
  of: string;
  /** 哪些会挪位置，各叫什么。拖着的那一个跟着指针走，不在里面 */
  find: () => Found;
  ms: number;
  /** 新来的淡入 */
  fresh?: boolean;
  /** 不滑，换了位置的也淡入：里面有谁正靠量位置来守着他看的那一行 */
  still?: boolean;
  /** 横着排的 */
  across?: boolean;
  /** 这一次不滑，直接到位 */
  skip?: () => boolean;
  children: ReactNode;
}

/** 里面换了先后，换了位置的从原来的地方滑过去，不跳。只有这一种写法能在页面改动之前量一次。 */
export class Slides extends Component<Props> {
  getSnapshotBeforeUpdate(before: Props) {
    return before.of === this.props.of || reducedMotion() || this.props.skip?.() ? null : new Map([...this.props.find()].map(([key, el]) => [key, this.place(el)]));
  }
  place(el: Element) {
    const { left, top } = el.getBoundingClientRect();
    return this.props.across ? left : top;
  }
  componentDidUpdate(_props: Props, _state: unknown, was: Map<string, number> | null) {
    if (!was) return;
    const now = [...this.props.find()], fade = (el: Element) => el.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 240, easing: OUT });
    // 还没滑完又换了一次，从眼前的位置接着走：先停下，再量它该在哪儿。
    for (const [, el] of now) for (const a of el.getAnimations()) if (a.id === SLIDE) a.cancel();
    for (const [key, el] of now) {
      const from = was.get(key);
      if (from === undefined) {
        if (this.props.fresh && was.size) fade(el);
        continue;
      }
      const by = from - this.place(el);
      if (Math.abs(by) <= (this.props.still ? 1 : 0.5)) continue;
      if (this.props.still) fade(el);
      else el.animate([{ transform: `translate${this.props.across ? "X" : "Y"}(${by}px)` }, { transform: "none" }], { duration: this.props.ms, easing: OUT, id: SLIDE });
    }
  }
  render() {
    return this.props.children;
  }
}
