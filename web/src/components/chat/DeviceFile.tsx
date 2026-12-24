import { t } from "@lingui/core/macro";
import { Download } from "lucide-react";
import { createContext, use, useEffect, useState, useSyncExternalStore } from "react";
import { hubRequest } from "@/api/webAccess";

/** 正在画的是哪一轮的回答。文件在那一轮的设备上，只有知道是哪一轮才取得到。 */
export const TurnOf = createContext("");

/** 链接里的中文名是编过码的，还原成人看得懂的路径。 */
export function readablePath(href: string): string {
  try {
    return decodeURIComponent(href);
  } catch {
    return href;
  }
}

/** 设备给的真名。英文名和中文名在这个头里写法不同。 */
function fileName(disposition: string | null): string | undefined {
  const [, coded, quoted, plain] = /filename(?:\*=utf-8''([^;]+)|="((?:[^"\\]|\\.)*)"|=([^;\s]+))/i.exec(disposition ?? "") ?? [];
  return coded ? readablePath(coded) : (quoted?.replace(/\\(.)/g, "$1") ?? plain);
}

// 回答里写成代码的那些，哪些是设备上取得到的文件：轮次 → 原文 → 是不是。问到一半的是 undefined。
const known = new Map<string, Map<string, boolean | undefined>>();
const watching = new Set<() => void>();
const watch = (changed: () => void) => {
  watching.add(changed);
  return () => void watching.delete(changed);
};
const toAsk = new Map<string, string[]>();

/** 同一轮的攒在一起问。没问成的不记，下次画到再问。 */
async function askDevice(turn: string) {
  const paths = toAsk.get(turn) ?? [];
  toAsk.delete(turn);
  const told = known.get(turn)!;
  for (let i = 0; i < paths.length; i += 200) {
    const some = paths.slice(i, i + 200);
    try {
      const res = await hubRequest(`/api/v1/sessions/${turn}/files`, {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Alex-Web": "1" },
        body: JSON.stringify({ paths: some }),
      });
      if (!res.ok) throw new Error();
      const there = new Set(((await res.json()) as { there: string[] | null }).there);
      for (const path of some) told.set(path, there.has(path));
    } catch {
      for (const path of some) told.delete(path);
    }
  }
  for (const changed of watching) changed();
}

/** 写成代码的一段如果是设备上取得到的文件，后面给一个下载。是不是由设备说，不看它长什么样。 */
export function FileInCode({ text }: { text: string }) {
  const turn = use(TurnOf);
  const there = useSyncExternalStore(watch, () => known.get(turn)?.get(text));
  useEffect(() => {
    if (!turn) return;
    const told = known.get(turn) ?? new Map<string, boolean | undefined>();
    known.set(turn, told);
    if (told.has(text)) return;
    told.set(text, undefined);
    const waiting = toAsk.get(turn);
    if (waiting) return void waiting.push(text);
    toAsk.set(turn, [text]);
    window.setTimeout(() => void askDevice(turn), 50);
  }, [turn, text]);
  return there ? <DeviceFile path={text} small /> : null;
}

/** 把回答里提到的文件从那台设备取回来。能不能给由设备决定，不给时原样说原因。 */
export function DeviceFile({ path, small }: { path: string; small?: boolean }) {
  const turn = use(TurnOf);
  const [state, setState] = useState<{ busy?: boolean; why?: string }>({});
  if (!turn) return null;
  const take = async () => {
    setState({ busy: true });
    try {
      const res = await hubRequest(`/api/v1/sessions/${turn}/file?path=${encodeURIComponent(path)}`, { headers: { "X-Alex-Web": "1" } });
      if (!res.ok) throw new Error((await res.text()).trim());
      const link = document.createElement("a");
      link.href = URL.createObjectURL(await res.blob());
      link.download = fileName(res.headers.get("Content-Disposition")) ?? path.split("/").at(-1)!;
      link.click();
      window.setTimeout(() => URL.revokeObjectURL(link.href), 60_000);
      setState({});
    } catch (e) {
      // 浏览器自己的报错是英文的：没连上，或者取到一半断了。
      setState({ why: e instanceof TypeError ? t`没有取完，请再试一次。` : (e as Error).message });
    }
  };
  return (
    <>
      <button
        type="button"
        disabled={state.busy}
        onClick={() => void take()}
        data-file-in-code={small || undefined}
        aria-label={small ? t`下载` : undefined}
        title={small ? t`下载` : undefined}
        className={`whitespace-nowrap text-[12px] disabled:opacity-60 pointer-coarse:py-2 ${small ? "alex-fade-in px-1 align-middle text-[var(--ink-3)] hover:text-[var(--ink)] pointer-coarse:px-2" : "text-[var(--working-fg)] hover:underline"}`}
      >
        {state.busy ? t`正在取…` : small ? <Download className="size-3" strokeWidth={1.75} /> : t`下载`}
      </button>
      {!small && " "}
      {state.why && <span role="alert" className="text-[12px] text-[var(--danger-fg)]">{state.why} </span>}
    </>
  );
}
