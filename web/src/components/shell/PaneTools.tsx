import { t } from "@lingui/core/macro";
import { useQueryClient } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { api } from "@/api/client";
import { HubError } from "@/api/webAccess";
import { Icon } from "@/components/look/Icon";
import { Item, Menu } from "@/components/look/Menu";
import { useHere } from "./PaneStage";
import { closePane, hasRoom, keyOf, splitHere } from "./panes";
import { shutTab } from "./tabs";
import { toast } from "./Toast";

/** 一格右上角：分屏，和关掉这一格。旁支关掉就归档，和问完就散一样；还在做的留着。 */
export function usePaneTools(onSide?: () => void) {
  const { id, path, on, many, side } = useHere();
  const qc = useQueryClient();
  const button = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const pick = (go: () => void) => () => {
    setOpen(false);
    go();
  };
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
  const split = (edge: "right" | "bottom") => pick(() => void splitHere("/c", edge));
  return {
    side: !!side,
    /** 右键那一条也是这张选单。 */
    onContextMenu: (e: React.MouseEvent) => {
      e.preventDefault();
      setOpen(true);
    },
    tools: (
      <>
        <button ref={button} type="button" className="ibtn sm" data-split aria-haspopup="menu" aria-expanded={open} aria-label={t`分屏`} title={t`分屏`} onClick={() => setOpen(!open)}><Icon name="splitR" /></button>
        {many && <button type="button" className="ibtn sm" data-close-pane aria-label={label} title={label} onClick={() => void close()}><Icon name="x" /></button>}
        <Menu open={open} onClose={() => setOpen(false)} anchor={button} title={t`分屏`}>
          <Item icon="splitR" name={t`右边开一条新对话`} disabled={!on || !hasRoom("right")} onPick={split("right")} />
          <Item icon="splitB" name={t`下边开一条新对话`} disabled={!on || !hasRoom("bottom")} onPick={split("bottom")} />
          {onSide && <Item icon="branch" name={t`开一条旁支`} sub={t`带着前面的内容另外问，不打断这条。也可以打 /side`} onPick={pick(onSide)} />}
          {many && <Item icon="x" name={label} onPick={pick(() => void close())} />}
        </Menu>
      </>
    ),
  };
}
