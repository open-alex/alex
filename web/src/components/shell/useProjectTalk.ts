import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useLocation } from "wouter";
import { api } from "@/api/client";
import { isEmpty, NEW, readChoice, readSent, writeChoice } from "@/lib/composer";
import { toast } from "./Toast";
import { write } from "./useNewTalk";

// Never put a new working directory under an existing draft, quotation or
// unconfirmed send. Home and New Conversation have separate draft stores.
const available = (id: string) => isEmpty(id) && !readChoice(id).quote && !readSent(id).length;

/** 在一个项目里新开一条：开出来就列在它下面，有连着的代码目录就在那里做。没有目录的项目照样能开。 */
export function useProjectTalk() {
  const [, navigate] = useLocation();
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects }).data;
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data;
  return (id: string) => {
    const project = projects?.find((p) => p.id === id);
    if (!project) return;
    const primary = project.repositories?.find((r) => r.primary)?.id;
    const folders = project.folders.filter((f) => !project.repositories?.some((r) => r.id === f.repository_id && r.metadata_only)).map((f) => ({
      path: f.path, node: nodes?.find((n) => n.ID === f.node_id),
      main: !!primary && f.repository_id === primary,
    }));
    const folder = folders.filter((f) => f.node?.Status === "online").sort((a, b) => Number(b.main) - Number(a.main))[0];
    const box = available(NEW) ? NEW : available("home") ? "home" : "";
    if (!box) {
      toast(t`总台和新对话都有未发内容，请先处理一份草稿。`, {
        act: { name: t`查看草稿`, run: () => navigate("/c") },
      });
      return;
    }
    const { cwd: _, cwdNode, node, into: __, quote: ___, inCopy: ____, ...rest } = readChoice(box);
    writeChoice(box, {
      ...rest,
      // 上次跟着目录选上的设备，不带到这个项目来。
      ...(node && node !== cwdNode && { node }),
      ...(folder?.node && { cwd: folder.path, node: folder.node.Name, cwdNode: folder.node.Name }),
      filed: { id, name: project.name },
      ...(box === "home" && { direct: true }),
    });
    if (folders.length && !folder) toast(t`「${project.name}」的目录现在都连不上，这条先不带目录。`);
    navigate(box === "home" ? "/" : "/c");
    requestAnimationFrame(write);
  };
}
