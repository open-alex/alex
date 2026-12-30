import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useEffect, useLayoutEffect, useRef, type RefObject } from "react";
import { useLocation } from "wouter";
import { api, type Filing, type Project } from "@/api/client";
import { reducedMotion } from "@/lib/motion";
import { play, SLIDE } from "./motion";
import { toast } from "./Toast";

/** 最近的对话归到哪一步了。实时更新断着的时候，没归完就隔一会儿问一次。 */
export const useFilingNow = () => useQuery({ queryKey: ["filing"], queryFn: api.filing, refetchInterval: (q) => (q.state.data?.running ? 2000 : false) }).data;

/** 归完以后的那一句，和它说到的那几条。不写项目就是连着建了几个，一起说。 */
export function filedNews(f: Filing, projects: Project[], project = "") {
  const here = f.moved.filter((one) => (project ? one.to === project : f.for.includes(one.to))), away = f.moved.filter((one) => !f.for.includes(one.to));
  const homes = [...new Set(away.map((one) => one.to))], home = homes.length === 1 && projects.find((p) => p.id === homes[0])?.name;
  const words = [
    here.length ? t`归进来 ${here.length} 条` : f.of ? t`看过最近没归项目的 ${f.of} 条，没有要归进来的` : t`最近的对话都已经有着落，没有要归进来的`,
    away.length > 0 && (home ? t`另有 ${away.length} 条归到了「${home}」` : t`另有 ${away.length} 条归到了别的项目`),
    f.mute > 0 && t`${f.mute} 条没判断出来，留在原处`,
  ];
  return { text: words.filter(Boolean).join(t`，`), ids: [...here, ...away].map((one) => one.id) };
}

/** 那句结果看过了。带着编号就是把那几条撤回去。 */
export async function closeFiling(qc: QueryClient, project: string, back: string[] = []) {
  try {
    const { back: n } = await api.closeFiling(project, back);
    if (back.length) toast(n ? t`撤回了 ${n} 条，以后不再自动归它们` : t`这几条你后来都挪过了，没有动`);
  } catch (e) {
    toast((e as Error).message, { bad: true });
  }
  await Promise.all(["filing", "threads"].map((key) => qc.invalidateQueries({ queryKey: [key] })));
}

/** 归完了说一声。正看着那个项目的页面时，那里已经写着了。 */
export function useFilingNews() {
  const qc = useQueryClient();
  const [pathname] = useLocation();
  const f = useFilingNow(), projects = useQuery({ queryKey: ["projects"], queryFn: api.projects }).data;
  const told = useRef<string>(undefined);
  useEffect(() => {
    if (!f || f.running || !projects) return;
    const ended = f.ended ?? "", before = told.current;
    told.current = ended;
    if (before === undefined || before === ended || !f.for.length || f.for.some((id) => pathname === "/projects/" + id)) return;
    const one = f.for.length === 1 ? projects.find((p) => p.id === f.for[0]) : undefined, { text, ids } = filedNews(f, projects, one?.id);
    toast(one ? t`「${one.name}」${text}` : text, ids.length ? { act: { name: t`撤回`, run: () => void closeFiling(qc, one?.id ?? "", ids) } } : {});
  }, [f, projects, pathname, qc]);
}

/** 换了项目的那几行怎么走过来：一条接一条，路上托起来一点，到了亮一下。at 是哪一行在哪一组，没有就是这时候不看。 */
export function useArrivals(box: RefObject<HTMLElement | null>, at?: Map<string, string>) {
  const before = useRef(at);
  useLayoutEffect(() => {
    const was = before.current;
    before.current = at;
    if (!was || !at || reducedMotion()) return;
    let nth = 0;
    for (const row of box.current!.querySelectorAll<HTMLElement>("[data-node]")) {
      const id = row.dataset.node!, from = was.get(id);
      if (from === undefined || !at.has(id) || from === at.get(id) || row.closest("[inert]")) continue;
      const wait = Math.min(nth++, 6) * 70, slide = row.getAnimations().find((a) => a.id === SLIDE);
      if (slide) {
        slide.effect!.updateTiming({ duration: 560, delay: wait, fill: "backwards" });
        row.dataset.moving = "";
        const down = () => delete row.dataset.moving;
        slide.finished.then(down, down);
      }
      const pill = row.querySelector(".row-pill");
      if (pill) play(pill, [{ backgroundColor: "color-mix(in oklab, var(--brand-accent) 14%, transparent)" }, { backgroundColor: "transparent" }], { duration: 1400, delay: wait + (slide ? 420 : 0), easing: "ease-out" });
    }
  });
}
