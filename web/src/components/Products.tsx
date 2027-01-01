import { t } from "@lingui/core/macro";
import { Link } from "wouter";
import { api, type Product } from "@/api/client";
import { Icon } from "@/components/look/Icon";
import { openPreview } from "@/components/preview/opened";
import "./products.css";

/** GitHub、Gitea 写 pull(s)，GitLab 写 merge_requests。 */
const isPR = (url = "") => /\/(pulls?|merge_requests)\/\d+(?=$|[/?#])/.test(url);

/** 到哪一步了，写成几个字。是 Alex 查到的还是执行器说的，差别写在 title 里。 */
export function productState(p: Pick<Product, "state" | "kind" | "version"> & Partial<Pick<Product, "url" | "unpushed">> & { known?: boolean }): { text: string; tone: "good" | "busy" | "bad" | "plain" } {
  switch (p.state) {
    case "live": return { text: p.version ? t`已上线 ${p.version}` : t`已上线`, tone: "good" };
    case "queued": return { text: t`排队上线`, tone: "busy" };
    case "checking": return { text: t`正在检查`, tone: "busy" };
    case "failed": return { text: t`没有上成`, tone: "bad" };
    case "held": return { text: t`被扣住了`, tone: "bad" };
    case "committed": return { text: !p.known ? t`说是已提交，没核对到` : isPR(p.url) ? t`已开 PR` : p.unpushed ? t`已提交，没有推送` : t`已提交`, tone: "plain" };
    case "draft": return { text: t`草稿`, tone: "plain" };
    case "in_effect": return { text: p.kind === "page" ? t`已发布` : p.kind === "change" ? t`已生效` : t`在用`, tone: "good" };
    case "dropped": return { text: t`不要了`, tone: "plain" };
    case "replaced": return { text: t`有了新的一版`, tone: "plain" };
    default: return { text: p.kind === "finding" ? t`已查清` : t`做好了`, tone: "good" };
  }
}

const picture = (p: Product) => !!p.asset_id && /^image\/(png|jpeg|webp|gif)$/.test(p.content_type ?? "");
const past = (p: Product) => p.state === "replaced" || p.state === "dropped";

function Row({ product: p }: { product: Product }) {
  const state = productState(p);
  const { added = 0, removed = 0, file_count: count = 0 } = p;
  // 类型先看文件名，原来的名字比标题靠得住。
  const look = () => openPreview({ asset: p.asset_id!, name: p.path?.split("/").pop() || p.title });
  return (
    <li className="made" data-product={p.kind} data-state={p.state}>
      {picture(p) && !past(p) && (
        <button type="button" className="made-shot" onClick={look} aria-label={t`打开图片：${p.title}`}><img src={api.assetInlineUrl(p.asset_id!)} alt="" loading="lazy" /></button>
      )}
      <div>
        <div className="made-top">
          <b>{p.title}</b>
          <span className="made-state" data-tone={state.tone} title={p.known ? t`Alex 查到的` : t`执行器说的`}>{state.text}</span>
        </div>
        {p.note && <p>{p.note}</p>}
        {p.reason && <p className="made-why">{p.reason}</p>}
        {p.unchecked && !past(p) && <p>{t`没验证：${p.unchecked}`}</p>}
        <div className="made-more">
          {count > 0 && <span>{t`${count} 个文件`} <span className="diffn"><span className="p">+{added}</span><span className="m">-{removed}</span></span></span>}
          {p.result_id && <Link href={"/missions/" + p.result_id}>{t`看这件事项`}</Link>}
          {p.commit && <code title={p.commit}>{p.commit.slice(0, 9)}</code>}
          {p.url && <a href={p.url} target="_blank" rel="noreferrer">{t`打开`}<Icon name="arrowR" /></a>}
          {p.asset_id && !picture(p) && <button type="button" className="made-look" onClick={look}>{t`预览`}</button>}
          {p.asset_id && !picture(p) && <a href={api.assetDownloadUrl(p.asset_id)}>{t`下载`}</a>}
        </div>
      </div>
    </li>
  );
}

/** 一条对话做出来的东西，新的在前，换掉了的排在最后。 */
export const Products = ({ list }: { list: Product[] }) => <ul className="made-list">{list.map((p) => <Row key={p.id} product={p} />)}</ul>;
