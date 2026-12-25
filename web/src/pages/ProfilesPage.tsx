import { language } from "@/i18n";
import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useQuery } from "@tanstack/react-query";
import { Bot, ChevronRight, Plus } from "lucide-react";
import { Link, useLocation } from "wouter";
import { profilesApi, type ProfileInfo, type ProfileItem } from "@/api/profiles";
import { Badge, type BadgeTone } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { EmptyState } from "@/components/affect/empty-state-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { formatRelativeTime } from "@/components/models/modelUtils";
import { CannotAnswer, useGroups } from "./Groups";

export const useProfiles = () => useQuery({ queryKey: ["profiles"], queryFn: profilesApi.list, retry: false });

export const join = (list: string[]) => list.join(language === "en" ? ", " : "、");
export const quote = (list: ProfileItem[]) => join(list.map((p) => t`「${p.name}」`));

export function ProfileState({ profile }: { profile: ProfileInfo }) {
  const bot = profile.bot;
  const [tone, label]: [BadgeTone, string] = !profile.enabled
    ? ["neutral", t`已停用`]
    : !bot
      ? ["neutral", t`还没有机器人`]
      : bot.state === "connected"
        ? ["success", t`机器人已连上`]
        : bot.state === "failed"
          ? ["danger", t`机器人连不上`]
          : bot.state === "waiting"
            ? ["warning", t`等主机器人连上`]
            : ["info", t`正在连接`];
  return <Badge tone={tone} dot={profile.enabled && !!bot}>{label}</Badge>;
}

/** 建好以后它在群里会做什么、到哪里看。 */
export function InGroups() {
  const { data } = useGroups();
  return (
    <div className="flex flex-col gap-2 rounded-xl border border-[var(--border)] bg-[var(--surface)] px-4 py-2.5">
      <p className="m-0 text-[12.5px] leading-relaxed text-[var(--ink-2)]">
        {t`谁把机器人拉进群都行，@ 它才回答，只用这份 profile 里选好的资料，只查不改。没有把握的留给你。`}{" "}
        <Link href="/channels" className="font-medium text-[var(--working-fg)] no-underline hover:underline">{t`看它在哪些群里`}</Link>
      </p>
      {data && <CannotAnswer groups={data} />}
    </div>
  );
}

export function ProfilesPage() {
  const [, navigate] = useLocation();
  const { data: list, isLoading, error } = useProfiles();
  const add = <Button variant="primary" size="sm" icon={<Plus className="size-3.5" strokeWidth={1.75} />} onClick={() => navigate("/profiles/new")}>{t`新建`}</Button>;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-[var(--hairline)] px-5 max-md:px-4">
        <div className="flex min-w-0 items-center gap-2">
          <Bot className="size-4 shrink-0 text-[var(--ink-2)]" strokeWidth={1.75} />
          <h1 className="m-0 truncate text-[13.5px] font-semibold">{t({ message: "Profile", context: "导航" })}</h1>
        </div>
        {add}
      </header>
      <div className="flex-1 overflow-y-auto px-6 py-5 max-md:px-4">
        <div className="mx-auto flex max-w-[960px] flex-col gap-4">
          <InGroups />
          {error ? (
            <p role="alert" className="m-0 text-[12.5px] text-[var(--danger-fg)]">{error.message}</p>
          ) : isLoading || !list ? (
            <div className="flex items-center gap-2 py-4 text-[12.5px] text-[var(--ink-3)]"><Spinner size={14} />{t`正在读取…`}</div>
          ) : list.length === 0 ? (
            <EmptyState
              title={t`还没有 profile`}
              text={t`一份 profile 写清一个机器人解决什么、怎么说话、能用哪些工具和资料。想建几个建几个。`}
              icon={<Bot />}
            />
          ) : (
            <ul className="m-0 list-none divide-y divide-[var(--hairline)] overflow-hidden rounded-xl border border-[var(--border)] bg-[var(--surface)] p-0">
              {list.map((p) => (
                <li key={p.id}>
                  <a
                    href={"/profiles/" + p.id}
                    onClick={(e) => {
                      if (e.metaKey || e.ctrlKey) return;
                      e.preventDefault();
                      navigate("/profiles/" + p.id);
                    }}
                    className="flex items-center gap-3 px-4 py-3 text-[13px] text-[var(--ink)] no-underline transition-colors hover:bg-[var(--fill)]/60"
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                        <span className="min-w-0 truncate font-medium">{p.name}</span>
                        <ProfileState profile={p} />
                      </div>
                      <div className="mt-0.5 truncate text-[12px] text-[var(--ink-3)]">{p.solves || t`还没写解决什么`}</div>
                      {p.style_with.length > 0 && <div className="mt-0.5 truncate text-[12px] text-[var(--ink-3)]">{t`和${quote(p.style_with)}共用说话方式`}</div>}
                      {p.sources_with.length > 0 && <div className="mt-0.5 truncate text-[12px] text-[var(--ink-3)]">{t`和${quote(p.sources_with)}共用工具和资料`}</div>}
                    </div>
                    <span className="shrink-0 text-[12px] text-[var(--ink-3)] max-md:hidden">{t`${formatRelativeTime(p.updated_at)}改过`}</span>
                    <ChevronRight className="size-4 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                  </a>
                </li>
              ))}
            </ul>
          )}
          <p className="m-0 text-[12px] leading-relaxed text-[var(--ink-3)]">
            <Trans>你自己的 Alex 不在这里：称呼和沟通偏好在<Link className="text-[var(--working-fg)] no-underline hover:underline" href="/settings">设置</Link>里写，它的飞书机器人在<Link className="text-[var(--working-fg)] no-underline hover:underline" href="/channels">渠道</Link>里连。</Trans>
          </p>
        </div>
      </div>
    </div>
  );
}
