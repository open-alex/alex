import { t } from "@lingui/core/macro";
import { BookOpen } from "lucide-react";
import { useLocation } from "wouter";
import { Go } from "@/components/kit/button";
import { Sec } from "@/components/kit/page";
import { Empty, Row } from "@/components/kit/parts";
import { Reading } from "@/components/Unread";
import { useProjectKnowledge } from "../knowledge/records";
import { Gist } from "../knowledge/Wishes";

/** 只列，改在知识库里改。 */
export function Know({ project }: { project: string }) {
  const { read, items } = useProjectKnowledge(project), [, navigate] = useLocation(), keep = `?project=${encodeURIComponent(project)}`;
  if (!read.data) return <Reading of={read} />;
  if (!items.length) return <Empty icon={<BookOpen />} title={t`还没有这个项目的知识`} note={t`在项目的对话里说过的约定、决策和做法，Alex 会提取出来，拿不准的先等你确认。`} action={<Go to="/knowledge" variant="secondary">{t`打开知识库`}</Go>} />;
  return (
    <Sec name={t`这个项目的知识`} note={t`在项目里开对话，说到相关的事时会带上`} acts={<Go to={`/knowledge${keep}&view=all`}>{t`在知识库里看`}</Go>}>
      {items.map((it) => <Row key={it.id} title={it.title} note={it.text === it.title ? undefined : <Gist>{it.text}</Gist>} value={it.kind} onOpen={() => navigate(`/knowledge/${it.id}${keep}`)} />)}
    </Sec>
  );
}
