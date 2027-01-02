import { t } from "@lingui/core/macro";
import type { NodeInfo } from "@/api/client";
import { Sec } from "@/components/kit/page";
import { DesktopRow } from "./DesktopRow";

/** 不在设备旁边时怎么连上它：每种方式一行。现在连不上的写明为什么。 */
export const Connect = ({ of: n }: { of: NodeInfo }) => <Sec name={t`连接`} note={n.Status === "online" ? t`在这里直接操作这台设备` : undefined}><DesktopRow of={n} /></Sec>;
