import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { api } from "@/api/client";
import { useOwnerPage, useSignedIn } from "@/api/webAccess";
import { Button, Go } from "@/components/kit/button";
import { Stack, Text } from "@/components/kit/layout";
import { Notice, Sec } from "@/components/kit/page";
import { Code, Fold, Row, Tag, type Tone } from "@/components/kit/parts";
import { Reading } from "@/components/Unread";
import { askToSignIn, leave } from "@/shell/RemoteAccess";

/** Who this browser is, and how it stops being that. */
export function Login() {
  const owner = useOwnerPage(), signedIn = useSignedIn(), here = ["127.0.0.1", "localhost", "[::1]"].includes(location.hostname);
  return (
    <Sec name={t`登录与访问`}>
      <Row title={t`这个浏览器`} note={here ? t`在装着 Alex 的设备上打开，就是你本人` : signedIn ? t`从域名登录着，就是你本人` : owner ? t`你本人` : t`没有登录，只能看`} value={<Tag tone={owner ? "good" : "calm"}>{owner ? t`本人` : t`只读`}</Tag>}
        control={signedIn ? [<Button key="out" onClick={() => void leave()}>{t`退出登录`}</Button>] : undefined} />
      <Row title={t`用令牌登录`} note={t`给登记过的其他人用。令牌只留在打开着的这一页，刷新就没了`} control={!owner ? [<Button key="in" onClick={askToSignIn}>{t`登录`}</Button>] : undefined} value={owner ? t`你不需要` : undefined} />
    </Sec>
  );
}

/** The database, copied elsewhere all the time. */
export function Backup() {
  const q = useQuery({ queryKey: ["litestreamStatus"], queryFn: api.litestreamStatus, refetchInterval: 30000 }), at = q.data;
  const [tone, state]: [Tone, string] = !at ? ["faint", ""] : at.status === "configured" ? ["good", t`已配置`] : at.binary_available ? ["warn", t`可用`] : ["calm", t`未安装`];
  return (
    <Sec name={t`持续备份`} note={t`能重建的检索索引不备份`} acts={<Go to="/health">{t`看运行状况`}</Go>}>
      {!at ? q.isError ? <Notice tone="bad" title={t`备份状态加载失败。`} act={<Button loading={q.isFetching} onClick={() => void q.refetch()}>{t`重试`}</Button>} /> : <Reading of={q} /> : <>
        <Row title={t`主数据库一直同步到另一个位置`} note={at.message || t`可选：装上 litestream 并填好备份位置就能一直同步。`} value={<Tag tone={tone}>{state}</Tag>} />
        {at.db_path && <Stack className="px-3 pt-2"><Fold name={t`高级：备份哪些文件`}><Code label={t`备份哪些文件`}>{[t`包含：${at.db_path}`, ...(at.excluded_paths ?? []).map((p) => t`排除：${p}`)].join("\n")}</Code></Fold></Stack>}
      </>}
    </Sec>
  );
}

/** What each device would use if Alex ran it, read and not touched. */
export function Migration() {
  const skills = useQuery({ queryKey: ["managedSkills"], queryFn: api.managedSkills, gcTime: 0 });
  const sources = useQuery({ queryKey: ["connectors"], queryFn: api.connectors, gcTime: 0 });
  const extensions = useQuery({ queryKey: ["extensions"], queryFn: api.extensions, gcTime: 0 });
  if (!skills.data || !sources.data || !extensions.data) return <Sec name={t`迁移核对`} bare>{[skills, sources, extensions].some((q) => q.isError) ? <Text size="xs" tone="bad" role="alert">{t`未取得完整配置`}</Text> : <Reading of={skills} />}</Sec>;
  const on = skills.data.library.items.filter((s) => s.enabled), tools = Object.values(sources.data.Items).reduce((n, s) => n + Object.keys(s.Allowed).length, 0), added = Object.values(extensions.data.Library.Items).filter((s) => s.Enabled).length;
  return (
    <>
      <Text size="xs" tone="soft" className="leading-5">{t`核对已授权内容。此预览不会修改个人 CLI、登录、项目或自动化。`}</Text>
      <Sec name={t`会带上什么`}>
        <Row title={t`技能`} note={on.map((s) => s.name).join(t`、`) || undefined} value={String(on.length)} control={[<Go key="go" to="/settings?section=skills">{t`管理`}</Go>]} />
        <Row title={t`已授权的 MCP 工具`} value={String(tools)} control={[<Go key="go" to="/settings?section=mcp">{t`管理`}</Go>]} />
        <Row title={t`已启用的扩展`} value={String(added)} control={[<Go key="go" to="/settings?section=hooks">{t`管理`}</Go>]} />
      </Sec>
      <Sec name={t`各设备`} note={t`有独立工作区授权的设备使用受管环境，个人指令、技能和 MCP 不再按目录继承`}>
        {skills.data.nodes.map((n) => <Row key={n.id} title={n.name} value={!n.online ? <Tag tone="faint">{t`离线`}</Tag> : !n.managed ? <Tag tone="warn">{t`待核对隔离环境`}</Tag> : n.receipt ? <Tag tone="good">{t`已准备好`}</Tag> : <Tag tone="calm">{t`可以托管，还没有准备`}</Tag>} />)}
      </Sec>
    </>
  );
}
