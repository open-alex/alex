import { t } from "@lingui/core/macro";
import { X } from "lucide-react";
import { useEffect, useState } from "react";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { WordsButton } from "@/components/chat/WaitingMessage";
import { drop, isGoing, repicked, takeBack, whyNot, type Sent } from "@/lib/composer";

/** 一句话叫什么：写的字，没写字就是附件的名字。 */
export const called = ({ text, files }: Pick<Sent, "text" | "files">) => text.trim() || files.map((it) => it.file.name).join("、");

export function notSent(it: Sent) {
  const why = whyNot(it);
  return t`没送到：${why}`;
}

/** 还没交出去是在等什么，正在交出去的没有。 */
export const held = (it: Sent, behind: boolean) =>
  it.at === "device" ? t`设备没连上，连上就发，这一页先别关`
    : it.at === "queue" && behind ? t`等前一句有了着落就发`
    : it.waits ? it.waits
    : it.at === "unheard" ? t`没等到回音，不知道送到没有`
    : undefined;
/** 前面还有一句排着的同一件事。 */
export const isBehind = (lost: Sent[], i: number) => lost.slice(0, i).some((other) => isGoing(other) && other.apart === lost[i]!.apart);

type Props = {
  lost: Sent[];
  /** 正交出去的时候写什么。 */
  doing?: string;
  /** 多半一转眼就到，等久了才写出来，免得每说一句都闪一下。 */
  slowly?: boolean;
  /** 没送到的能再发。 */
  again?: (it: Sent) => void;
};

/** 发出去、还没有着落，又不在输入框里的话，按发的先后一句一行。字不会丢，附件也还跟着。 */
export function Unheard({ lost, ...rest }: Props) {
  return lost.map((it, i) => (
    <Line key={it.number} it={it} behind={isBehind(lost, i)} {...rest} />
  ));
}

function Line({ it, behind, doing, slowly, again }: Omit<Props, "lost"> & { it: Sent; behind: boolean }) {
  const [waited, setWaited] = useState(false);
  useEffect(() => {
    const id = window.setTimeout(() => setWaited(true), 400);
    return () => window.clearTimeout(id);
  }, []);
  const going = isGoing(it);
  if (going && slowly && !waited && it.at !== "device") return null;
  const names = it.text.trim() ? it.files.map((f) => f.file.name).join("、") : "";
  const back = <WordsButton onClick={() => takeBack(it)}>{t`放回输入框`}</WordsButton>;
  const gone = <IconButton size="sm" className="ml-auto" label={t`不管它了`} onClick={() => drop(it.number)} icon={<X className="size-3.5" strokeWidth={1.75} />} />;
  const words = <span className="min-w-0 truncate text-[var(--ink-3)]">「{called(it)}」{names}</span>;
  const row = "alex-fade-in flex min-w-0 items-center gap-x-2 px-1 text-[12.5px] text-[var(--ink-2)] ";
  if (!going)
    // 原因可能很长，另起一行写全。
    return (
      <div role="status" data-unheard className={row + "flex-wrap"}>
        <span className="flex w-full min-w-0 text-[var(--ink-2)]">{words}</span>
        <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
          <span className="mr-2 text-[var(--attention-fg)]">{notSent(it)}</span>
          {again && <><WordsButton onClick={() => again(it)}>{t`再发一次`}</WordsButton>{back}</>}
          {again && repicked(it) && <span className="text-[var(--ink-3)]">{" "}{t`再发还照原来选的；要换执行器或权限，先点「放回输入框」`}</span>}
        </span>
        {gone}
      </div>
    );
  return (
    <div role="status" data-sending className={row + "max-md:flex-wrap"}>
      <Spinner size={12} />
      <span className="shrink-0">
        {held(it, behind) ?? doing ?? t`正在交出去`}
      </span>
      {words}
      {it.at === "unheard" ? gone : it.at !== "out" && <span className={"ml-auto shrink-0 text-[11.5px] text-[var(--ink-3)]"}>{back}</span>}
    </div>
  );
}
