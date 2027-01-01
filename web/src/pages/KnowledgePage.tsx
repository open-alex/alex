import { t } from "@lingui/core/macro";
import { Plus } from "lucide-react";
import { useCallback, useState } from "react";
import { Button } from "@/components/kit/button";
import { Column, Page } from "@/components/kit/page";
import { isUnread, Reading, Unread } from "@/components/Unread";
import { Asking, Dialogs, type Ask } from "./knowledge/dialogs";
import { Bin, Library } from "./knowledge/Library";
import { useAt, useKnowledge } from "./knowledge/records";
import { Sources } from "./knowledge/Sources";
import { Wishes } from "./knowledge/Wishes";

const VIEWS = ["ask", "all", "bin", "from"];
/** 只放以后还用得上的。有要本人定的就先打开它，没有就打开全部。 */
export function KnowledgePage() {
  const data = useKnowledge(), at = useAt(), [ask, setAsk] = useState<Ask>();
  const ready = !!data.entries.data && !data.points.isLoading && !data.patrol.isLoading;
  // 定下来就不再变，免得处理完最后一件时整页跳走。
  const [usual, setUsual] = useState<string>();
  if (ready && !usual) setUsual(data.wishes.length ? "ask" : "all");
  const asked = at.q.get("view") ?? "", view = at.id ? asked === "bin" ? "bin" : "all" : VIEWS.includes(asked) ? asked : usual ?? "all";
  const write = <Button variant="ghost" icon={<Plus />} onClick={() => setAsk({ what: "add" })}>{t`记一条`}</Button>;
  const views = [{ id: "ask", name: t`待你确认`, n: data.wishes.length }, { id: "all", name: t`全部知识` }, { id: "bin", name: t`回收区`, n: data.gone.length }, { id: "from", name: t`来源与维护` }];
  const turn = (to: string) => at.go("", { view: to }), shut = useCallback(() => setAsk(undefined), []);
  if (!ready) return <Page name={t`知识库`}><Column>{isUnread(data.entries) ? <Unread of={data.entries} /> : <Reading of={data.entries} />}</Column></Page>;
  return (
    <Asking value={setAsk}>
      <Page pane name={t`知识库`} views={views} view={view} onView={turn} act={write}>
        {view === "ask" ? <Wishes data={data} /> : view === "bin" ? <Bin data={data} /> : view === "from" ? <Sources data={data} /> : <Library data={data} />}
      </Page>
      <Dialogs key={ask?.what} ask={ask} data={data} onClose={shut} />
    </Asking>
  );
}
