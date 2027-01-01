import { useCallback, useEffect, useState } from "react";
import { left } from "@/components/home/left";

/**
 * 过程摊开没有。正在做的摊开着，做完收起；本人点过的照他点的。
 * going 是这一轮还在做，fresh 是刚才一直看着它做、换成了回答。reading 是他正往上翻着看，这时不收，免得眼前的字没了。
 * bare 是没有结论的一轮，收起来就什么都看不到了。
 */
export function useWorkOpen(turn: string, { going, fresh = false, bare = false, reading }: { going: boolean; fresh?: boolean; bare?: boolean; reading?: () => boolean }) {
  const [picked, setPicked] = useState(left.steps.get(turn));
  const [held, setHeld] = useState(going || fresh);
  if (going && !held) setHeld(true);
  useEffect(() => {
    if (going || !held || reading?.()) return;
    // 先按原来的样子画一帧，再慢慢收。
    let frame = requestAnimationFrame(() => {
      frame = requestAnimationFrame(() => setHeld(false));
    });
    return () => cancelAnimationFrame(frame);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [going, held]);
  const pick = useCallback((to: boolean) => {
    left.steps.set(turn, to ? "all" : "");
    setPicked(to ? "all" : "");
  }, [turn]);
  return { open: picked === undefined ? held || bare : !!picked, picked, pick };
}
