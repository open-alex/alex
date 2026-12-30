import { t } from "@lingui/core/macro";
import type { TimelineRow, TimelineWhole } from "@/api/client";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import { cleanFileBasename } from "@/components/chat/chatUtils";
import { Icon } from "@/components/look/Icon";
import { effortShort, harnessDisplayName } from "@/components/models/modelUtils";
import { locale } from "@/i18n";
import { elapsed } from "@/lib/workStatus";

/** 用了多久，不到一分钟的写秒。 */
export const lasted = (ms: number) => (ms < 60_000 ? t`${Math.max(1, Math.round(ms / 1000))} 秒` : elapsed(new Date(0).toISOString(), ms));

/** 过程最下面那一行：谁做的、用哪一档、在哪台设备上、用了多少。没记下的就不写。 */
export function Ran({ ran, usage, inline, title = ran?.model }: Pick<TimelineWhole, "ran" | "usage"> & { inline?: boolean; title?: string }) {
  if (!ran) return null;
  const tokens = usage ? usage.input_tokens + usage.output_tokens : 0;
  const many = new Intl.NumberFormat(locale, { notation: "compact", maximumFractionDigits: 1 }).format(tokens);
  const kept = usage?.input_tokens ? Math.round((usage.cached_input_tokens / usage.input_tokens) * 100) : 0;
  const model = [ran.tier || ran.model, ran.effort && effortShort(ran.effort)].filter(Boolean).join(" ");
  const parts = [model, inline && ran.tier && ran.model !== ran.tier && ran.model, ran.node, tokens > 0 && t`${many} token`, kept > 0 && t`缓存 ${kept}%`].filter(Boolean);
  if (inline) return parts.length ? <span data-ran className="ax-trace-details" title={title}>{parts.join(" · ")}</span> : null;
  return (
    <div className="hm-env" data-ran>
      <span className="logo"><ExecutorLogo executor={ran.harness} size="xs" variant="glyph" /></span>
      <span title={ran.model}>{[harnessDisplayName(ran.harness), ...parts].join(" · ")}</span>
    </div>
  );
}

/** 设备一轮最多报这么多个，再多就不数了。 */
const MOST = 300;

/** 这一轮改过的文件，点了去那条对话里看改了哪几行。 */
export function Changed({ files, onOpen }: { files: NonNullable<TimelineRow["files"]>; onOpen: () => void }) {
  const [first] = files;
  if (!first) return null;
  const sum = (of: "added" | "removed") => files.reduce((n, f) => n + (f[of] ?? 0), 0);
  const [added, removed] = [sum("added"), sum("removed")], name = cleanFileBasename(first.path);
  return (
    <button type="button" className="companion-msg-foot-btn" data-f="files" title={files.map((f) => f.path).join("\n")} onClick={onOpen}>
      <Icon name="file" className="xs" /><span>{files.length >= MOST ? t`${name} 等 ${MOST} 个以上文件` : files.length > 1 ? t`${name} 等 ${files.length} 个文件` : name}</span>
      {added + removed > 0 && <span className="diffn">{added > 0 && <span className="p">+{added}</span>}{removed > 0 && <span className="m">−{removed}</span>}</span>}
    </button>
  );
}
