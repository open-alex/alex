import { t } from "@lingui/core/macro";
import { Images } from "lucide-react";
import { api, type ListedProduct } from "@/api/client";
import { Grid, Text } from "@/components/kit/layout";
import { Empty } from "@/components/kit/parts";
import { kindOf, past } from "@/components/results/ResultRow";
import { mediaOf } from "@/components/results/ProductView";
import type { Item } from "@/lib/items";
import { StateTag } from "./ItemList";

function Shot({ product: p }: { product: ListedProduct }) {
  const { Icon } = kindOf(p);
  if (mediaOf(p) === "picture") return <img src={api.assetInlineUrl(p.asset_id!)} alt="" loading="lazy" className="size-full object-cover object-top" />;
  if (p.kind === "code" && (p.added || p.removed)) return <span className="font-mono text-sm tabular-nums"><span className="text-ok">+{p.added ?? 0}</span>{" "}<span className="text-bad">−{p.removed ?? 0}</span></span>;
  return <span className="flex size-11 items-center justify-center rounded-lg bg-background text-muted-foreground"><Icon className="size-5" /></span>;
}

/** What was made, as pictures. A press opens the item it was made for. */
export function Gallery({ items, kind, onOpen }: { items: Item[]; kind: string; onOpen: (it: Item) => void }) {
  const made = items.flatMap((it) => it.results.flatMap((r) => r.products.filter((p) => !past(p) && (!kind || p.kind === kind)).map((p, n) => ({ it, p, key: r.id + n }))));
  if (!made.length) return <Empty icon={<Images />} title={t`这些事项还没有成果`} note={t`做出来的网页、图片、代码和结论会列在这里。`} />;
  return (
    <Grid role="list" aria-label={t`成果`} data-gallery className="grid-cols-[repeat(auto-fill,minmax(228px,1fr))] gap-x-6 gap-y-8 max-md:grid-cols-2 max-md:gap-x-3 max-md:gap-y-5">
      {made.map(({ it, p, key }) => (
        <div key={key} role="listitem" data-item={it.id} className="group/t relative flex min-w-0 flex-col gap-1">
          <div className="mb-1.5 flex aspect-[21/9] items-center justify-center overflow-hidden rounded-lg bg-fill transition-colors group-hover/t:bg-fill-2"><Shot product={p} /></div>
          <button type="button" onClick={() => onOpen(it)} className="truncate text-left text-sm font-medium outline-none after:absolute after:inset-0 after:rounded-lg focus-visible:after:ring-2 focus-visible:after:ring-ring">{p.title}</button>
          <Text size="xs" tone="soft" clip>{[kindOf(p).name, p.note].filter(Boolean).join(" · ")}</Text>
          <div className="flex items-center justify-between gap-3 text-xs text-muted-foreground"><span className="truncate">{it.title !== p.title && it.title}</span><span className="shrink-0"><StateTag state={it.state} /></span></div>
        </div>
      ))}
    </Grid>
  );
}
