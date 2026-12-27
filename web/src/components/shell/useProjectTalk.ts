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

export function useProjectTalk() {
  const [, navigate] = useLocation();
  const projects = useQuery({ queryKey: ["projects"], queryFn: api.projects }).data;
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data;
  const folders = (id: string) => {
    const project = projects?.find((p) => p.id === id);
    const primary = project?.repositories?.find((r) => r.primary)?.id;
    const folders = (project?.folders ?? []).filter((f) => !project?.repositories?.some((r) => r.id === f.repository_id && r.metadata_only));
    return folders.map((f) => ({
      path: f.path, node: nodes?.find((n) => n.ID === f.node_id),
      main: !!primary && f.repository_id === primary,
    })).filter((f) => f.node?.Status === "online").sort((a, b) => Number(b.main) - Number(a.main));
  };
  return {
    can: (id: string) => !!folders(id).length,
    go(id: string) {
      const folder = folders(id)[0];
      if (!folder?.node) return;
      const box = available("home") ? "home" : available(NEW) ? NEW : "";
      if (!box) {
        toast(t`总台和新对话都有未发内容，请先处理一份草稿。`, {
          act: { name: t`查看草稿`, run: () => navigate("/") },
        });
        return;
      }
      const name = folder.node.Name;
      writeChoice(box, { ...readChoice(box), cwd: folder.path, node: name, cwdNode: name,
        into: undefined, quote: undefined, direct: box === "home" });
      navigate(box === "home" ? "/" : "/c");
      requestAnimationFrame(write);
    },
  };
}
