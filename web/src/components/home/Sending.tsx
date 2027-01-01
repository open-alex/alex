import { t } from "@lingui/core/macro";
import { atDomain } from "@/api/webAccess";
import { SaidBubble } from "@/components/home/Bubble";
import { From } from "@/components/home/SaidRow";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { held, isBehind, notSent } from "@/components/Unheard";
import { drop, isGoing, repicked, takeBack, type Sent } from "@/lib/composer";
import { Button } from "@/components/kit/button";

/** 就是在这一页说的。 */
const Here = () => <From from={{ entry: atDomain() ? "domain" : "web" }} />;
const filesOf = (it: Sent) => it.files.map(({ assetId = "", file }) => ({ id: assetId, name: file.name, content_type: file.type, size_bytes: file.size, url: "" }));

/** 刚送到、线上还没读到的一句，先照它进了对话的样子留着。 */
export const Landed = ({ it }: { it: Sent }) => (
  <div data-landed className="companion-vrow"><SaidBubble text={it.text} files={filesOf(it)} quote={it.picked?.quote}><div className="hm-go"><Here /></div></SaidBubble></div>
);

/** 说了、还没有着落的几句：正在交出去的、在等什么的、没送到的。 */
export function Sending({ lost, doing, again }: { lost: Sent[]; doing: string; /** 现在发不了的就不给。 */ again?: (it: Sent) => void }) {
  return lost.map((it, i) => {
    const going = isGoing(it);
    const waits = going ? held(it, isBehind(lost, i)) : undefined;
    const back = <Button variant="ghost" size="xs" onClick={() => takeBack(it)}>{t`放回输入框`}</Button>;
    const gone = <Button variant="ghost" size="xs" onClick={() => drop(it.number)}>{t`不管它了`}</Button>;
    return (
      <div key={it.number} className="companion-vrow" role="status" data-sending={going ? "" : undefined} data-unheard={going ? undefined : ""}>
        <SaidBubble text={it.text} files={filesOf(it)} quote={it.picked?.quote} pending={!going ? "rejected" : waits ? (it.at === "unheard" ? "unconfirmed" : "queued_offline") : undefined}>
          {going && !waits ? <div className="hm-go"><Here /><span className="hm-think"><Spin />{doing}</span></div> : (
            <div className="companion-outbox-recovery" data-state={going ? "queued" : "rejected"}>
              <span className="companion-outbox-recovery-copy">
                <Icon name={going ? "clock" : "x"} className="xs" />
                <span>{waits ?? notSent(it)}{!going && repicked(it) && <> {t`再发还照原来选的；要换执行器或权限，先点「放回输入框」`}</>}</span>
              </span>
              <span className="companion-outbox-recovery-acts">
                {!going && again && <Button size="xs" onClick={() => again(it)}>{t`再发一次`}</Button>}
                {it.at !== "unheard" && back}
                {(!going || it.at === "unheard") && gone}
              </span>
            </div>
          )}
        </SaidBubble>
      </div>
    );
  });
}
