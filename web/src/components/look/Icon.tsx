import { shapes } from "@/components/look/shapes";

export type IconName = keyof typeof shapes;

/** 新界面的图标，线条粗细和悬停时的小动作都由 styles/look 管。大小用 `xs`、`sm`，不写像素。 */
export function Icon({ name, className = "sm" }: { name: IconName; className?: string }) {
  return <svg className={`i ${className}`} data-ic={name} viewBox="0 0 24 24" aria-hidden="true" dangerouslySetInnerHTML={{ __html: shapes[name] }} />;
}
