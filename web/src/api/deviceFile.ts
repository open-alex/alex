import { t } from "@lingui/core/macro";
import { HubError, hubRequest } from "./webAccess";

/** 一轮里提到的文件，从那一轮的设备上取。have 是手上那一份的 ETag，没变过就回 304，不带内容。 */
export async function fetchFile(turn: string, path: string, { signal, have }: { signal?: AbortSignal; have?: string } = {}) {
  const res = await hubRequest(`/api/v1/sessions/${turn}/file?path=${encodeURIComponent(path)}`, {
    headers: { "X-Alex-Web": "1", ...(have && { "If-None-Match": have }) },
    signal,
  });
  if (!res.ok && res.status !== 304) throw new HubError((await res.text()).trim(), res.status);
  return res;
}

/** 浏览器自己的报错是英文的：没连上，或者取到一半断了。 */
export const whyNot = (e: unknown) => (e instanceof TypeError ? t`没有取完，请再试一次。` : (e as Error).message);
