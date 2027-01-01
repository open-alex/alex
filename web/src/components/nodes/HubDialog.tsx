import { t } from "@lingui/core/macro";
import { useLocation } from "wouter";
import type { FeishuRuntimeStatus, HubStatus } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { Text } from "@/components/kit/layout";
import { Row, Rows, Tag, type Tone } from "@/components/kit/parts";
import { buildLabel, hubStarted } from "./NodeVersion";

export function feishuState(feishu?: FeishuRuntimeStatus): { name: string; tone: Tone } {
  if (feishu?.needs_owner) return { name: t`待绑定`, tone: "warn" };
  if (feishu?.running) return { name: t`监听中`, tone: "good" };
  if (feishu?.last_error) return { name: t`连接异常`, tone: "warn" };
  if (feishu?.configured) return { name: t`已停止`, tone: "calm" };
  return { name: feishu?.configured === false ? t`未接入` : "—", tone: "faint" };
}

/** 从哪几处能找到 Alex，它自己跑的是哪一版、带着几台设备。 */
export function HubDialog({ status, feishu, close }: { status?: HubStatus; feishu?: FeishuRuntimeStatus; close: () => void }) {
  const [, navigate] = useLocation(), { name, tone } = feishuState(feishu), slots = status?.slot_status;
  return (
    <Dialog open onOpenChange={(to) => { if (!to) close(); }} title={t`接入方式和 Hub`} note={t`从哪里跟 Alex 说话，和它把活派给谁。`} foot={<Button variant="ghost" onClick={close}>{t`关闭`}</Button>}>
      <Rows label={t`接入方式`}>
        <Row title={t`网页`} note={t`本机和你的域名`} />
        <Row title={t`命令行`} note={t`设备上的 alex 命令`} />
        <Row title={t`飞书`} note={t`私聊和群里的机器人`} value={<Tag tone={tone}>{name}</Tag>} leaves onOpen={() => navigate("/settings?section=feishu")} />
        <Row title="Alex Hub" leaves onOpen={() => navigate("/health")} note={status && <Text size="xs" tone="soft" data-alex-started>{hubStarted(status)}</Text>} value={status?.version && <Text size="xs" tone="soft" data-alex-version>{buildLabel(status.version.version, status.version.commit)}</Text>} />
        <Row title={t`执行设备`} value={status ? t`${status.nodes_online} / ${status.nodes_total} 在线` : "—"} note={slots && t`一共能同时做 ${slots.slot_cap} 件，正在做 ${slots.active} 件`} onOpen={close} />
      </Rows>
    </Dialog>
  );
}
