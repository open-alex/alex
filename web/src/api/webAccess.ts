import { t } from "@lingui/core/macro";
import { useSyncExternalStore } from "react";
import { noteRevision } from "./revision";
export type Access = {
  remote: boolean;
  can_write?: boolean;
  owner_session?: boolean;
  expired?: boolean;
  id?: string;
  role?: string;
};
type Credential = { id: string; token: string };

// A capability for this page only. Keep it out of React Query, URLs, logs,
// cookies, browser storage, and the public event stream.
let credential: Credential | undefined;
let access: Access | undefined;
let listener: ((mode: Access, prompt?: string) => void) | undefined;
/** 这一页是从域名打开的。 */
export const atDomain = () => !!access?.remote;
const guest: Access = { remote: true, can_write: false };

// React to expiry and sign-out without sharing the credential with any page.
const pageListeners = new Set<() => void>();
function updateAccess(mode?: Access) {
  access = mode;
  for (const changed of pageListeners) changed();
}
/** 谁在用这一页变了就叫一声：登录、退出、过期。 */
export function watchPage(changed: () => void) {
  pageListeners.add(changed);
  return () => { pageListeners.delete(changed); };
}
/** 这一页是本人在用。 */
export const onOwnerPage = () => !!access && !credential && !access.expired &&
  (access.remote ? access.owner_session === true : ["127.0.0.1", "localhost", "[::1]"].includes(location.hostname));
export const useOwnerPage = () => useSyncExternalStore(watchPage, onOwnerPage);
const signedIn = () => !!access?.remote && !!access.owner_session && !access.expired;
/** 本人从域名登录着，还没过期。菜单里这时才有退出登录。 */
export const useSignedIn = () => useSyncExternalStore(watchPage, signedIn);

function headersFor(identity: Credential, headers?: HeadersInit) {
  const next = new Headers(headers);
  next.set("X-Alex-Principal", identity.id);
  next.set("Authorization", "Bearer " + identity.token);
  return next;
}

function ask(identity?: Credential, signal?: AbortSignal) {
  return fetch("/api/v1/web/access", {
    headers: identity ? headersFor(identity) : undefined,
    cache: "no-store",
    redirect: "error",
    signal,
  });
}

async function check(
  identity?: Credential,
  signal?: AbortSignal,
): Promise<Access> {
  const res = await ask(identity, signal);
  if (res.status === 401) throw new Error(t`身份或令牌无效，请核对后重试。`);
  if (!res.ok) throw new Error(t`暂时无法核对身份，请稍后重试。`);
  return res.json();
}

export function observeAccess(onChange: NonNullable<typeof listener>) {
  listener = onChange;
  const controller = new AbortController();
  void check(undefined, controller.signal)
    .then((value) => {
      if (controller.signal.aborted || credential) return;
      updateAccess(value);
      onChange(value);
    })
    .catch(() => {
      /* Writes still require server-side authorization. */
    });
  window.addEventListener("pagehide", signOut);
  return () => {
    controller.abort();
    window.removeEventListener("pagehide", signOut);
    listener = undefined;
    credential = undefined;
    updateAccess(undefined);
  };
}

let asking: ReturnType<typeof askLogin> | undefined;
const loggedIn = new Set<() => void>();

/** 登录过期以后又登录了，不管是在哪个窗口。 */
export function onLoggedIn(fn: () => void) {
  loggedIn.add(fn);
  return () => { loggedIn.delete(fn); };
}

/** 实时更新重连前先问一次。登录过期时顶部会写明，调用方就别再连了。同时来问的只问一次。 */
export const checkLogin = () => (asking ??= askLogin().finally(() => (asking = undefined)));

/** 已经知道登录过期了。 */
export const loginExpired = () => !!access?.expired;

async function askLogin(): Promise<"ok" | "expired" | "down"> {
  let value: Access;
  try {
    const res = await ask(undefined, AbortSignal.timeout(10_000));
    if (res.status === 401)
      value = { remote: true, owner_session: true, expired: true };
    else if (res.ok) value = await res.json();
    else return "down";
  } catch {
    return "down";
  }
  const back = loginExpired() && !value.expired;
  if (!credential) {
    updateAccess(value);
    listener?.(value);
  }
  if (back) for (const fn of loggedIn) fn();
  return value.expired ? "expired" : "ok";
}

export async function signIn(id: string, token: string, signal: AbortSignal) {
  const identity = { id: id.trim(), token: token.trim() };
  if (!/^[!-~]+$/.test(identity.id) || !/^[!-~]+$/.test(identity.token)) {
    throw new Error(t`请检查身份 ID 和令牌，去掉空格或特殊字符。`);
  }
  const value = await check(identity, signal);
  if (signal.aborted) return;
  if (!value.remote || value.id !== identity.id)
    throw new Error(t`请核对当前实例与登记身份。`);
  if (!value.can_write)
    throw new Error(t`这个身份只有查看权限。请使用可操作的身份登录。`);
  credential = identity;
  updateAccess(value);
  listener?.(value);
}

export function signOut() {
  credential = undefined;
  if (access?.remote) {
    updateAccess(guest);
    listener?.(guest);
  }
}

export interface HostChoice {
  reason: string;
  current: string;
  harness: string;
  model?: string;
  effort?: string;
  hosts: { node: string; dir: string }[];
}

/** status 是 0 时，请求发出去了，没有收到回音，办没办成不知道。 */
export class HubError extends Error {
  constructor(text: string, readonly status: number, readonly hostChoice?: HostChoice) {
    super(text);
  }
}

export const noReply = (e: unknown) => e instanceof HubError && e.status === 0;

/** 根本没连上，或者只有中间的代理回了话。 */
export const unreached = (e: unknown) => e instanceof HubError && (e.status <= 0 || [502, 503, 504].includes(e.status));

/** Alex 回过话说没办。没连上、没等到、代理等不及了，都不算，那样办没办成不知道。 */
export const answered = (e: unknown) => !(e instanceof HubError) || (e.status >= 400 && ![502, 504].includes(e.status));

export async function hubRequest(path: string, init: RequestInit = {}) {
  const url = new URL(path, window.location.origin);
  if (
    url.origin !== window.location.origin ||
    !url.pathname.startsWith("/api/v1/")
  ) {
    throw new Error(t`仅支持当前实例的接口。`);
  }
  const write =
    !["GET", "HEAD", "OPTIONS"].includes(init.method?.toUpperCase() ?? "GET") ||
    url.pathname.startsWith("/api/v1/channels/feishu/register/");
  const identity = credential;
  const needsLogin = (expired: boolean) => {
    const text = expired
      ? t`登录已失效，操作未执行。请重新登录。`
      : t`当前为远端只读，登录后请重新操作。`;
    if (identity === credential) {
      credential = undefined;
      updateAccess(guest);
      listener?.(guest, text);
    }
    return new Error(t`操作未执行。请在登录后重试。`);
  };
  if (write && access?.remote && !identity && !access.owner_session)
    throw needsLogin(false);
  if (write) {
    const headers = new Headers(init.headers);
    headers.set("X-Alex-Web", "1");
    init = { ...init, headers };
  }
  const expired = loginExpired();
  // 路由取消与网络超时都要保留。连接半断时，后续更新还在等这次读取结束。
  const deadline = write ? undefined : AbortSignal.timeout(60_000);
  const signal = deadline && init.signal
    ? AbortSignal.any?.([init.signal, deadline]) ?? init.signal
    : init.signal ?? deadline;
  const response = await fetch(path, {
    ...init,
    signal,
    ...(identity && {
      headers: headersFor(identity, init.headers),
      redirect: "error" as const,
      cache: "no-store" as const,
    }),
  }).catch((error: unknown) => {
    // 主动取消的照原样抛出；连不上时浏览器只给一句英文。
    const late = (error as Error).name === "TimeoutError";
    if (late && write) throw new HubError(t`没收到回音，不知道办成没有。先看一眼现在的样子，再决定要不要重来`, 0);
    if (error instanceof TypeError || (late && deadline?.aborted)) throw new HubError(t`没有连上 Alex，请检查网络后再试`, navigator.onLine ? 0 : -1);
    throw error;
  });
  if (
    response.status === 403 &&
    response.headers.get("X-Alex-Access") === "login-required"
  ) {
    throw needsLogin(!!identity);
  }
  // 实时更新还连着时，过期是在这里先发现的。别处重新登录过，下一次读到就收回。
  if (response.ok && expired) void checkLogin();
  if (response.ok && !write) noteRevision(response);
  if (
    response.status === 401 &&
    response.headers.get("X-Alex-Access") === "session-expired"
  ) {
    if (access?.owner_session && !loginExpired()) void checkLogin();
    throw new Error(t`登录已过期。请刷新页面登录，未重新发送操作。`);
  }
  return response;
}
