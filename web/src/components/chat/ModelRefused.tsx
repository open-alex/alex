import { t } from "@lingui/core/macro";
import { useLocation } from "wouter";
import { Failed } from "@/components/home/Failed";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { sanitizeDisplayText } from "./chatUtils";

const REFUSED = "[error: model_unavailable]";

export const isModelRefused = (content: string) => content.startsWith(REFUSED);

/** 账号用不了选的模型。执行器没坏，换个模型就能接着做。用不了的就是默认模型时，换回默认没有用，只能换执行器或改默认。 */
export function ModelRefused({ harness, model, content, others, taken, onTake }: {
  harness: string;
  /** 空是默认模型；不知道当时用的是哪个就不给。 */
  model?: string;
  content: string;
  /** 现在能接手的别的执行器。 */
  others: string[];
  /** 已经自动换了别的执行器接着做，下面那行写着换了谁。 */
  taken?: boolean;
  /** 换回默认模型，或者换成这个执行器，把那句话放回输入框。后面已经接着说了就没有。 */
  onTake?: (harness?: string) => void;
}) {
  const name = harnessDisplayName(harness);
  const [, navigate] = useLocation();
  return (
    <Failed data-model-refused="" muted={!onTake} raw={sanitizeDisplayText(content.slice(REFUSED.length))}
      title={taken
        ? t`你的账号在 ${name} 里用不了选的模型。`
        : model
          ? t`你的账号在 ${name} 里用不了「${model}」这个模型，这一轮没有做。`
          : model === ""
            ? t`你的账号用不了 ${name} 的默认模型，这一轮没有做。`
            : t`你的账号在 ${name} 里用不了选的模型，这一轮没有做。`}
      next={onTake && t`那句话会放回输入框。也可以在输入框下面选别的模型。`}
      acts={onTake && (
        <>
          {model && <button type="button" className="btn sm primary" onClick={() => onTake()}>{t`换回默认模型`}</button>}
          {!model && others.map((h) => {
            const other = harnessDisplayName(h);
            return <button key={h} type="button" className="btn sm" onClick={() => onTake(h)}>{t`改用 ${other}`}</button>;
          })}
          {!model && <button type="button" className="btn sm ghost" onClick={() => navigate("/settings?section=executors")}>{t`到设置里改`}</button>}
        </>
      )} />
  );
}
