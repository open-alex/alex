import { t } from "@lingui/core/macro";
import { Link } from "wouter";
import type { TimelineRow } from "@/api/client";
import { lookFrom } from "@/components/home/left";
import { Icon } from "@/components/look/Icon";
import { onlyPath, useOnly } from "./only";

/** 这一行说的事不止一条对话，写它叫什么，点一下只看这件。只有一条的什么都不写；正只看着这一件，也不用每行再写一遍。 */
export function TopicName({ of: { id, topic } }: { of: TimelineRow["thread"] }) {
  const only = useOnly();
  if (!topic || only) return null;
  return (
    <Link href={onlyPath(topic.id)} data-topic-name className="hm-to hm-topic" title={t`只看《${topic.title}》，一共 ${topic.n} 条对话`} onClick={(e) => lookFrom(topic.id, e.currentTarget)}>
      <Icon name="suites" className="xs" /><span className="ell">{topic.id === id ? t`${topic.n} 条` : topic.title}</span>
    </Link>
  );
}
