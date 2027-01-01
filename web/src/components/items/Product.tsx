import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, Copy, Download, ExternalLink, FileCode2 } from "lucide-react";
import { useRef, useState, type KeyboardEvent } from "react";
import { flushSync } from "react-dom";
import { cn } from "cn";
import { api, type Product } from "@/api/client";
import { DiffLines } from "@/components/chat/DiffLines";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Button } from "@/components/kit/button";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Group, Plan, type Step } from "@/components/kit/parts";
import { openPreview } from "@/components/preview/opened";
import { productState } from "@/components/Products";
import { toast } from "@/components/shell/Toast";
import { Button as Base } from "@/components/ui/button";
import { kindOf, mediaOf, past } from "./kinds";

const TONE = { good: "ok", busy: "live", bad: "bad", plain: "soft" } as const;
export const ProductState = ({ product: p }: { product: Product }) => { const s = productState(p); return <Text size="xs" tone={TONE[s.tone]} title={p.known ? t`Alex 查到的` : t`执行器说的`}>{s.text}</Text>; };

const MANY = 9;
/** What was made, one of them open. Left and right go through them, as they were made, the replaced ones last. */
export function Picker({ of, at, onPick }: { of: Product[]; at: Product; onPick: (p: Product) => void }) {
  const box = useRef<HTMLDivElement>(null), [all, setAll] = useState(false), many = !all && of.length > MANY && of.indexOf(at) < MANY - 1, shown = many ? of.slice(0, MANY - 1) : of;
  const walk = (e: KeyboardEvent) => {
    const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key], next = step && of[of.indexOf(at) + step];
    if (!next) return;
    e.preventDefault();
    flushSync(() => onPick(next));
    box.current?.querySelector<HTMLElement>(`[data-product="${next.id}"]`)?.focus();
  };
  return (
    <div ref={box} role="tablist" aria-label={t`做出了什么`} onKeyDown={walk} className="flex flex-wrap gap-1.5 no-scrollbar max-md:-mx-4 max-md:flex-nowrap max-md:overflow-x-auto max-md:px-4 max-md:*:shrink-0">
      {shown.map((p) => {
        const { Icon } = kindOf(p);
        return (
          <button key={p.id} type="button" role="tab" title={p.title} aria-selected={p === at} tabIndex={p === at ? 0 : -1} data-product={p.id} data-past={past(p) || undefined} onClick={() => onPick(p)}
            className={cn("flex h-8 max-w-60 min-w-0 cursor-pointer items-center gap-1.5 rounded-md px-2.5 text-sm text-muted-foreground outline-none hover:bg-fill focus-visible:ring-2 focus-visible:ring-ring max-md:h-10", p === at && "bg-fill-2 text-foreground hover:bg-fill-2", past(p) && "opacity-60")}>
            <Icon className="size-4 shrink-0" aria-hidden /><span className="truncate">{p.title}</span>{(past(p) || p.state === "draft") && <span className="shrink-0 text-xs text-faint">{productState(p).text}</span>}
          </button>
        );
      })}
      {many && <Button variant="ghost" className="max-md:h-10" size="md" onClick={() => setAll(true)}>{t`还有 ${of.length - shown.length} 样`}</Button>}
    </div>
  );
}

function FileDiff({ product, path }: { product: string; path: string }) {
  const q = useQuery({ queryKey: ["product-diff", product, path], queryFn: () => api.productDiff(product, path), staleTime: Infinity, retry: false });
  if (q.isError) return <Text size="xs" tone="bad" role="alert" block className="px-3 py-2">{q.error.message}</Text>;
  if (!q.data) return <Text size="xs" tone="soft" block className="px-3 py-2">{t`正在读取改动…`}</Text>;
  return q.data.diff ? <DiffLines diff={q.data.diff} /> : <Text size="xs" tone="soft" block className="px-3 py-2">{t`没有能按行看的改动`}</Text>;
}
const Lines = ({ added = 0, removed = 0 }: { added?: number; removed?: number }) => <span className="shrink-0 font-mono text-xs tabular-nums"><span className="text-ok">+{added}</span>{"  "}<span className="text-bad">−{removed}</span></span>;

const SOME = 8;
function CodeChange({ product: p }: { product: Product }) {
  const [open, setOpen] = useState(""), [all, setAll] = useState(false);
  // 以前等上线时自动记下的，当时没有问过设备改了哪些文件。
  const late = useQuery({ queryKey: ["product-files", p.id], queryFn: () => api.productFiles(p.id), enabled: !p.file_count && !!p.repository, staleTime: Infinity, retry: false });
  const from = p.file_count ? { files: p.files, count: p.file_count, added: p.added, removed: p.removed } : late.data, files = from?.files ?? [], count = from?.count ?? 0, shown = all ? files : files.slice(0, SOME);
  const folders = new Map<string, typeof files>();
  for (const f of shown) { const dir = f.path.split("/").slice(0, -1).join("/"); folders.set(dir, [...folders.get(dir) ?? [], f]); }
  // Without a record of its release it only got as far as the commit, and the rest is not promised.
  const at = ["queued", "checking", "live"].indexOf(p.state), live = p.state === "live", step = (n: number): Step["state"] => live || n <= at ? "done" : n === at + 1 ? "now" : "later";
  return (
    <Stack className="gap-3">
      {at >= 0 && (
        <div data-track={p.state}><Plan title={live ? t`已经上线` : t`还没上线`} of={[
          { label: t`提交`, state: "done", note: p.commit?.slice(0, 9) }, { label: t`排队`, state: step(1) }, { label: t`检查`, state: step(2) }, { label: t`上线`, state: live ? "done" : "later", note: live ? p.version : undefined },
        ]} /></div>
      )}
      {p.reason && <Text tone={p.state === "failed" || p.state === "held" ? "bad" : "soft"} block className="leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">{p.reason}</Text>}
      {late.isError && <Text size="xs" tone="soft" block>{late.error.message}</Text>}
      {count > 0 && <Flex className="gap-3"><Text size="xs" tone="soft">{t`改了 ${count} 个文件`}</Text><Lines added={from?.added} removed={from?.removed} />{p.commit && at < 0 && <Text mono tone="soft" title={p.commit}>{p.commit.slice(0, 9)}</Text>}</Flex>}
      {files.length > 0 && (
        <Stack data-files className="-mx-2">
          {[...folders].map(([dir, list]) => (
            <Group key={dir} name={<span className="min-w-0 truncate font-normal text-muted-foreground" title={dir}>{dir || t`项目根目录`}</span>} lead={<ChevronRight className="size-3.5 shrink-0 text-faint transition-transform group-data-[state=open]/g:rotate-90" />}>
              {list.map((f) => (
                <Stack key={f.path}>
                  <button type="button" aria-expanded={open === f.path} title={f.path} onClick={() => setOpen(open === f.path ? "" : f.path)} className="flex h-8 min-w-0 cursor-pointer items-center gap-2 rounded-md pr-2 pl-7 text-sm outline-none hover:bg-fill focus-visible:ring-2 focus-visible:ring-ring">
                    <FileCode2 className="size-4 shrink-0 text-muted-foreground" aria-hidden /><span className="min-w-0 truncate">{f.path.split("/").pop()}</span><Grow /><Lines added={f.added} removed={f.removed} />
                  </button>
                  {open === f.path && <div className="my-1 min-w-0 overflow-hidden rounded-md bg-fill/60"><FileDiff product={p.id} path={f.path} /></div>}
                </Stack>
              ))}
            </Group>
          ))}
          {shown.length < files.length && <Flex><Button variant="ghost" onClick={() => setAll(true)}>{t`其余 ${files.length - shown.length} 个文件`}</Button></Flex>}
          {all && count > files.length && <Text size="xs" tone="soft" className="px-2">{t`还有 ${count - files.length} 个文件没有列出`}</Text>}
        </Stack>
      )}
    </Stack>
  );
}

const Picture = ({ id, name, note }: { id: string; name: string; note?: string }) => (
  <figure className="flex min-w-0 flex-col gap-1.5">
    {note && <figcaption className="text-xs text-muted-foreground">{note}</figcaption>}
    <a href={api.assetInlineUrl(id)} target="_blank" rel="noreferrer" title={t`看原图`} className="rounded-lg outline-none focus-visible:ring-2 focus-visible:ring-ring"><img src={api.assetInlineUrl(id)} alt={name} className="max-h-[60vh] w-full rounded-lg bg-fill object-contain" /></a>
  </figure>
);

/** One of them, as it is: the picture, the page, the changes, the words. */
export function ProductView({ product: p, named, proves = [], onProves }: { product: Product; /** Its name stands above already */ named?: boolean; /** The numbers of the criteria that it is proof of */ proves?: number[]; onProves?: () => void }) {
  const media = mediaOf(p), url = p.asset_id && api.assetInlineUrl(p.asset_id), words = p.note || (named ? "" : p.title), finding = p.kind === "finding" || p.kind === "change";
  const copy = () => void navigator.clipboard.writeText([p.title, p.note].filter(Boolean).join("\n")).then(() => toast(t`已复制`), () => toast(t`没复制成，请手动选择`, { bad: true }));
  return (
    <div role="tabpanel" aria-label={p.title} data-product-view={p.id} className="flex min-w-0 flex-col gap-4">
      <div className="flex min-w-0 items-start gap-4 max-md:flex-col max-md:gap-2">
        <Stack className="flex-1 gap-1 [overflow-wrap:anywhere]">
          {!named && <Text strong>{p.title}</Text>}
          {words && words !== p.title && (finding ? <div className="text-sm leading-6"><MarkdownMessage evidence content={words} /></div> : <Text block tone={named ? "ink" : "soft"} className="leading-6">{words}</Text>)}
          <Flex wrap className="gap-x-2"><Text size="xs" tone="faint">{kindOf(p).name}</Text><ProductState product={p} />{proves.length > 0 && <Button variant="ghost" className="-my-1 h-6 px-1.5 text-xs font-normal text-muted-foreground" data-proves onClick={onProves}>{t`证明第 ${proves.join(t`、`)} 条标准`}</Button>}</Flex>
        </Stack>
        <Flex className="shrink-0">
          {p.url && <Base asChild size="sm" variant="outline"><a href={p.url} target="_blank" rel="noreferrer">{t`打开`}<ExternalLink aria-hidden /></a></Base>}
          {p.asset_id && !media && <Button onClick={() => openPreview({ asset: p.asset_id!, name: p.path?.split("/").pop() || p.title })}>{t`预览`}</Button>}
          {p.asset_id && <Base asChild size="sm" variant="outline"><a href={api.assetDownloadUrl(p.asset_id)}><Download aria-hidden />{t`下载`}</a></Base>}
          {finding && <Button icon={<Copy />} onClick={copy}>{t`复制`}</Button>}
        </Flex>
      </div>
      {p.kind === "code" ? <CodeChange product={p} /> : p.reason && <Text tone={p.state === "failed" || p.state === "held" ? "bad" : "soft"} block className="leading-6 whitespace-pre-wrap">{p.reason}</Text>}
      {media === "picture" && <div data-pair={p.before_asset_id ? "" : undefined} className="grid gap-4 data-pair:md:grid-cols-2">{p.before_asset_id && <Picture id={p.before_asset_id} name={t`${p.title}，改前`} note={t`改前`} />}<Picture id={p.asset_id!} name={p.title} note={p.before_asset_id && t`改后`} /></div>}
      {media === "video" && <video src={url} controls playsInline preload="metadata" className="max-h-[60vh] w-full rounded-lg bg-black" />}
      {media === "audio" && <audio src={url} controls preload="metadata" className="w-full" />}
    </div>
  );
}
