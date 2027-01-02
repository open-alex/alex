import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { reducedMotion } from "@/lib/motion";
import type { Block, Place } from "./left";

const NEAR = 100;
const GLIDE = 320;
/** 路上终点变了，至少还留这么久，从走到的地方接着滑。 */
const MORE = 160;

const lineOf = (flow: HTMLElement, id: string) => flow.querySelector<HTMLElement>(`[data-line="${CSS.escape(id)}"]`);
const blocksOf = (row: Element) => row.querySelectorAll<HTMLElement>("p, li, pre, tr, h1, h2, h3, h4, h5, h6");

// 只在这一页上复用节点。离开页面保留文字和出现次数，不能把整棵旧的 DOM 树也留下。
const anchors = new WeakMap<Block, WeakRef<Element>>();

/** 这一行里最上面看得见的一段。 */
function blockAt(row: Element, from: number, previous?: Block): Block | undefined {
  const edge = from + 1;
  const same = previous && anchors.get(previous)?.deref();
  if (previous && same && row.contains(same) && same.textContent === previous.text) {
    const at = same.getBoundingClientRect();
    if (at.top <= edge && at.bottom > edge) {
      previous.top = at.top - from;
      return previous;
    }
  }
  const all = blocksOf(row);
  // 正文按从上到下的顺序排。表格和长回答用二分法，避免滚一行量几百行。
  // 列表里还能嵌套段落和子列表，父项的下沿可能反而更低。按上沿找，再回到包住它的列表项。
  let lo = 0, hi = all.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (all[mid].getBoundingClientRect().top <= edge) lo = mid + 1;
    else hi = mid;
  }
  if (lo > 0) lo--;
  while (lo > 0 && all[lo].parentElement?.closest("li")) lo--;
  for (let i = lo; i < all.length; i++) {
    const el = all[i], at = el.getBoundingClientRect();
    if (at.bottom <= edge) continue;
    const text = el.textContent ?? "";
    let nth = 0;
    for (let j = 0; j < i; j++) if (all[j].textContent === text) nth++;
    const block = { text, nth, top: at.top - from };
    anchors.set(block, new WeakRef(el));
    return block;
  }
}
/** 看得见的从哪儿开始。手机的顶栏浮在上面，它占着的那一截不算。 */
const clear = (box: HTMLElement) => box.getBoundingClientRect().top + (parseFloat(getComputedStyle(box).scrollPaddingTop) || 0);
/** 滚到哪儿，这一行就离上沿 space 那么远。 */
function goalOf(box: HTMLElement, row: HTMLElement, space: number | "middle") {
  const top = box.getBoundingClientRect().top, under = clear(box) - top;
  const off = space === "middle" ? Math.max(56, under, (box.clientHeight - row.offsetHeight) / 3) : space + under;
  return Math.max(0, Math.min(box.scrollTop + row.getBoundingClientRect().top - top - off, box.scrollHeight - box.clientHeight));
}
function find(row: Element, block: Block) {
  const same = anchors.get(block)?.deref();
  if (same && row.contains(same) && same.textContent === block.text) return same;
  let nth = block.nth;
  for (const el of blocksOf(row)) if (el.textContent === block.text && nth-- === 0) return el;
}

/**
 * 正在看的那一段不动：上面接上更早的、下面来了新的、哪一行变高了、正在写的换成了回答，都留在原处。
 * 停在最下面时跟着往下走；往上翻一点就不跟，这时下面还有东西就有按钮，点了或者翻回最下面再跟。
 * keep 是从哪儿看起，走的时候也记在里面。
 */
export function usePlace(onTop: () => void, keep: { follow: boolean; places: Place[]; edge?: number }) {
  const pane = useRef<HTMLDivElement>(null);
  const flow = useRef<HTMLDivElement>(null);
  const follow = useRef(keep.follow);
  const top = useRef(0);
  /** 上次看的时候这一块有多高。 */
  const tall = useRef(0);
  /** 上次看的时候这一块的上沿在屏幕上哪儿。上面多出一条提示把它往下推了，字还留在原处。 */
  const edge = useRef(keep.edge);
  /** 眼前的几行各在哪儿。第一行没了，就照第二行对。 */
  const places = useRef(keep.places);
  /** 刚点的那个收起按钮：上面的字收走以后，它还在手指底下。 */
  const pinned = useRef<{ at: Element; top: number; until: number }>(undefined);
  /** 正在写的换成了回答，读到的那一段还没画出来，画出来了再对上。 */
  const seek = useRef<{ part: string; block: Block; until: number }>(undefined);
  /** 带他去的那一行，和它离上沿多远。他自己动之前，上面冒出一条提示、长出一截，它都还在这儿。 */
  const landed = useRef<{ id: string; space: number }>(undefined);
  /** 也写在这一块上：图在它下面取到了，要知道他是从这一行往下读的。 */
  const land = (at?: { id: string; space: number }) => {
    landed.current = at;
    pane.current?.toggleAttribute("data-at-line", !!at);
  };
  /** 正在自己滚过去，这时谁都不能去改滚动位置，也不能收走上面的。 */
  const gliding = useRef(0);
  /** 他来了以后自己翻过、点开过。 */
  const touched = useRef(false);
  /** 他的滚轮、手指上一次在这一块上动是什么时候。 */
  const hand = useRef(-Infinity);
  /** 他刚点开一处，那时滚到哪儿。 */
  const opened = useRef<{ top: number; until: number }>(undefined);
  /** 从什么时候起看着这一块的。刚打开时先到的一段段内容不算新来的。 */
  const began = useRef<number>(undefined);
  /** 里面的几行，随着页面自己变；和上次看的时候有几行。 */
  const rows = useRef<HTMLCollectionOf<Element>>(undefined);
  const many = useRef(0);
  /** 下面刚多出一行是什么时候。行先到、里面的字后到，都算这一下。 */
  const added = useRef(-Infinity);
  const below = useRef(false);
  const [more, setMore] = useState(false);
  const [resting, setResting] = useState(keep.follow);
  const [near, setNear] = useState(false);
  const [above, setAbove] = useState(false);

  const gap = () => {
    const box = pane.current;
    return box ? box.scrollHeight - box.scrollTop - box.clientHeight : 0;
  };

  const look = useCallback(() => {
    const box = pane.current;
    if (!box || !flow.current) return;
    const from = box.getBoundingClientRect().top;
    const to = from + box.clientHeight;
    const now: Place[] = [];
    if (!follow.current)
      for (const row of flow.current.querySelectorAll<HTMLElement>("[data-line]")) {
        const at = row.getBoundingClientRect();
        if (at.bottom <= from) continue;
        if (at.top >= to) break;
        const { line, part, writing } = row.dataset;
        now.push({ id: line!, part, top: at.top - from, block: !now.length || writing !== undefined ? blockAt(row, from, places.current.find((p) => p.id === line)?.block) : undefined });
      }
    places.current = now;
    edge.current = from;
    top.current = box.scrollTop;
    tall.current = box.clientHeight;
    many.current = (rows.current ??= flow.current.getElementsByClassName("companion-vrow")).length;
    below.current = !follow.current && gap() > 2;
    setMore(below.current);
    setResting(follow.current && !gliding.current);
    setNear(gap() <= NEAR);
    setAbove(box.scrollTop > 4);
  }, []);

  const stop = () => {
    cancelAnimationFrame(gliding.current);
    gliding.current = 0;
  };
  /** 滑过去，终点在路上变了就从走到的地方接着滑，不跳。太远的先跳到两屏以内。steady 是页面自己跟过去的：中间卡了一下也不一步走完，那样还是跳。 */
  const glide = useCallback((goal: () => number | undefined, steady = false) => {
    const box = pane.current!;
    stop();
    const first = goal();
    if (first === undefined) return;
    const most = box.clientHeight * 2;
    let now = first - Math.max(-most, Math.min(most, first - box.scrollTop)), to = first, far = to - now;
    let left = GLIDE, last = performance.now(), set = box.scrollTop;
    const step = () => {
      const at = goal();
      if (at === undefined) {
        stop();
        look();
        return;
      }
      // 里面变短了，位置被浏览器收回来一截，也从那儿接着滑。
      const moved = Math.abs(box.scrollTop - set) > 1;
      if (moved) now = box.scrollTop;
      if (moved || Math.abs(at - to) > 0.5) {
        // 一下多出大半屏字，滑着就跟不上了。
        left = Math.abs(at - to) > box.clientHeight / 2 ? 0 : Math.max(left, MORE);
        far = left && (at - now) / (left / GLIDE) ** 3;
        to = at;
      }
      const time = performance.now();
      left = reducedMotion() ? 0 : Math.max(0, left - Math.min(time - last, steady ? 34 : GLIDE));
      last = time;
      gliding.current = left ? requestAnimationFrame(step) : 0;
      now = to - far * (left / GLIDE) ** 3;
      box.scrollTop = now;
      set = box.scrollTop;
      look();
    };
    step();
  }, [look]);

  const toLast = useCallback(() => pane.current!.scrollHeight - pane.current!.clientHeight, []);
  const settle = useCallback(() => {
    const box = pane.current;
    if (!box || !flow.current) return;
    // 跟着往下滚，会把刚打开的选单一起带出屏幕。这时内容变短、被浏览器收回来的那一点也记下，不当成他在翻。
    if (gliding.current || box.querySelector(":popover-open:not([role=tooltip]), [aria-haspopup][aria-expanded=true]")) return void (top.current = box.scrollTop);
    if (!flow.current.querySelector("[data-line]")) return;
    began.current ??= performance.now();
    const from = edge.current ?? box.getBoundingClientRect().top;
    const shift = (el: Element, top: number) => {
      const off = el.getBoundingClientRect().top - from - top;
      if (Math.abs(off) > 0.5) box.scrollTop += off;
    };
    const led = landed.current && lineOf(flow.current, landed.current.id);
    if (led) {
      // Scroll position changes synchronously, the scroll event comes next
      // frame. A refresh in between must not restore the old away marker
      // over a move to the bottom. Let onScroll release the marker.
      if (box.scrollTop > top.current + 1 && gap() <= 2) return;
      box.scrollTop = goalOf(box, led, landed.current!.space);
      follow.current = gap() <= 2;
    } else if (follow.current) {
      // A focus change or scrollIntoView moves the pane immediately. Before
      // the scroll event, a refresh can run this observer with follow still
      // set. When the old end and viewport are unchanged, let onScroll see
      // the reader's move instead of writing the old position back.
      const end = box.scrollHeight - box.clientHeight;
      if (box.clientHeight === tall.current && Math.abs(end - top.current) <= 2 && box.scrollTop < end - 2) return;
      // 正在写的字要紧跟。下面多出一行，是说了一句、又开始一件：滑过去，正看着的字不跳。接着来的、收起来的输入框都合在这一段里。多出大半屏的直接到。
      if (rows.current && rows.current.length > many.current) added.current = performance.now();
      if (performance.now() - added.current < 300 && end - box.scrollTop > 2 && end - box.scrollTop < box.clientHeight / 2 && performance.now() - began.current > 1000 && !document.hidden) return glide(toLast, true);
      box.scrollTop = box.scrollHeight;
    } else if (Math.abs(box.scrollTop - top.current) > 1 && gap() > 2 && performance.now() - hand.current < 500) {
      // The same for who reads further up: he has just moved, and the scroll event that says so is still to come.
      // What was in sight before is not where he is, so it must not be brought back.
      return;
    } else if (pinned.current?.at.isConnected && performance.now() < pinned.current.until) shift(pinned.current.at, pinned.current.top - from);
    else {
      const rowOf = ({ id, part }: Pick<Place, "id" | "part">) =>
        lineOf(flow.current!, id) ?? (part ? flow.current!.querySelector<HTMLElement>(`[data-part="${CSS.escape(part)}"]`) : null);
      const late = seek.current && performance.now() < seek.current.until ? seek.current : undefined;
      const row = late && rowOf({ id: "", part: late.part });
      const found = row && find(row, late!.block);
      // 正在写的那几行没了，读着的字在它的回答里，先照那一段对。
      const turned = places.current.find((p) => p.block && p.part && !lineOf(flow.current!, p.id) && rowOf(p));
      const here = places.current.filter((p) => rowOf(p));
      // 最上面一行只露着后半截，里面又没有哪一段能认的，照下一行对：它收起来、长高了，看着的都不动。
      const at = turned ?? here.find((p) => p.block || p.top >= 0) ?? here[0];
      if (found) {
        shift(found, late!.block.top);
        seek.current = undefined;
      } else if (at) {
        const row = rowOf(at)!;
        const block = at.block && find(row, at.block);
        if (block) shift(block, at.block!.top);
        else {
          shift(row, turned ? Math.max(at.top, 0) : at.top);
          if (turned) seek.current = { part: at.part!, block: at.block!, until: performance.now() + 2000 };
        }
      } else if (places.current.length) {
        follow.current = true;
        box.scrollTop = box.scrollHeight;
      }
    }
    look();
  }, [look, glide, toLast]);

  useLayoutEffect(settle);
  useEffect(() => {
    const box = pane.current;
    const seen = new ResizeObserver(settle);
    if (box) seen.observe(box);
    if (flow.current) seen.observe(flow.current);
    // 一行先收走、换成的回答才到，中间位置会被浏览器收回来。当场跟上，不然下一帧看着像他自己往上翻了。
    const changed = new MutationObserver(() => follow.current && settle());
    // 选单开着的时候没有跟，关上了补一次。
    if (flow.current) changed.observe(flow.current, { childList: true, characterData: true, subtree: true, attributeFilter: ["aria-expanded"] });
    box?.addEventListener("toggle", settle, true);
    const moved = () => void (hand.current = performance.now());
    const ways = ["wheel", "touchmove", "keydown"];
    for (const way of ways) box?.addEventListener(way, moved, { passive: true });
    return () => {
      seen.disconnect();
      changed.disconnect();
      box?.removeEventListener("toggle", settle, true);
      for (const way of ways) box?.removeEventListener(way, moved);
      stop();
      Object.assign(keep, { follow: follow.current, places: places.current, edge: edge.current });
    };
  }, [settle]);

  /** 他自己动了。 */
  const mine = () => {
    touched.current = true;
    pinned.current = seek.current = opened.current = undefined;
    land();
    stop();
  };
  /** 是他在翻就是 true。 */
  const onScroll = () => {
    const box = pane.current!;
    // 输入框收起来、上面又多出一条，挤在同一下里：他没动手，位置是被浏览器收回来的，不是他往上翻。
    // 输入框收起来的头一帧还是原来那么高，看不出这一块变过高，要看它是不是正在动。
    // 权限档位读回来时只变边框颜色，阅读区没变高，不能把刚翻到的原话拉回底部。
    const squeezed = box.clientHeight !== tall.current || box.closest(".companion-talk-stage")?.querySelector(".composer")
      ?.getAnimations().some((a) => "transitionProperty" in a && String(a.transitionProperty).startsWith("padding-"));
    if (follow.current && squeezed && performance.now() - hand.current > 500) {
      settle();
      [top.current, tall.current] = [box.scrollTop, box.clientHeight];
      return false;
    }
    const by = box.scrollTop - top.current;
    const rest = gap();
    // 点开之前滚的那一下，这时才报上来，或者手机底栏让开，位置被浏览器收回来一点。里面还没长出来，看着像停在最下面，
    // 他没有再往下翻，就不能又跟过去，把点开的那一行顶走。
    const late = !!opened.current && performance.now() < opened.current.until && box.scrollTop <= opened.current.top + 1;
    // 正在滑过去，或者内容变短被浏览器收回来的，都不是他在翻。
    if (gliding.current && (Math.abs(by) <= 2 || rest <= 2)) return false;
    if (gliding.current || (by < -1 && rest > 2)) {
      mine();
      follow.current = false;
    } else if (!late && (rest <= 2 || (by > 1 && rest <= 40))) {
      if (by > 1) land();
      follow.current = true;
    } else if (by > 1 && !follow.current) mine();
    look();
    if (box.scrollTop < 600) onTop();
    return Math.abs(by) > 1;
  };

  return {
    pane, flow, onScroll,
    /** 别处动过滚动位置以后，把现在看着的记下来。 */
    look,
    /** 下面还有没看到的，而且没有在跟。 */
    more, below,
    /** 上面有滚出去的。 */
    above, gap,
    /** 停在最下面，跟着走。 */
    resting,
    /** 最新一行在不在眼前。画完以后才知道，要当场问的用后一个。 */
    near,
    isNear: useCallback(() => gap() <= NEAR, []),
    /** 他正在看别处，不能把他带走。 */
    reading: () => touched.current && !follow.current,
    /** 他自己展开、收起一处，那一处不动，也不跟到最下面去。正在写的那一轮按钮在字下面，看着最新的就接着跟。 */
    hold: (at: Element) => {
      const under = at.hasAttribute("data-below");
      if (under && follow.current) return;
      const closes = at.getAttribute("aria-expanded") === "true" || at.matches("details[open] > summary");
      mine();
      follow.current = false;
      if (!under && !closes) {
        opened.current = { top: pane.current!.scrollTop, until: performance.now() + 400 };
        return look();
      }
      pinned.current = { at, top: at.getBoundingClientRect().top, until: performance.now() + 400 };
      // 收起以后就在最下面了，接着跟。
      if (closes) window.setTimeout(() => {
        if (follow.current || gap() > 2) return;
        follow.current = true;
        look();
      }, 420);
    },
    /** 到最下面去，一按就算跟着了。 */
    toEnd: () => {
      mine();
      follow.current = true;
      if (gap() > 2) glide(toLast);
      else look();
    },
    /** 显式跳到一处控件；内容刷新时，由同一个滚动控制保持跳转。 */
    reveal: (target: HTMLElement) => {
      const box = pane.current;
      if (!box?.contains(target)) return;
      mine();
      follow.current = false;
      glide(() => box.contains(target) ? goalOf(box, target, "middle") : undefined);
    },
    /** 把这一行放到眼前，离上沿 space 那么远，middle 是放在中间偏上。没有这一行就什么都不做。 */
    toLine: (id: string, space: number | "middle", smooth = false) => {
      const row = flow.current && lineOf(flow.current, id);
      const box = pane.current;
      if (!row || !box) return undefined;
      const goal = () => goalOf(box, row, space);
      stop();
      pinned.current = seek.current = opened.current = undefined;
      land(space === "middle" ? undefined : { id, space });
      follow.current = false;
      if (smooth) glide(goal);
      else {
        touched.current = false;
        box.scrollTop = goal();
        // 后面没有多少，已经到底了。
        follow.current = gap() <= 2;
        look();
      }
      return row;
    },
  };
}
