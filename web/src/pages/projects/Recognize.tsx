import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { api, type Project, type SendChatPayload } from "@/api/client";
import { Button, Go, Jump } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { PickField, SwitchField } from "@/components/kit/form";
import { Text } from "@/components/kit/layout";
import { useAvailability } from "@/components/models/availability";
import { newNumber } from "@/lib/composer";

/** 让执行器另开一条只读的对话，找出和这个项目有关的仓库。 */
export function Recognize({ project, onClose }: { project: Project; onClose: () => void }) {
  const inventory = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, retry: false, gcTime: 0 });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const { blocked } = useAvailability(nodes.data ?? []);
  const [auto, setAuto] = useState(true), [harness, setHarness] = useState("codex");
  // 没等到回音，又按了一次的还是同一句，Alex 不会做两遍。
  const asked = useRef({ words: "", number: "" });
  const agent = useMutation({
    mutationFn: () => {
      const body: SendChatPayload = {
        permission_mode: "plan",
        project_recognition: {
          automatic: auto, name: project.name, description: project.description, project_id: project.id, project_revision: project.revision,
          revision: inventory.data!.State.Revision, repository_ids: (project.repositories ?? []).map((r) => r.id),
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
  const empty = inventory.data && !inventory.data.Groups?.length, error = inventory.error || agent.error;
  return (
    <Dialog open title={t`让 Agent 找相关仓库`} note={t`另开一条只读的对话来找。项目说明、仓库信息和依赖线索会交给当前模型服务，可能消耗订阅额度。`} onOpenChange={(open) => { if (!open) onClose(); }}
      foot={agent.data ? <><Button onClick={onClose}>{t`关闭`}</Button><Go variant="primary" to={"/c/" + agent.data.thread_id}>{t`去看这条对话`}</Go></>
        : <><Button onClick={onClose}>{t`取消`}</Button><Button variant="primary" disabled={!inventory.data || empty || blocked({ harness })} loading={agent.isPending} onClick={() => agent.mutate()}>{t`开始找`}</Button></>}>
      {agent.data ? <Text>{t`已经开始了。找到的会写在那条对话里，要你确认的也在那里。`}</Text> : (
        <>
          <PickField name={t`用哪个执行器`} value={blocked({ harness }) ? undefined : harness} onChange={setHarness} placeholder={t`请换一个执行器`}
            of={[!blocked({ harness: "codex" }) && { value: "codex", label: "Codex" }, !blocked({ harness: "cc" }) && { value: "cc", label: "Claude Code" }].filter((it) => !!it)} />
          <SwitchField name={t`有明确依据的直接关联`} note={t`只登记资料，不会让对话进那些目录做事。拿不准的留给你确认。`} checked={auto} onChange={setAuto} />
          {empty && <Text block size="xs" tone="soft">{t`还没有仓库清单。`} <Jump to="/nodes?view=repo">{t`先到「仓库」页扫描设备`}</Jump></Text>}
          {error && <Text block role="alert" size="xs" tone="bad">{error.message}</Text>}
        </>
      )}
    </Dialog>
  );
}
