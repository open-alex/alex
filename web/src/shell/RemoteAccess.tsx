import { t } from "@lingui/core/macro";
import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useMedia } from "@/lib/useMedia";
import { CloudOff, Eye, ShieldAlert, ShieldCheck } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { observeAccess, signIn, signOut, type Access } from "@/api/webAccess";
import { forgetTextDrafts } from "@/lib/composer";
import { clockTime } from "@/lib/workStatus";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { toast } from "@/components/shell/Toast";
import { TextField } from "@/components/affect/text-field-clean";

const signedOut = new BroadcastChannel("alex.signed-out");

/** lost 是连不上，不然就只有进度没读到。readAt 是最后一次读到的时间，还没读到过是 0。told 是这一页自己写明了，这里只留着位置。 */
type Trouble = { lost: boolean; readAt: number; told?: boolean };

/** 连不上的时候写什么，下面是几点的内容。 */
export function cutWords(readAt: number) {
  const at = clockTime(new Date(readAt).toISOString());
  return readAt ? t`连不上 Alex，下面是 ${at} 的内容，正在重连` : t`连不上 Alex，正在重连`;
}

function Cut({ lost, readAt, told }: Trouble) {
  const at = clockTime(new Date(readAt).toISOString());
  if (told) return <span className="flex-1" />;
  return (
    <span role="status" {...{ [lost ? "data-connection-lost" : "data-progress-stale"]: true }} className="alex-fade-in flex min-w-0 flex-1 items-center gap-2 text-[var(--ink)]">
      <CloudOff className="size-3.5 shrink-0 text-[var(--attention)]" strokeWidth={1.75} />
      {lost
        ? cutWords(readAt)
        : readAt ? t`进度没读到，等你的事停在 ${at}` : t`进度没读到，不知道有没有事在等你`}
    </span>
  );
}

/** 刷新会先到登录页，登录后回到这一页，输入框里写到一半的话还在。搜索和筛选条件不带回来。 */
function Expired() {
  return (
    <>
      <ShieldAlert className="size-3.5 shrink-0 text-[var(--attention-fg)]" />
      <span role="alert" className="min-w-0 flex-1 font-medium text-[var(--attention-fg)]">{t`登录已过期，这一页不再更新`}</span>
      <button type="button" className="shrink-0 px-2 py-1 underline" onClick={() => window.location.reload()}>{t`重新登录`}</button>
    </>
  );
}

/** 本人退出登录，开着的别的标签页一起退。 */
export async function leave() {
  try {
    const r = await fetch("/api/v1/auth/logout", { method: "POST", headers: { "X-Alex-Web": "1" }, redirect: "error" });
    // 401 是登录早已过期，和退出了一样。
    if (!r.ok && r.status !== 401) throw new Error(r.statusText);
    forgetTextDrafts();
    signedOut.postMessage("");
    window.location.replace("/");
  } catch {
    toast(t`退出失败，请重试。`, { bad: true });
  }
}

/** 设置里的「登录」打开的是同一个框。 */
let openLogin: (() => void) | undefined;
export const askToSignIn = () => openLogin?.();

export function RemoteAccess({ trouble, toolbar }: { trouble?: Trouble; toolbar?: HTMLElement | null }) {
  // Wide windows have room in the top bar. Narrow screens and non-owner
  // login forms have their own row.
  const wide = useMedia("(min-width: 1320px)");
  const [access, setAccess] = useState<Access>();
  const [open, setOpen] = useState(false);
  const [identity, setIdentity] = useState("");
  const [token, setToken] = useState("");
  const [problem, setProblem] = useState("");
  const [pending, setPending] = useState(false);
  const verifying = useRef<AbortController | null>(null);
  useEffect(() => {
    openLogin = () => setOpen(true);
    return () => { openLogin = undefined; };
  }, []);
  const qc = useQueryClient();

  useEffect(
    () =>
      observeAccess((mode, prompt) => {
        setAccess(mode);
        if (prompt) {
          setProblem(prompt);
          setOpen(true);
        }
      }),
    [],
  );
  useEffect(() => () => verifying.current?.abort(), []);
  useEffect(() => {
    signedOut.onmessage = () => {
      forgetTextDrafts();
      window.location.reload();
    };
    return () => {
      signedOut.onmessage = null;
    };
  }, []);

  const cut = trouble && !access?.expired && <Cut {...trouble} />;
  const owner = !!access?.remote && !!access.owner_session;
  // 本机打开，或者本人登录着，平时没有这一条。退出登录在菜单里，登录过期了在这里写明。
  if (!access?.remote || owner) {
    const note = access?.expired ? <Expired /> : !trouble?.told && cut;
    const mark = owner && note ? { "data-remote-access": "" } : {};
    if (owner && wide && toolbar) return note ? createPortal(<div {...mark}>{note}</div>, toolbar) : null;
    // 慢慢推开和收起，不让下面的内容猛地一跳。
    return (
      <div className={"grid shrink-0 transition-[grid-template-rows,visibility] duration-200 ease-[var(--aui-ease)] motion-reduce:transition-none " + (note ? "grid-rows-[1fr]" : "invisible grid-rows-[0fr]")}>
        <div className="min-h-0 overflow-hidden">
          <div {...mark} className={"flex min-h-8 items-center gap-2 border-b border-[var(--border)] px-4 text-xs " + (access?.expired ? "bg-[var(--attention-soft)]" : "bg-[var(--surface-l2)]")}>{note}</div>
        </div>
      </div>
    );
  }
  const close = () => {
    verifying.current?.abort();
    setPending(false);
    setOpen(false);
    setIdentity("");
    setToken("");
    setProblem("");
  };
  const verify = async () => {
    if (pending || !identity.trim() || !token.trim()) return;
    const controller = new AbortController();
    verifying.current = controller;
    setPending(true);
    setProblem("");
    try {
      await signIn(identity, token, controller.signal);
      if (controller.signal.aborted) return;
      close();
      void qc.invalidateQueries({ queryKey: ["principals"] });
    } catch (err) {
      if (controller.signal.aborted) return;
      setToken("");
      setProblem(
        err instanceof TypeError
          ? t`连接失败，请检查网络后重试。`
          : (err as Error).message,
      );
    } finally {
      if (!controller.signal.aborted) setPending(false);
    }
  };
  const Icon = access.can_write ? ShieldCheck : Eye;
  return (
    <div
      className="flex min-w-0 shrink-0 items-center gap-2 border-b border-[var(--border)] bg-[var(--working-soft)] px-3 py-1.5 text-[12px] text-[var(--working-fg)] md:px-5"
      data-remote-access
    >
      {cut || (
        <>
          <Icon className="size-3.5 shrink-0" />
          <span className="min-w-0 flex-1 truncate">
            {access.can_write
              ? t`已登录 · ${access.id ?? ""} · 可操作`
              : t`远端只读 · 登录后可发消息和处理审批`}
          </span>
        </>
      )}
      <Button
        variant="secondary"
        size="sm"
        className={cut ? "invisible" : undefined}
        onClick={() => {
          if (access.can_write) {
            signOut();
            qc.removeQueries({ queryKey: ["principals"] });
          } else setOpen(true);
        }}
      >
        {access.can_write ? t`退出登录` : t`登录`}
      </Button>
      <Dialog
        open={open}
        onOpenChange={(value) => {
          if (!value) close();
        }}
        size="sm"
        title={t`登录当前实例`}
        description={t`使用已登记的身份和访问令牌。仅保留在当前页面，刷新或退出即清除。`}
        footer={
          <div className="flex gap-2">
            <Button variant="secondary" onClick={close}>{t`取消`}</Button>
            <Button
              onClick={() => void verify()}
              loading={pending}
              disabled={!identity.trim() || !token.trim()}
            >{t`登录`}</Button>
          </div>
        }
      >
        <div
          className="flex flex-col gap-3"
          onKeyDown={(e) => {
            if (
              e.key === "Enter" &&
              !e.nativeEvent.isComposing &&
              e.target instanceof HTMLInputElement
            ) {
              e.preventDefault();
              void verify();
            }
          }}
        >
          <TextField
            label={t`身份 ID`}
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            maxLength={128}
            disabled={pending}
            value={identity}
            onChange={(e) => setIdentity(e.target.value)}
          />
          <TextField
            label={t`访问令牌`}
            type="password"
            autoComplete="off"
            spellCheck={false}
            maxLength={4096}
            disabled={pending}
            value={token}
            onChange={(e) => setToken(e.target.value)}
          />
          {location.protocol === "http:" && (
            <p className="text-[12px] text-[var(--ink-3)]">{t`当前使用 HTTP，请确认连接已通过可信的加密组网保护。`}</p>
          )}
          {problem && (
            <p role="alert" className="text-[13px] text-[var(--danger-fg)]">
              {problem}
            </p>
          )}
        </div>
      </Dialog>
    </div>
  );
}
