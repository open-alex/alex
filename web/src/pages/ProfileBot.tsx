import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ExternalLink, QrCode } from "lucide-react";
import { useEffect, useState } from "react";
import type { FeishuRegisterStartResponse } from "@/api/client";
import { profilesApi, type ProfileInfo } from "@/api/profiles";
import { AlertDialog } from "@/components/affect/dialog-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Switch } from "@/components/affect/switch-clean";
import { maskSecretId } from "./FeishuAccess";
import { ProfileState } from "./ProfilesPage";

const quiet = "m-0 text-[12.5px] leading-relaxed text-[var(--ink-2)]";
const alarm = "m-0 text-[12.5px] leading-relaxed text-[var(--danger-fg)]";

/** 扫码建应用。二维码由服务端画好，这里按它给的间隔问结果。 */
function Scan({ profile, onEnd }: { profile: ProfileInfo; onEnd: () => void }) {
  const qc = useQueryClient();
  const [code, setCode] = useState<FeishuRegisterStartResponse>();
  const [problem, setProblem] = useState("");
  const [now, setNow] = useState(() => Date.now());
  const begin = useMutation({
    mutationFn: () => profilesApi.scan(profile.id),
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
      const res = await profilesApi.scanned(profile.id, code.session_id).catch((e: Error) => ({ status: "failed", error: e.message, interval_sec: wait }));
      if (closed) return;
      if (res.status === "completed") {
        await qc.invalidateQueries({ queryKey: ["profiles"] });
        onEnd();
      } else if (res.status === "pending") {
        timer = window.setTimeout(() => void ask(res.interval_sec ?? wait), (res.interval_sec ?? wait) * 1000);
      } else {
        setCode(undefined);
        setProblem(res.status === "denied" ? t`你在飞书里取消了。` : res.status === "expired" ? t`二维码过期了。` : (res.error ?? t`没有建成。`));
      }
    };
    timer = window.setTimeout(() => void ask(code.interval_sec), code.interval_sec * 1000);
    const clock = window.setInterval(() => setNow(Date.now()), 1000);
    return () => { closed = true; clearTimeout(timer); clearInterval(clock); };
  }, [code, profile.id, qc, onEnd]);

  if (!code) {
    return (
      <div className="flex flex-col gap-3">
        <p role={problem ? "alert" : "status"} className={problem ? alarm : quiet}>{problem || t`正在取二维码…`}</p>
        <div className="flex gap-2">
          {problem && <Button size="sm" onClick={() => start()} loading={begin.isPending}>{t`重新取二维码`}</Button>}
          <Button size="sm" variant="ghost" onClick={onEnd}>{t`取消`}</Button>
        </div>
      </div>
    );
  }
  const left = Math.max(0, Math.floor((Date.parse(code.expires_at) - now) / 1000));
  return (
    <div className="flex flex-col gap-3">
      <div
        role="img"
        aria-label={t`建机器人的二维码`}
        className="mx-auto size-[176px] rounded-lg border border-[var(--border)] bg-white p-1 [&>svg]:size-full"
        // 服务端用确认链接画的，不含别处来的内容。
        dangerouslySetInnerHTML={{ __html: code.qr_svg }}
      />
      <p className={quiet}>{t`用你自己的飞书扫码，谁扫的机器人就认谁。名字和头像在打开的页面里改。`}</p>
      <div className="flex flex-wrap items-center gap-2">
        <a
          href={code.create_url}
          target="_blank"
          rel="noopener noreferrer"
          className="inline-flex h-7 items-center gap-1.5 rounded-lg bg-[var(--primary)] px-3 text-[12px] font-medium text-[var(--on-primary)] no-underline hover:bg-[var(--primary-hover)]"
        >
          {t`在飞书里打开`}<ExternalLink className="size-3.5" strokeWidth={1.75} />
        </a>
        <Button size="sm" variant="ghost" onClick={onEnd}>{t`取消`}</Button>
        <span className="ml-auto font-mono text-[11.5px] tabular-nums text-[var(--ink-3)]">{`${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}`}</span>
      </div>
    </div>
  );
}

export function ProfileBot({ profile }: { profile: ProfileInfo }) {
  const qc = useQueryClient();
  const [scanning, setScanning] = useState(false);
  const [replacing, setReplacing] = useState(false);
  const [end] = useState(() => () => setScanning(false));
  const enable = useMutation({
    mutationFn: (on: boolean) => profilesApi.enable(profile.id, on),
    onSuccess: (list) => qc.setQueryData(["profiles"], list),
    onError: () => qc.invalidateQueries({ queryKey: ["profiles"] }), // 开关可能已经拨过去了，只是正在答的那一轮没停下来
  });
  const bot = profile.bot;
  return (
    <Card as="section" aria-label={t`飞书机器人`}>
      <CardHeader titleAs="h2" title={t`飞书机器人`} action={<ProfileState profile={profile} />} />
      <CardContent className="flex flex-col gap-3">
        {scanning ? (
          <Scan profile={profile} onEnd={end} />
        ) : !bot ? (
          <>
            <p className={quiet}>{t`扫一次码，飞书就给这份 profile 建一个新的机器人，建好自动连上。`}</p>
            <Button className="self-start" size="sm" variant="primary" icon={<QrCode className="size-3.5" strokeWidth={1.75} />} onClick={() => setScanning(true)}>{t`扫码建机器人`}</Button>
          </>
        ) : (
          <>
            <Switch
              size="sm"
              placement="end"
              label={t`启用`}
              description={t`停用后它断开，不再回话，正在答的也停掉。内容都留着。`}
              checked={profile.enabled}
              disabled={enable.isPending}
              onChange={(e) => enable.mutate(e.target.checked)}
            />
            {bot.problem && <p role="alert" className={bot.state === "failed" ? alarm : quiet}>{t`连不上飞书：${bot.problem}`}</p>}
            {bot.state === "waiting" && <p className={quiet}>{t`「渠道」页的主机器人没有连着。它连上以后，这个会跟着连上。`}</p>}
            {bot.state === "connected" && (
              <p className={quiet}>
                {bot.stranger
                  ? t`现在能私聊它，但它认不出你：不带你的记忆，只能看，不能替你改东西。到「渠道」页把主机器人接成长连接，并填上你的飞书账号，它就认得你了。`
                  : t`现在就能私聊它。它记得你的事，也能替你做事，说「停下」就停。`}
              </p>
            )}
            {bot.nameless && <p role="alert" className={quiet}>{bot.nameless}</p>}
            <div className="flex flex-wrap items-center gap-2">
              {bot.state === "failed" && <Button size="sm" loading={enable.isPending} onClick={() => enable.mutate(true)}>{t`重新连接`}</Button>}
              <Button size="sm" variant="secondary" onClick={() => setReplacing(true)}>{t`换一个机器人`}</Button>
              <span className="ml-auto font-mono text-[11.5px] text-[var(--ink-3)]" title={bot.app_id}>{maskSecretId(bot.app_id)}</span>
            </div>
          </>
        )}
        {enable.error && <p role="alert" className={alarm}>{enable.error.message}</p>}
      </CardContent>
      <AlertDialog
        open={replacing}
        onOpenChange={setReplacing}
        title={t`换一个机器人？`}
        description={t`扫码建好新的以后，现在这个就断开，正在答的也停掉，它的密钥也会删掉。飞书里的旧应用要你自己到开发者后台删。`}
        confirmLabel={t`去扫码`}
        cancelLabel={t`取消`}
        onConfirm={() => setScanning(true)}
      />
    </Card>
  );
}
