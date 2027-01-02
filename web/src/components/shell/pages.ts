import { t } from "@lingui/core/macro";
import type { IconName } from "@/components/look/Icon";

export interface Page {
  path: string;
  name: string;
  icon: IconName;
  /** 搜索里写得更全一点的名字，和还能用哪些词找到它 */
  full?: string;
  words?: string[];
  /** 收在哪一页里面：菜单上不另占一行，地址照旧能打开 */
  under?: string;
}

export const HOME = "/";
/** 对话就是左栏下半截那份清单，所以桌面的菜单里不另列；手机底栏有它。 */
export const TALKS = "/c";
/** 别人发给他的。从哪个应用来都在这一页，一个都没接上就没有这一页。 */
export const MESSAGES = "/messages";
const SETTINGS = "/settings", RUN = "/health";
export const dailyPage: Page = { path: "/health?view=day", name: t`每日反馈`, icon: "calendarClock", under: RUN };

/** 能打开的页面就这一份名单。左栏的菜单、标签、搜索都照它写。 */
export const PAGES: Page[] = [
  { path: HOME, name: t`总台`, icon: "home" },
  { path: TALKS, name: t`对话`, icon: "chat" },
  { path: "/missions", name: t`事项`, icon: "spec", words: [t`全部事项`, t`全部进度`, t`目标`, t`推进记录`, t`成果`, t`交付物`, t`正在做`, t`等你`, t`等条件`, t`需要我`, t`刚完成`] },
  { path: MESSAGES, name: t({ message: "消息", context: "导航" }), icon: "at", words: [t`飞书`, t`@我`, t`私聊`, t`重点群`, t`等你回`] },
  { path: "/projects", name: t`项目`, icon: "folder" },
  { path: "/knowledge", name: t`知识库`, icon: "context", words: [t`长期记忆`, t`文档`, t`归档`, t`回收区`] },
  { path: "/nodes", name: t({ message: "设备", context: "导航" }), icon: "monitor", words: [t`配对`, t`执行器`, t`并发`] },
  { path: "/automations", name: t`自动化`, icon: "calendarClock" },
  { path: "/repositories", name: t`仓库`, icon: "branch", words: [t`工作目录`], under: "/nodes" },
  { path: RUN, name: t({ message: "运行", context: "导航" }), icon: "bolt", words: [t`运行状况`, t`告警`, t`延迟`, t`巡检`] },
  { path: SETTINGS, name: t`设置`, icon: "gear", words: [t`偏好`, t`人格`, t`记忆`, t`称呼`] },
  { path: "/settings?section=feishu", name: t({ message: "飞书", context: "导航" }), icon: "globe", full: t`飞书连接`, words: [t`渠道`, "Lark"], under: SETTINGS },
  { path: "/settings?section=bots", name: t({ message: "机器人档案", context: "导航" }), icon: "user", words: [t`飞书机器人`], under: SETTINGS },
  { path: "/settings?section=tiers", name: t({ message: "模型", context: "导航" }), icon: "sparkles", full: t`模型与执行器`, under: SETTINGS },
  { path: "/telemetry", name: t`用量与额度`, icon: "target", words: [t`可观测`, t`用量`, t`预算`, "token"], under: RUN },
];

/** 这几页搬进了设置，旧地址照旧打开。 */
const IN_SETTINGS = ["/models", "/channels", "/profiles"];
/** 并进别的页的那些：旧链接打开的是并成的那一页，他在菜单里排过的位置也留给它。 */
const JOINED: Record<string, string> = { "/progress": "/missions", "/results": "/missions", "/repositories": "/nodes", "/feishu": MESSAGES };

const IN_MENU = PAGES.filter((p) => !p.under).map((p) => p.path);
/** 手机的底栏放菜单的前这么几项，第五格是「更多」。 */
export const BAR = 4;
/** 他没有动过的时候，前六项露着，有「消息」就多露一项，其余收在「更多」里。 */
const SHOWN = 6;

export const pageOf = (path: string) => PAGES.find((p) => p.path === path)!;

/** 这个地址是哪一页。没有这一页的都打开总台，和路由一致。 */
export function pageAt(pathname: string): Page {
  const root = "/" + (pathname.split("/")[1] ?? "");
  return PAGES.find((p) => p.path === (JOINED[root] ?? root)) ?? pageOf(IN_SETTINGS.includes(root) ? SETTINGS : HOME);
}

/** 对话的地址里写着是哪一条。 */
export const threadAt = (pathname: string) => /^\/c\/([^/]+)/.exec(pathname)?.[1];

/** 外壳顶上放什么：总台、对话，还是自己有页头的页。 */
export const placeOf = (pathname: string) => pageAt(pathname).path === HOME ? "home" : pageAt(pathname).path === TALKS ? "talk" : "page";

/** 菜单就是一份排好的名单，这一格后面的都收在「更多」里。 */
export const CUT = "|";
/** 菜单上有的那几页。没接上来源时少一页。 */
export const present = (list: string[], messages: boolean) => messages ? list : list.filter((path) => path !== MESSAGES);
export function usualOf(messages: boolean) {
  const all = present(IN_MENU, messages), shown = SHOWN + Number(messages);
  return [...all.slice(0, shown), CUT, ...all.slice(shown)];
}

export function cut(list: string[]) {
  const at = list.indexOf(CUT);
  return [list.slice(0, at), list.slice(at + 1)] as const;
}

/** 照他存下来的排。现在没有的页去掉，后来新加的接在最后，总台不会收起来。「消息」这会儿不在菜单上，它的位置也留着。 */
export function arranged(menu: { order: string[]; more: string[] } | undefined, messages: boolean): string[] {
  if (!menu?.order?.length) return usualOf(messages);
  const known = (list: string[]) => list.map((path) => JOINED[path] ?? path).filter((path) => IN_MENU.includes(path));
  const list = [...new Set([...known(menu.order), CUT, ...known(menu.more ?? []), ...present(IN_MENU, messages)])];
  return allowed(list) ? list : [HOME, ...list.filter((path) => path !== HOME)];
}

/** 桌面的菜单不列对话和设置：对话是下面那棵树，设置是左下角一直在的齿轮。 */
const ELSEWHERE = [TALKS, SETTINGS];
export const listed = (list: string[]) => list.filter((path) => !ELSEWHERE.includes(path));
/** 没列出来的那几页，挪完以后还跟在原来那一项后面，别处的顺序不变。 */
export function relisted(next: string[], was: string[]) {
  const whole = [...next];
  was.forEach((path, i) => !whole.includes(path) && whole.splice(whole.indexOf(was[i - 1]!) + 1, 0, path));
  return whole;
}

/** 总台一直留在菜单里。 */
export const allowed = (list: string[]) => list.indexOf(HOME) < list.indexOf(CUT);
export const same = (a: string[], b: string[]) => a.join() === b.join();

/** 桌面和手机共用同一份顺序。恢复默认时留空，以后新入口可以跟随默认布局。 */
export function menuOf(list: string[], open: boolean, messages: boolean) {
  const [order, more] = same(present(list, messages), usualOf(messages)) ? [[], []] : cut(list);
  return { order, more, open };
}
