import { useQuery } from "@tanstack/react-query";
import { api, type PermissionMode, type SessionInfo, type TierInEffect } from "@/api/client";
import { useAvailability } from "@/components/models/availability";
import { tiersIn, whoRuns } from "@/components/models/modelUtils";
import { notSent } from "@/components/Unheard";
import { useAttachments } from "@/lib/attachments";
import { runsOn, tierOf, useChoice } from "@/lib/choice";
import { useSent, useTextDraft } from "@/lib/composer";

export interface Box {
  /** 哪个输入框：写的字、附件、选好的项和没送到的话都按它存，见 lib/composer.tsx。 */
  id: string;
  permission: {
    /** 不另选就是这一档。 */
    usual?: PermissionMode;
    /** 刚发出去的那句选的，对话还没换过来。 */
    sent?: PermissionMode | null;
    actual?: TierInEffect | null;
    /** 选回原来那档就等于没选。首页的话可能接到别的对话里去，那里原来是哪档不知道，所以选了就算。 */
    same?: boolean;
    /** 选了管到哪儿，写在选单最下面。 */
    scope: string;
  };
  /** 接着的那条对话正用着的，没有就按档位挑。 */
  session?: SessionInfo | null;
  sessionNode?: string;
  problem?: string | null;
}

/** 一个输入框里写着什么、选着什么，照现在的选法会交给谁。样子由各页自己画。 */
export function useComposer({ id, permission, session, sessionNode, problem }: Box) {
  const [text, setText] = useTextDraft(id);
  const files = useAttachments(id);
  const { choice, choose, override } = useChoice(id);
  const lost = useSent(id);

  const available = useAvailability(useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data ?? []);
  const { nodes } = available;
  const tiers = useQuery({ queryKey: ["tiers"], queryFn: api.tiers }).data?.tiers ?? [];
  const tierId = (!choice.tier && tiers.find((t) => t.id === session?.Tier && t.candidates.some((c) => c.harness === override.harness))?.id) || tierOf(choice, tiers);

  const picked = choice.permission ?? permission.sent;
  const mode = picked ?? permission.usual;
  const actual = picked ? null : permission.actual;
  // Where the owner wants to be asked, Antigravity hands over to somebody who does.
  const stays = !choice.tier && !(mode === "default" && session?.Harness === "agy") && session;
  const now = session && !choice.tier ? runsOn(session, nodes) : undefined;
  const usable = tiersIn(mode, available.tiers(tiers));
  const runs = whoRuns(nodes, usable, tierId, {
    mode,
    harness: override.harness || (stays && stays.Harness) || "",
    node: override.node || (stays && stays.NodeID) || "",
  });
  const changedDirectory = choice.cwd !== undefined && (choice.cwd || ".") !== (session?.CWD || ".");
  const willHandoff = !!session && (changedDirectory || !!choice.tier || (["node", "harness", "model", "effort"] as const).some((k) => override[k] && override[k] !== (now?.[k] || "default")));

  const cwd = choice.cwd ?? session?.CWD ?? "";
  const device = override.node || sessionNode;
  const written = text.trim().length > 0 || files.assetIds.length > 0;
  const wrong = problem ?? (lost.box && notSent(lost.box));
  return { available, text, setText, files, choice, choose, override, lost, nodes, usable, tierId, mode, actual, stays, now, runs, willHandoff, cwd, device, written, wrong };
}
