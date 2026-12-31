import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, ExternalLink } from "lucide-react";
import { useState } from "react";
import { api, type ListedProduct, type Product } from "@/api/client";
import { DiffLines } from "@/components/chat/DiffLines";

/** 图片和录音录像，浏览器能直接放的那几种。 */
export const mediaOf = (p: ListedProduct) => {
  const kind = p.content_type ?? "";
  if (!p.asset_id) return "";
  return /^image\/(png|jpeg|webp|gif)$/.test(kind) ? "picture" : kind.startsWith("video/") ? "video" : kind.startsWith("audio/") ? "audio" : "";
};

/** 代码走到哪一步。没有发布记录的只到「已提交」，后面几步不写，免得像是一定会上线。 */
function Track({ product: p }: { product: Product }) {
  const at = ["queued", "checking", "live"].indexOf(p.state);
  if (at < 0) return null;
  const steps = [t`已提交`, t`排队`, t`检查`, p.version && p.state === "live" ? t`上线 ${p.version}` : t`上线`];
  const now = p.state === "live" ? steps.length : at + 1;
  return (
    <ol className="res-track">
      {steps.map((name, i) => <li key={name} data-step={i < now ? "past" : i === now ? "now" : "next"} aria-current={i === now ? "step" : undefined}>{name}</li>)}
    </ol>
  );
}

function FileDiff({ product, path }: { product: string; path: string }) {
  const q = useQuery({ queryKey: ["product-diff", product, path], queryFn: () => api.productDiff(product, path), staleTime: Infinity, retry: false });
  if (q.isError) return <p role="alert" className="res-note">{q.error.message}</p>;
  if (!q.data) return <p className="res-note">{t`正在读取改动…`}</p>;
  return q.data.diff ? <DiffLines diff={q.data.diff} /> : <p className="res-note">{t`没有能按行看的改动`}</p>;
}

function Code({ product: p }: { product: Product }) {
  const [open, setOpen] = useState("");
  const [all, setAll] = useState(false);
  // 以前等上线时自动记下的，当时没有问过设备改了哪些文件。
  const late = useQuery({ queryKey: ["product-files", p.id], queryFn: () => api.productFiles(p.id), enabled: !p.file_count && !!p.repository, staleTime: Infinity, retry: false });
  const from = p.file_count ? { files: p.files, count: p.file_count, added: p.added, removed: p.removed } : late.data;
  const files = from?.files ?? [], count = from?.count ?? 0;
  const shown = all ? files : files.slice(0, 8);
  return (
    <>
      <Track product={p} />
      {p.reason && <p className="res-why">{p.reason}</p>}
      {late.isError && <p className="res-note">{late.error.message}</p>}
      {count > 0 && <p className="res-note">{t`改了 ${count} 个文件`} <span className="res-plus">+{from?.added ?? 0}</span> <span className="res-minus">−{from?.removed ?? 0}</span>{p.commit && <> · <code title={p.commit}>{p.commit.slice(0, 9)}</code></>}</p>}
      {files.length > 0 && (
        <ul className="res-files">
          {shown.map((f) => (
            <li key={f.path}>
              <button type="button" aria-expanded={open === f.path} onClick={() => setOpen(open === f.path ? "" : f.path)}>
                <b>{f.path.split("/").pop()}</b><span title={f.path}>{f.path.split("/").slice(0, -1).join("/")}</span>
                <small><span className="res-plus">+{f.added ?? 0}</span> <span className="res-minus">−{f.removed ?? 0}</span></small>
                <ChevronRight size={15} aria-hidden />
              </button>
              {open === f.path && <FileDiff product={p.id} path={f.path} />}
            </li>
          ))}
        </ul>
      )}
      {shown.length < files.length && <button type="button" className="res-more" onClick={() => setAll(true)}>{t`其余 ${files.length - shown.length} 个文件`}</button>}
      {all && count > files.length && <p className="res-note">{t`还有 ${count - files.length} 个文件没有列出`}</p>}
    </>
  );
}

const Picture = ({ id, name, note }: { id: string; name: string; note?: string }) => (
  <figure>{note && <figcaption>{note}</figcaption>}<a href={api.assetInlineUrl(id)} target="_blank" rel="noreferrer"><img src={api.assetInlineUrl(id)} alt={name} /></a></figure>
);

/** 选中的那件产物，直接看到东西本身。 */
export function ProductView({ product: p }: { product: Product }) {
  const media = mediaOf(p), url = p.asset_id && api.assetInlineUrl(p.asset_id);
  return (
    <div className="res-view" role="tabpanel" aria-label={p.title}>
      <div className="res-view-head">
        <p data-lead={p.kind === "finding" || undefined}>{p.note || p.title}</p>
        {p.url && <a className="res-open" href={p.url} target="_blank" rel="noreferrer">{t`打开`}<ExternalLink size={13} aria-hidden /></a>}
        {p.asset_id && <a className="res-open" href={api.assetDownloadUrl(p.asset_id)}>{t`下载`}</a>}
      </div>
      {p.kind === "code" && <Code product={p} />}
      {media === "picture" && (
        <div className="res-stage" data-pair={p.before_asset_id ? "" : undefined}>
          {p.before_asset_id && <Picture id={p.before_asset_id} name={t`${p.title}，改前`} note={t`改前`} />}
          <Picture id={p.asset_id!} name={p.title} note={p.before_asset_id && t`改后`} />
        </div>
      )}
      {media === "video" && <div className="res-stage"><video src={url} controls playsInline preload="metadata" /></div>}
      {media === "audio" && <div className="res-stage"><audio src={url} controls preload="metadata" /></div>}
    </div>
  );
}
