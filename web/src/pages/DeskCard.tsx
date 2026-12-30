import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "wouter";
import { DeskInbox } from "@/components/home/Desk";
import { api } from "@/api/client";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Switch } from "@/components/affect/switch-clean";

/** 总台主会话的开关。 */
export function DeskCard() {
  const qc = useQueryClient();
  const desk = useQuery({ queryKey: ["desk"], queryFn: api.desk });
  const save = useMutation({ mutationFn: api.switchDesk, onSuccess: () => Promise.all(["desk", "threads", "timeline", "progress"].map((key) => qc.invalidateQueries({ queryKey: [key] }))) });
  const on = save.isPending ? save.variables : !!desk.data?.on;
  const error = save.error ?? desk.error;
  return (
    <Card>
      <CardHeader title={t`总台`} description={t`首页说的话由谁接。只管网页，飞书照旧。`} />
      <CardContent className="flex flex-col gap-3">
        <Switch placement="end" label={t`总台主会话（试用）`} aria-label={t`总台主会话`} checked={on} disabled={!desk.data || save.isPending}
          description={t`打开后，首页就是主会话。分类器认准的续话直达原对话，其他没点名的话交给总台。它直接回答，或者把事情派给新对话，做完、没做成、要你定的都会回来告诉你。`}
          onChange={(e) => save.mutate(e.target.checked)} />
        {desk.data?.on && !desk.data.ready && <p role="status" className="m-0 text-[12px] text-[var(--attention-fg)]">{t`现在没有能坐总台的设备，说的话照原来的办法走。设备连上、更新到新版后就会生效。`}</p>}
        {desk.data?.thread_id && <Link href={desk.data.on ? "/" : `/c/${desk.data.thread_id}`} className="text-[12.5px]">{t`打开这条对话`}</Link>}
        <DeskInbox desk={desk.data} />
        {error && <p role="alert" className="m-0 text-[12px] text-[var(--danger-fg)]">{error.message}</p>}
        <ul className="m-0 flex list-disc flex-col gap-1 pl-4 text-[12.5px] leading-relaxed text-[var(--ink-2)]">
          <li>{t`默认会做到上线并核实。只有删除数据、改密钥或权限、花钱、对外发布需要你点头。`}</li>
          <li>{t`它默认用「最强推理」那一档，在首页点「主会话」可更换执行器、模型和权限。每次有任务结束都会多用一轮额度。`}</li>
          <li>{t`想自己另开一条，在输入框的「归到哪件」里选「新开一件」。`}</li>
        </ul>
      </CardContent>
    </Card>
  );
}
