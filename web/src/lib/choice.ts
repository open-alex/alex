import { useCallback, useEffect, useMemo, useState } from "react";
import type { ComposerOverride } from "@/components/TierComposerBar";
import type { ModelTier, NodeInfo } from "@/api/client";
import { effortsForSelection, resolveCatalog } from "@/components/models/modelUtils";
import { useTextDraft } from "./composer";

/** 本人在一个输入框旁边亲手选过的项。没动过的不在里面，默认的不算选过。 */
export interface Choice extends Partial<ComposerOverride> {
  tier?: string;
  permission?: string;
  cwd?: string;
  /** 跟着目录一起选上的设备，清掉目录时一起清掉。 */
  cwdNode?: string;
  /** 首页：不让 Alex 判断这句归哪件事，直接新开一条。 */
  direct?: boolean;
}

/** Alex 没把握本人是不是要换成这个执行器，连同那句话。随跳转带到对话页。 */
export interface Offer {
  harness: string;
  said: string;
}

/**
 * 选择和草稿一样留在当前标签页：去别的页看一眼、刷新，回来都还在。发出去就清掉。
 * 完全放行不留：隔一阵回来，本人未必记得它还开着。
 */
export function useChoice(id: string) {
  const [text, setText] = useTextDraft("choice." + id);
  const [unasked, setUnasked] = useState("");
  useEffect(() => () => setUnasked(""), [id]);
  const choice = useMemo(() => {
    const kept = JSON.parse(text || "{}") as Choice;
    if (kept.permission === "bypass") delete kept.permission;
    return unasked === id ? { ...kept, permission: "bypass" } : kept;
  }, [text, unasked, id]);
  const choose = useCallback(
    (next: Choice) => {
      if (next.permission === "bypass") {
        setUnasked(id);
        next = { ...next, permission: "" };
      } else if (next.permission !== undefined) {
        setUnasked((was) => (was === id ? "" : was));
      }
      setText((was) => {
        // 目录可以正改到一半，一个字都没有。
        const kept = Object.entries({ ...JSON.parse(was || "{}"), ...next }).filter(([k, v]) => v || (k === "cwd" && v === ""));
        return kept.length ? JSON.stringify(Object.fromEntries(kept)) : "";
      });
    },
    [setText, id],
  );
  const override = useMemo(
    () => ({ node: choice.node ?? "", harness: choice.harness ?? "", model: choice.model ?? "", effort: choice.effort ?? "" }),
    [choice],
  );
  return { choice, choose, override };
}

/** 一条对话现在用的是什么。 */
export type Running = { node?: string; harness: string; model?: string; effort?: string };

/** 接着一条对话说：没动过的项沿用它现在用的。换了执行器，模型和强度用档位里给它定的，没定就是它自己的默认。新的模型没有的强度也用默认。 */
export function goOn(now: Running, o: ComposerOverride, nodes: NodeInfo[], tier?: ModelTier) {
  const harness = o.harness || now.harness;
  const other = harness !== now.harness;
  const set = other ? tier?.candidates.find((c) => c.harness === harness) : now;
  const model = o.model || set?.model || "default";
  const effort = set?.effort || now.effort || "";
  const has = (!other && !o.model) || effortsForSelection(resolveCatalog(nodes, "", harness), model).includes(effort);
  return { node: o.node || now.node, harness, model, effort: o.effort || (has && effort) || "default" };
}
