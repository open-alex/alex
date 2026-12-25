import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { QrCode } from "lucide-react";
import { useState } from "react";
import { profilesApi, type ProfileInfo } from "@/api/profiles";
import { AlertDialog } from "@/components/affect/dialog-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Switch } from "@/components/affect/switch-clean";
import { maskSecretId } from "./FeishuAccess";
import { FeishuScan } from "./FeishuScan";
import { ProfileState } from "./ProfilesPage";

const quiet = "m-0 text-[12.5px] leading-relaxed text-[var(--ink-2)]";
const alarm = "m-0 text-[12.5px] leading-relaxed text-[var(--danger-fg)]";

export function ProfileBot({ profile }: { profile: ProfileInfo }) {
  const qc = useQueryClient();
  const [scanning, setScanning] = useState(false);
  const [replacing, setReplacing] = useState(false);
  const end = async (done: boolean) => {
    if (done) await qc.invalidateQueries({ queryKey: ["profiles"] });
    setScanning(false);
  };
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
          <FeishuScan begin={() => profilesApi.scan(profile.id)} ask={(session) => profilesApi.scanned(profile.id, session)} onEnd={(done) => void end(!!done)} />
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
