import { t } from "@lingui/core/macro";
import { AlertCircle } from "lucide-react";
import { useLocation } from "wouter";
import { Button } from "@/components/affect/button-clean";
import { Card } from "@/components/affect/card-clean";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { sanitizeDisplayText } from "./chatUtils";

const REFUSED = "[error: model_unavailable]";

export const isModelRefused = (content: string) => content.startsWith(REFUSED);

/** 账号用不了选的模型。执行器没坏，换个模型就能接着做。用不了的就是默认模型时，换回默认没有用，只能换执行器或改默认。 */
export function ModelRefused({ harness, model, content, others, onTake }: {
  harness: string;
  /** 空是默认模型；不知道当时用的是哪个就不给。 */
  model?: string;
  content: string;
  /** 现在能接手的别的执行器。 */
  others: string[];
  /** 换回默认模型，或者换成这个执行器，把那句话放回输入框。后面已经接着说了就没有。 */
  onTake?: (harness?: string) => void;
}) {
  const name = harnessDisplayName(harness);
  const [, navigate] = useLocation();
  return (
    <Card className="p-3" data-model-refused>
      <div className="flex items-start gap-2.5">
        <AlertCircle className="mt-0.5 size-4 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
        <div className="flex min-w-0 flex-1 flex-col items-start gap-2 text-[12.5px] text-[var(--ink-2)]">
          <div className="text-[13px] [overflow-wrap:anywhere]">
            {model
              ? t`你的账号在 ${name} 里用不了「${model}」这个模型，这一轮没有做。`
              : model === ""
                ? t`你的账号用不了 ${name} 的默认模型，这一轮没有做。`
                : t`你的账号在 ${name} 里用不了选的模型，这一轮没有做。`}
          </div>
          {onTake && (
            <div className="flex flex-wrap items-center gap-2">
              {model && <Button size="sm" variant="secondary" onClick={() => onTake()}>{t`换回默认模型`}</Button>}
              {!model && others.map((h) => {
                const other = harnessDisplayName(h);
                return <Button key={h} size="sm" variant="secondary" onClick={() => onTake(h)}>{t`改用 ${other}`}</Button>;
              })}
              {!model && <Button size="sm" variant="ghost" onClick={() => navigate("/models")}>{t`到模型页改`}</Button>}
              <span className="text-[12px] text-[var(--ink-3)]">{t`那句话会放回输入框。也可以在输入框下面选别的模型。`}</span>
            </div>
          )}
          <details className="max-w-full text-[12px] text-[var(--ink-3)]">
            <summary className="cursor-pointer select-none hover:text-[var(--ink-2)]">{t`原始报错`}</summary>
            <div className="mt-1 [overflow-wrap:anywhere]">{sanitizeDisplayText(content.slice(REFUSED.length))}</div>
          </details>
        </div>
      </div>
    </Card>
  );
}
