import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { api, type KnowledgeEntry } from "@/api/client";
import type { ProfileItem, ProfileModel, ProfileTool } from "@/api/profiles";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { CheckField, Find } from "@/components/kit/form";
import { Flex, Stack, Text, Title } from "@/components/kit/layout";
import { Row } from "@/components/kit/parts";
import { useAvailability } from "@/components/models/availability";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { join } from "./bots";
import { Trouble } from "./capability";

interface Choice<T> { key: string; label: string; note?: string; group?: string; value: T }
export const byId = (one: ProfileItem) => one.id;
export const byName = (one: ProfileItem) => one.name;
export const toolKey = (one: ProfileTool) => `${one.service}\n${one.tool}`;
export const toolName = (one: ProfileTool) => `${one.service} · ${one.tool}`;
export const modelKey = (one: ProfileModel) => `${one.harness}\n${one.model}`;
export const modelName = (one: ProfileModel) => `${harnessDisplayName(one.harness)} · ${one.model || t`默认模型`}`;

/** A corrected document has a new id. This is the one that counts now. */
export function current(entries: KnowledgeEntry[], id: string): string {
  const seen = new Set<string>();
  for (let one = entries.find((e) => e.id === id); one?.status === "superseded" && one.replaced_by && !seen.has(one.id);) {
    seen.add(one.id); id = one.replaced_by; one = entries.find((e) => e.id === id);
  }
  return id;
}

/** Everything a profile can use was put in on another page. Here it is only listed. */
export function useChoices() {
  const once = { retry: false } as const, services = useQuery({ queryKey: ["connectors"], queryFn: api.connectors, ...once }), skills = useQuery({ queryKey: ["managedSkills"], queryFn: api.managedSkills, ...once });
  const repos = useQuery({ queryKey: ["repositoryMap"], queryFn: api.repositoryMap, ...once }), docs = useQuery({ queryKey: ["knowledge"], queryFn: api.knowledge, ...once }), nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, ...once });
  const models = new Map<string, Choice<ProfileModel>>(), kinds: Record<string, string> = { memory: t`记忆`, archive: t`归档` };
  for (const h of useAvailability(nodes.data ?? []).nodes.flatMap((n) => n.Harnesses ?? [])) {
    const list = h.Capabilities?.catalog?.models ?? [];
    for (const m of list.length || h.defaultRemoved ? list : [{ id: "", label: t`默认模型` }]) {
      const value = { harness: h.Harness, model: m.id };
      models.set(modelKey(value), { key: modelKey(value), label: m.label || m.id, group: harnessDisplayName(h.Harness), value });
    }
  }
  return {
    entries: docs.data,
    tools: {
      error: services.error,
      choices: services.data && Object.entries(services.data.Items).flatMap(([service, s]) => (s.Tools ?? []).filter((x) => s.Allowed[x.Name]).map((x): Choice<ProfileTool> => {
        const value = { service, tool: x.Name, digest: x.Digest, changes: true };
        return { key: toolKey(value), label: x.Name, group: service, note: join([s.Paused ? t`这个服务暂停着` : "", s.Reads[x.Name] ? t`只读` : t`会改东西，群里不能用`].filter(Boolean)), value };
      })),
    },
    skills: { error: skills.error, choices: skills.data?.library.items.map((s): Choice<string> => ({ key: s.name, label: s.name, note: s.description, value: s.name })) },
    repos: { error: repos.error, choices: repos.data && (repos.data.Groups ?? []).map((g): Choice<ProfileItem> => ({ key: g.ID, label: g.Name, note: g.Remote, value: { id: g.ID, name: g.Name } })) },
    docs: { error: docs.error, choices: docs.data?.filter((d) => d.status === "active").map((d): Choice<ProfileItem> => ({ key: d.id, label: d.title, group: d.shared ? t`共享` : (kinds[d.kind] ?? t`文档`), value: { id: d.id, name: d.title, digest: d.digest } })) },
    devices: { error: nodes.error, choices: nodes.data?.map((n): Choice<ProfileItem> => ({ key: n.ID, label: n.Name, note: n.Status === "online" ? t`在线` : t`离线`, value: { id: n.ID, name: n.Name } })) },
    models: { error: nodes.error, choices: nodes.data && [...models.values()] },
  };
}

interface PicksProps<T> {
  name: string;
  hint?: string;
  /** To know before choosing */
  note?: string;
  picked: T[];
  /** undefined while it is not read yet */
  choices?: Choice<T>[];
  error?: Error | null;
  /** Where to put the first one in */
  nothing: ReactNode;
  keyOf: (one: T) => string;
  nameOf: (one: T) => string;
  /** More about one that was chosen, next to its name */
  word?: (one: T) => string;
  onChange: (next: T[]) => void;
  readOnly?: boolean;
  /** Beside one that is chosen */
  extra?: (one: T, set: (next: T) => void) => ReactNode;
  /** What was chosen is not what it was: why, and what makes it right again */
  stale?: (one: T, now?: T) => string;
  renew?: (one: T, now: T) => ReactNode;
}

/** One kind of thing it may use: what was chosen on the line, and all there is behind it. */
export function Picks<T>({ name, hint, note, picked, choices, error, nothing, keyOf, nameOf, word, onChange, readOnly, extra, stale, renew }: PicksProps<T>) {
  const [open, setOpen] = useState(false), [words, setWords] = useState(""), now = new Map(choices?.map((c) => [c.key, c.value])), chosen = new Map(picked.map((one) => [keyOf(one), one]));
  const wrong = !choices ? [] : picked.flatMap((one) => { const it = now.get(keyOf(one)), why = stale ? stale(one, it) : it === undefined ? t`已经不在了` : ""; return why ? [{ one, it, why }] : []; });
  const shown = (choices ?? []).filter((c) => [c.label, c.note, c.group].join(" ").toLowerCase().includes(words.trim().toLowerCase())), groups = [...new Set(shown.map((c) => c.group ?? ""))];
  const put = (one: T, next?: T) => onChange(next === undefined ? picked.filter((it) => it !== one) : picked.map((it) => it === one ? next : it));
  return (
    <>
      <Row hooks={{ "data-picks": name }} title={name} opens={t`选${name}`} onOpen={readOnly ? undefined : () => { setWords(""); setOpen(true); }} value={picked.length ? t`${picked.length} 个` : t`没有选`} note={
        <Stack className="gap-0.5 leading-5 [overflow-wrap:anywhere]">
          {!!picked.length && <Text size="xs" tone="soft" className="line-clamp-3">{join(picked.map((one) => nameOf(one) + (word?.(one) ?? "")))}</Text>}
          {wrong.map(({ one, why }) => <Text key={keyOf(one)} size="xs" tone="warn">{t`${nameOf(one)}：${why}`}</Text>)}
          {hint && <Text size="xs" tone="soft">{hint}</Text>}
        </Stack>} />
      <Dialog open={open} onOpenChange={setOpen} title={name} note={choices?.length ? note : undefined} foot={<Button variant="primary" onClick={() => setOpen(false)}>{t`选好了`}</Button>}>
        {wrong.map(({ one, it, why }) => <Flex key={keyOf(one)} wrap><Stack className="flex-1 basis-40"><Text>{nameOf(one)}</Text><Text size="xs" tone="warn">{why}</Text></Stack>{it !== undefined && renew?.(one, it)}<Button variant="ghost" aria-label={t`去掉 ${nameOf(one)}`} onClick={() => put(one)}>{t`去掉`}</Button></Flex>)}
        {error ? <Trouble of={error} /> : !choices ? <Text role="status" size="xs" tone="soft">{t`正在读取…`}</Text> : !choices.length ? <Text block tone="soft" className="leading-6">{nothing}</Text> : <>
          {choices.length > 7 && <Flex><Find grow hint={t`搜索`} value={words} onChange={setWords} /></Flex>}
          {!shown.length && <Text size="xs" tone="soft">{t`没有对得上的`}</Text>}
          {groups.map((group) => (
            <Stack key={group} className="gap-2.5">
              {group && <Title level={4} className="text-xs text-muted-foreground">{group}</Title>}
              {shown.filter((c) => (c.group ?? "") === group).map((c) => {
                const one = chosen.get(c.key);
                return <Flex key={c.key} wrap className="items-start justify-between"><Stack className="flex-1 basis-52"><CheckField name={c.label} note={c.note} checked={one !== undefined} onChange={(on) => on ? onChange([...picked, c.value]) : one !== undefined && put(one)} /></Stack>{one !== undefined && extra?.(one, (next) => put(one, next))}</Flex>;
              })}
            </Stack>
          ))}
        </>}
      </Dialog>
    </>
  );
}
