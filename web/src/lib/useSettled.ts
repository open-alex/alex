import { useEffect, useState } from "react";

/** 停下来不打字了才算数，免得每个字都去问一遍。 */
export function useSettled(words: string): string {
  const [settled, setSettled] = useState(words);
  useEffect(() => {
    const timer = window.setTimeout(() => setSettled(words), words ? 160 : 0);
    return () => window.clearTimeout(timer);
  }, [words]);
  return words && settled;
}
