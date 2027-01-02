import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { Monitor } from "lucide-react";
import { useState } from "react";
import { useLocation } from "wouter";
import { api, type NodeInfo } from "@/api/client";
import { DesktopSetup, useDesktopSet, whyNoDesktop } from "@/components/desktop/DesktopSetup";
import { Button } from "@/components/kit/button";
import { Glyph, Row } from "@/components/kit/parts";
import { toast } from "@/components/shell/Toast";
import { nodeAt } from "./NodeVersion";

/** 「连接」里的远程桌面：默认关着，逐台打开。用不了的写明为什么，不给入口。 */
export function DesktopRow({ of: n }: { of: NodeInfo }) {
  const [, navigate] = useLocation(), [setup, setSetup] = useState(false), set = useDesktopSet(n.ID);
  const way = n.Ways?.desktop, why = whyNoDesktop(way);
  // 盖子打开、显示器接上，那台设备不会来说。这一页开着就隔一会儿问它一次，变了 Alex 会通知这里。
  useQuery({ queryKey: ["desktop-again", n.ID], queryFn: () => api.setDesktop(n.ID), enabled: way === "dark", refetchInterval: 10_000, retry: false, gcTime: 0 });
  const note = why || (way === "off" ? t`关着。打开以后，能在网页里看到并操作整个桌面` : way === "asks" ? t`打开了，还差那台设备的系统同意` : t`看到并操作整个桌面`);
  return (
    <>
      <Row hooks={{ "data-connect": "desktop", "data-way": way }} lead={<Glyph><Monitor /></Glyph>} title={t`远程桌面`} note={note}
        control={[!why && (way === "open" ? <Button key="open" onClick={() => navigate(nodeAt(n.ID) + "/desktop")}>{t`打开桌面`}</Button> : <Button key="set" onClick={() => setSetup(true)}>{way === "off" ? t`开启` : t`去允许`}</Button>)]}
        menu={way === "open" || way === "dark" ? [
          { label: t`查看设置`, onSelect: () => setSetup(true) },
          { label: t`关闭远程桌面`, divider: true, onSelect: () => set.mutate({ open: false }, { onError: (e) => toast(e.message, { bad: true }) }) },
        ] : undefined} />
      <DesktopSetup device={n.ID} name={n.Name} open={setup} onOpenChange={setSetup} />
    </>
  );
}
