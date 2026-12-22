import { useEffect, useRef, useState } from "react";
import { Eye, ShieldCheck } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { observeAccess, signIn, signOut, type Access } from "@/api/webAccess";
import { forgetTextDrafts } from "@/lib/composer";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { TextField } from "@/components/affect/text-field-clean";

const signedOut = new BroadcastChannel("alex.signed-out");

export function RemoteAccess() {
  const [access, setAccess] = useState<Access>();
  const [open, setOpen] = useState(false);
  const [identity, setIdentity] = useState("");
  const [token, setToken] = useState("");
  const [problem, setProblem] = useState("");
  const [pending, setPending] = useState(false);
  const verifying = useRef<AbortController | null>(null);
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

  if (!access?.remote) return null;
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
          ? "连接失败，请检查网络后重试。"
          : (err as Error).message,
      );
    } finally {
      if (!controller.signal.aborted) setPending(false);
    }
  };
  if (access.owner_session)
    return (
      <form
        className="flex items-center gap-2 border-b border-[var(--border)] bg-[var(--surface-l2)] px-4 py-1 text-xs"
        data-remote-access
        onSubmit={async (e) => {
          e.preventDefault();
          // 刷新会先到登录页，登录后回到这一页，输入框里写到一半的话还在。搜索和筛选条件不带回来。
          if (access.expired) return window.location.reload();
          try {
            const r = await fetch("/api/v1/auth/logout", {
              method: "POST",
              headers: { "X-Alex-Web": "1" },
              redirect: "error",
            });
            // 401 是登录早已过期，和退出了一样。
            if (!r.ok && r.status !== 401) throw new Error("退出失败");
            forgetTextDrafts();
            signedOut.postMessage("");
            window.location.replace("/");
          } catch {
            setProblem("退出失败，请重试。");
          }
        }}
      >
        <ShieldCheck size={14} />
        {access.expired ? (
          <span role="alert" className="flex-1">
            登录已过期，这一页不再更新
          </span>
        ) : (
          <span className="flex-1">已登录 · 本人</span>
        )}
        {problem && <span role="alert">{problem}</span>}
        <button type="submit" className="px-2 py-1 underline">
          {access.expired ? "重新登录" : "退出登录"}
        </button>
      </form>
    );
  const Icon = access.can_write ? ShieldCheck : Eye;
  return (
    <div
      className="flex min-w-0 shrink-0 items-center gap-2 border-b border-[var(--border)] bg-[var(--working-soft)] px-3 py-1.5 text-[12px] text-[var(--working-fg)] md:px-5"
      data-remote-access
    >
      <Icon className="size-3.5 shrink-0" />
      <span className="min-w-0 flex-1 truncate">
        {access.can_write
          ? `已登录 · ${access.id} · 可操作`
          : "远端只读 · 登录后可发消息和处理审批"}
      </span>
      <Button
        variant="secondary"
        size="sm"
        onClick={() => {
          if (access.can_write) {
            signOut();
            qc.removeQueries({ queryKey: ["principals"] });
          } else setOpen(true);
        }}
      >
        {access.can_write ? "退出登录" : "登录"}
      </Button>
      <Dialog
        open={open}
        onOpenChange={(value) => {
          if (!value) close();
        }}
        size="sm"
        title="登录当前实例"
        description="使用已登记的身份和访问令牌。仅保留在当前页面，刷新或退出即清除。"
        footer={
          <div className="flex gap-2">
            <Button variant="secondary" onClick={close}>
              取消
            </Button>
            <Button
              onClick={() => void verify()}
              loading={pending}
              disabled={!identity.trim() || !token.trim()}
            >
              登录
            </Button>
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
            label="身份 ID"
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            maxLength={128}
            disabled={pending}
            value={identity}
            onChange={(e) => setIdentity(e.target.value)}
          />
          <TextField
            label="访问令牌"
            type="password"
            autoComplete="off"
            spellCheck={false}
            maxLength={4096}
            disabled={pending}
            value={token}
            onChange={(e) => setToken(e.target.value)}
          />
          {location.protocol === "http:" && (
            <p className="text-[12px] text-[var(--ink-3)]">
              当前使用 HTTP，请确认连接已通过可信的加密组网保护。
            </p>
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
