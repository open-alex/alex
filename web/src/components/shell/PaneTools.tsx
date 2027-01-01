import { t } from "@lingui/core/macro";
import { useQueryClient } from "@tanstack/react-query";
import { X } from "lucide-react";
import { api } from "@/api/client";
import { HubError } from "@/api/webAccess";
import { IconButton } from "@/components/kit/button";
import type { MenuEntry } from "@/components/kit/parts";
import { usePhone } from "@/components/look/Look";
import { useHere } from "./PaneStage";
import { closePane, hasRoom, keyOf, splitHere } from "./panes";
import { shutTab } from "./tabs";
import { toast } from "./Toast";

/** 一格右上角：分屏，和关掉这一格。旁支关掉就归档，和问完就散一样；还在做的留着。 */
export function usePaneTools(onSide?: () => void) {
  const { id, path, on, many, side } = useHere();
  const qc = useQueryClient();
  const thread = keyOf(path);
  const again = () => {
    for (const key of ["threads", "thread", "progress"]) void qc.invalidateQueries({ queryKey: [key] });
  };
  const close = async () => {
    closePane(id);
    if (!side) return;
    if (thread.startsWith("new")) return shutTab("new");
    try {
      await api.changeThread(thread, { archived: true });
      shutTab(thread);
      again();
      toast(t`旁支收起来了，在「已归档」里`, { act: { name: t`留下`, run: () => void api.changeThread(thread, { archived: false }).then(again, (e: Error) => toast(e.message, { bad: true })) } });
    } catch (e) {
      toast(e instanceof HubError && e.status === 409 ? t`旁支还在做，先留在标签里` : (e as Error).message, { bad: !(e instanceof HubError && e.status === 409) });
    }
  };
  const label = side ? t`关掉这条旁支` : t`关掉这一格`;
  const split = (edge: "right" | "bottom") => () => void splitHere("/c", edge);
  const phone = usePhone();
  /** 分屏在「更多」里。手机上只有一格。 */
  const items: (MenuEntry | false | undefined)[] = [
    !phone && { label: t`右边开一条新对话`, divider: true, disabled: !on || !hasRoom("right"), onSelect: split("right") },
    !phone && { label: t`下边开一条新对话`, disabled: !on || !hasRoom("bottom"), onSelect: split("bottom") },
    !!onSide && { label: t`开一条旁支`, note: t`带着前面的内容另外问，不打断这条。也可以打 /side`, onSelect: onSide },
    many && { label, onSelect: () => void close() },
  ];
  return { side: !!side, many, items, close: many && <IconButton label={label} icon={<X />} hooks={{ "data-close-pane": "" }} onClick={() => void close()} /> };
}
