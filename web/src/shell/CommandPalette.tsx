import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { Command, defaultFilter } from "cmdk";
import { Activity, BookOpen, BarChart3, Clock, FolderKanban, BookMarked, Layers, LayoutGrid, Link2, MessagesSquare, Monitor, Moon, PanelLeft, Search, Settings, Sun, Target } from "lucide-react";
import { useEffect, useState } from "react";
import { useLocation } from "wouter";
import { api, type MessageHit } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { stripTitleMarkdown } from "@/components/chat/chatUtils";

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onToggleTheme: () => void;
  onToggleSidebar: () => void;
  dark: boolean;
}

const SENDERS: Record<string, string> = { user: t`我`, assistant: t`助手`, system: t`系统` };

function hitDate(iso: string): string {
  const at = new Date(iso);
  return at.toLocaleString(locale, {
    year: at.getFullYear() === new Date().getFullYear() ? undefined : "numeric",
    month: "long",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

export function CommandPalette({ open, onOpenChange, onToggleTheme, onToggleSidebar, dark }: Props) {
  const [query, setQuery] = useState("");
  const [, navigate] = useLocation();

  const words = query.trim();
  const searchQ = useQuery({
    queryKey: ["search", words],
    queryFn: ({ signal }) => api.search(words, signal),
    enabled: open && words.length >= 2,
  });

  useEffect(() => {
    if (!open) setQuery("");
  }, [open]);

  if (!open) return null;

  const go = (path: string) => {
    onOpenChange(false);
    navigate(path);
  };

  const openHit = (hit: MessageHit) => {
    onOpenChange(false);
    // A new state object each time, so choosing the message already open goes back to it.
    navigate(`/c/${hit.ThreadID}?reply=${encodeURIComponent(hit.ID)}`, { state: { words: words.split(/\s+/) } });
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-black/35 pt-20"
      onClick={(e) => {
        if (e.target === e.currentTarget) onOpenChange(false);
      }}
    >
      <Command
        className="alex-cmdk-root"
        filter={(value, search, keywords) =>
          value.startsWith("msg-") ? 1 : defaultFilter(value, search.trim(), keywords)
        }
      >
        <div className="flex items-center border-b border-[var(--border)] px-3">
          <Search className="size-4 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
          <Command.Input
            autoFocus
            value={query}
            onValueChange={setQuery}
            placeholder={t`搜索历史消息、跳转页面或执行命令…`}
            className="alex-cmdk-input border-b-0"
          />
        </div>
        <Command.List className="alex-cmdk-list">
          <Command.Empty className="py-6 text-center text-xs text-[var(--ink-3)]">
            {searchQ.isFetching ? t`搜索中…` : searchQ.isError ? t`消息搜索失败，请稍后重试` : t`没有匹配项`}
          </Command.Empty>

          <Command.Group heading={t`导航`} className="alex-cmdk-group">
            <Command.Item onSelect={() => go("/")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><LayoutGrid className="size-4" strokeWidth={1.75} />{" "}{t`总台`}</span>
              <Badge size="sm">/</Badge>
            </Command.Item>
            <Command.Item keywords={[t`正在做`,t`等你`,t`等条件`,t`需要我`,t`刚完成`]} onSelect={() => go("/progress")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><Activity className="size-4" strokeWidth={1.75} />{" "}{t`事项 · 进度概览`}</span>
              <Badge size="sm">/progress</Badge>
            </Command.Item>
            <Command.Item onSelect={() => go("/c")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><MessagesSquare className="size-4" strokeWidth={1.75} />{" "}{t`对话`}</span>
              <Badge size="sm">/c</Badge>
            </Command.Item>
            <Command.Item onSelect={() => go("/projects")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><FolderKanban className="size-4" strokeWidth={1.75} />{" "}{t`项目`}</span>
              <Badge size="sm">/projects</Badge>
            </Command.Item>
            <Command.Item onSelect={() => go("/repositories")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><BookMarked className="size-4" strokeWidth={1.75} />{" "}{t`仓库`}</span>
              <Badge size="sm">/repositories</Badge>
            </Command.Item>
            <Command.Item onSelect={() => go("/missions")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><Target className="size-4" strokeWidth={1.75} />{" "}{t`全部事项`}</span>
              <Badge size="sm">/missions</Badge>
            </Command.Item>
            <Command.Item onSelect={() => go("/automations")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><Clock className="size-4" strokeWidth={1.75} />{" "}{t`自动化`}</span>
              <Badge size="sm">/automations</Badge>
            </Command.Item>
            <Command.Item onSelect={() => go("/channels")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><Link2 className="size-4" strokeWidth={1.75} />{" "}{t`渠道`}</span>
              <Badge size="sm">/channels</Badge>
            </Command.Item>
            <Command.Item onSelect={() => go("/nodes")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><Monitor className="size-4" strokeWidth={1.75} />{" "}{t({ message: "设备", context: "导航" })}</span>
              <Badge size="sm">/nodes</Badge>
            </Command.Item>
            <Command.Item onSelect={() => go("/models")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><Layers className="size-4" strokeWidth={1.75} />{" "}{t`模型与执行器`}</span>
              <Badge size="sm">/models</Badge>
            </Command.Item>
            <Command.Item onSelect={() => go("/telemetry")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><BarChart3 className="size-4" strokeWidth={1.75} />{" "}{t`可观测`}</span>
              <Badge size="sm">/telemetry</Badge>
            </Command.Item>
            <Command.Item keywords={[t`长期记忆`,t`文档`,t`归档`,t`回收区`]} onSelect={() => go("/knowledge")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><BookOpen className="size-4" strokeWidth={1.75} />{" "}{t`知识库`}</span>
              <Badge size="sm">/knowledge</Badge>
            </Command.Item>
            <Command.Item keywords={[t`偏好`, t`人格`, t`记忆`, t`称呼`]} onSelect={() => go("/settings")} className="alex-cmdk-item">
              <span className="flex items-center gap-2"><Settings className="size-4" strokeWidth={1.75} />{" "}{t`设置`}</span>
              <Badge size="sm">/settings</Badge>
            </Command.Item>
          </Command.Group>

          <Command.Group heading={t`操作`} className="alex-cmdk-group">
            <Command.Item
              onSelect={() => go("/models")}
              className="alex-cmdk-item"
            >
              <span className="flex items-center gap-2"><Layers className="size-4" strokeWidth={1.75} />{" "}{t`配置多层模型与执行器`}</span>
              <Badge size="sm">/models</Badge>
            </Command.Item>
            <Command.Item
              onSelect={() => {
                onToggleTheme();
                onOpenChange(false);
              }}
              className="alex-cmdk-item"
            >
              <span className="flex items-center gap-2">
                {dark ? <Sun className="size-4" strokeWidth={1.75} /> : <Moon className="size-4" strokeWidth={1.75} />}{t`切换${dark ? t`浅色` : t`深色`}主题`}</span>
            </Command.Item>
            <Command.Item
              onSelect={() => {
                onToggleSidebar();
                onOpenChange(false);
              }}
              className="alex-cmdk-item"
            >
              <span className="flex items-center gap-2"><PanelLeft className="size-4" strokeWidth={1.75} />{" "}{t`折叠/展开侧栏`}</span>
              <Badge size="sm">⌘B</Badge>
            </Command.Item>
          </Command.Group>

          {/* Last, because cmdk keeps the order of groups and Enter must still open the page named in the query. */}
          {words.length >= 2 && (searchQ.data?.length ?? 0) > 0 && (
            <Command.Group heading={t`消息`} className="alex-cmdk-group">
              {searchQ.data!.map((hit) => (
                <Command.Item
                  key={hit.ID}
                  value={`msg-${hit.ID}`}
                  onSelect={() => openHit(hit)}
                  className="alex-cmdk-item"
                >
                  <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <div className="flex items-center gap-2 text-[11.5px] text-[var(--ink-3)]">
                      <span className="min-w-0 flex-1 truncate">{stripTitleMarkdown(hit.ThreadTitle)}</span>
                      <span className="shrink-0 tabular-nums">{hitDate(hit.CreatedAt)}</span>
                      <Badge size="sm">{hit.External && hit.SenderType === "user" ? t`外部群` : (SENDERS[hit.SenderType] ?? hit.SenderType)}</Badge>
                    </div>
                    <div className="line-clamp-2 [overflow-wrap:anywhere]">{hit.Content}</div>
                  </div>
                </Command.Item>
              ))}
            </Command.Group>
          )}
        </Command.List>
      </Command>
    </div>
  );
}
