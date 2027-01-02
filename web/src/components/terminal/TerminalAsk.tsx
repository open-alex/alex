import { t } from "@lingui/core/macro";
import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, type TerminalThere } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Confirm, Dialog } from "@/components/kit/dialog";
import { TextField } from "@/components/kit/form";
import { Issue } from "@/components/MissionActions";
import { calledOf } from "./terminals";

export type Asks = { what: "name" | "end"; it: TerminalThere };

/** 改名，和里面还有程序在跑时结束之前问一声。 */
export function TerminalAsk({ asks: { what, it }, close, onEnded }: { asks: Asks; close: () => void; onEnded?: (id: string) => void }) {
  const qc = useQueryClient(), again = () => qc.invalidateQueries({ queryKey: ["terminals"] });
  const [name, setName] = useState(it.name ?? ""), [busy, setBusy] = useState(false), [failed, setFailed] = useState<Error>();
  if (what === "end") return (
    <Confirm open onOpenChange={(open) => !open && close()} danger title={t`结束「${calledOf(it)}」？`} yes={t`结束`}
      note={it.running ? t`里面的 ${it.running} 还在跑，会一起停下。` : t`里面的程序会停下，画面也不再保留。`}
      onYes={async () => {
        await api.endTerminal(it.id);
        void again();
        onEnded?.(it.id);
      }} />
  );
  const save = async () => {
    setBusy(true);
    try {
      await api.nameTerminal(it.id, name);
      await again();
      close();
    } catch (e) {
      setFailed(e as Error);
      setBusy(false);
    }
  };
  return (
    <Dialog open onOpenChange={(open) => !open && close()} size="sm" title={t`给终端起个名字`} note={t`留空就显示正在跑的程序，或者所在的目录。`} foot={<Button variant="primary" loading={busy} onClick={save}>{t`保存`}</Button>}>
      <TextField name={t`名称`} value={name} onChange={setName} maxLength={40} autoFocus onKeyDown={(e) => e.key === "Enter" && !e.nativeEvent.isComposing && void save()} />
      {failed && <Issue error={failed} />}
    </Dialog>
  );
}
