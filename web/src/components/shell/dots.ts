import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useCallback, useMemo } from "react";
import { api, type DotColor } from "@/api/client";
import { useLayout } from "./useLayout";

export const COLORS: [DotColor, string][] = [
  ["red", t`红色`], ["orange", t`橙色`], ["yellow", t`黄色`], ["green", t`绿色`], ["blue", t`蓝色`], ["purple", t`紫色`], ["gray", t`灰色`], ["none", t`无颜色`],
];
/** 他没选过的自己给一个。红和橙留给「没做完」「等你」，不自动给。 */
const GIVEN: DotColor[] = ["blue", "green", "purple", "yellow"];

/** 项目那个小圆点是什么颜色。没选过的按建项目的先后轮着给，编号就是按时间排的。 */
export function useDots() {
  const { layout, save } = useLayout();
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects }).data;
  const nth = useMemo(() => new Map((projects ?? []).map((p) => p.id).sort().map((id, i) => [id, i])), [projects]);
  const colors = layout.colors;
  const colorOf = useCallback((id: string): DotColor => {
    const at = nth.get(id);
    return colors?.[id] ?? (at === undefined ? "none" : GIVEN[at % GIVEN.length]!);
  }, [colors, nth]);
  return { colorOf, paint: (id: string, color: DotColor) => save({ colors: { ...colors, [id]: color } }) };
}
