export function reducedMotion(): boolean {
  if (typeof document !== "undefined" && document.documentElement.classList.contains("reduce-motion")) {
    return true;
  }
  return typeof window !== "undefined" && !!window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
}
