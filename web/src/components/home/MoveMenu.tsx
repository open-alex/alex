import { t } from "@lingui/core/macro";
import { useRef } from "react";
import type { RouteRecord } from "@/api/client";
import { useMove } from "@/components/chat/useMove";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { Head, Item, Line, Menu, Note } from "@/components/look/Menu";

/** 去向旁边的「换」：放错了，从这里挪到别的对话，人还留在首页。 */
export function MoveMenu({ route, threadId, name = t`换`, onMoved = () => {} }: { route: RouteRecord; threadId: string; name?: string; onMoved?: (to: string) => void }) {
  const button = useRef<HTMLButtonElement>(null);
  const { open, after, along, list, move, query, setQuery, others, take, start, close } = useMove(route, threadId, onMoved);
  const busy = move.isPending;
  return (
    <>
      <button ref={button} type="button" className="hm-mv" aria-haspopup="dialog" aria-expanded={open} title={t`改到别的对话`} onClick={open ? close : start}>{name}</button>
      <Menu open={open} onClose={close} anchor={button} role="dialog" title={t`这句话该去哪儿`} wide>
        <Note>{t`会在那边重新说一遍，因它在这里开始的事会停下。`}</Note>
        {after.length > 0 && (
          <div role="group" aria-label={t`后面说的，要一起挪走就勾上`}>
            <Head>{t`后面说的，要一起挪走就勾上`}</Head>
            {after.map((s) => <Item key={s.id} role="checkbox" on={along.includes(s.id)} disabled={busy} name={s.text} onPick={() => take(s.id)} />)}
            <Line />
          </div>
        )}
        <div className="input-wrap hm-seek">
          <Icon name="search" className="xs" />
          <input placeholder={t`按标题或说过的话找`} value={query} onChange={(e) => setQuery(e.target.value)} />
          {query && <button type="button" className="ibtn sm" aria-label={t`清除搜索`} onClick={() => setQuery("")}><Icon name="x" className="xs" /></button>}
        </div>
        {list.words && list.failed && <p role="alert" className="hm-note">{t`说过的话现在搜不了，只按标题找了`}</p>}
        <Item icon="plus" name={t`新开一条`} disabled={busy} onPick={() => move.mutate("")} />
        {others.map((th) => <Item key={th.ID} icon="chat" name={list.activities.get(th.ID)?.title} disabled={busy} onPick={() => move.mutate(th.ID)} />)}
        {list.words && list.more && <Item name={t`再找更早的`} disabled={list.busy} onPick={() => void list.next()} />}
        {list.words && !others.length && list.current && !list.failed && <Note>{t`没有匹配的对话`}</Note>}
        {(!list.current && !list.failed || busy) && <p className="hm-note"><Spin /></p>}
        {move.isError && <p role="alert" className="hm-note hm-bad">{move.error.message}</p>}
      </Menu>
    </>
  );
}
