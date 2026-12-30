import { t } from "@lingui/core/macro";
import { useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link } from "wouter";
import { api, type Project, type SendChatPayload } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { useAvailability } from "@/components/models/availability";
import { Issue, field, small } from "@/components/MissionActions";
import { newNumber } from "@/lib/composer";

/** 让执行器另开一条只读的对话，找出和这个项目有关的仓库。 */
export function ProjectRecognition({ project, onClose }: { project: Project; onClose: () => void }) {
  const inventory = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, retry: false, gcTime: 0 });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const { blocked } = useAvailability(nodes.data ?? []);
  const [auto, setAuto] = useState(true);
  const [harness, setHarness] = useState("codex");
  // 没等到回音，又按了一次的还是同一句，Alex 不会做两遍。
  const asked = useRef({ words: "", number: "" });
  const agent = useMutation({
    mutationFn: () => {
      const body: SendChatPayload = {
        permission_mode: "plan",
        project_recognition: {
          automatic: auto,
          name: project.name,
          description: project.description,
          project_id: project.id,
          project_revision: project.revision,
          revision: inventory.data!.State.Revision,
          repository_ids: (project.repositories ?? []).map((r) => r.id),
        },
        harness,
        auto_route: false,
        prompt: t`请识别项目「${project.name}」的相关仓库并归纳依据。`,
      };
      const words = JSON.stringify(body);
      if (asked.current.words !== words) asked.current = { words, number: newNumber() };
      return api.sendChat({ ...body, external_msg_id: asked.current.number });
    },
  });
  const empty = inventory.data && !inventory.data.Groups?.length;
  return (
    <Dialog
      open
      title={t`让 Agent 找相关仓库`}
      description={t`另开一条只读的对话来找。项目说明、仓库信息和依赖线索会交给当前模型服务，可能消耗订阅额度。`}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={onClose}>{agent.data ? t`关闭` : t`取消`}</Button>
          {!agent.data && <Button disabled={!inventory.data || empty || blocked({ harness })} loading={agent.isPending} onClick={() => agent.mutate()}>{t`开始找`}</Button>}
        </div>
      }
    >
      {agent.data ? (
        <Link className="text-[13px] text-[var(--working-fg)] hover:underline" href={"/c/" + agent.data.thread_id}>{t`已经开始，去看这条对话`}</Link>
      ) : (
        <div className="flex flex-col gap-3">
          <select aria-label={t`归纳执行器`} className={field} value={harness} onChange={(e) => setHarness(e.target.value)}>
            {blocked({ harness }) && <option disabled value={harness}>{t`请换一个执行器`}</option>}
            {!blocked({ harness: "codex" }) && <option value="codex">Codex</option>}
            {!blocked({ harness: "cc" }) && <option value="cc">Claude Code</option>}
          </select>
          <label className="flex items-start gap-2 text-[13px]">
            <input type="checkbox" className="mt-1" checked={auto} onChange={(e) => setAuto(e.target.checked)} />
            <span>{t`有明确依据的直接关联`}<span className={small + " block"}>{t`只作资料关联，不会让对话进那些目录做事。拿不准的留给你确认。`}</span></span>
          </label>
          {empty && <p className={small}>{t`还没有仓库清单。`} <Link className="text-[var(--working-fg)] hover:underline" href="/repositories">{t`先到「仓库」页扫描设备`}</Link></p>}
          <Issue error={inventory.error || agent.error} />
        </div>
      )}
    </Dialog>
  );
}
