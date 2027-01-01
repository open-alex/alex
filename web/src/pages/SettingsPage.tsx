import { t } from "@lingui/core/macro";
import { Bot, Cpu, MessageCircle, Palette, Server, UserRound, Wrench, type LucideIcon } from "lucide-react";
import { useState, type ComponentType } from "react";
import { Redirect, useLocation, useParams, useSearch } from "wouter";
import { Find } from "@/components/kit/form";
import { Text } from "@/components/kit/layout";
import { Detail, Page, Split, Tabs, Tools } from "@/components/kit/page";
import { Glyph, Row } from "@/components/kit/parts";
import { Desk, Identity, Instructions, Permission } from "./settings/assistant";
import { BotPage, BOTS } from "./settings/bot";
import { Bots } from "./settings/bots";
import { Connections } from "./settings/connections";
import { Executors } from "./settings/executors";
import { Extensions } from "./settings/extensions";
import { Feishu } from "./settings/feishu";
import { Groups } from "./settings/groups";
import { Judge } from "./settings/judge";
import { Appearance, LanguageTab, MenuOrder } from "./settings/look";
import { Market } from "./settings/market";
import { Notices } from "./settings/notice";
import { Personal } from "./settings/personal";
import { Profile, ProfileForm, Scope } from "./settings/profile";
import { Skills } from "./settings/skills";
import { Backup, Login, Migration } from "./settings/system";
import { Tiers } from "./settings/tiers";

/** One subject. Its id is in the address, as /settings?section=…, and has been since before there were groups. */
interface Section { id: string; name: string; body: ComponentType; /** What is set there, to be found by its name */ holds: string[] }
interface Group { id: string; name: string; icon: LucideIcon; of: Section[] }

const GROUPS: Group[] = [
  { id: "me", name: t`你`, icon: UserRound, of: [
    { id: "profile", name: t`个人档案`, body: Profile, holds: [t`我的称呼`, t`身份`, t`性格`, t`决策习惯`, t`审美`, t`技术取向`, t`协作与节奏`, t`近期关注`, t`助理风格`, t`常用工具`, t`各项目的约定`, t`重新认识一下`, t`以前的版本`] },
    { id: "scope", name: t`使用范围`, body: Scope, holds: [t`对我生效`, t`「我是谁？」回答预览`, t`长期记忆`] },
  ] },
  { id: "look", name: t`界面`, icon: Palette, of: [
    { id: "appearance", name: t`外观`, body: Appearance, holds: [t`主题`, t`浅色主题`, t`深色主题`, t`对话正文`, t`代码和命令输出`, t`使用手形光标`, t`强调色`, t`背景色`, t`前景色`, t`对比度`, t`界面字体`, t`代码字体`, t`半透明侧栏`, t`复制主题`] },
    { id: "language", name: "语言 / Language", body: LanguageTab, holds: ["中文", "English"] },
    { id: "menu", name: t`菜单`, body: MenuOrder, holds: [t`调整菜单`, t`手机底栏`, t`恢复默认`] },
  ] },
  { id: "alex", name: t`助理`, icon: Bot, of: [
    { id: "identity", name: t`名字和身份`, body: Identity, holds: [t`你怎么叫它`, t`头像`, t`助理身份`] },
    { id: "instructions", name: t`全局指令`, body: Instructions, holds: [t`Markdown 指令`, t`版本历史`, t`导入 Markdown`] },
    { id: "desk", name: t`总台`, body: Desk, holds: [t`总台主会话`, t`现在接待的对话`] },
    { id: "permission", name: t`权限`, body: Permission, holds: [t`新对话默认`, t`完全放开`, t`各执行器会怎么做`] },
  ] },
  { id: "tool", name: t`技能与工具`, icon: Wrench, of: [
    { id: "skills", name: t`技能`, body: Skills, holds: [t`导入技能`, t`从设备扫描`] },
    { id: "market", name: t`插件市场`, body: Market, holds: [t`添加市场`, t`已安装的插件`] },
    { id: "mcp", name: t`MCP 服务`, body: Connections, holds: [t`授权工具`, t`操作记录`] },
    { id: "hooks", name: t`Hooks 与插件`, body: Extensions, holds: [t`导入扩展`, t`试运行`] },
  ] },
  { id: "model", name: t`模型`, icon: Cpu, of: [
    { id: "tiers", name: t`默认与档位`, body: Tiers, holds: [t`默认模型`, t`轻量任务`, t`派发档位`, t`备用模型`, t`单独指定的地方`] },
    { id: "executors", name: t`执行器与目录`, body: Executors, holds: [t`执行器`, t`完整模型目录`, t`全部设备刷新`, t`管理可用的执行器和模型`, t`执行器默认型号`, t`权限和推理强度对照`] },
    { id: "judge", name: t`分类器`, body: Judge, holds: [t`开启分类器`, t`按回复整理任务清单`, t`建议把同一件事的对话归到一起`, t`把握高时自动归类`, t`话题测试`, t`最近的判断`] },
  ] },
  { id: "feishu", name: t`飞书`, icon: MessageCircle, of: [
    { id: "feishu", name: t`连接`, body: Feishu, holds: [t`主机器人`, t`扫码接入`, t`发送测试消息`, t`你的飞书账号`, t`默认执行档位`, t`消息展示模式`, t`解绑`] },
    { id: "bots", name: t({ message: "机器人档案", context: "导航" }), body: Bots, holds: [t`扫码建机器人`, t`可以讲代码细节`] },
    { id: "groups", name: t`群聊`, body: Groups, holds: [t`在哪些群里回答`, t`本群发言身份`, t`没有 @ 也答`, t`你的网段`] },
    { id: "notice", name: t`提醒`, body: Notices, holds: [t`需要我时发私聊`, t`到期再提醒一次`, t`免打扰时段`] },
    { id: "mine", name: t`个人飞书`, body: Personal, holds: [t`个人飞书档案`, t`加一个来源`, t`查档案`, t`场景委托`] },
  ] },
  { id: "sys", name: t`系统`, icon: Server, of: [
    { id: "login", name: t`登录与访问`, body: Login, holds: [t`退出登录`, t`用令牌登录`] },
    { id: "backup", name: t`备份`, body: Backup, holds: [t`持续备份`] },
    { id: "migration", name: t`迁移核对`, body: Migration, holds: [t`各设备`] },
  ] },
];
const at = (id: string) => "/settings?section=" + id;

/** A page that became a section here. Its address still opens it, with what it was asked for. */
export function NowInSettings({ section }: { section: string }) {
  const q = new URLSearchParams(useSearch());
  q.set("section", section);
  return <Redirect to={"/settings?" + q} replace />;
}

export function SettingsPage() {
  const { profileId } = useParams<{ profileId?: string }>(), inAddress = new URLSearchParams(useSearch()).get("section"), asked = profileId ? "bots" : inAddress, [, go] = useLocation(), [words, setWords] = useState("");
  const group = GROUPS.find((g) => g.of.some((s) => s.id === asked)) ?? GROUPS[0]!, section = group.of.find((s) => s.id === asked) ?? group.of[0]!, Body = section.body;
  const all = GROUPS.flatMap((g) => g.of.map((s) => ({ g, s }))), hit = (name: string) => name.toLowerCase().includes(words.trim().toLowerCase());
  const found = words.trim() ? all.flatMap(({ g, s }) => [s.name, ...s.holds].filter(hit).map((name) => ({ g, s, name }))).slice(0, 20) : undefined;
  return (
    <ProfileForm>
      <Page pane name={t`设置`}>
        <Split slim open={!!asked} back={profileId ? t`回到列表` : t`设置`} onBack={() => go(profileId ? BOTS : "/settings")} tools={<Tools pane><Find grow hint={t`搜设置`} value={words} onChange={setWords} /></Tools>}
          list={found
            ? found.length ? found.map(({ g, s, name }) => <Row key={s.id + name} title={name} note={name === s.name ? g.name : `${g.name} › ${s.name}`} onOpen={() => go(at(s.id))} />) : <Row title={<Text tone="soft">{t`没有匹配的设置`}</Text>} />
            : GROUPS.map((g) => <Row key={g.id} title={g.name} lead={<Glyph><g.icon className="size-4" /></Glyph>} current={g === group} onOpen={() => go(at(g.of[0]!.id))} />)}
          detail={profileId ? <BotPage key={profileId} id={profileId} /> : <Detail title={group.name}><Tabs name={t`${group.name}的设置`} value={section.id} onChange={(id) => go(at(id), { replace: true })} of={group.of.map(({ id, name }) => ({ id, name }))}><Body key={section.id} /></Tabs></Detail>} />
      </Page>
    </ProfileForm>
  );
}
