import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Link } from "wouter";
import { groupsApi, type GroupInfo, type GroupsInfo } from "@/api/groups";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { AlertDialog } from "@/components/affect/dialog-clean";
import { Switch } from "@/components/affect/switch-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { formatTokens } from "@/components/models/modelUtils";
import { linkClass } from "@/components/OwnerList";
import { language } from "@/i18n";

const quiet = "m-0 text-[12px] leading-relaxed text-[var(--ink-3)]";
const alarm = "m-0 text-[12px] text-[var(--danger-fg)]";
const notice = "m-0 rounded-lg bg-[var(--attention-soft)] px-3 py-2 text-[12px] leading-relaxed text-[var(--attention-fg)]";

/** 旧的主机器人要去飞书后台补的，见 feishu_registration.go。 */
const goings = ["im.chat.member.bot.added_v1", "im.chat.member.bot.deleted_v1", "im.chat.disbanded_v1"];

export const useGroups = () => useQuery({ queryKey: ["groups"], queryFn: groupsApi.list, refetchInterval: 10_000 });

/** 群里现在答不了的原因，本人动手才能好。 */
export function CannotAnswer({ groups: { problem, his_alone } }: { groups: GroupsInfo }) {
  const where = his_alone.join(language === "en" ? ", " : "、");
  return (
    <>
      {problem && (
        <p role="alert" className={notice}>{t`现在哪个群都不回答：${problem}`} <Link href="/settings?section=judge" className={linkClass}>{t`去开分类器`}</Link></p>
      )}
      {where && (
        <p role="status" className={notice}>{t`${where} 上的 Claude 没有能用来回答别人的登录，存在系统钥匙串里的读不到。在那台设备上运行 claude setup-token，把得到的 token 设成设备程序的环境变量 CLAUDE_CODE_OAUTH_TOKEN。没设之前由 Codex 来答，选了仓库的机器人档案答不了。`}</p>
      )}
    </>
  );
}

/** 改完以后，答复里就是新的清单。主机器人的群记在飞书配置里，那份也要重读。 */
function useChange<T>(change: (arg: T) => Promise<GroupsInfo>) {
  const qc = useQueryClient();
  return useMutation({
    scope: { id: "groups" },
    mutationFn: change,
    onSuccess: async (now) => {
      await qc.cancelQueries({ queryKey: ["groups"] }); // 保存前就发出的刷新带着旧清单，别让它盖回来
      qc.setQueryData(["groups"], now);
      void qc.invalidateQueries({ queryKey: ["feishu"] });
    },
  });
}

const used = ({ answered, tokens }: GroupInfo["today"]) => (tokens ? t`${answered} 次 · ${formatTokens(tokens)} token` : t`${answered} 次`);

function Group({ group, mute }: { group: GroupInfo; mute: boolean }) {
  const voice = useChange((mode: string) => groupsApi.voice(group, mode));
  const turn = useChange((open: boolean) => groupsApi.turn(group, open));
  const join = useChange((on: boolean) => groupsApi.unasked(group, on));
  const { open, off, unasked } = group;
  const added = group.added_by === "you" ? t`你拉进去的` : group.added_by ? t`同事拉进去的` : "";
  return (
    <li data-group={group.chat_id} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1.5 px-3.5 py-2.5 sm:grid-cols-[minmax(0,1fr)_auto_auto]">
      <div className="min-w-0">
        <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
          <span className="min-w-0 text-[13px] font-medium text-[var(--ink)] [overflow-wrap:anywhere]">{group.name || t`没取到群名`}</span>
          <Badge size="sm" tone={!open || off || mute || ["other","silent"].includes(group.voice) ? "neutral" : "success"} dot>{off ? t`机器人停用着` : group.voice === "silent" ? t`全群静默` : group.voice === "other" ? t`无发言权` : !open ? t`关着` : mute ? t`开着` : t`@ 它就回答`}</Badge>
        </div>
        <div className={quiet + " [overflow-wrap:anywhere]"}>{[group.by, added, group.chat_id].filter(Boolean).join(" · ")}</div>
      </div>
      <dl className="m-0 grid grid-cols-[auto_auto] gap-x-2 text-[12px] tabular-nums text-[var(--ink-2)] max-sm:order-last max-sm:col-span-2 max-sm:justify-start sm:text-right">
        <dt className="text-[var(--ink-3)]">{t`今天`}</dt><dd className="m-0">{used(group.today)}</dd>
        <dt className="text-[var(--ink-3)]">{t`近 7 天`}</dt><dd className="m-0">{used(group.week)}</dd>
      </dl>
      <Button size="sm" variant="secondary" loading={turn.isPending} onClick={() => turn.mutate(!open)}>{open ? t`关掉这个群` : t`打开`}</Button>
      {open && (
        <div className="col-span-full flex flex-col gap-1.5">
          <label className={quiet}>{t`本群发言身份`}{" "}
            <select className="rounded-md border border-[var(--hairline)] bg-[var(--surface)] px-2 py-1" disabled={voice.isPending} value={group.voice} onChange={e => voice.mutate(e.target.value)}>
              <option value="auto">{t`按群规则，只答一次`}</option>
              <option value="only" disabled={off}>{t`仅此机器人`}</option>
              {group.voice === "other" && <option value="other" disabled>{t`已指定其他身份`}</option>}
              <option value="silent">{t`所有机器人静默`}</option>
            </select>
          </label>
          {voice.error && <p role="alert" className={alarm}>{voice.error.message}</p>}
          <Switch
            size="sm"
            label={t`没有 @ 也答`}
            description={t`有人提问，3 分钟没人回答，又归它管，它才接话。有人答了或你在群里说了话，它就不插话。`}
            checked={unasked}
            disabled={join.isPending || group.voice === "silent" || group.voice === "other"}
            onChange={(e) => join.mutate(e.target.checked)}
          />
          {unasked && <p className={quiet}>{t`它一直不接话，多半是应用收不到没有 @ 的消息：到飞书开放平台给这个应用开通「获取群组中所有消息」（im:message.group_msg），再发布一个版本。`}</p>}
        </div>
      )}
      {join.error && <p role="alert" className={alarm + " col-span-full"}>{t`没改成：${join.error.message}`}</p>}
      {turn.error && <p role="alert" className={alarm + " col-span-full"}>{t`没改成：${turn.error.message}`}</p>}
    </li>
  );
}

/** 自己的网段。填了以后，草稿里出现这些地址就算带出了设备在哪。 */
function Networks({ saved }: { saved: string[] }) {
  const qc = useQueryClient();
  const [words, setWords] = useState<string>();
  const save = useMutation({
    mutationFn: () => groupsApi.networks((words ?? "").split("\n")),
    onSuccess: async (networks) => {
      await qc.cancelQueries({ queryKey: ["groups"] });
      qc.setQueryData<GroupsInfo>(["groups"], (now) => now && { ...now, networks });
      setWords(undefined);
    },
  });
  return (
    <details className="rounded-lg border border-[var(--hairline)] px-3.5 py-2.5">
      <summary className="cursor-pointer text-[12.5px] text-[var(--ink-2)]">{saved.length ? t`你的网段 · ${saved.length} 个` : t`你的网段 · 没有登记`}</summary>
      <div className="mt-2 flex flex-col items-start gap-2">
        <TextArea
          label={t`一行一个`}
          value={words ?? saved.join("\n")}
          placeholder="192.168.1.0/24"
          readOnly={save.isPending}
          onChange={(e) => setWords(e.target.value)}
        />
        <p className={quiet}>{t`草稿里出现这些网段的地址，就不发到群里。连着的设备自己的地址，不登记也认得。`}</p>
        {save.error && <p role="alert" className={alarm}>{save.error.message}</p>}
        <Button size="sm" variant="secondary" disabled={words === undefined} loading={save.isPending} onClick={() => save.mutate()}>{t`保存网段`}</Button>
      </div>
    </details>
  );
}

/** 机器人都在哪些群里，各答了多少，在这里关掉。 */
export function Groups({ nameless }: { nameless?: string }) {
  const { data, error } = useGroups();
  const [asking, setAsking] = useState(false);
  const closeAll = useChange(groupsApi.closeAll);
  const open = data?.groups.filter((g) => g.open).length ?? 0;
  return (
    <section aria-label={t`在哪些群里回答`} className="flex flex-col gap-2 border-t border-[var(--hairline)] pt-3">
      <div className="flex min-h-7 items-center justify-between gap-3">
        <h2 className="m-0 shrink-0 text-[13px] font-semibold">{t`在哪些群里回答`}</h2>
        {open > 0 && (
          <div className="flex items-center gap-2.5">
            <span className={quiet}>{t`只关现在列着的`}</span>
            <Button size="sm" variant="secondary" className="shrink-0" loading={closeAll.isPending} onClick={() => setAsking(true)}>{t`全部关掉`}</Button>
          </div>
        )}
      </div>
      <p className={quiet}>
        <Trans>
          @ 它才回答，只查不改；要它没有 @ 也答，在下面按群打开。发之前先在本机检查，没有把握的不进群，放到<Link href="/progress?show=owner" className={linkClass}>等你</Link>里。主机器人默认不在群里说话，有人 @ 过它，那个群就会列在这里，由你打开。
        </Trans>
      </p>
      {data && <CannotAnswer groups={data} />}
      {nameless && <p role="alert" className={notice}>{nameless}</p>}
      {error && <p role="alert" className={alarm}>{t`没读到群列表：${error.message}`}</p>}
      {closeAll.error && <p role="alert" className={alarm}>{t`没关成：${closeAll.error.message}`}</p>}
      {data?.groups.length === 0 && (
        <p className="m-0 rounded-lg border border-[var(--hairline)] px-3.5 py-3 text-[12.5px] text-[var(--ink-3)]">{t`还没有进过群。`}</p>
      )}
      {!!data?.groups.length && (
        <ul className="m-0 list-none divide-y divide-[var(--hairline)] rounded-lg border border-[var(--hairline)] p-0">
          {data.groups.map((g) => <Group key={g.profile_id + g.chat_id} group={g} mute={!!data.problem} />)}
        </ul>
      )}
      <details className="rounded-lg border border-[var(--hairline)] px-3.5 py-2.5">
        <summary className="cursor-pointer text-[12.5px] text-[var(--ink-2)]">{t`主机器人进了群，这里却没有？`}</summary>
        <div className="mt-2 flex flex-col gap-1.5">
          <p className={quiet}>{t`早先建的主机器人收不到进群、退群的消息。到飞书开放平台打开这个应用，在「事件与回调」里加上这三个事件，再发布一个版本：`}</p>
          <ul className="m-0 list-none p-0 font-mono text-[11.5px] leading-relaxed text-[var(--ink-2)]">
            {goings.map((name) => <li key={name} className="[overflow-wrap:anywhere]">{name}</li>)}
          </ul>
        </div>
      </details>
      {data && <Networks saved={data.networks} />}
      <AlertDialog
        open={asking}
        onOpenChange={setAsking}
        title={t`关掉这 ${open} 个群？`}
        description={t`正在答的马上停下，之后 @ 它也不回，要一个一个再打开。以后新拉它进去的群不受影响。`}
        confirmLabel={t`全部关掉`}
        cancelLabel={t`取消`}
        onConfirm={() => closeAll.mutate(undefined)}
      />
    </section>
  );
}
