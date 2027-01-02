import { t } from "@lingui/core/macro";
import { ChevronLeft } from "lucide-react";
import { Go } from "@/components/kit/button";
import { nodeAt } from "./NodeVersion";

/** 连着一台设备的页，左上角写着是哪台，点了回到它。 */
export const BackTo = ({ node, name }: { node: string; name: string }) => (
  <Go to={nodeAt(node)} className="max-w-48 shrink-0 gap-1 pl-1! max-md:h-9 max-md:max-w-28" icon={<ChevronLeft aria-hidden="true" />}><span className="sr-only">{t`回到`}</span><span className="truncate">{name}</span></Go>
);
