import { t } from "@lingui/core/macro";
import { useMutation } from "@tanstack/react-query";
import { ExternalLink } from "lucide-react";
import { useEffect, useState } from "react";
import type { FeishuRegisterPollResponse, FeishuRegisterStartResponse } from "@/api/client";
import { Button } from "@/components/affect/button-clean";

const quiet = "m-0 text-[12.5px] leading-relaxed text-[var(--ink-2)]";
const alarm = "m-0 text-[12.5px] leading-relaxed text-[var(--danger-fg)]";

/** 扫码建应用，或者给已有的应用补权限（again）。二维码由服务端画好，这里按它给的间隔问结果。 */
export function FeishuScan({ again, begin: get, ask: look, onEnd }: {
  again?: boolean;
  begin: () => Promise<FeishuRegisterStartResponse>;
  ask: (session: string) => Promise<FeishuRegisterPollResponse>;
  onEnd: (done?: FeishuRegisterPollResponse) => void;
}) {
  const [calls] = useState({ get, look, onEnd });
  const [code, setCode] = useState<FeishuRegisterStartResponse>();
  const [problem, setProblem] = useState("");
  const [now, setNow] = useState(() => Date.now());
  const begin = useMutation({
    mutationFn: calls.get,
    onSuccess: (next) => { setProblem(""); setCode(next); },
    onError: (e: Error) => setProblem(e.message),
  });
  const { mutate: start } = begin;
  useEffect(() => start(), [start]);
  useEffect(() => {
    if (!code) return;
    let closed = false;
    let timer = 0;
    const ask = async (wait: number) => {
      const res = await calls.look(code.session_id).catch((e: Error) => ({ status: "failed", error: e.message, interval_sec: wait }));
      if (closed) return;
      if (res.status === "completed") {
        calls.onEnd(res);
      } else if (res.status === "pending") {
        timer = window.setTimeout(() => void ask(res.interval_sec ?? wait), (res.interval_sec ?? wait) * 1000);
      } else {
        setCode(undefined);
        setProblem(res.status === "denied" ? t`你在飞书里取消了。` : res.status === "expired" ? t`二维码过期了。` : (res.error ?? t`没有完成。`));
      }
    };
    timer = window.setTimeout(() => void ask(code.interval_sec), code.interval_sec * 1000);
    const clock = window.setInterval(() => setNow(Date.now()), 1000);
    return () => { closed = true; clearTimeout(timer); clearInterval(clock); };
  }, [code, calls]);

  if (!code) {
    return (
      <div className="flex flex-col gap-3">
        <p role={problem ? "alert" : "status"} className={problem ? alarm : quiet}>{problem || t`正在取二维码…`}</p>
        <div className="flex gap-2">
          {problem && <Button size="sm" onClick={() => start()} loading={begin.isPending}>{t`重新取二维码`}</Button>}
          <Button size="sm" variant="ghost" onClick={() => onEnd()}>{t`取消`}</Button>
        </div>
      </div>
    );
  }
  const left = Math.max(0, Math.floor((Date.parse(code.expires_at) - now) / 1000));
  return (
    <div className="flex flex-col gap-3">
      <div
        role="img"
        aria-label={again ? t`补权限的二维码` : t`建机器人的二维码`}
        className="mx-auto size-[176px] rounded-lg border border-[var(--border)] bg-white p-1 [&>svg]:size-full"
        // 服务端用确认链接画的，不含别处来的内容。
        dangerouslySetInnerHTML={{ __html: code.qr_svg }}
      />
      <p className={quiet}>{again
        ? t`用你自己的飞书扫码确认。机器人不换，群也不用重拉，只补上缺的。`
        : t`用你自己的飞书扫码，谁扫的机器人就认谁。名字和头像在打开的页面里改。`}</p>
      <div className="flex flex-wrap items-center gap-2">
        <a
          href={code.create_url}
          target="_blank"
          rel="noopener noreferrer"
          className="inline-flex h-7 items-center gap-1.5 rounded-lg bg-[var(--primary)] px-3 text-[12px] font-medium text-[var(--on-primary)] no-underline hover:bg-[var(--primary-hover)]"
        >
          {t`在飞书里打开`}<ExternalLink className="size-3.5" strokeWidth={1.75} />
        </a>
        <Button size="sm" variant="ghost" onClick={() => onEnd()}>{t`取消`}</Button>
        <span className="ml-auto font-mono text-[11.5px] tabular-nums text-[var(--ink-3)]">{`${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}`}</span>
      </div>
    </div>
  );
}
