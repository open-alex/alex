import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useParams } from "wouter";
import { api } from "@/api/client";
import { BrowserPanel } from "@/components/browser/BrowserPanel";
import { Look } from "@/components/look/Look";
import { BackTo } from "@/components/nodes/BackTo";

/** 一台设备上 Alex 的浏览器，不经过对话直接用。标签是这台设备自己的，登录和各条对话共用。 */
export function DeviceBrowserPage() {
  const { nodeId } = useParams<{ nodeId: string }>();
  const name = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data?.find((n) => n.ID === nodeId)?.Name || t`设备`;
  return (
    <Look>
      <h1 className="sr-only">{t`${name} 的浏览器`}</h1>
      <BrowserPanel key={nodeId} at={"devices/" + encodeURIComponent(nodeId)} device={nodeId}
        lead={<BackTo node={nodeId} name={name} />} />
    </Look>
  );
}
