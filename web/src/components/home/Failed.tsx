import { t } from "@lingui/core/macro";
import { useState, type ReactNode } from "react";
import { Fold } from "@/components/look/Fold";
import { Icon, type IconName } from "@/components/look/Icon";

/** 没做完：为什么、接下来怎么办、能按哪几样。原话收着，点开才看。他说过怎么办了，就是灰的。 */
export function Failed({ title, next, raw, muted, icon = "x", acts, children, ...rest }: {
  title: string;
  next?: ReactNode;
  /** 执行器报的原话。 */
  raw?: string;
  muted?: boolean;
  icon?: IconName;
  acts?: ReactNode;
  children?: ReactNode;
  [data: `data-${string}`]: string | undefined;
}) {
  const [open, setOpen] = useState(false);
  return (
    <section className="companion-failure-card" data-tone={muted ? "muted" : undefined} aria-label={title} {...rest}>
      <div className="companion-failure-head">
        <span className="companion-failure-ic"><Icon name={icon} /></span>
        <div className="companion-failure-copy"><b>{title}</b>{next && <p>{next}</p>}{children}</div>
      </div>
      {raw && <Fold open={open} part="raw"><pre className="companion-failure-raw">{raw}</pre></Fold>}
      {(acts || raw) && (
        <div className="companion-failure-acts">
          {acts}
          {raw && <button type="button" className="btn sm ghost hm-more" aria-expanded={open} onClick={() => setOpen(!open)}><span>{open ? t`收起` : t`看原因`}</span></button>}
        </div>
      )}
    </section>
  );
}
