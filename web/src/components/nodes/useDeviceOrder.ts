import type { NodeInfo } from "@/api/client";
import { useLayout } from "@/components/shell/useLayout";

/** 照他排的先后，存在 Alex 里，换一个浏览器也一样。没排过的是新的，跟在最后。 */
export function useDeviceOrder(nodes: NodeInfo[]) {
  const { layout, save } = useLayout(), order = layout.devices ?? [];
  const at = (id: string) => { const i = order.indexOf(id); return i < 0 ? Infinity : i; };
  const sorted = [...nodes].sort((a, b) => at(a.ID) === at(b.ID) ? 0 : at(a.ID) - at(b.ID));
  /** 只排了眼前这几台，没列出来的还在原来的位置上。 */
  const put = (shown: string[]) => {
    let next = 0;
    save({ devices: sorted.map((n) => shown.includes(n.ID) ? shown[next++]! : n.ID) });
  };
  return { sorted, put };
}
