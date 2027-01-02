import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Check, Copy } from "lucide-react";
import { useEffect, useRef, type ReactNode } from "react";
import { api, type DesktopStanding, type DesktopWay } from "@/api/client";
import { Button, IconButton, Retry, Spinner } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { toast } from "@/components/shell/Toast";

/** 为什么现在用不了。空的是可以用，off 和 asks 由人自己去打开。 */
export function whyNoDesktop(way: DesktopWay | undefined): string {
  switch (way) {
    case "open": case "off": case "asks": return "";
    case "closed": return t`这台设备限定了工作目录，没有开放`;
    case "dark": return t`现在没有可用的显示器，打开盖子或接上显示器就能用`;
    case "none": return t`这台设备没有图形桌面，用终端或者浏览器`;
    case "unfit": return t`还不支持这种系统，现在只有 Mac 能用`;
    case "old": return t`这台设备上的 Alex 版本太旧，升级以后就能用`;
    default: return t`这台设备不在线，连上以后就能用`;
  }
}

/** 管键盘鼠标的那一项，苹果在 27.0 和 27.3 各改过一次名。 */
export function handsIn(system = "") {
  const [major = 0, minor = 0] = system.split(".").map(Number);
  return major < 27 ? t`辅助功能` : major === 27 && minor < 3 ? t`设备控制和数据访问` : t`系统与 App 保护覆盖`;
}

export const useDesktopSet = (device: string) => {
  const qc = useQueryClient();
  return useMutation({ mutationFn: (body: { open?: boolean; ask?: boolean }) => api.setDesktop(device, body), onSuccess: () => void qc.invalidateQueries({ queryKey: ["nodes"] }) });
};

/** 打开远程桌面，再到那台设备的系统设置里允许它。 */
export function DesktopSetup({ device, name, open, onOpenChange, onReady }: { device: string; name: string; open: boolean; onOpenChange: (open: boolean) => void; onReady?: () => void }) {
  const set = useDesktopSet(device), now = set.data, { mutate, reset } = set, ready = now?.way === "open" && !!now.types, told = useRef(onReady);
  told.current = onReady;
  useEffect(() => { if (open) mutate({}); else reset(); }, [open, mutate, reset]);
  useEffect(() => { if (now?.way === "open") told.current?.(); }, [now?.way]);
  const close = () => onOpenChange(false), off = now?.way === "off", dark = now?.way === "dark", why = now && whyNoDesktop(now.way);
  return (
    <Dialog open={open} onOpenChange={onOpenChange} title={off || !now ? t`在网页里用 ${name} 的桌面` : t`${name} 的远程桌面`}
      foot={!now || (why && !dark) ? undefined : off ? <><Button variant="ghost" onClick={close}>{t`取消`}</Button><Button variant="primary" loading={set.isPending} onClick={() => mutate({ open: true })}>{t`开启`}</Button></>
        : <><Button variant="ghost" disabled={set.isPending} onClick={() => mutate({ open: false }, { onSuccess: close })}>{t`关闭远程桌面`}</Button>{ready ? <Button variant="primary" onClick={close}>{t`完成`}</Button> : <Button variant="primary" loading={set.isPending} onClick={() => mutate({})}>{dark ? t`再看看` : t`我允许了，再看看`}</Button>}</>}>
      {set.error ? <Flex className="justify-between"><Text tone="bad" role="alert">{set.error.message}</Text><Retry onClick={() => mutate({})} /></Flex>
        : !now ? <Flex role="status"><Spinner /><Text tone="soft">{t`正在看它现在怎样`}</Text></Flex>
        : why ? <Text block>{why}</Text>
        : off ? <Off />
        : ready ? <Flex><Check className="size-4 text-ok" /><Text>{t`已经可以看，也可以操作`}</Text></Flex>
        : <Steps of={now} name={name} busy={set.isPending} ask={() => mutate({ ask: true })} />}
    </Dialog>
  );
}

const Off = () => (
  <ul className="flex list-disc flex-col gap-1.5 pl-5 text-sm leading-6">
    <li>{t`只有你本人登录的网页能打开，Alex 派的活和它的浏览器都进不来。`}</li>
    <li>{t`有人在看的时候，那台设备的菜单栏上会一直写着，在那边也能点断开。`}</li>
    <li>{t`画面、按键和剪贴板不保存，也不写进日志。那边复制的文字会拿到这边，这边复制的要粘贴才送过去。`}</li>
  </ul>
);

function Steps({ of, name, busy, ask }: { of: DesktopStanding; name: string; busy: boolean; ask: () => void }) {
  const program = of.program ?? "", called = program.split("/").at(-1) ?? "", hands = handsIn(of.system);
  const copy = () => navigator.clipboard.writeText(program).then(() => toast(t`复制好了`), () => toast(t`这个浏览器不让写剪贴板`, { bad: true }));
  return (
    <Stack className="gap-4">
      <Text block>{t`还差 ${name} 的系统同意。下面要在那台设备上点，人不在旁边的话，先用你现有的远程工具连过去。`}</Text>
      <Flex><Button loading={busy} onClick={ask}>{t`让它弹出来问`}</Button><Text size="xs" tone="soft">{t`会在那台设备的屏幕上弹出系统的提示`}</Text></Flex>
      <ol className="m-0 flex list-none flex-col gap-3 p-0">
        <Step done={of.way === "open"} title={t`系统设置 → 隐私与安全性 → 录屏与系统录音`}>{t`打开「${called}」。这是看画面。`}</Step>
        <Step done={!!of.types} title={t`系统设置 → 隐私与安全性 → ${hands}`}>{t`打开「${called}」。这是用鼠标和键盘。`}</Step>
      </ol>
      <Stack className="gap-1">
        <Text size="xs" tone="soft">{t`清单里没有它，就点下面的加号，选这个文件：`}</Text>
        <Flex><Text size="xs" mono className="wrap-anywhere">{program}</Text><IconButton size="xs" label={t`复制这个路径`} icon={<Copy />} onClick={copy} /></Flex>
      </Stack>
    </Stack>
  );
}
const Step = ({ done, title, children }: { done: boolean; title: string; children: ReactNode }) => (
  <li className="flex items-start gap-3">
    <span className="mt-0.5 grid size-4 shrink-0 place-items-center rounded-full border" data-done={done || undefined}>{done && <Check className="size-3 text-ok" aria-label={t`已允许`} />}</span>
    <Stack><Text strong>{title}</Text><Text size="xs" tone="soft">{children}</Text></Stack>
  </li>
);
