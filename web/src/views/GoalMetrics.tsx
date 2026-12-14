import { useState } from "react";
import type { Goal } from "../api/client";

export function MetricFields({
  goals,
  initialKind = "",
  initialMetrics = [],
}: {
  goals: Goal[];
  initialKind?: string;
  initialMetrics?: Goal["metrics"];
}) {
  const [kind, change] = useState(initialKind || (initialMetrics.length > 0 ? "KPI" : ""));
  const [size, count] = useState(Math.max(1, initialMetrics.length));
  const [reuse, choose] = useState("");
  const templates = goals.filter(
    (x) => x.kind === "KPI" && x.metrics.length === 1,
  );
  const templateMetric = templates.find((x) => x.id === reuse)?.metrics[0];
  return (
    <>
      <label>
        衡量方式
        <select
          name="kind"
          value={kind}
          onChange={(ev) => {
            change(ev.target.value);
            count(Math.max(1, ev.target.value === initialKind ? initialMetrics.length : 1));
            choose("");
          }}
        >
          <option value="">完成标准</option>
          <option>OKR</option>
          <option>KPI</option>
        </select>
      </label>
      {kind === "KPI" && !!templates.length && initialMetrics.length === 0 && (
        <label>
          复用指标
          <select value={reuse} onChange={(ev) => choose(ev.target.value)}>
            <option value="">新指标</option>
            {templates.map((x) => (
              <option key={x.id} value={x.id}>
                {x.metrics[0].name} · {x.cycle} · {x.name}
              </option>
            ))}
          </select>
        </label>
      )}
      {kind &&
        Array.from({ length: size }, (_, i) => {
          const prefix = "metric-" + i + "-";
          const existing = templateMetric && i === 0 ? templateMetric : initialMetrics[i];
          const fromTemplate = Boolean(templateMetric && i === 0);
          return (
            <article key={kind + ":" + reuse + ":" + i}>
              <label>
                {kind === "OKR" ? "KR " + (i + 1) : "指标名称"}
                <input
                  required
                  name={prefix + "name"}
                  defaultValue={existing?.name}
                />
              </label>
              <div className="gw-fields">
                <label>
                  单位
                  <input
                    required
                    name={prefix + "unit"}
                    defaultValue={existing?.unit}
                  />
                </label>
                <label>
                  方向
                  <select
                    name={prefix + "direction"}
                    defaultValue={existing?.direction || "up"}
                  >
                    <option value="up">越高越好</option>
                    <option value="down">越低越好</option>
                  </select>
                </label>
              </div>
              <div className="gw-fields">
                {(["baseline", "current", "target"] as const).map((k) => (
                  <label key={k}>
                    {
                      { baseline: "基线", current: "当前值", target: "目标值" }[
                        k
                      ]
                    }
                    <input
                      required
                      type="number"
                      step="any"
                      name={prefix + k}
                      defaultValue={fromTemplate && k === "current" ? undefined : existing?.[k]}
                    />
                  </label>
                ))}
              </div>
            </article>
          );
        })}
      {kind === "OKR" && (
        <div className="gw-bar">
          <button
            type="button"
            disabled={size >= 20}
            onClick={() => count(size + 1)}
          >
            ＋ KR
          </button>
          {size > 1 && (
            <button type="button" onClick={() => count(size - 1)}>
              移除末项
            </button>
          )}
        </div>
      )}
    </>
  );
}

export function readMetrics(data: FormData): Goal["metrics"] {
  const result: Goal["metrics"] = [];
  for (let i = 0; data.has("metric-" + i + "-name"); i++) {
    const field = (k: string) =>
      String(data.get("metric-" + i + "-" + k)).trim();
    result.push({
      name: field("name"),
      unit: field("unit"),
      direction: field("direction"),
      baseline: Number(field("baseline")),
      current: Number(field("current")),
      target: Number(field("target")),
    });
  }
  return result;
}
