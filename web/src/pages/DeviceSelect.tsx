import { t } from "@lingui/core/macro";
import type { NodeInfo } from "@/api/client";
import { field } from "@/components/MissionActions";

/** 没挑过设备时先用哪台：Alex 自己在的那台，它不在线就用别的在线的。 */
export const usualDevice = (nodes: NodeInfo[] = []) => {
  const online = nodes.filter((n) => n.Status === "online");
  return online.find((n) => n.Labels?.local === "true" || n.Name === "local") ?? online[0];
};

export function DeviceSelect({ label, nodes, value, onChange }: { label: string; nodes: NodeInfo[]; value: string; onChange: (id: string) => void }) {
  return (
    <select aria-label={label} className={field} value={value} onChange={(e) => onChange(e.target.value)}>
      {nodes.map((n) => (
        <option key={n.ID} value={n.ID}>{n.Name}{n.Status === "online" ? "" : t`（离线）`}</option>
      ))}
    </select>
  );
}
