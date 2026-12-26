import { t } from "@lingui/core/macro";
import {
  Blocks,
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
import { useRef, useLayoutEffect } from "react";
import "./library.css";
import { AlexLook, MeetAgain, ProfileExtras } from "./ProfileExtras";
import { TransitionCard } from "./TransitionCard";
import { AppearanceCard } from "./AppearanceCard";
import { ExtensionCard } from "./ExtensionCard";
import { ConnectorCard } from "./ConnectorCard";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ArrowUpRight,
  BookOpen,
  ChevronRight,
  Fingerprint,
  Layers,
  Link2,
  LockKeyhole,
  Monitor,
  Settings,
  SlidersHorizontal,
  UserRound,
  Languages,
} from "lucide-react";
import { LanguageCard } from "./LanguageCard";
import { PermissionCard } from "./PermissionCard";
import { SkillCard } from "./SkillCard";
import { InstructionCard } from "./InstructionCard";
import { useEffect, useState } from "react";
import { Link, useSearch, useLocation } from "wouter";
import { api, type PersonalSettings } from "@/api/client";
import { PageHead } from "@/components/shell/PageHead";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";

import { Switch } from "@/components/affect/switch-clean";
import { Icon } from "@/components/look/Icon";
import { PAGES } from "@/components/shell/pages";

const icon = "size-4 shrink-0";
const errorClass = "text-[12.5px] text-[var(--danger-fg)]";
const hint = "text-[12px] leading-relaxed text-[var(--ink-3)]";
const profileKey = ["personalSettings"];
const fields = [
  ["preferences", t`沟通偏好`, 2000],
  ["style", t`助理风格`, 1000],
  ["focus", t`近期关注`, 1000],
  ["tools", t`常用工具`, 1000],
  ["projects", t`各项目的约定`, 2000],
] as const;
function ReadingField({
  label,
  value,
  limit,
  change,
}: {
  label: string;
  value: string;
  limit: number;
  change: (v: string) => void;
}) {
  const el = useRef<HTMLTextAreaElement>(null);
  useLayoutEffect(() => {
    const input = el.current;
    if (!input) return;
    const fit = () => {
      input.style.height = "auto";
      input.style.height = input.scrollHeight + 2 + "px";
    };
    fit();
    const observer = new ResizeObserver(fit);
    observer.observe(input.parentElement!);
    return () => observer.disconnect();
  }, [value]);
  return (
    <section className="profile-field">
      <div className="flex items-center justify-between">
        <strong>{label}</strong>
        <button
          type="button"
          aria-label={t`编辑${label}`}
          onClick={() => el.current?.focus()}
        >
          <Pencil size={13} />
          {value ? t`编辑` : t`添加`}
        </button>
      </div>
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
  const dirty =
    draft.name !== saved.name ||
    draft.preferences !== saved.preferences ||
    draft.style !== saved.style ||
    draft.focus !== saved.focus ||
    draft.tools !== saved.tools ||
    draft.assistant !== saved.assistant ||
    draft.projects !== saved.projects ||
    draft.web_enabled !== saved.web_enabled ||
    (draft.bind_feishu ?? saved.feishu_bound) !== saved.feishu_bound;
  useEffect(() => {
    if (!dirty) setDraft(null);
  }, [dirty, edits]);
  const save = useMutation({
    mutationFn: api.saveSettings,
    onMutate: () => ({ shared: saved.web_enabled }),
    onSuccess: (result) => {
      setDraft(null);
      qc.setQueryData(profileKey, result);
      void qc.invalidateQueries({ queryKey: ["look"] });
    },
  });
  // 开关一直没碰过，填完称呼多半就是想用起来。
  const firstName =
    !saved.name && !!draft.name.trim() && !draft.web_enabled;
  const unused = save.isSuccess && !dirty && !saved.web_enabled;
  // 特意关掉的，不劝他再打开。
  const closed = unused && save.context?.shared;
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
                <input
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
                label={label}
                value={draft[key] ?? ""}
                limit={limit}
                change={(v) => edit({ [key]: v })}
              />
            ))}
            <ProfileExtras saved={saved} dirty={dirty} />
            <Link className="profile-link" href="/settings?section=scope">
              <ShieldCheck size={17} />{t`使用范围`}<span className={hint}>
                {[
                  draft.web_enabled ? t`本人网页` : "",
                  (draft.bind_feishu ?? saved.feishu_bound)
                    ? t`飞书本人私聊`
                    : "",
                ]
                  .filter(Boolean)
                  .join("、") || t`尚未共用`}
              </span>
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
                label={t`在本人网页共用档案`}
                placement="end"
                description={t`总台和对话会使用你的称呼、偏好和相关记忆。关闭后，新请求不再附带个人资料，已有记录保留。`}
                checked={draft.web_enabled}
                onChange={(e) => edit({ web_enabled: e.target.checked })}
              />
            </div>
            {(saved.feishu_available || saved.feishu_bound) && (
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-1.5 text-[12.5px]">
                  <Fingerprint className={icon} />{" "}{t`飞书本人私聊`}</div>
                <Badge
                  size="sm"
                  tone={saved.feishu_bound ? "success" : "neutral"}
                  dot
                >
                  {saved.feishu_bound ? t`已绑定档案` : t`未绑定档案`}
                </Badge>
              </div>
            )}
            {saved.feishu_available && (
              <Switch
                label={t`绑定飞书本人私聊`}
                placement="end"
                checked={draft.bind_feishu ?? saved.feishu_bound}
                onChange={(e) => edit({ bind_feishu: e.target.checked })}
                description={t`保存后仅授权当前已验证的本人私聊。更换机器人后需重新绑定。`}
              />
            )}
            <div className="rounded-lg bg-[var(--fill)] p-3 text-[13px]">
              <strong>{t`「我是谁？」回答预览`}</strong>
              <p className={hint + " mt-1"}>{t`本人网页 · ${draft.web_enabled
                  ? draft.name.trim()
                    ? t`你希望我称呼你为「${draft.name.trim()}」。`
                    : t`尚未填写称呼`
                  : t`未开启共用`}`}
              </p>
              {(saved.feishu_available || saved.feishu_bound) && (
                <p className={hint}>{t`飞书私聊 · ${(draft.bind_feishu ?? saved.feishu_bound)
                    ? draft.name.trim() || t`尚未填写称呼`
                    : t`未绑定档案`} · 群聊不披露`}</p>
              )}
            </div>
            <p className={hint + " m-0"}>{t`本人网页包括本机直连和已登录的正式站。群聊不自动引用个人档案。`}</p>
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
                  ? t`有未保存的更改。启用后，总台和对话会用你的称呼、偏好和相关记忆。`
                  : t`有未保存的更改`
                : closed
                  ? saved.feishu_bound
                    ? t`已保存，共用已关闭，网页下轮起不再带上你的资料，飞书私聊照旧`
                    : t`已保存，共用已关闭，下轮起不再带上你的资料`
                  : save.isSuccess
                    ? saved.web_enabled
                      ? t`已保存，下轮生效`
                      : saved.feishu_bound
                        ? t`已保存，飞书私聊下轮生效，网页还没有用起来`
                        : t`已保存，还没有用起来。打开后，总台和对话会用你的称呼、偏好和相关记忆。`
                    : t`正在保存…`}
            </span>
          )}
          {/* 挨着说明放，不占「保存设置」的位置：连点两下保存不会顺带打开。 */}
          {unused && !closed && (
            <Button size="sm" variant="secondary" onClick={() => save.mutate({ ...draft, web_enabled: true })}>
              {t`打开「在本人网页共用档案」`}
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
                onClick={() => save.mutate({ ...draft, web_enabled: true })}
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
const inside = PAGES.filter((p) => p.under === "/settings");
const sections = [
  ["profile", t`个人档案`, UserRound],
  ["scope", t`使用范围`, ShieldCheck],
  ["appearance", t`外观`, Type],
  ["permission", t`权限`, Shield],
  ["instructions", t`全局指令`, ScrollText],
  ["skills", t`技能`, Blocks],
  ["mcp", t`MCP 服务`, Plug],
  ["hooks", t`Hooks 与插件`, Workflow],
  ["migration", t`迁移核对`, Package],
  ["language", "语言 / Language", Languages],
  ["more", t`其他设置`, Settings],
] as const;
export function SettingsPage() {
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
    <div className="min-h-0 min-w-0 flex-1 overflow-y-auto">
      <div className="workspace settings-view" key="settings">
        <PageHead path="/settings">
          <select
            className="ws-input md:hidden"
            aria-label={t`设置分类`}
            value={current}
            onChange={(e) => go(e.target.value.startsWith("/") ? e.target.value : url(e.target.value))}
          >
            {sections.map(([id, title]) => (
              <option key={id} value={id}>
                {title}
              </option>
            ))}
            <optgroup label={t`接入与用量`}>
              {inside.map(({ path, name }) => <option key={path} value={path}>{name}</option>)}
            </optgroup>
          </select>
        </PageHead>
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
                {current === "instructions" && <InstructionCard />}
                {current === "skills" && <SkillCard />}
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
  );
}
