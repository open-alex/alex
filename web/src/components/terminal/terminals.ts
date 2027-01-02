import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type TerminalSize, type TerminalThere, type Ways } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";

/** 各台设备上开着的终端。只有本人的页面看得到，开了、结束了、改了名都会自己更新。 */
export function useTerminals() {
  const owner = useOwnerPage();
  return useQuery({ queryKey: ["terminals"], queryFn: api.terminals, enabled: owner });
}

/** 哪台设备上的哪一个，地址里写的也是这两样。 */
export type At = Pick<TerminalThere, "id" | "node">;
export const terminalAt = (node: string, id?: string) => "/nodes/" + encodeURIComponent(node) + "/terminal" + (id ? "/" + encodeURIComponent(id) : "");

/** 家目录写成 ~，一眼看得到后面那截。Alex 给对话单开的目录只有编号，写出来没用，就是空的。 */
export const homely = (dir = "") => /(^|\/)(thr|ses)_\w+$/.test(dir) ? "" : dir.replace(/^(\/Users|\/home)\/[^/]+|^\/root(?=\/|$)/, "~");
/** 本人起的名字，没有就是正在跑的程序，再没有就是在哪个目录。 */
export const calledOf = (it: Partial<TerminalThere>) => it.name || it.running || homely(it.dir).split("/").filter(Boolean).at(-1) || t`终端`;
/** 几个叫一样的，从第二个起加上号。 */
export function namesOf(all: Partial<TerminalThere>[]): string[] {
  const seen = new Map<string, number>();
  return all.map((it) => {
    const name = calledOf(it), key = it.node + name, n = (seen.get(key) ?? 0) + 1;
    seen.set(key, n);
    return n > 1 ? `${name} ${n}` : name;
  });
}

/** 现在为什么连不上，连得上就是空的。away 是没有连着。 */
export function whyNot(ways: Ways | undefined, way: keyof Ways): string {
  switch (ways?.[way] ?? "away") {
    case "open": return "";
    case "closed": return t`这台设备限定了工作目录，没有开放`;
    case "none": return t`这台设备上没有找到 Chrome 这类浏览器`;
    case "old": return t`这台设备上的 Alex 版本太旧，升级以后就能用`;
    default: return t`这台设备不在线，连上以后就能用`;
  }
}

/** 先照页面估一个大小，画出来以后按实际的改。 */
export function roughly(part = 1): TerminalSize {
  const main = document.querySelector("main")?.getBoundingClientRect();
  return { cols: Math.max(40, Math.floor((main?.width ?? 800) * part / 7.9)), rows: Math.max(12, Math.floor(((main?.height ?? 600) - 60) / 17)) };
}

/** 新开一个。没开成不会自己再试，不知道那边开了没有，由人再点。 */
export function useNewTerminal(onOpened: (it: At) => void, part?: number) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (at: { node: string } | { thread: string }) => api.openTerminal(at, roughly(part)),
    onSuccess: async (it) => {
      await qc.invalidateQueries({ queryKey: ["terminals"] });
      onOpened(it);
    },
  });
}
