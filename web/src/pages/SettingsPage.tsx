import { ProfileSources } from "./ProfileSources";
import { TransitionCard } from "./TransitionCard";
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
  Plus,
  Settings,
  SlidersHorizontal,
  UserRound,
} from "lucide-react";
import { SkillCard } from "./SkillCard";
import { InstructionCard } from "./InstructionCard";
import { useEffect, useState } from "react";
import { Link } from "wouter";
import { api, type MemoryEntry, type PersonalSettings } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { Switch } from "@/components/affect/switch-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";

const icon = "size-4 shrink-0";
const errorClass = "text-[12.5px] text-[var(--danger-fg)]";
const hint = "text-[12px] leading-relaxed text-[var(--ink-3)]";
const profileKey = ["personalSettings"];
const memoryKey = ["ownerMemories"];

function MemoryCard() {
  const qc = useQueryClient();
  const list = useQuery({ queryKey: memoryKey, queryFn: api.memories, retry: false, gcTime: 0 });
  const [adding, setAdding] = useState(false);
  const [forget, setForget] = useState<MemoryEntry | null>(null);
  const [title, setTitle] = useState("");
  const [content, setContent] = useState("");
  const change = useMutation({
    mutationFn: (entry: MemoryEntry | null) =>
      entry ? api.forgetMemory(entry.id) : api.addMemory(title.trim(), content.trim()),
    onSuccess: (items) => {
      qc.setQueryData(memoryKey, items);
      void qc.invalidateQueries({queryKey:["knowledge"]});
      setAdding(false);
      setForget(null);
      setTitle("");
      setContent("");
    },
  });
  const close = () => {
    if (change.isPending) return;
    setAdding(false);
    setForget(null);
    setTitle("");
    setContent("");
    change.reset();
  };
  return (
    <>
      <Card>
        <CardHeader
          icon={<BookOpen className={icon} />}
          title="长期记忆"
          description="只在问题相关时引用，跨会话保留。"
          action={
            <Button
              size="sm"
              variant="secondary"
              icon={<Plus className="size-3.5" />}
              onClick={() => setAdding(true)}
              disabled={!list.data}
            >
              添加记忆
            </Button>
          }
        />
        <CardContent>
          {list.isError ? (
            <div className={errorClass} role="alert">
              {list.error.message}{" "}
              <Button variant="ghost" size="sm" onClick={() => void list.refetch()}>
                重试
              </Button>
            </div>
          ) : !list.data ? (
            <p className={hint}>正在读取记忆…</p>
          ) : list.data.length === 0 ? (
            <div className="rounded-lg border border-dashed border-[var(--border)] p-4 text-center">
              <p className="m-0 text-[13px] font-medium">还没有长期记忆</p>
              <p className={hint + " mt-1 mb-0"}>可以记录项目约定、常用流程和长期偏好。</p>
            </div>
          ) : (
            <div className="max-h-80 divide-y divide-[var(--hairline)] overflow-y-auto">
              {list.data.map((item) => (
                <details className="group py-2" key={item.id}>
                  <summary className="flex cursor-pointer list-none items-center gap-1.5 text-[13px] font-medium">
                    <ChevronRight className="size-3.5 shrink-0 group-open:rotate-90" />
                    <span className="min-w-0 break-all">{item.title}</span>
                  </summary>
                  <p className="my-2 whitespace-pre-wrap break-words text-[12.5px] leading-relaxed text-[var(--ink-2)]">
                    {item.content}
                  </p>
                  <Button variant="secondary" size="sm" onClick={() => setForget(item)}>
                    忘记
                  </Button>
                </details>
              ))}
            </div>
          )}
        </CardContent>
      </Card>
      <Dialog
        open={adding || !!forget}
        onOpenChange={(open) => {
          if (!open) close();
        }}
        closeLabel="关闭"
        title={forget ? "忘记这条记忆？" : "添加长期记忆"}
        description={
          forget
            ? "将移至回收目录，停止在新请求中检索。已有对话记录保留，后续提问将切换执行上下文。可在知识库回收区内撤销。"
            : "仅记录需要长期保留的事实。请勿填写密码、密钥等敏感信息。"
        }
        footer={
          <div className="flex justify-end gap-2">
            <Button variant="secondary" onClick={close} disabled={change.isPending}>
              取消
            </Button>
            <Button
              variant={forget ? "destructive" : "primary"}
              disabled={change.isPending || (!forget && (!title.trim() || !content.trim()))}
              loading={change.isPending}
              onClick={() => change.mutate(forget)}
            >
              {forget ? "确认忘记" : "保存记忆"}
            </Button>
          </div>
        }
      >
        {forget ? (
          <p className="break-all">{forget.title}</p>
        ) : (
          <div className="flex flex-col gap-3">
            <TextField
              label="记忆标题"
              maxLength={100}
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder="例如，周报格式"
            />
            <TextArea
              label="记忆内容"
              minRows={4}
              maxLength={2000}
              value={content}
              onChange={(e) => setContent(e.target.value)}
              placeholder="写下希望 Alex 记住的内容"
            />
          </div>
        )}
        {change.isError && (
          <p role="alert" className={errorClass}>
            {change.error.message}
          </p>
        )}
      </Dialog>
    </>
  );
}

function PersonalForm({ saved }: { saved: PersonalSettings }) {
  const qc = useQueryClient();
  const [edits, setDraft] = useState<PersonalSettings | null>(null);
  const draft = edits ?? saved;
  const dirty =
    draft.name !== saved.name ||
    draft.preferences !== saved.preferences ||
    draft.style !== saved.style ||
    draft.focus !== saved.focus ||
    draft.tools !== saved.tools ||
    draft.web_enabled !== saved.web_enabled ||
    (draft.bind_feishu ?? saved.feishu_bound) !== saved.feishu_bound;
  useEffect(() => {
    if (!dirty) setDraft(null);
  }, [dirty, edits]);
  const save = useMutation({
    mutationFn: api.saveSettings,
    onSuccess: (result) => {
      setDraft(null);
      qc.setQueryData(profileKey, result);
    },
  });
  function edit(changes: Partial<PersonalSettings>) {
    save.reset();
    setDraft((prev) => ({ ...(prev ?? saved), ...changes }));
  }
  return (
    <Card>
      <CardHeader
        title="个人档案"
        icon={<UserRound className={icon} />}
        description="根据已授权的会话自动整理，手动修改优先。"
      />
      <CardContent>
        <fieldset disabled={save.isPending} className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0">
          <ProfileSources dirty={dirty} />
          <TextField
            label="我的称呼"
            value={draft.name}
            autoComplete="off"
            onChange={(e) => edit({ name: e.target.value })}
            maxLength={64}
            placeholder="希望助理怎么称呼你？"
          />
          <TextArea
            label="沟通偏好"
            value={draft.preferences}
            onChange={(e) => edit({ preferences: e.target.value })}
            minRows={3}
            maxRows={8}
            maxLength={2000}
            placeholder="例如，使用中文，先说结论，再给依据。"
          />
          <TextArea
            label="助理风格"
            value={draft.style}
            onChange={(e) => edit({ style: e.target.value })}
            minRows={2}
            maxRows={6}
            maxLength={1000}
            placeholder="默认是工程参谋，保持独立判断，给出验证结果。"
            hint="补充你希望的协作方式。留空时沿用默认人格。"
          />
          <TextArea label="近期关注" value={draft.focus ?? ""} onChange={(e) => edit({focus:e.target.value})}
            minRows={2} maxRows={6} maxLength={1000} placeholder="近期重点推进的方向" />
          <TextArea label="常用工具" value={draft.tools ?? ""} onChange={(e) => edit({tools:e.target.value})}
            minRows={2} maxRows={5} maxLength={1000} placeholder="常用工具与技术栈" />
          <div className="border-t border-[var(--hairline)] pt-4">
            <Switch
              label="在本人网页共用档案"
              placement="end"
              description="总台和对话会使用你的称呼、偏好和相关记忆。关闭后，新请求不再附带个人资料，已有记录保留。"
              checked={draft.web_enabled}
              onChange={(e) => edit({ web_enabled: e.target.checked })}
            />
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 text-[12.5px]">
              <Fingerprint className={icon} /> 飞书本人私聊
            </div>
            <Badge size="sm" tone={saved.feishu_bound ? "success" : "neutral"} dot>
              {saved.feishu_bound ? "已绑定档案" : "未绑定档案"}
            </Badge>
          </div>
          {saved.feishu_available && (
            <Switch
              label="绑定飞书本人私聊"
              placement="end"
              checked={draft.bind_feishu ?? saved.feishu_bound}
              onChange={(e) => edit({ bind_feishu: e.target.checked })}
              description="保存后仅授权当前已验证的本人私聊。更换机器人后需重新绑定。"
            />
          )}
          <div className="rounded-lg bg-[var(--fill)] p-3 text-[13px]">
            <strong>「我是谁？」回答预览</strong>
            <p className={hint + " mt-1"}>本人网页 · {draft.web_enabled ? draft.name.trim() ? "你希望我称呼你为「" + draft.name.trim() + "」。" : "尚未填写称呼" : "未开启共用"}</p>
            <p className={hint}>飞书私聊 · {(draft.bind_feishu ?? saved.feishu_bound) ? draft.name.trim() || "尚未填写称呼" : "未绑定档案"} · 群聊不披露</p>
          </div>
          <p className={hint + " m-0"}>本人网页包括本机直连和已登录的正式站。群聊不自动引用个人档案。</p>
        </fieldset>
        <div className="mt-4 flex flex-wrap items-center justify-between gap-2 border-t border-[var(--hairline)] pt-4">
          {save.isError ? (
            <span className={errorClass} role="alert">
              {save.error.message}
            </span>
          ) : (
            <span role="status" className={hint}>
              {dirty ? "有未保存的更改" : save.isSuccess ? "已保存，下轮生效" : "会话更新自动保存，手动编辑后请保存设置"}
            </span>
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
              >
                撤销更改
              </Button>
            )}
            <Button
              size="sm"
              variant="primary"
              disabled={!dirty || save.isPending}
              loading={save.isPending}
              onClick={() => save.mutate(draft)}
            >
              保存设置
            </Button>
          </div>
        </div>
      </CardContent>
    </Card>
  );
}

const links = [
  { label: "知识库与回收区", href: "/knowledge", icon: BookOpen },
  { label: "模型与执行器", href: "/models", icon: Layers },
  { label: "飞书与消息渠道", href: "/channels", icon: Link2 },
  { label: "节点与设备配对", href: "/nodes", icon: Monitor },
  { label: "自动化与路由", href: "/automations", icon: SlidersHorizontal },
  { label: "用量与预算", href: "/telemetry", icon: ArrowUpRight },
];

export function SettingsPage() {
  const profile = useQuery({
    queryKey: profileKey,
    queryFn: api.settings,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      <header className="flex h-12 shrink-0 items-center gap-2 border-b border-[var(--hairline)] px-5 max-md:px-4">
        <Settings className={icon} />
        <h1 className="m-0 text-[14px] font-semibold">设置</h1>
      </header>
      <div className="flex-1 overflow-y-auto px-6 py-5 max-md:px-4">
        <div className="mx-auto grid max-w-[1000px] grid-cols-1 items-start gap-4 lg:grid-cols-[minmax(0,1.5fr)_minmax(320px,1fr)]">
          {profile.isError ? (
            <Card>
              <CardHeader
                icon={<LockKeyhole className={icon} />}
                title="个人设置暂不可用"
                description={profile.error.message}
              />
              <CardContent>
                <Button size="sm" variant="secondary" onClick={() => void profile.refetch()}>
                  重试
                </Button>
              </CardContent>
            </Card>
          ) : profile.data ? (
            <div className="flex min-w-0 flex-col gap-4">
              <PersonalForm saved={profile.data} />
              <InstructionCard />
            </div>
          ) : (
            <div className={hint}>正在加载设置…</div>
          )}
          <div className="flex min-w-0 flex-col gap-4">
            {profile.data && <MemoryCard />}
            {profile.data && <SkillCard />}
            {profile.data && <ConnectorCard />}
            {profile.data && <ExtensionCard />}
            {profile.data && <TransitionCard />}
            <Card>
              <CardHeader title="其他设置" />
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
          </div>
        </div>
      </div>
    </div>
  );
}
