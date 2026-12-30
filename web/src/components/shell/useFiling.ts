import { t } from "@lingui/core/macro";
import { useQueryClient, type InfiniteData, type QueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type PointerEvent as Press, type RefObject } from "react";
import { api, type Project, type ThreadPage, type WasFiled } from "@/api/client";
import { carry } from "./carry";
import { aimAt, dropAim } from "./panes";
import { keep as stay } from "./tabs";
import { toast } from "./Toast";

/** 列在哪个项目下面，当场就挪。同一件事的几条一起走，不然它会在两个地方。 */
const place = (qc: QueryClient, id: string, project?: Pick<Project, "id" | "name">) =>
  qc.setQueriesData<InfiniteData<ThreadPage>>({ queryKey: ["threads", "pages"] }, (was) => {
    const topic = was?.pages.flatMap((page) => page.threads ?? []).find((th) => th.ID === id)?.topic?.id;
    return was && { ...was, pages: was.pages.map((page) => ({ ...page, threads: page.threads?.map((th) => (th.ID === id || (topic && th.topic?.id === topic) ? { ...th, project: project && { id: project.id, name: project.name } } : th)) ?? null })) };
  });

/** 左栏的清单，和开着的那条对话顶上写的。 */
const reread = (qc: QueryClient) => Promise.all([["threads"], ["thread"]].map((queryKey) => qc.invalidateQueries({ queryKey })));

async function putBack(qc: QueryClient, id: string, was: WasFiled[]) {
  try {
    await api.fileBack(id, was);
    toast(t`撤回了，和原来一样`);
  } catch (e) {
    toast((e as Error).message, { bad: true });
  }
  await reread(qc);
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
    void reread(qc);
  }
}

/**
 * 把一条对话、一件事拖进项目。光标旁边跟着它的名字，经过的那个项目亮起来，松手才存，Esc 和拖到别处都不算。
 * 能拖的行上写 data-lift，是对话的编号；能放的写 data-drop，是项目的编号，空的是不归项目。
 * 拖到正开着的对话上，是和它分着看，按什么分组都行。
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
    const row = (e.target as Element).closest<HTMLElement>("[data-lift]");
    if (!row) return;
    const { lift: id = "", liftFrom: from = "" } = row.dataset, title = row.dataset.liftName!, node = row.closest<HTMLElement>(".sb-agent-node")!;
    let over: string | undefined;
    stop.current = carry(e, row, title, {
      onStart: () => {
        node.dataset.dragging = "true";
        document.documentElement.dataset.carrying = "";
        if (on) setDrag({ from });
      },
      onStep: (x, y) => {
        aimAt(x, y, id);
        if (!on) return;
        const at = document.elementFromPoint(x, y)?.closest<HTMLElement>("[data-drop]"), next = at && box.current?.contains(at) ? at.dataset.drop : undefined;
        if (next !== over) setDrag({ from, over: (over = next) });
      },
      onEnd: (keep) => {
        delete node.dataset.dragging;
        delete document.documentElement.dataset.carrying;
        setDrag(undefined);
        if (keep) stay(id);
        if (dropAim(`/c/${id}`, keep)) return;
        if (!keep || over === undefined || over === from) return;
        const project = latest.current.find((p) => p.id === over);
        if (project || !over) void fileIn(qc, { id, title }, project).catch((e: Error) => toast(t`没有归成：${e.message}`, { bad: true }));
      },
    });
  };
  return { drag, onPointerDown };
}
