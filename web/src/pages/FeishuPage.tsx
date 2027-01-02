import { AtSign, ExternalLink, MessageCircle, Settings2, Star } from "lucide-react";
import { useState } from "react";
import { Button, IconButton } from "@/components/kit/button";
import { Drawer } from "@/components/kit/dialog";
import { Chips, Switch } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Detail, Page, Pager, Sec, Split, Tools } from "@/components/kit/page";
import { Glyph, Group, Panel, Row } from "@/components/kit/parts";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";

// 样稿：内容都是编的，只用来定版面。
const why = { at: <AtSign />, dm: <MessageCircle />, room: <Star /> };
const LIST = [
  { id: "1", why: "at" as const, need: true, who: "周一", where: "缓存迁移推进群", time: "18:02", what: "问华东集群今晚能不能切流", reply: "可以，今晚切。你 21 点前把变更单提上来，我来批。", said: [["周一", "zhouyi.x", "17:58", "华东这边压测过了，P99 稳定在 6ms"], ["周一", "zhouyi.x", "18:02", "@李鹏翔 今晚能切流吗？能的话我 21 点前把变更单提了"]] },
  { id: "2", why: "dm" as const, need: true, who: "陈默", where: "私聊", time: "17:46", what: "催你审批只读副本扩容单，今天要用", reply: "看到了，我现在去批。", said: [] },
  { id: "3", why: "at" as const, need: true, who: "林夏", where: "Oncall 值班群", time: "16:31", what: "想确认大 key 告警归谁跟进", reply: "", said: [] },
  { id: "4", why: "room" as const, need: false, who: "巡检助手", where: "资源池负载巡检", time: "17:18", what: "华北资源池写流量 10 分钟涨了 3 倍，已自动恢复", reply: "", said: [] },
  { id: "5", why: "room" as const, need: false, who: "赵宁", where: "基础架构周知", time: "15:20", what: "下周三凌晨机房网络割接，影响 2 个可用区", reply: "", said: [] },
  { id: "6", why: "dm" as const, need: false, who: "孙悦", where: "私聊", time: "14:05", what: "发来上周故障复盘文档，说不急，有空看", reply: "", said: [] },
  { id: "7", why: "at" as const, need: false, who: "吴桐", where: "效能指标对齐", time: "11:40", what: "告诉你指标口径已按你的意见改好", reply: "", said: [] },
];
const ROOMS = [["资源池负载巡检", "只看没自动恢复的突增"], ["基础架构周知", "割接、停服、权限变更"], ["缓存迁移推进群", "由 Alex 判断"]];

export function FeishuPage() {
  const [at, setAt] = useState(""), [kind, setKind] = useState("all"), [say, setSay] = useState("yes"), [set, setSet] = useState(location.search.includes("set"));
  const shown = LIST.filter((it) => kind === "all" || it.why === kind), now = LIST.find((it) => it.id === (at || "1"))!, n = LIST.indexOf(now);
  const row = (it: typeof LIST[number]) => <Row key={it.id} lead={<Glyph>{why[it.why]}</Glyph>} title={it.what} time={it.time} note={`${it.who} · ${it.where}`} current={it === now} onOpen={() => setAt(it.id)} />;
  return (
    <Page pane name="飞书" act={<IconButton label="关注什么" icon={<Settings2 />} onClick={() => setSet(true)} />}>
      <Split open={!!at} back="飞书" onBack={() => setAt("")}
        tools={<Tools pane><Chips label="只看" value={kind} onChange={setKind} of={[{ value: "all", label: "全部" }, { value: "at", label: "@我" }, { value: "dm", label: "私聊" }, { value: "room", label: "重点群" }]} /></Tools>}
        list={<><Group name="要你回" count={shown.filter((it) => it.need).length}>{shown.filter((it) => it.need).map(row)}</Group><Group name="知道就行" count={shown.filter((it) => !it.need).length}>{shown.filter((it) => !it.need).map(row)}</Group></>}
        detail={<Detail title={now.what} facts={<Text size="xs" tone="soft">{now.who} · {now.where} · 今天 {now.time}</Text>} acts={<Button variant="ghost" icon={<ExternalLink />}>去飞书</Button>} nav={<Pager at={n + 1} of={LIST.length} />}>
          <Panel title="可以这样回" act={<Chips label="你的意思" value={say} onChange={setSay} of={[{ value: "yes", label: "能切" }, { value: "no", label: "先不切" }]} />} foot={<><Button variant="primary">复制，去飞书回</Button><Button>改一改</Button><Button variant="ghost">不用回</Button></>}><Text block className="leading-6">{say === "yes" ? now.reply : "今晚先不切，P99 我还想再看看，明天上午给你准信。变更单先别提。"}</Text></Panel>
          <Sec name="原话" bare><Stack className="gap-4">{now.said.map(([who, mail, time, text]) => <Stack key={time} className="gap-0.5"><Flex><Text strong>{who}</Text><Text size="xs" tone="faint">{mail} · {time}</Text></Flex><MarkdownMessage evidence content={text!} /></Stack>)}</Stack></Sec>
        </Detail>} />
      <Drawer open={set} onOpenChange={setSet} title="关注什么" note="打开就生效。只整理给你看，不会替你发消息。">
        <Sec name="一直盯着">
          <Row lead={<Glyph><AtSign /></Glyph>} title="@我的" note="所有群里 @ 到你的消息，@所有人 不算" value={<Switch label="@我的" checked onChange={() => {}} />} />
          <Row lead={<Glyph><MessageCircle /></Glyph>} title="私聊我的" note="所有人发给你的私聊，机器人通知不算" value={<Switch label="私聊我的" checked onChange={() => {}} />} />
        </Sec>
        <Sec name="重点群" note="只留要紧的，闲聊略过" acts={<Button>添加群</Button>}>
          {ROOMS.map(([name, what]) => <Row key={name} lead={<Glyph><Star /></Glyph>} title={name} note={what} onOpen={() => {}} />)}
        </Sec>
      </Drawer>
    </Page>
  );
}
