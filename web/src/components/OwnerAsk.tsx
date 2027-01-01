import { t } from "@lingui/core/macro";
import { useIsMutating, useMutation } from "@tanstack/react-query";
import { useEffect, useState, type ReactNode } from "react";
import { api, type ProgressSnapshot } from "@/api/client";
import { answered, HubError } from "@/api/webAccess";
import { Button, Jump } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { AreaField, PickField, TextField } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { useRefreshWork } from "@/components/MissionActions";
import { askedWhat, askTitle, postedTo } from "@/components/OwnerList";
import { Reading } from "@/components/Unread";
import { useTextDraft } from "@/lib/composer";
import { useInstruct } from "@/lib/instruct";
import { onceShown, type OwnerRows } from "@/lib/useOwnerRows";
import { useSince } from "@/lib/useSince";

type Asking = NonNullable<OwnerRows["asking"]> & { owner: OwnerRows; data: ProgressSnapshot };

/** 从一行里打开的对话框。放在清单外面，写到一半时那一行被挤下去、换了样子或者没了，写的都还在。 */
export function OwnerAsk({ owner, data }: { owner: OwnerRows; data: ProgressSnapshot }) {
  const { asking } = owner;
  if (!asking) return null;
  const Ask = asking.mode === "instruction" ? Instruct : asking.mode === "reply" ? Reply : Decide;
  return <Ask key={asking.at} {...asking} owner={owner} data={data} />;
}

/** 办好了：关上对话框，那一行还在就写在那一行上。 */
function done({ owner, item }: Asking, said: string, receipt: string) {
  owner.asked();
  const row = owner.rows.find((r) => r.item.mission_id === item.mission_id && r.item.group_ask?.id === item.group_ask?.id);
  if (row) owner.run(row, said, async () => receipt);
  else owner.setReceipt(receipt);
}

function Frame({ asking, action, children }: { asking: Asking; action: ReactNode; children: ReactNode }) {
  const { owner, item, mode, open } = asking;
  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        if (!v) owner.asked();
      }}
      title={askTitle(mode, item)}
      note={item.title}
      foot={<><Button size="md" onClick={owner.asked}>{t`返回`}</Button>{action}</>}
    >
      {children}
    </Dialog>
  );
}
const Small = ({ children }: { children: ReactNode }) => <Text size="xs" tone="soft" block className="leading-5">{children}</Text>;
const Issue = ({ error }: { error: Error | null }) => error && <Text size="xs" tone="bad" role="alert" block>{error.message}</Text>;

/** 自己写一句发到群里。写着的字关了再开还在。 */
function Reply(asking: Asking) {
  const ask = asking.item.group_ask!;
  const [words, setWords] = useTextDraft("ask:" + ask.id);
  const refresh = useRefreshWork();
  useEffect(() => {
    if (!words) setWords(ask.draft ?? "");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  const post = useMutation({
    mutationFn: () => api.answerAsk(ask.id, words),
    onSuccess: () => {
      setWords("");
      done(asking, t`已发到群里`, postedTo(ask));
    },
    onSettled: () => refresh(),
  });
  return (
    <Frame asking={asking} action={<Button size="md" variant="primary" loading={post.isPending} disabled={!words.trim()} onClick={() => post.mutate()}>{t`发到群里`}</Button>}>
      <Small>{askedWhat(ask)}</Small>
      <AreaField name={t`发到群里的话`} rows={5} value={words} readOnly={post.isPending} onChange={setWords} />
      <Small>{t`以机器人的名义发在他那句下面。你定的不再检查，只拦密钥和口令。`}</Small>
      <Issue error={post.error} />
    </Frame>
  );
}

/** 再等多久，或者取消等待。只对打开时的那一问。 */
function Decide(asking: Asking) {
  const { item, mode } = asking;
  const [count, setCount] = useState("2");
  const [unit, setUnit] = useState("3600");
  const refresh = useRefreshWork();
  const extend = mode === "extend";
  const decide = useMutation({
    mutationFn: () =>
      api.controlMission(item.mission_id!, extend ? "answer" : "cancel-wait", {
        generation: item.generation,
        ...(extend && { wait_seconds: Number(count) * Number(unit) }),
      }),
    onSuccess: ({ receipt }) => done(asking, extend ? t`已延长等待` : t`已交给原事项`, receipt),
    onSettled: () => refresh(),
  });
  return (
    <Frame
      asking={asking}
      action={
        <Button size="md" variant="primary" loading={decide.isPending} disabled={extend && !(Number.isSafeInteger(Number(count)) && Number(count) > 0)} onClick={() => decide.mutate()}>
          {extend ? t`确认延长` : t`确认取消等待`}
        </Button>
      }
    >
      {extend ? (
        <>
          <TextField name={t`时长`} type="number" min="1" value={count} onChange={setCount} />
          <PickField name={t`单位`} value={unit} onChange={setUnit} of={[{ value: "60", label: t`分钟` }, { value: "3600", label: t`小时` }, { value: "86400", label: t`天` }]} />
          <Small>{t`从现在开始计算。期间如果条件满足，会自动继续。`}</Small>
        </>
      ) : (
        <Text block>{t`取消后不会在条件满足时自动开始，已有工作和记录会保留。`}</Text>
      )}
      <Issue error={decide.error} />
    </Frame>
  );
}

/**
 * 说下一步，或者直接干预。话是对本人看着的那一版说的，那一版的编号也就是这句话的编号：没等到回音再按一次，
 * 还是同一句。写着的时候它变了，先写出变成了什么，看过了再按才交给新的一版。
 */
function Instruct(asking: Asking) {
  const { item, open, data } = asking;
  const { words, setWords, lost, say: tell, settle, forget } = useInstruct(item.mission_id!);
  const refresh = useRefreshWork();
  // 上次交出去没等到回音的，从交出去的那一版看起。
  const [from] = useState(lost[0]?.number ?? item.generation!);
  const [seen, setSeen] = useState(from);
  const [there, setThere] = useState("");

  const live = [...data.owner, ...data.doing, ...data.waiting].find((i) => i.mission_id === item.mission_id && i.generation);
  const asks = !!live && data.owner.includes(live);
  const say = useMutation({
    mutationKey: ["say", item.mission_id],
    mutationFn: () => tell(seen, () => api.controlMission(item.mission_id!, "answer", { generation: seen, instruction: words })),
    onSuccess: ({ receipt }) => done(asking, t`已交给原事项`, receipt),
    onSettled: () => refresh(),
  });
  // 关了又打开的，前一次交的可能还在路上。
  const sending = useIsMutating({ mutationKey: ["say", item.mission_id] }) > 0;

  // 自己这句正在交出去，交到了它就会变，那不算。
  const changed = open && !sending && live?.generation !== from;
  const thread = (live ?? item).thread_id;
  const { news, told, reply, fresh } = useSince({ ...(live ?? item), generation: live?.generation }, from, changed);
  const arrived = fresh && lost.find((it) => told.includes(it.text.trim()));
  useEffect(() => {
    if (!arrived) return;
    setThere(arrived.text.trim());
    settle(arrived);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [arrived]);
  const got = !!there || !!arrived;
  const version = fresh && asks && !arrived ? live.generation : undefined;
  useEffect(() => {
    if (!version || version === seen) return;
    return onceShown(() => {
      // 对话里没有，那一次就是没交到，再交是对新的一版说的。
      forget();
      setSeen(version);
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [version, seen]);

  const ready = asks && live.generation === seen;
  const refused = say.error instanceof HubError && say.error.status === 409;
  // 没等到回音的另外写，变了的上面已经写明。
  const problem = answered(say.error) && !(refused && changed) ? say.error : null;
  const wait = data.conditions?.find((w) => w.id === (live ?? item).wait_id);
  return (
    <Frame
      asking={asking}
      action={
        <Button
          size="md" variant="primary"
          className="aria-disabled:cursor-default aria-disabled:opacity-40"
          loading={sending}
          disabled={!words.trim()}
          aria-disabled={!ready || sending || undefined}
          onClick={() => ready && !sending && say.mutate()}
        >{t`交给原事项`}</Button>
      }
    >
      {there && <Text size="xs" role="status" block>{t`「${there}」刚才已经交到了，没有再说一遍。`}</Text>}
      {changed && (
        <Stack role="status" data-news className="gap-1.5 rounded-md bg-fill px-3 py-2.5 text-xs leading-5 text-muted-foreground [overflow-wrap:anywhere]">
          <Text size="xs" tone="warn" strong>
            {!live ? t`你写的时候这件事已经不在等你了。` : refused && !got ? t`这句没有交出去，这件事先有了变化。` : t`你写的时候这件事有了变化。`}
          </Text>
          {fresh || news.data ? (
            <>
              {told.filter((text) => text !== there).slice(-3).map((text, i) => <News key={i} what={t`后来又交代了`}>「{text}」</News>)}
              {reply && <News what={t`最新的回答`}>{reply}</News>}
              {live && live.detail !== item.detail && <News what={t`现在`}>{live.detail}</News>}
              {live && !told.length && !reply && live.detail === item.detail && <Text size="xs" tone="soft">{t`没有新的话，只是进度更新过。`}</Text>}
            </>
          ) : <Reading of={news} />}
          {!asks ? (fresh || !lost.length) && (
            <Flex wrap className="gap-y-0">
              {got
                ? live ? t`它会接着做。还有话就等它再问你，或者到对话里说。` : t`还有话就到对话里说。`
                : live ? t`它正在接着做，这句先交不出去。等它再问你，或者到对话里说。` : t`这句没有地方交了，想接着说就到对话里说。`}
              {thread && <Jump to={"/c/" + thread}>{t`打开对话`}</Jump>}
            </Flex>
          ) : fresh && !there && <Text size="xs" tone="soft">{t`看过以后再按一次，这句就交给现在这一版。`}</Text>}
        </Stack>
      )}
      <AreaField
        name={t`你希望怎么做`}
        rows={4}
        value={words}
        readOnly={sending}
        onChange={setWords}
        placeholder={t`例如，改用已发布的版本核对，先把差异告诉我。`}
      />
      {wait?.state === "waiting" && <Small>{t`将原样交给这个事项，替代未触发的等待。`}</Small>}
      {!sending && <Issue error={ready && lost.some((it) => it.text === words) ? new Error(t`没等到回音，还不知道交到没有。再按一次还是这一句，不会说两遍。`) : problem} />}
    </Frame>
  );
}

function News({ what, children }: { what: string; children: ReactNode }) {
  return (
    <Stack>
      <Text size="xs" tone="faint">{what}</Text>
      <Text size="xs" block className="line-clamp-3 whitespace-pre-wrap">{children}</Text>
    </Stack>
  );
}
