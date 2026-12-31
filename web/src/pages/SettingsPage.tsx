import { t } from "@lingui/core/macro";
import {
  Blocks,
  Store,
  ConciergeBell,
  Plug,
  Workflow,
  ScrollText,
  Shield,
  ShieldCheck,
  Package,
  Pencil,
  BookMarked,
  Type,
} from "lucide-react";
import { Select } from "@/components/affect/select-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { usePhone } from "@/components/look/Look";
import { useProfileField } from "@/lib/useProfileField";
import { FACETS, stale } from "@/lib/facets";
import "./library.css";
import { AlexLook, MeetAgain, ProfileExtras } from "./ProfileExtras";
import { TransitionCard } from "./TransitionCard";
import { AppearanceCard } from "./AppearanceCard";
import { ExtensionCard } from "./ExtensionCard";
import { MarketCard } from "./MarketCard";
import { ConnectorCard } from "./ConnectorCard";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArrowUpRight,
  BookOpen,
  ChevronRight,
  Layers,
  Link2,
  LockKeyhole,
  Monitor,
  Settings,
  SlidersHorizontal,
  UserRound,
  Languages,
} from "lucide-react";
import { DeskCard } from "./DeskCard";
import { LanguageCard } from "./LanguageCard";
import { PermissionCard } from "./PermissionCard";
import { SkillCard } from "./SkillCard";
import { InstructionCard } from "./InstructionCard";
import { useEffect, useState } from "react";
import { Link, useSearch, useLocation } from "wouter";
import { api, type PersonalSettings } from "@/api/client";
import "@/styles/graphite.css";
import "./preferences.css";
import { PageHead } from "@/components/shell/PageHead";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";

import { Switch } from "@/components/affect/switch-clean";
import { Icon } from "@/components/look/Icon";
import { useOwnerPage } from "@/api/webAccess";
import { dailyPage, PAGES } from "@/components/shell/pages";

const icon = "size-4 shrink-0";
const errorClass = "text-[12.5px] text-[var(--danger-fg)]";
const hint = "text-[12px] leading-relaxed text-[var(--ink-3)]";
const profileKey = ["personalSettings"];
const fields = [
  ...FACETS.map(([, field, label]) => [field, label, field === "preferences" ? 2000 : 1000] as const),
  ["style", t`助理风格`, 1000],
  ["tools", t`常用工具`, 1000],
  ["projects", t`各项目的约定`, 2000],
] as const;
function ReadingField({
  note,
  label,
  value,
  limit,
  change,
}: {
  note?: string;
  label: string;
  value: string;
  limit: number;
  change: (v: string) => void;
}) {
  const el = useProfileField(value, 2);
  return (
    <section className="profile-field">
      <div className="flex items-center justify-between">
        <strong>{label}</strong>
        <Button
          variant="ghost"
          size="sm"
          icon={<Pencil size={13} />}
          aria-label={t`编辑${label}`}
          onClick={() => el.current?.focus()}
        >
          {value ? t`编辑` : t`添加`}
        </Button>
      </div>
      {note && <p className={hint + " m-0"}>{note}</p>}
      <textarea
        aria-label={label}
        ref={el}
        rows={1}
        value={value}
        placeholder={t`未填写`}
        maxLength={limit}
        onChange={(e) => change(e.target.value)}
      />
    </section>
  );
}

const focusNote = (at: string) => stale(at) ? t`${at} 记下，已经过期，不再带进对话。改一改就重新算起。` : t`${at} 记下，只说明最近在忙什么，满 30 天不再带进对话。`;

function PersonalForm({
  saved,
  scope,
}: {
  saved: PersonalSettings;
  scope: boolean;
}) {
  const qc = useQueryClient();
  const [edits, setDraft] = useState<PersonalSettings | null>(null);
  const draft = edits ?? saved;
  const dirty = draft.on !== saved.on || (["name", "assistant", ...fields.map(([key]) => key)] as const).some((key) => (draft[key] ?? "") !== (saved[key] ?? ""));
  useEffect(() => {
    if (!dirty) setDraft(null);
  }, [dirty, edits]);
  const save = useMutation({
    mutationFn: api.saveSettings,
    onMutate: () => ({ was: saved.on }),
    onSuccess: (result) => {
      setDraft(null);
      qc.setQueryData(profileKey, result);
      void qc.invalidateQueries({ queryKey: ["look"] });
    },
  });
  // 开关一直没碰过，填完称呼多半就是想用起来。
  const firstName =
    !saved.name && !!draft.name.trim() && !draft.on;
  const unused = save.isSuccess && !dirty && !saved.on;
  // 特意关掉的，不劝他再打开。
  const closed = unused && save.context?.was;
  function edit(changes: Partial<PersonalSettings>) {
    save.reset();
    setDraft((prev) => ({ ...(prev ?? saved), ...changes }));
  }
  return (
    <Card>
      <CardContent>
        <fieldset
          className="m-0 min-w-0 border-0 p-0"
          disabled={save.isPending}
        >
          <div hidden={scope}>
            <h2 className="sr-only">{t`个人档案`}</h2>
            <div className="owner-name">
              <span aria-hidden>
                {Array.from(draft.name)[0] || <UserRound size={22} />}
              </span>
              <div className="min-w-0 flex-1">
                <TextField
                  id="profile-name"
                  aria-label={t`我的称呼`}
                  type="text"
                  autoComplete="off"
                  maxLength={64}
                  placeholder={t`填写称呼`}
                  value={draft.name}
                  onChange={(e) => edit({ name: e.target.value })}
                />
                <label htmlFor="profile-name">{t`修改称呼`}</label>
              </div>
            </div>
            <AlexLook name={draft.assistant ?? ""} change={(assistant) => edit({ assistant })} />
            <MeetAgain saved={saved} dirty={dirty} />
            {fields.map(([key, label, limit]) => (
              <ReadingField
                key={key}
                note={key === "focus" && saved.focus_at ? focusNote(saved.focus_at) : undefined}
                label={label}
                value={draft[key] ?? ""}
                limit={limit}
                change={(v) => edit({ [key]: v })}
              />
            ))}
            <ProfileExtras saved={saved} dirty={dirty} />
            <Link className="profile-link" href="/settings?section=scope">
              <ShieldCheck size={17} />{t`使用范围`}<span className={hint}>{draft.on ? t`已开启` : t`未开启`}</span>
              <ChevronRight size={15} />
            </Link>
            <Link className="profile-link" href="/knowledge">
              <BookMarked size={17} />{t`长期记忆`}<span className={hint}>{t`去知识库管理`}</span>
              <ChevronRight size={15} />
            </Link>
          </div>
          <div className={scope ? "space-y-5" : "hidden"}>
            <h2 className="panel-title">{t`使用范围`}</h2>
            <div className="border-t border-[var(--hairline)] pt-4">
              <Switch
                label={t`对我生效`}
                placement="end"
                description={t`你在网页或飞书私聊里说话，Alex 都会用你的称呼、偏好和相关记忆。关掉后哪里都不带，已有记录保留。`}
                checked={draft.on}
                onChange={(e) => edit({ on: e.target.checked })}
              />
            </div>
            <div className="rounded-lg bg-[var(--fill)] p-3 text-[13px]">
              <strong>{t`「我是谁？」回答预览`}</strong>
              <p className={hint + " mt-1"}>
                {!draft.on
                  ? t`未开启`
                  : draft.name.trim()
                    ? t`你希望我称呼你为「${draft.name.trim()}」。`
                    : t`尚未填写称呼`}
              </p>
            </div>
            <p className={hint + " m-0"}>{t`群聊和没认出是你的消息从来不带。`}</p>
          </div>
        </fieldset>
        <div
          className="save-profile"
          hidden={!dirty && save.isIdle}
        >
          {save.isError ? (
            <span className={errorClass} role="alert">
              {save.error.message}
            </span>
          ) : (
            <span role="status" className={hint}>
              {dirty
                ? firstName
                  ? t`有未保存的更改。启用后，网页和飞书私聊都会用你的称呼、偏好和相关记忆。`
                  : t`有未保存的更改`
                : closed
                  ? t`已保存，下轮起不再带上你的资料`
                  : save.isSuccess
                    ? saved.on
                      ? t`已保存，下轮生效`
                      : t`已保存，还没有用起来。打开后，网页和飞书私聊都会用你的称呼、偏好和相关记忆。`
                    : t`正在保存…`}
            </span>
          )}
          {/* 挨着说明放，不占「保存设置」的位置：连点两下保存不会顺带打开。 */}
          {unused && !closed && (
            <Button size="sm" variant="secondary" onClick={() => save.mutate({ ...draft, on: true })}>
              {t`打开「对我生效」`}
            </Button>
          )}
          <div className="ml-auto flex items-center gap-2">
            {dirty && (
              <Button
                size="sm"
                variant="ghost"
                disabled={save.isPending}
                onClick={() => {
                  save.reset();
                  setDraft(null);
                }}
              >{t`撤销更改`}</Button>
            )}
            <Button
              size="sm"
              variant={firstName ? "secondary" : "primary"}
              disabled={!dirty || save.isPending}
              loading={save.isPending}
              onClick={() => save.mutate(draft)}
            >{t`保存设置`}</Button>
            {firstName && (
              <Button
                size="sm"
                variant="primary"
                disabled={save.isPending}
                onClick={() => save.mutate({ ...draft, on: true })}
              >{t`保存并启用`}</Button>
            )}
          </div>
        </div>
      </CardContent>
    </Card>
  );
}

const links = [
  { label: t`知识库与回收区`, href: "/knowledge", icon: BookOpen },
  { label: t`模型与执行器`, href: "/models", icon: Layers },
  { label: t`消息渠道`, href: "/channels", icon: Link2 },
  { label: t`设备与配对`, href: "/nodes", icon: Monitor },
  { label: t`自动化与路由`, href: "/automations", icon: SlidersHorizontal },
  { label: t`用量与预算`, href: "/telemetry", icon: ArrowUpRight },
];

/** 收在设置里、自己有地址的几页。 */
const subpages = PAGES.filter((p) => p.under === "/settings");
const sections = [
  ["profile", t`个人档案`, UserRound],
  ["scope", t`使用范围`, ShieldCheck],
  ["appearance", t`外观`, Type],
  ["permission", t`权限`, Shield],
  ["desk", t`总台`, ConciergeBell],
  ["instructions", t`全局指令`, ScrollText],
  ["skills", t`技能`, Blocks],
  ["market", t`插件市场`, Store],
  ["mcp", t`MCP 服务`, Plug],
  ["hooks", t`Hooks 与插件`, Workflow],
  ["migration", t`迁移核对`, Package],
  ["language", "语言 / Language", Languages],
  ["more", t`其他设置`, Settings],
] as const;
export function SettingsPage() {
  const phone = usePhone();
  const inside = useOwnerPage() ? [...subpages, dailyPage] : subpages;
  const profile = useQuery({
    queryKey: profileKey,
    queryFn: api.settings,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  const section = new URLSearchParams(useSearch()).get("section");
  const current = sections.find(([id]) => id === section)?.[0] ?? "profile";
  const [, go] = useLocation();
  const url = (id: string) =>
    id === "profile" ? "/settings" : "/settings?section=" + id;
  return (
    <div className="graphite-page preferences-page flex min-h-0 min-w-0 flex-1 flex-col">
      <PageHead path="/settings">
        {phone && (
          <Select
            className="settings-picker"
            aria-label={t`设置分类`}
            align="end"
            listMinWidth={244}
            value={current}
            onChange={(to) => go(to.startsWith("/") ? to : url(to))}
            options={[
              ...sections.map(([value, label, Glyph]) => ({ value, label, icon: <Glyph size={16} /> })),
              ...inside.map(({ path, name, icon }) => ({
                value: path, label: name, icon: <Icon name={icon} className="alex-line-icon" />,
                content: <span className="settings-destination">{name}<ArrowUpRight size={14} aria-hidden /></span>,
              })),
            ]}
          />
        )}
      </PageHead>
      <div className="min-h-0 flex-1 overflow-y-auto">
      <div className="workspace settings-view" key="settings">
        <div className="settings-layout">
          <nav aria-label={t`设置分类`} className="hidden md:block">
            <span className="settings-caption">{t`个人`}</span>
            {sections.map(([id, title, Icon]) => (
              <div key={id}>
                {id === "permission" && (
                  <span className="settings-caption">{t`助理与能力`}</span>
                )}
                {id === "migration" && (
                  <span className="settings-caption">{t`管理`}</span>
                )}
                <Link
                  href={url(id)}
                  aria-current={current === id ? "page" : undefined}
                >
                  <Icon size={16} />
                  {title}
                </Link>
              </div>
            ))}
            <span className="settings-caption">{t`接入与用量`}</span>
            {inside.map(({ path, name, icon }) => (
              <Link key={path} href={path}><Icon name={icon} className="alex-line-icon" />{name}</Link>
            ))}
          </nav>
          <div className="min-w-0">
            {profile.isError && !profile.data ? (
              <Card>
                <CardHeader
                  icon={<LockKeyhole className={icon} />}
                  title={t`个人设置暂不可用`}
                  description={profile.error.message}
                />
                <CardContent>
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() => void profile.refetch()}
                  >{t`重试`}</Button>
                </CardContent>
              </Card>
            ) : profile.data ? (
              <>
                <div hidden={current !== "profile" && current !== "scope"}>
                  <PersonalForm
                    saved={profile.data}
                    scope={current === "scope"}
                  />
                </div>
                {current === "permission" && <PermissionCard />}
                {current === "desk" && <DeskCard />}
                {current === "instructions" && <InstructionCard />}
                {current === "skills" && <SkillCard />}
                {current === "market" && <MarketCard />}
                {current === "mcp" && <ConnectorCard />}
                {current === "hooks" && <ExtensionCard />}
                {current === "migration" && <TransitionCard />}
                {current === "appearance" && <AppearanceCard />}
                {current === "language" && <LanguageCard />}
                {current === "more" && (
                  <Card>
                    <CardHeader title={t`其他设置`} />
                    <CardContent className="flex flex-col">
                      {links.map(({ href, label, icon: Icon }) => (
                        <Link
                          key={href}
                          href={href}
                          className="flex items-center gap-2 rounded-md px-2 py-2.5 text-[13px] text-[var(--ink-2)] no-underline hover:bg-[var(--fill)]"
                        >
                          <Icon className={icon} />
                          <span className="flex-1">{label}</span>
                          <ChevronRight className="size-3.5 text-[var(--ink-3)]" />
                        </Link>
                      ))}
                    </CardContent>
                  </Card>
                )}
              </>
            ) : (
              <p className={hint}>{t`正在加载设置…`}</p>
            )}
          </div>
        </div>
      </div>
      </div>
    </div>
  );
}
