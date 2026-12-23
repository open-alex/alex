import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useLocation } from "wouter";
import { blankProfile, profilesApi, type OldBot, type ProfileInfo } from "@/api/profiles";
import { Button } from "@/components/affect/button-clean";
import { maskSecretId } from "./FeishuAccess";

const alarm = "m-0 text-[12.5px] leading-relaxed text-[var(--danger-fg)]";

/** 升级后没有接上的机器人，扫过码或者说了不要才从这里消失。 */
export function OldBots({ profiles }: { profiles: ProfileInfo[] }) {
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const old = useQuery({ queryKey: ["profiles", "old-bots"], queryFn: profilesApi.oldBots, retry: false });
  const scan = useMutation({
    mutationFn: async (bot: OldBot) => {
      const same = profiles.find((p) => p.name === bot.name);
      if (same?.bot) return navigate("/profiles/new");
      const id = same?.id ?? (await profilesApi.create({ ...blankProfile, name: bot.name, base: 0, style_of: "", sources_of: "" })).id;
      await qc.invalidateQueries({ queryKey: ["profiles"] });
      navigate("/profiles/" + id, { state: { scan: true } });
    },
  });
  const dismiss = useMutation({
    mutationFn: (bot: OldBot) => profilesApi.dismissOldBot(bot.app_id),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["profiles"] }),
  });
  const busy = scan.isPending || dismiss.isPending;
  const problem = old.error ?? scan.error ?? dismiss.error;
  if (!old.data?.length) return problem && <p role="alert" className={alarm}>{problem.message}</p>;
  return (
    <section aria-label={t`升级后要重新扫码才能接着用`} className="overflow-hidden rounded-xl border border-[var(--border)] bg-[var(--surface)]">
      <div className="flex flex-col gap-1 px-4 py-3">
        <h2 className="m-0 text-[13px] font-semibold">{t`升级后要重新扫码才能接着用`}</h2>
        <p className="m-0 text-[12.5px] leading-relaxed text-[var(--ink-2)]">{t`这些机器人现在没有连着。扫码会建一个新的，先只能私聊。飞书里的旧应用还在，要你自己到开发者后台删。`}</p>
        {problem && <p role="alert" className={alarm}>{problem.message}</p>}
      </div>
      <ul className="m-0 list-none divide-y divide-[var(--hairline)] border-t border-[var(--hairline)] p-0">
        {old.data.map((bot) => (
          <li key={bot.app_id} className="flex items-center gap-2 px-4 py-2.5 text-[13px]">
            <div className="min-w-0 flex-1 md:flex md:items-baseline md:gap-2.5">
              <div className="truncate font-medium">{bot.name}</div>
              <div className="shrink-0 truncate font-mono text-[11.5px] text-[var(--ink-3)]" title={bot.app_id}>{maskSecretId(bot.app_id)}</div>
            </div>
            <Button size="sm" variant="ghost" disabled={busy} aria-label={t`不要了：${bot.name}`} onClick={() => { scan.reset(); dismiss.mutate(bot); }}>{t`不要了`}</Button>
            <Button size="sm" variant="secondary" disabled={busy} aria-label={t`去扫码：${bot.name}`} onClick={() => { dismiss.reset(); scan.mutate(bot); }}>{t`去扫码`}</Button>
          </li>
        ))}
      </ul>
    </section>
  );
}
