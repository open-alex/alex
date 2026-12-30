import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useSyncExternalStore, type ReactNode } from "react";
import { useLocation } from "wouter";
import { api } from "@/api/client";
import { Dialog } from "@/components/affect/dialog-clean";
import { Icon, type IconName } from "@/components/look/Icon";
import { Spin } from "@/components/look/Fold";
import { Issue } from "@/components/MissionActions";
import { toast } from "@/components/shell/Toast";

/** 接着原来的会话，还是只开一个命令行。 */
export type TerminalView = "term" | "shell";
interface Ask { thread: string; view: TerminalView }
let asked: Ask | undefined;
const listeners = new Set<() => void>();
const ask = (next?: Ask) => {
  asked = next;
  listeners.forEach((changed) => changed());
};
const watch = (changed: () => void) => {
  listeners.add(changed);
  return () => listeners.delete(changed);
};

/** 在哪条对话里打开终端。只算一次，刷新网页不会又开一个。 */
export const openHere = (thread: string, view: TerminalView) => ask({ thread, view });
export const useOpenHere = () => [useSyncExternalStore(watch, () => asked), () => ask()] as const;

/** 复制好了说一声。浏览器不让复制就照实说，命令就写在旁边，能自己选中。 */
export const copyCommand = (command: string) =>
  navigator.clipboard.writeText(command).then(() => toast(t`命令复制好了`), () => {
    throw new Error(t`浏览器不让复制，请选中命令自己复制`);
  });

const Way = ({ icon, name, sub, ...rest }: { icon: IconName; name: string; sub: ReactNode; disabled: boolean; onClick: () => void }) => (
  <button type="button" className="hm-take-way" aria-label={name} {...rest}><Icon name={icon} /><span><b>{name}</b><small>{sub}</small></span></button>
);

/** 转到终端之前先问一声，选定之前什么都不停。命令自己会告诉 Hub 的，空闲时只给命令，跑了才算转过去。 */
export function TakeOver({ thread, open, onClose }: { thread: { id: string }; open: boolean; onClose: () => void }) {
  const qc = useQueryClient();
  const [pathname, navigate] = useLocation();
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, enabled: open });
  const detail = useQuery({ queryKey: ["thread", thread.id, ""], queryFn: ({ signal }) => api.threadDetail(thread.id, "", signal), enabled: open, refetchInterval: open && 3000 });
  const sess = detail.data?.session, command = sess?.CLIResumeCmd ?? "", access = detail.data?.terminal?.access;
  const node = nodes.data?.find((n) => n.ID === sess?.NodeID)?.Name ?? sess?.NodeID ?? "";
  const busy = detail.data?.handover?.state === "going" || ["starting", "queued", "running", "waiting_approval"].includes(detail.data?.thread.Status ?? "");
  const tells = command.includes(" node resume "), waiting = detail.data?.followups?.filter((w) => w.status !== "apart").length ?? 0;
  const act = useMutation({ mutationFn: (what: () => Promise<unknown> | void) => Promise.resolve(what()), onSuccess: () => close() });
  const close = () => {
    onClose();
    act.reset();
  };
  const there = () => pathname !== "/c/" + thread.id && navigate("/c/" + thread.id);
  const here = (view: TerminalView) => {
    there();
    openHere(thread.id, view);
  };
  const move = async () => {
    await api.detachThread(thread.id, "owner took over CLI from Web ADE");
    for (const key of ["threads", "thread", "status"]) void qc.invalidateQueries({ queryKey: [key] });
    there();
  };
  const no = act.isPending || !detail.data;
  const closed = access === "away" ? t`「${node}」现在不在线，连上后才能在网页里打开。`
    : access === "old" ? t`「${node}」上的 Alex 版本太旧，更新后才能在网页里打开。`
      : access === "closed" ? t`「${node}」限定了工作目录，没有开放网页终端。`
        : !access ? t`只有本人能在网页里打开终端。` : "";
  const problem = act.error ?? detail.error;
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => !next && close()}
      size="md"
      closeLabel={t`关闭`}
      title={t`在终端里继续`}
      description={!detail.data ? t`正在看这条对话现在怎么样。` : busy ? t`这一轮还在跑。选之前什么都不会停。` : t`这条对话在「${node}」上。选之前什么都不会变。`}
    >
      <div className="hm-take-ways">
        <Way icon="term" name={t`在这里接管`} disabled={no || !!closed || !tells} onClick={() => act.mutate(() => here("term"))}
          sub={closed || (!tells ? t`这个执行器的对话还不能在网页终端里接着做。` : busy ? t`停下这一轮，在网页里打开原来的会话。没做完的不会自动接着做，退出后交还给 Alex。` : t`在网页里打开原来的会话，Alex 先不往里写。退出后交还给 Alex。`)} />
        <Way icon="monitor" name={t`只开命令行`} disabled={no || !!closed} onClick={() => act.mutate(() => here("shell"))}
          sub={closed || t`在同一个目录里跑命令，对话照常进行。别和 Alex 同时改一个文件。`} />
        {!busy && tells
          ? <Way icon="copy" name={t`复制命令`} disabled={no} onClick={() => act.mutate(() => copyCommand(command))} sub={<>{t`在「${node}」的终端里运行。运行之前，这里照常能用。`}<code className="mt-1.5 block select-all break-all text-[12px]">{command}</code></>} />
          : <Way icon="copy" name={t`转到自己的终端`} disabled={no} onClick={() => act.mutate(move)} sub={busy ? t`停下这一轮，停好后给出命令。要回来说，点「交还给 Alex」。` : t`Alex 不再往里写，直到你点「交还给 Alex」。`} />}
      </div>
      {waiting > 0 && <p className="hm-note mt-3">{t`排着的 ${waiting} 句话：接管后先留着，交还给 Alex 后再发。`}</p>}
      {act.isPending && <p className="hm-note mt-3"><Spin /></p>}
      {problem && <div className="mt-3"><Issue error={problem} /></div>}
    </Dialog>
  );
}
