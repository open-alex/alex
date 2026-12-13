import * as Popover from "@radix-ui/react-popover";
import * as Select from "@radix-ui/react-select";
import { Check, ChevronDown, Cpu, Server } from "lucide-react";
import type { NodeDTO, SendThreadTurnRequest } from "../../api/client";
import { resolveHarnessCatalog } from "../ade/HarnessIcons";

export type DispatchChoice = Pick<
  SendThreadTurnRequest,
  "preferred_node_id" | "harness_instance_id" | "model" | "reasoning_effort"
>;
type Option = { id: string; label: string };
function Field({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value?: string;
  options: Option[];
  onChange: (id?: string) => void;
}) {
  const selected = options.some((o) => o.id === value);
  return (
    <div className="dispatch-field">
      <span>{label}</span>
      <Select.Root
        value={value ? "id:" + value : "auto"}
        onValueChange={(v) => onChange(v === "auto" ? undefined : v.slice(3))}
      >
        <Select.Trigger aria-label={label}>
          <Select.Value />
          <Select.Icon>
            <ChevronDown size={14} />
          </Select.Icon>
        </Select.Trigger>
        <Select.Portal>
          <Select.Content className="dispatch-menu" position="popper" collisionPadding={10} sideOffset={5}>
            <Select.Viewport>
              <Select.Item value="auto">
                <Select.ItemText>自动</Select.ItemText>
                <Select.ItemIndicator>
                  <Check size={14} />
                </Select.ItemIndicator>
              </Select.Item>
              {value && !selected && (
                <Select.Item disabled value={"id:" + value}>
                  <Select.ItemText>暂不可用</Select.ItemText>
                </Select.Item>
              )}
              {options.map((o) => (
                <Select.Item value={"id:" + o.id} key={o.id}>
                  <Select.ItemText>{o.label}</Select.ItemText>
                  <Select.ItemIndicator>
                    <Check size={14} />
                  </Select.ItemIndicator>
                </Select.Item>
              ))}
            </Select.Viewport>
          </Select.Content>
        </Select.Portal>
      </Select.Root>
    </div>
  );
}
const intensity: Record<string, string> = { low: "低", medium: "中", high: "高", xhigh: "很高", max: "最高" };
export function DispatchControl({
  nodes,
  value,
  change,
  disabled,
}: {
  nodes: NodeDTO[];
  value: DispatchChoice;
  change: (next: DispatchChoice) => void;
  disabled: boolean;
}) {
  const preferred = nodes.find((n) => n.id === value.preferred_node_id);
  const catalog = resolveHarnessCatalog(preferred ? [preferred] : nodes).filter((h) => h.onlineCount > 0);
  const harness = catalog.find((h) => h.id === value.harness_instance_id);
  const choices = (values: string[]) =>
    Array.from(new Set(values))
      .filter(Boolean)
      .map((id) => ({ id, label: id }));
  return (
    <Popover.Root>
      <Popover.Trigger className="dispatch-trigger" disabled={disabled} aria-label="模型与执行节点">
        <Cpu size={15} />
        <span>{value.model || harness?.label || "自动调度"}</span>
        {preferred && <span> · {preferred.name}</span>}
        <ChevronDown size={13} />
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content
          side="top"
          align="start"
          collisionPadding={12}
          sideOffset={10}
          className="dispatch-panel"
        >
          <strong>
            <Server size={16} />
            下一轮执行偏好
          </strong>
          <Field
            label="优先节点"
            value={value.preferred_node_id}
            options={nodes.map((n) => ({ id: n.id, label: n.name || n.id }))}
            onChange={(preferred_node_id) => change({ preferred_node_id })}
          />
          <Field
            label="执行工具"
            value={value.harness_instance_id}
            options={catalog}
            onChange={(harness_instance_id) =>
              change({ preferred_node_id: value.preferred_node_id, harness_instance_id })
            }
          />
          {harness && (
            <>
              <Field
                label="模型"
                value={value.model}
                options={choices(harness.availableModels)}
                onChange={(model) => change({ ...value, model })}
              />
              <Field
                label="思考强度"
                value={value.reasoning_effort}
                options={choices(harness.supportedEfforts).map((o) => ({
                  ...o,
                  label: intensity[o.id] || o.label,
                }))}
                onChange={(reasoning_effort) => change({ ...value, reasoning_effort })}
              />
            </>
          )}
          <small>仅对本会话生效。实际派发受空间、仓库权限和节点可用性限制。</small>
          <div className="decision-actions">
            <button onClick={() => change({})}>恢复自动</button>
            <Popover.Close>完成</Popover.Close>
          </div>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}
