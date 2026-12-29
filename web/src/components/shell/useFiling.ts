import { t } from "@lingui/core/macro";
import { useQueryClient, type InfiniteData, type QueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type PointerEvent as Press, type RefObject } from "react";
import { api, type Project, type ThreadPage, type WasFiled } from "@/api/client";
import { toast } from "./Toast";

/** 列在哪个项目下面，当场就挪。同一件事的几条一起走，不然它会在两个地方。 */
const place = (qc: QueryClient, id: string, project?: Pick<Project, "id" | "name">) =>
  qc.setQueriesData<InfiniteData<ThreadPage>>({ queryKey: ["threads", "pages"] }, (was) => {
    const topic = was?.pages.flatMap((page) => page.threads ?? []).find((th) => th.ID === id)?.topic?.id;
    return was && { ...was, pages: was.pages.map((page) => ({ ...page, threads: page.threads?.map((th) => (th.ID === id || (topic && th.topic?.id === topic) ? { ...th, project: project && { id: project.id, name: project.name } } : th)) ?? null })) };
  });

async function putBack(qc: QueryClient, id: string, was: WasFiled[]) {
  try {
    await api.fileBack(id, was);
    toast(t`撤回了，和原来一样`);
  } catch (e) {
    toast((e as Error).message, { bad: true });
  }
  await qc.invalidateQueries({ queryKey: ["threads"] });
}

/** 归到一个项目，不写就是不归项目。说一声，旁边就能撤回，每一条都回到各自原来的地方。没存成就挪回去。 */
export async function fileIn(qc: QueryClient, thread: { id: string; title: string }, project?: Pick<Project, "id" | "name">) {
  // 正读着的那份是改之前的，晚到了会把它又摆回去。
  await qc.cancelQueries({ queryKey: ["threads", "pages"] });
  place(qc, thread.id, project);
  try {
    const { was } = await api.fileInProject(thread.id, project?.id ?? "");
    const many = was.length;
    toast(project ? (many > 1 ? t`《${thread.title}》归到「${project.name}」了，同一件事的 ${many} 条一起` : t`《${thread.title}》归到「${project.name}」了`) : many > 1 ? t`《${thread.title}》不归项目了，同一件事的 ${many} 条一起` : t`《${thread.title}》不归项目了`,
      { act: { name: t`撤回`, run: () => void putBack(qc, thread.id, was) } });
  } finally {
    void qc.invalidateQueries({ queryKey: ["threads"] });
  }
}

/** 离上下边多近，清单自己往那边滚 */
const NEAR = 36;
/** 挪了这么远才算拖，不然是点 */
const SLOP = 6;

/**
 * 把一条对话、一件事拖进项目。光标旁边跟着它的名字，经过的那个项目亮起来，松手才存，Esc 和拖到别处都不算。
 * 能拖的行上写 data-lift，是对话的编号；能放的写 data-drop，是项目的编号，空的是不归项目。
 * 手指按着是滚动，不拖，手机上从选单里归。
 */
export function useFiling(box: RefObject<HTMLElement | null>, projects: Project[], on: boolean) {
  const qc = useQueryClient();
  const [drag, setDrag] = useState<{ from: string; over?: string }>();
  const latest = useRef(projects);
  latest.current = projects;
  const stop = useRef<() => void>(undefined);
  useEffect(() => () => stop.current?.(), []);

  const onPointerDown = (e: Press) => {
    const target = e.target as Element, row = target.closest<HTMLElement>("[data-lift]");
    if (!on || !row || e.button || e.ctrlKey || e.pointerType === "touch" || target.closest("button")) return;
    const { lift: id = "", liftFrom: from = "" } = row.dataset, title = row.dataset.liftName!;
    const look = row.closest<HTMLElement>(".look")!, pane = row.closest<HTMLElement>(".sbb")!, start = { x: e.clientX, y: e.clientY };
    let x = start.x, y = start.y, frame = 0, ghost: HTMLElement | undefined, over: string | undefined;

    const step = () => {
      const seen = pane.getBoundingClientRect(), inside = x >= seen.left && x <= seen.right;
      if (inside && y < seen.top + NEAR) pane.scrollTop -= 8;
      else if (inside && y > seen.bottom - NEAR) pane.scrollTop += 8;
      ghost!.style.transform = `translate(${x + 12}px, ${y + 8}px)`;
      const at = document.elementFromPoint(x, y)?.closest<HTMLElement>("[data-drop]"), next = at && box.current?.contains(at) ? at.dataset.drop : undefined;
      if (next !== over) {
        over = next;
        setDrag({ from, over });
      }
      frame = requestAnimationFrame(step);
    };
    const move = (e: PointerEvent) => {
      ({ clientX: x, clientY: y } = e);
      if (ghost || Math.hypot(x - start.x, y - start.y) < SLOP) return;
      ghost = document.createElement("div");
      ghost.className = "hm-lifted";
      ghost.textContent = title;
      ghost.setAttribute("aria-hidden", "true");
      look.append(ghost);
      look.dataset.sorting = "";
      window.getSelection()?.removeAllRanges();
      row.closest<HTMLElement>(".sb-agent-node")!.dataset.dragging = "true";
      setDrag({ from });
      step();
    };
    const quit = () => {
      stop.current = undefined;
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", no);
      window.removeEventListener("blur", no);
      window.removeEventListener("keydown", esc, true);
      cancelAnimationFrame(frame);
      ghost?.remove();
      delete look.dataset.sorting;
      for (const el of look.querySelectorAll<HTMLElement>(".sb-agent-node[data-dragging]")) delete el.dataset.dragging;
    };
    const end = (keep: boolean) => {
      quit();
      if (!ghost) return;
      setDrag(undefined);
      if (keep && over !== undefined && over !== from) {
        const project = latest.current.find((p) => p.id === over);
        if (project || !over) void fileIn(qc, { id, title }, project).catch((e: Error) => toast(t`没有归成：${e.message}`, { bad: true }));
      }
      // 松手会跟着一下点击，那不是要打开这条对话。
      const eat = (e: Event) => {
        e.stopPropagation();
        e.preventDefault();
      };
      window.addEventListener("click", eat, { capture: true, once: true });
      window.setTimeout(() => window.removeEventListener("click", eat, true));
    };
    const up = () => end(true), no = () => end(false);
    const esc = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || !ghost) return;
      e.preventDefault();
      e.stopPropagation();
      end(false);
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", no);
    window.addEventListener("blur", no);
    window.addEventListener("keydown", esc, true);
    stop.current = quit;
  };
  return { drag, onPointerDown };
}
