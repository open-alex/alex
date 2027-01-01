import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useParams } from "wouter";
import { api } from "@/api/client";
import { Go } from "@/components/kit/button";
import { Column, Page } from "@/components/kit/page";
import { Empty } from "@/components/kit/parts";
import { named } from "@/components/nodes/DeviceSessions";
import { nodeAt } from "@/components/nodes/NodeVersion";
import { OutsideTalk } from "@/components/nodes/OutsideTalk";
import { useOutsideSessions } from "@/components/shell/useOutside";
import { isUnread, Reading, Unread } from "@/components/Unread";

const LONG = 40;
/** 本人在别的编程工具里聊的一条会话，导入进来只能看。 */
export function OutsidePage() {
  const { nodeId, source, sessionId } = useParams<{ nodeId: string; source: string; sessionId: string }>(), list = useOutsideSessions();
  const device = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data?.find((n) => n.ID === nodeId)?.Name || nodeId;
  const s = list.data?.sessions.find((one) => one.node_id === nodeId && one.source === source && one.id === sessionId), name = s?.title || named(source);
  return (
    <Page name={name.length > LONG ? name.slice(0, LONG) + "…" : name} act={<Go to={nodeAt(nodeId)}>{device}</Go>}>
      {s ? <OutsideTalk key={s.node_id + s.source + s.id} s={s} device={device} /> : (
        <Column>{isUnread(list) ? <Unread of={list} /> : !list.data ? <Reading of={list} /> : <Empty title={t`没有登记这条会话`} note={t`可能已经在原设备上删掉了。`} action={<Go to={nodeAt(nodeId)} variant="secondary">{t`回到设备页`}</Go>} />}</Column>
      )}
    </Page>
  );
}
