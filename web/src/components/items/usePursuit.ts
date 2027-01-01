import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, type Pursuit } from "@/api/client";
import type { Tone } from "@/components/kit/parts";

/** It goes on by itself, at once or when what it waits for is there. */
export const underWay = (p?: Pursuit) => !!p && !p.historical && (p.state === "pursuing" || p.state === "holding");

/** Another model is at it, and there is no verdict yet. */
export const beingChecked = (p?: Pursuit) => p?.state === "pursuing" && !p.historical && !!p.checks?.length && !p.checks.at(-1)!.state;

/** How it stands, in a word and a mark. */
export function standing(p: Pursuit, met = 0): { word: string; tone: Tone; value?: number; dashed?: boolean } {
  if (p.historical) return { word: t`历史记录`, tone: "calm", dashed: true };
  switch (p.state) {
    case "pursuing": return { word: beingChecked(p) ? t`正在核对` : t`正在推进`, tone: "live", value: met };
    case "holding": return p.for_owner ? { word: t`等你`, tone: "warn" } : { word: t`先等着`, tone: "calm", dashed: true };
    case "asking": return { word: t`等你说一声`, tone: "warn" };
    case "reached": return { word: t`看起来做完了`, tone: "info" };
    default: return { word: t`已暂停`, tone: "calm", dashed: true };
  }
}

/** Pause, go on, and how many rounds until he is asked. */
export function useSteer(mission: string, thread: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (to: { action: "pause" | "resume" } | { action: "every"; every: number }) => api.steerPursuit(mission, { ...to, thread_id: thread }),
    onSettled: () => Promise.all([["mission", mission], ["thread", thread], ["progress"]].map((queryKey) => qc.invalidateQueries({ queryKey }))),
  });
}
export const ROUNDS = [10, 20, 40];
