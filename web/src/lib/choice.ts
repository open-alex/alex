import { useCallback, useEffect, useMemo } from "react";
import type { ModelTier, NodeInfo, PermissionMode, SessionInfo } from "@/api/client";
import { effortsForSelection, resolveCatalog } from "@/components/models/modelUtils";
import type { Mention } from "./mention";
import { CHOICE, lasting, readChoice, useTextDraft, writeChoice } from "./composer";

/** 不照档位来的那几项，空着就是照档位。 */
export interface ComposerOverride {
  node: string;
  harness: string;
  model: string;
  effort: string;
}

export const EMPTY_OVERRIDE: ComposerOverride = { node: "", harness: "", model: "", effort: "" };

export const hasComposerOverride = (o: ComposerOverride) => Boolean(o.node || o.harness || o.model || o.effort);

/** 本人在一个输入框旁边亲手选过的项。没动过的不在里面，默认的不算选过。 */
export interface Choice extends Omit<Partial<ComposerOverride>, "model"> {
  /** 自动选执行器时，手选的模型跟着它的执行器一起存。旧草稿和还原默认仍是字符串。 */
  model?: string | { id: string; harness: string };
  tier?: string;
  useDefault?: boolean;
  permission?: PermissionMode;
  cwd?: string;
  /** 跟着目录一起选上的设备，清掉目录时一起清掉。 */
  cwdNode?: string;
  confirmedHost?: boolean;
  /** 从哪个项目里新开的，开出来就列在它下面。 */
  filed?: { id: string; name: string };
  /** 在副本里改，看过再放回去。 */
  inCopy?: boolean;
  /** 首页：不让 Alex 判断这句归哪件事，直接新开一条。 */
  direct?: boolean;
  /** 交给总台的这句先办，手上的先停一停。只有他自己点了才算。 */
  urgent?: boolean;
  /** 首页：这句接着哪条对话说，他点了名的。 */
  into?: { id: string; title: string };
  /** 首页：引用了哪一句，who 是谁在哪件事里说的。 */
  quote?: Quoted;
  /** 打 @ 或 # 从列表里选中的。字里还留着它的名字才算数，见 mention.ts。 */
  mentions?: Mention[];
}

/** 引用的一句。id 交给 Alex，原文由它自己取；其余的只给人看。 */
export interface Quoted {
  id: string;
  who: string;
  text: string;
  thread: { id: string; title: string };
}

/** Alex 没把握本人是不是要换成这个执行器，连同那句话。随跳转带到对话页。 */
export interface Offer {
  harness: string;
  said: string;
}

export function overrideOf({ node = "", harness = "", model = "", effort = "" }: Choice): ComposerOverride {
  return typeof model === "string" ? { node, harness, model, effort } : { node, harness: model.harness, model: model.id, effort };
}

/**
 * 选择和草稿一样留在当前标签页：去别的页看一眼、刷新，回来都还在。送到了就清掉，按下以后又动过的留给下一句，见 composer.tsx。
 * 完全放行不留：隔一阵回来，本人未必记得它还开着。
 */
export function useChoice(id: string) {
  const [text] = useTextDraft(CHOICE + id);
  const choice = useMemo(() => JSON.parse(text || "{}") as Choice, [text]);
  useEffect(() => () => writeChoice(id, lasting(readChoice(id))), [id]);
  const choose = useCallback(
    (next: Choice) =>
      // 目录可以正改到一半，一个字都没有。
      writeChoice(id, Object.fromEntries(Object.entries({ ...readChoice(id), ...(("model" in next || "harness" in next || "tier" in next) && { useDefault: undefined }), ...next }).filter(([k, v]) => v || (k === "cwd" && v === "")))),
    [id],
  );
  const override = useMemo(() => overrideOf(choice), [choice]);
  return { choice, choose, override };
}

/** 没选就是默认的那一档。 */
export function tierOf({ tier }: Choice, tiers: ModelTier[]) {
  const main = tiers.find(t => t.is_default) ?? tiers[0];
  return tier || (main?.daily ? "default" : main?.id) || "";
}

/** 只换执行器时优先沿用原档。默认引用可能另有日常主选，只在读取时展开。 */
export function turnTiers(choice: Choice, tiers: ModelTier[], session?: SessionInfo | null) {
  const harness = overrideOf(choice).harness;
  const retained = !choice.tier && harness && session && !choice.useDefault &&
    tiers.find(t => t.id === session.Tier && t.candidates.some(c => c.harness === harness));
  const tierId = (retained && retained.id) || tierOf(choice, tiers);
  const effective = tierId === "default" ? tiers.map(tier => tier.daily && tier.is_default
    ? { ...tier, candidates: [tier.daily, ...tier.candidates.slice(1)] } : tier) : tiers;
  const active = effective.find(t => t.id === tierId) ?? effective.find(t => t.is_default);
  return { tierId, effective, active };
}

/** 一条对话现在用的是什么。 */
export type Running = { node?: string; harness: string; model?: string; effort?: string };

export const runsOn = (s: SessionInfo, nodes: NodeInfo[]): Running => ({ node: nodes.find((n) => n.ID === s.NodeID)?.Name, harness: s.Harness, model: s.Model, effort: s.Effort });

/** 接着一条对话说：没动过的项沿用它现在用的。换了执行器，模型和强度用档位里给它定的，没定就是它自己的默认。新的模型没有的强度也用默认。 */
export function goOn(now: Running, o: ComposerOverride, nodes: NodeInfo[], tier?: ModelTier) {
  const harness = o.harness || now.harness;
  const other = harness !== now.harness;
  const set = other ? tier?.candidates.find((c) => c.harness === harness) : now;
  const model = o.model || set?.model || "default";
  const effort = set?.effort || (!other && now.effort) || "";
  const has = (!other && !o.model) || effortsForSelection(resolveCatalog(nodes, o.node || now.node || "", harness), model).includes(effort);
  return { node: o.node || now.node, harness, model, effort: o.effort || (has && effort) || "default" };
}
