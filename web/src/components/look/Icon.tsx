import { shapes } from "@/components/look/shapes";

/** 原型里没有的，照同样的框和线画。 */
const ours = {
  splitR: '<path class="ic-wash" d="M12 4h5.5A2.5 2.5 0 0 1 20 6.5v11a2.5 2.5 0 0 1-2.5 2.5H12z"/><rect x="4" y="4" width="16" height="16" rx="2.5"/><path d="M12 4v16"/>',
  splitB: '<path class="ic-wash" d="M4 12h16v5.5a2.5 2.5 0 0 1-2.5 2.5h-11A2.5 2.5 0 0 1 4 17.5z"/><rect x="4" y="4" width="16" height="16" rx="2.5"/><path d="M4 12h16"/>',
};
const drawn = { ...shapes, ...ours };
export type IconName = keyof typeof drawn;

/** 新界面的图标，线条粗细和悬停时的小动作都由 styles/look 管。大小用 `xs`、`sm`，不写像素。 */
export function Icon({ name, className = "sm" }: { name: IconName; className?: string }) {
  return <svg className={`i ${className}`} data-ic={name} viewBox="0 0 24 24" aria-hidden="true" dangerouslySetInnerHTML={{ __html: drawn[name] }} />;
}
