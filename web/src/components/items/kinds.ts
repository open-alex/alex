import { t } from "@lingui/core/macro";
import { AppWindow, AudioLines, Code2, FileText, Film, Image, Lightbulb, Paperclip, SlidersHorizontal, type LucideIcon } from "lucide-react";
import type { ListedProduct } from "@/api/client";

/** 图片和录音录像，浏览器能直接放的那几种。 */
export const mediaOf = (p: ListedProduct) => {
  const kind = p.content_type ?? "";
  if (!p.asset_id) return "";
  return /^image\/(png|jpeg|webp|gif)$/.test(kind) ? "picture" : kind.startsWith("video/") ? "video" : kind.startsWith("audio/") ? "audio" : "";
};
export const past = (p: ListedProduct) => p.state === "replaced" || p.state === "dropped";
export function kindOf(p: ListedProduct): { Icon: LucideIcon; name: string } {
  switch (p.kind) {
    case "code": return { Icon: Code2, name: t`代码` };
    case "page": return { Icon: AppWindow, name: t`网页` };
    case "picture": return p.before_asset_id ? { Icon: Image, name: t`前后对比` } : { Icon: Image, name: t`图片` };
    case "media": return mediaOf(p) === "audio" ? { Icon: AudioLines, name: t`音频` } : { Icon: Film, name: t`视频` };
    case "file": return { Icon: Paperclip, name: t`文件` };
    case "change": return { Icon: SlidersHorizontal, name: t`改动` };
    case "finding": return { Icon: Lightbulb, name: t`结论` };
    default: return { Icon: FileText, name: t`产物` };
  }
}
