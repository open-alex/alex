import { t } from "@lingui/core/macro";
import { X } from "lucide-react";
import { useEffect, useState } from "react";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { MessageAttachments } from "@/components/chat/MediaAttachments";
import { UserMessageBubble } from "@/components/chat/UserMessageBubble";
import { WordsButton } from "@/components/chat/WaitingMessage";
import { drop, isGoing, repicked, takeBack, whyNot, type Sent } from "@/lib/composer";

/** 一句话叫什么：写的字，没写字就是附件的名字。 */
export const called = ({ text, files }: Pick<Sent, "text" | "files">) => text.trim() || files.map((it) => it.file.name).join("、");

export function notSent(it: Sent) {
  const why = whyNot(it);
  return t`没送到：${why}`;
}

type Props = {
  lost: Sent[];
  /** 正交出去的时候写什么。 */
  doing?: string;
  /** 多半一转眼就到，等久了才写出来，免得每说一句都闪一下。 */
  slowly?: boolean;
  /** 没送到的能再发。 */
  again?: (it: Sent) => void;
  /** 首页：这句已经排在对话里了，样子和说完的一样。 */
  bubble?: boolean;
};

/** 发出去、还没有着落，又不在输入框里的话，按发的先后一句一行。字不会丢，附件也还跟着。 */
export function Unheard({ lost, ...rest }: Props) {
  return lost.map((it, i) => (
    <Line key={it.number} it={it} behind={lost.slice(0, i).some((other) => isGoing(other) && other.apart === it.apart)} {...rest} />
  ));
}

/** 一句刚说的话，和它进了对话以后一个样子。 */
export function SentWords({ it }: { it: Sent }) {
  const files = it.files.map(({ assetId = "", file }) => ({ id: assetId, name: file.name, content_type: file.type, size_bytes: file.size, url: "" }));
  return (
    <div className="flex w-full min-w-0 flex-col items-end gap-2">
      <MessageAttachments attachments={files} align="end" />
      {it.text.trim() && <UserMessageBubble content={it.text} jumpedTo={false} />}
    </div>
  );
}

function Line({ it, behind, doing, slowly, again, bubble }: Omit<Props, "lost"> & { it: Sent; behind: boolean }) {
  const [waited, setWaited] = useState(false);
  useEffect(() => {
    const id = window.setTimeout(() => setWaited(true), 400);
    return () => window.clearTimeout(id);
  }, []);
  const going = isGoing(it);
  if (going && slowly && !waited && it.at !== "device") return null;
  const names = it.text.trim() ? it.files.map((f) => f.file.name).join("、") : "";
  const back = <WordsButton onClick={() => takeBack(it)}>{t`放回输入框`}</WordsButton>;
  const gone = <IconButton size="sm" className={bubble ? "" : "ml-auto"} label={t`不管它了`} onClick={() => drop(it.number)} icon={<X className="size-3.5" strokeWidth={1.75} />} />;
  const words = bubble ? <SentWords it={it} /> : <span className="min-w-0 truncate text-[var(--ink-3)]">「{called(it)}」{names}</span>;
  const row = "alex-fade-in flex min-w-0 items-center gap-x-2 " + (bubble ? "flex-wrap justify-end gap-y-1.5 text-[11.5px] text-[var(--ink-3)] " : "px-1 text-[12.5px] text-[var(--ink-2)] ");
  if (!going)
    // 原因可能很长，另起一行写全。
    return (
      <div role="status" data-unheard className={row + "flex-wrap"}>
        <span className="flex w-full min-w-0 text-[var(--ink-2)]">{words}</span>
        <span className={"min-w-0 [overflow-wrap:anywhere] " + (bubble ? "text-right" : "flex-1")}>
          <span className="mr-2 text-[var(--attention-fg)]">{notSent(it)}</span>
          {again && <><WordsButton onClick={() => again(it)}>{t`再发一次`}</WordsButton>{back}</>}
          {again && repicked(it) && <span className="text-[var(--ink-3)]">{" "}{t`再发还照原来选的；要换执行器或权限，先点「放回输入框」`}</span>}
        </span>
        {gone}
      </div>
    );
  return (
    <div role="status" data-sending className={row + "max-md:flex-wrap"}>
      {bubble && words}
      <Spinner size={12} />
      <span className="shrink-0">
        {it.at === "device" ? t`设备没连上，连上就发，这一页先别关`
          : it.at === "queue" && behind ? t`等前一句有了着落就发`
          : it.waits ? it.waits
          : it.at === "unheard" ? t`没等到回音，不知道送到没有`
          : (doing ?? t`正在交出去`)}
      </span>
      {!bubble && words}
      {it.at === "unheard" ? gone : it.at !== "out" && <span className={"shrink-0 text-[11.5px] text-[var(--ink-3)] " + (bubble ? "" : "ml-auto")}>{back}</span>}
    </div>
  );
}
