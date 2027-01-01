import { t } from "@lingui/core/macro";
import { useMutation } from "@tanstack/react-query";
import { useRef } from "react";
import { useLocation } from "wouter";
import { api, type SendChatPayload } from "@/api/client";
import { unreached, useOwnerPage } from "@/api/webAccess";
import { Button } from "@/components/kit/button";
import { toast } from "@/components/shell/Toast";
import { newNumber } from "@/lib/composer";
import { evidence, stamp, type Check, type Report } from "./model";

/** 把现在的告警连同读数交给 Alex，另开一条对话去查，按完就到那条对话里看。 */
export function Analyze({ alerts, report: r, stale }: { alerts: Check[]; report: Report; stale: boolean }) {
  const owner = useOwnerPage(), [, navigate] = useLocation();
  // 没等到回音，又按了一次的还是同一句，Alex 不会开两条。断线时按钮留着不让按，编号才不会丢。
  const unheard = useRef<SendChatPayload>(undefined);
  const ask = useMutation({
    mutationFn: () => {
      // 日志和数据库在 Alex 自己那台上。它没连着时由 Alex 挑一台。
      const home = r.Devices?.find((d) => d.Hub && d.Online);
      const list = alerts.map((a, i) => `${i + 1}. ${a.title}${a.value ? ` · ${a.value}` : ""}\n${evidence(r, a).map((line) => `   - ${line}`).join("\n")}`).join("\n");
      unheard.current ??= {
        prompt: t`分析「运行」页现在的 ${alerts.length} 条告警，能优化的直接优化。` + "\n\n" + t`${stamp(r.At)} 采样，Alex 版本 ${r.HubVersion}，最近启动 ${stamp(r.Started)}：` + "\n" + list + "\n\n"
          + t`逐条用线上记录和日志找原因，分清是真故障还是告警算得不准，同一个原因的合在一起说。` + "\n"
          + t`随时能撤回、又不影响别的任务的，直接做，做完核对效果。改代码、重启、换版、删数据、改密钥或权限，先写清做法，等我同意。` + "\n"
          + t`最后先给结论，再逐条写原因、依据、做了什么、还要我定什么。`,
        auto_route: false, force_new_session: true, external_msg_id: newNumber(), ...(home && { node: home.Name }),
      };
      return api.sendChat(unheard.current);
    },
    onSuccess: ({ thread_id }) => navigate("/c/" + encodeURIComponent(thread_id)),
    onError: (e: Error) => toast(t`没有开始分析：${e.message}`, { bad: true }),
    onSettled: (_, e) => { if (!unreached(e)) unheard.current = undefined; },
  });
  return owner && alerts.length > 0 && <Button title={t`另开一条对话，查清原因并处理`} disabled={stale} loading={ask.isPending} onClick={() => ask.mutate()}>{t`分析并优化`}</Button>;
}
