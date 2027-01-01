import { t } from "@lingui/core/macro";
import { useState } from "react";
import { api } from "@/api/client";
import { formatBytes, isSafeInlineImage, PictureDialog, type PendingAttachment } from "@/components/chat/MediaAttachments";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import type { useAttachments } from "@/lib/attachments";

/** 这张图现在能画出来的地址。没传上的要写明原因，按文件画。 */
const pictureOf = (it: PendingAttachment) =>
  it.error ? "" : it.previewUrl ?? (it.assetId && isSafeInlineImage(it.file.type) ? api.assetInlineUrl(it.assetId) : "");

/** 还没发出去的附件，在输入框里、字的上面。图片是看得清的一块，点开看原图；别的文件是一小片。 */
export function DraftFiles({ files: { items, remove } }: { files: Pick<ReturnType<typeof useAttachments>, "items" | "remove"> }) {
  const [opened, setOpened] = useState<string>();
  if (!items.length) return null;
  const pictures = items.filter(pictureOf), others = items.filter((it) => !pictureOf(it));
  const big = pictures.find((it) => it.localId === opened);
  const holding = items.some((it) => it.error) ? t`没传上的附件不会悄悄丢掉，移除它才能发送。` : items.some((it) => it.uploading) ? t`附件传完就能发送。` : "";
  const away = (it: PendingAttachment) => <button type="button" className="draft-x" aria-label={t`移除 ${it.file.name}`} title={t`移除`} onClick={() => remove([it])}><Icon name="x" className="xs" /></button>;
  return (
    <div className="draft-files" data-pending-attachments="">
      {pictures.length > 0 && (
        <div className="draft-pics">
          {pictures.map((it) => (
            <div key={it.localId} className="draft-pic" data-uploading={it.uploading || undefined}>
              <button type="button" aria-label={t`预览 ${it.file.name}`} title={`${it.file.name} · ${formatBytes(it.file.size)}`} onClick={() => setOpened(it.localId)}>
                <img src={pictureOf(it)} alt={it.file.name} />
                {it.uploading && <span className="draft-wait"><Spin /></span>}
              </button>
              {away(it)}
            </div>
          ))}
        </div>
      )}
      {others.length > 0 && (
        <div className="hm-files is-draft">
          {others.map((it) => (
            <span key={it.localId} className={"hm-file" + (it.error ? " is-bad" : "")}>
              {it.uploading ? <Spin /> : <Icon name={it.file.type.startsWith("image/") ? "image" : "file"} className="xs" />}
              <span className="ell" title={it.file.name}>{it.file.name}</span>
              <span className="hm-sub">{it.error ?? (it.uploading ? t`上传中…` : formatBytes(it.file.size))}</span>
              <button type="button" aria-label={t`移除 ${it.file.name}`} onClick={() => remove([it])}><Icon name="x" className="xs" /></button>
            </span>
          ))}
        </div>
      )}
      {holding && <p role="status" className="hm-sub">{holding}</p>}
      <PictureDialog onClose={() => setOpened(undefined)} picture={big ? { name: big.file.name, size: big.file.size, src: pictureOf(big) } : null} />
    </div>
  );
}
