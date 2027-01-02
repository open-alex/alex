import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { ChevronLeft } from "lucide-react";
import { useLocation, useParams } from "wouter";
import { api } from "@/api/client";
import { DesktopPanel } from "@/components/desktop/DesktopPanel";
import { IconButton } from "@/components/kit/button";
import { Look } from "@/components/look/Look";
import { nodeAt } from "@/components/nodes/NodeVersion";

/** 一台设备的整个桌面。 */
export function DesktopPage() {
  const { nodeId } = useParams<{ nodeId: string }>(), [, navigate] = useLocation();
  const name = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data?.find((n) => n.ID === nodeId)?.Name || t`设备`;
  return (
    <Look>
      <h1 className="sr-only">{t`${name} 的桌面`}</h1>
      <DesktopPanel key={nodeId} device={nodeId} name={name}
        lead={<IconButton className="shrink-0 text-muted-foreground max-md:size-9" label={t`回到${name}`} icon={<ChevronLeft />} onClick={() => navigate(nodeAt(nodeId))} />} />
    </Look>
  );
}
