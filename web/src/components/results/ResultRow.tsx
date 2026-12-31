import { ReviewLines } from "@/components/MilestoneEvidence";
import { t } from "@lingui/core/macro";
import { AppWindow, AudioLines, Code2, FileText, Film, Image, Lightbulb, Paperclip, SlidersHorizontal, type LucideIcon } from "lucide-react";
import { Link } from "wouter";
import { api, type DeskMatter, type ListedProduct, type ListedResult } from "@/api/client";
import { deskDetail } from "@/lib/desk";
import { mediaOf } from "./ProductView";
import "./results.css";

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

/** 到哪一步，写成几个字。最近那件代码上线了没有，比「做完了」说得更准。 */
export function resultState(r: ListedResult): { text: string; tone: "good" | "busy" | "bad" | "his" | "plain" } {
  if (r.closed === "dropped") return { text: t`不要了`, tone: "plain" };
  if (r.closed === "done") return { text: t`做完了`, tone: "good" };
  const now = r.products.filter((p) => !past(p)), code = now.filter((p) => p.kind === "code");
  switch (r.state) {
    case "owner": return { text: t`等你`, tone: "his" };
    case "idle": return { text: t`待开始`, tone: "plain" };
    case "failed": return { text: t`没有上成`, tone: "bad" };
    case "doing": return { text: now.some((p) => p.state === "checking") ? t`正在检查` : now.some((p) => p.state === "queued") ? t`排队上线` : t`正在做`, tone: "busy" };
    default: return code.length > 0 && code.every((p) => p.state === "live") ? { text: t`已上线`, tone: "good" } : code.some((p) => p.state === "committed") ? { text: t`已提交`, tone: "plain" } : { text: t`做完了`, tone: "good" };
  }
}

function Thumb({ result: r }: { result: ListedResult }) {
  const now = r.products.filter((p) => !past(p)), shown = now.find((p) => mediaOf(p) === "picture"), first = now[0] ?? r.products[0];
  const { Icon } = first ? kindOf(first) : { Icon: FileText };
  const code = now.filter((p) => p.kind === "code"), added = code.reduce((n, p) => n + (p.added ?? 0), 0), removed = code.reduce((n, p) => n + (p.removed ?? 0), 0);
  return (
    <span className="res-thumb" aria-hidden>
      {shown ? <img src={api.assetInlineUrl(shown.asset_id!)} alt="" loading="lazy" />
        : added + removed > 0 ? <span className="res-lines"><b>+{added}</b><span>−{removed}</span></span>
        : <Icon size={20} strokeWidth={1.6} />}
    </span>
  );
}

/** 总览里的一件事项：看得到东西、一句话说成了什么、有哪几样、到哪一步。 */
export function ResultRow({ result: r, matter }: { result: ListedResult; matter?: DeskMatter }) {
  const state = resultState(r), kinds = new Map<string, { Icon: LucideIcon; n: number }>();
  for (const p of r.products.filter((p) => !past(p))) {
    const { Icon, name } = kindOf(p);
    kinds.set(name, { Icon, n: (kinds.get(name)?.n ?? 0) + 1 });
  }
  const line = (matter ? deskDetail(matter) : r.summary) || r.products[0]?.note || (r.products[0]?.title !== r.title && r.products[0]?.title) || r.said;
  return (
    <Link href={"/results/" + r.id} className="res-row" data-result={r.id} data-state={matter?.state ?? r.state}>
      <Thumb result={r} />
      <div>
        <strong>{matter?.title ?? r.title}</strong>
        {line && <p title={line}>{line}</p>}
        <ReviewLines note={matter ?? r} />
        <span className="res-kinds">{[...kinds].map(([name, { Icon, n }]) => <span key={name}><Icon size={13} aria-hidden />{name}{n > 1 && ` ${n}`}</span>)}</span>
      </div>
      {!matter && <span className="res-state" data-tone={state.tone}>{state.text}</span>}
    </Link>
  );
}
