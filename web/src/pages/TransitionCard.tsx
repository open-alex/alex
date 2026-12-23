import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { api } from "@/api/client";
import { Card, CardHeader, CardContent } from "@/components/affect/card-clean";

export function TransitionCard() {
  const bots = useQuery({
    queryKey: ["botScopes"],
    queryFn: api.scopedBots,
    retry: false,
    gcTime: 0,
  });
  const skills = useQuery({
    queryKey: ["managedSkills"],
    queryFn: api.managedSkills,
    gcTime: 0,
  });
  const sources = useQuery({
    queryKey: ["connectors"],
    queryFn: api.connectors,
    gcTime: 0,
  });
  const extensions = useQuery({
    queryKey: ["extensions"],
    queryFn: api.extensions,
    gcTime: 0,
  });
  return (
    <Card>
      <CardHeader
        title={t`迁移与机器人范围`}
        description={t`核对已授权内容。此预览不会修改个人 CLI、登录、项目或自动化。`}
      />
      <CardContent className="flex flex-col gap-3 text-[13px]">
        <details>
          <summary className="cursor-pointer font-medium">{t`查看配置差异`}</summary>
          <p className="my-2">{t`有独立工作区授权的设备使用受管环境。个人全局指令、技能和 MCP 不再按目录继承。未授权设备请先核对执行环境。`}</p>
          {skills.data && sources.data && extensions.data ? (
            <>
              {["web", "feishu"].map((scope) => {
                const names = skills.data.library.items
                  .filter((s) => s.enabled && (!s.scope || s.scope === scope))
                  .map((s) => s.name);
                return (
                  <p key={scope} className="break-all">
                    {t`${scope === "web" ? t`本人网页` : t`已绑定私聊`}技能 · ${names.join("、") || t`无`}`}
                  </p>
                );
              })}
              <p>{t`仅本人网页 · 已授权 ${Object.values(sources.data.Items).reduce(
                  (n, s) => n + Object.keys(s.Allowed).length,
                  0,
                )} 个 MCP 工具，已启用 ${
                  Object.values(extensions.data.Library.Items).filter(
                    (s) => s.Enabled,
                  ).length} 个扩展`}</p>
              {skills.data.nodes.map((n) => (
                <p key={n.id}>
                  {n.name} ·{" "}
                  {!n.online
                    ? t`离线`
                    : !n.managed
                      ? t`待核对隔离环境`
                      : n.receipt
                        ? t`已有准备回执`
                        : t`支持托管，暂无执行回执`}
                </p>
              ))}
            </>
          ) : (
            <p>{t`未取得完整配置`}</p>
          )}
        </details>
        <details>
          <summary className="cursor-pointer font-medium">{t`附加飞书机器人`}</summary>
          <p className="my-2">{t`独立应用使用指定角色和只读会话。群聊须在允许列表内并提及机器人。审批请回本人网页处理。`}</p>
          {bots.data?.bots.map((b, i) => (
            <p key={i}>
              {b.name} · {b.persona}
            </p>
          ))}
          {bots.data?.problem && <p role="alert">{bots.data.problem}</p>}
          {bots.data && !bots.data.problem && bots.data.bots.length === 0 && (
            <p>{t`未配置附加机器人。`}</p>
          )}
          {bots.error && <p role="alert">{bots.error.message}</p>}
          <p className="text-[var(--ink-3)]">{t`从 Hub 的 feishu-bots.json 读取应用与角色，使用独立保险库引用。保存后重新启动飞书连接。`}</p>
        </details>
      </CardContent>
    </Card>
  );
}
