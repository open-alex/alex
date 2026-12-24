import { t } from "@lingui/core/macro";
import { createContext, use, useState } from "react";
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

/** 把回答里提到的文件从那台设备取回来。能不能给由设备决定，不给时原样说原因。 */
export function DeviceFile({ path }: { path: string }) {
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
        className="whitespace-nowrap text-[12px] text-[var(--working-fg)] hover:underline disabled:opacity-60 pointer-coarse:py-2"
      >
        {state.busy ? t`正在取…` : t`下载`}
      </button>{" "}
      {state.why && <span role="alert" className="text-[12px] text-[var(--danger-fg)]">{state.why} </span>}
    </>
  );
}
