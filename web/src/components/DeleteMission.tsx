import { t } from "@lingui/core/macro";
import { useMutation } from "@tanstack/react-query";
import { Trash2 } from "lucide-react";
import { api } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Icon } from "@/components/look/Icon";
import { Spin } from "@/components/look/Fold";
import { useRefreshWork } from "@/components/MissionActions";
import { toast } from "@/components/shell/Toast";

/** 从各处清单里拿掉一件事项。对话和文件都不动，按错了当场能撤。 */
export function DeleteMission({ id, title, icon, onDone }: { id: string; title: string; /** 清单里的一行只放图标：首页右栏、事项页。 */ icon?: "side" | "page"; onDone?: () => void }) {
  const refresh = useRefreshWork();
  const failed = (e: Error) => toast(e.message, { bad: true });
  const change = async (action: "delete" | "restore") => {
    const { mission } = await api.missionDetail(id);
    await api.changeMission(id, mission.CurrentRevisionNo, { action });
    await refresh();
  };
  const remove = useMutation({
    mutationFn: () => change("delete"),
    onSuccess: () => {
      toast(t`已删除「${title}」`, { act: { name: t`撤销`, run: () => void change("restore").catch(failed) } });
      onDone?.();
    },
    onError: failed,
  });
  if (icon === "page") return (
    <IconButton size="sm" data-delete-mission label={t`删除事项：${title}`} disabled={remove.isPending} onClick={() => remove.mutate()} icon={<Trash2 className="size-3.5" strokeWidth={1.75} />} />
  );
  if (icon) return (
    <button type="button" className="ibtn sm hm-sr-stop" data-delete-mission aria-label={t`删除事项：${title}`} title={t`删除事项`} aria-disabled={remove.isPending || undefined}
      onClick={() => !remove.isPending && remove.mutate()}>
      {remove.isPending ? <Spin /> : <Icon name="trash" className="xs" />}
    </button>
  );
  return <Button size="sm" variant="ghost" data-delete-mission loading={remove.isPending} onClick={() => remove.mutate()}>{t`删除事项`}</Button>;
}
