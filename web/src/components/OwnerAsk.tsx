import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { MoveUpRight } from "lucide-react";
import { useEffect, useState, type ReactNode } from "react";
import { Link } from "wouter";
import { api, type ProgressItem, type ProgressSnapshot } from "@/api/client";
import { answered, HubError } from "@/api/webAccess";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";
import { Select } from "@/components/affect/select-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { extractDeltaBlock } from "@/components/chat/chatUtils";
import { Issue, small, stack, useRefreshWork } from "@/components/MissionActions";
import { askTitle, linkClass, ownerPhase } from "@/components/OwnerList";
import { Reading } from "@/components/Unread";
import { forget, sendDraft, settle, useTextDraft, useUnheard } from "@/lib/composer";
import { onceShown, type OwnerRows } from "@/lib/useOwnerRows";

type Asking = NonNullable<OwnerRows["asking"]> & { owner: OwnerRows; data: ProgressSnapshot };

/** 从一行里打开的对话框。放在清单外面，写到一半时那一行被挤下去、换了样子或者没了，写的都还在。 */
export function OwnerAsk({ owner, data }: { owner: OwnerRows; data: ProgressSnapshot }) {
  const { asking } = owner;
  if (!asking) return null;
  const Ask = asking.mode === "instruction" ? Instruct : Decide;
  return <Ask key={asking.at} {...asking} owner={owner} data={data} />;
}

/** 办好了：关上对话框，那一行还在就写在那一行上。 */
function done({ owner, item }: Asking, said: string, receipt: string) {
  owner.asked();
  const row = owner.rows.find((r) => r.item.mission_id === item.mission_id);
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
      description={item.title}
      footer={
        <div className="flex gap-2">
          <Button variant="secondary" onClick={owner.asked}>{t`返回`}</Button>
          {action}
        </div>
      }
    >
      <div className={stack}>{children}</div>
    </Dialog>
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
        <Button loading={decide.isPending} disabled={extend && !(Number.isSafeInteger(Number(count)) && Number(count) > 0)} onClick={() => decide.mutate()}>
          {extend ? t`确认延长` : t`确认取消等待`}
        </Button>
      }
    >
      {extend ? (
        <>
          <div className="grid grid-cols-2 gap-3">
            <TextField label={t`时长`} type="number" min="1" value={count} onChange={(e) => setCount(e.target.value)} />
            <Select
              label={t`单位`}
              options={[
                { value: "60", label: t`分钟` },
                { value: "3600", label: t`小时` },
                { value: "86400", label: t`天` },
              ]}
              value={unit}
              onChange={setUnit}
            />
          </div>
          <p className={small}>{t`从现在开始计算。期间如果条件满足，会自动继续。`}</p>
        </>
      ) : (
        <p>{t`取消后不会在条件满足时自动开始，已有工作和记录会保留。`}</p>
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
  const draft = "mission:" + item.mission_id;
  const [words, setWords] = useTextDraft(draft);
  const lost = useUnheard(draft);
  const refresh = useRefreshWork();
  // 上次交出去没等到回音的，从交出去的那一版看起。
  const [from] = useState(lost.all[0]?.number ?? item.generation!);
  const [seen, setSeen] = useState(from);
  const [there, setThere] = useState("");

  const live = [...data.owner, ...data.doing, ...data.waiting].find((i) => i.mission_id === item.mission_id && i.generation);
  const asks = !!live && data.owner.includes(live);
  const say = useMutation({
    mutationKey: ["say", item.mission_id],
    mutationFn: () => sendDraft(draft, [], (generation) => api.controlMission(item.mission_id!, "answer", { generation, instruction: words }), words, seen),
    onSuccess: ({ receipt }) => {
      setWords("");
      done(asking, t`已交给原事项`, receipt);
    },
    onSettled: () => refresh(),
  });

  // 自己这句正在交出去，交到了它就会变，那不算。
  const changed = open && !say.isPending && live?.generation !== from;
  const thread = (live ?? item).thread_id;
  const news = useQuery({
    queryKey: ["thread", thread, "since", from, live?.generation],
    queryFn: ({ signal }) => Promise.all([api.missionDetail(item.mission_id!), thread ? api.threadDetail(thread, "", signal) : undefined]),
    enabled: changed,
    placeholderData: (old) => old,
  });
  const fresh = changed && !!news.data && !news.isPlaceholderData;
  const [mission, chat] = news.data ?? [];
  const after = (at: string) => Date.parse(at) > bornAt(from);
  const messages = chat?.messages?.filter((m) => after(m.CreatedAt)) ?? [];
  // 设备不在线时，收下的话先排在事项里，对话里还没有。
  const since = [
    ...messages.filter((m) => m.SenderType === "user").map((m) => ({ at: m.CreatedAt, text: extractDeltaBlock(m.Content).clean })),
    ...(chat?.followups ?? []),
    ...(mission?.mailbox ?? []).filter((m) => !m.advance).map((m) => ({ at: m.enqueued_at, text: m.instruction })),
  ].filter((w) => after(w.at));
  const told = [...new Set(since.sort((a, b) => Date.parse(a.at) - Date.parse(b.at)).map((w) => w.text))];
  const reply = messages.filter((m) => m.SenderType === "assistant").at(-1)?.Content;

  const arrived = fresh && lost.all.find((it) => told.includes(it.text.trim()));
  useEffect(() => {
    if (!arrived) return;
    setThere(arrived.text.trim());
    settle(draft, arrived);
  }, [draft, arrived]);
  const got = !!there || !!arrived;
  const version = fresh && asks && !arrived ? live.generation : undefined;
  useEffect(() => {
    if (!version || version === seen) return;
    return onceShown(() => {
      // 对话里没有，那一次就是没交到，再交是对新的一版说的。
      forget(draft);
      setSeen(version);
    });
  }, [draft, version, seen]);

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
          className="aria-disabled:cursor-default aria-disabled:opacity-40"
          loading={say.isPending}
          disabled={!words.trim()}
          aria-disabled={!ready || say.isPending || undefined}
          onClick={() => ready && say.mutate()}
        >{t`交给原事项`}</Button>
      }
    >
      {there && <p role="status" className="text-[12.5px] text-[var(--ink)]">{t`「${there}」刚才已经交到了，没有再说一遍。`}</p>}
      {changed && (
        <div role="status" data-news className="alex-fade-in flex min-w-0 flex-col gap-1.5 rounded-lg border border-[var(--hairline)] px-3 py-2.5 text-[12.5px] text-[var(--ink-2)] [overflow-wrap:anywhere]">
          <p className="font-medium text-[var(--attention-fg)]">
            {!live ? t`你写的时候这件事已经不在等你了。` : refused && !got ? t`这句没有交出去，这件事先有了变化。` : t`你写的时候这件事有了变化。`}
          </p>
          {fresh || news.data ? (
            <>
              {told.filter((text) => text !== there).slice(-3).map((text, i) => <News key={i} what={t`后来又交代了`}>「{text}」</News>)}
              {reply && <News what={t`最新的回答`}>{reply}</News>}
              {live && live.detail !== item.detail && <News what={t`现在`}>{live.detail}</News>}
              {live && !told.length && !reply && live.detail === item.detail && <p>{t`没有新的话，只是进度更新过。`}</p>}
            </>
          ) : <Reading of={news} />}
          {!asks ? (fresh || !lost.all.length) && (
            <p className="flex flex-wrap items-center gap-x-2">
              {got
                ? live ? t`它会接着做。还有话就等它再问你，或者到对话里说。` : t`还有话就到对话里说。`
                : live ? t`它正在接着做，这句先交不出去。等它再问你，或者到对话里说。` : t`这句没有地方交了，想接着说就到对话里说。`}
              {thread && <Link href={"/c/" + thread} className={linkClass}>{t`打开对话`}<MoveUpRight size={12} /></Link>}
            </p>
          ) : fresh && !there && <p>{t`看过以后再按一次，这句就交给现在这一版。`}</p>}
        </div>
      )}
      <TextArea
        label={t`你希望怎么做`}
        value={words}
        onChange={(e) => setWords(e.target.value)}
        placeholder={t`例如，改用已发布的版本核对，先把差异告诉我。`}
      />
      {wait?.state === "waiting" && <p className={small}>{t`将原样交给这个事项，替代未触发的等待。`}</p>}
      {!say.isPending && <Issue error={ready && lost.here ? new Error(t`没等到回音，还不知道交到没有。再按一次还是这一句，不会说两遍。`) : problem} />}
    </Frame>
  );
}

function News({ what, children }: { what: string; children: ReactNode }) {
  return (
    <div>
      <span className="text-[var(--ink-3)]">{what}</span>
      <div className="line-clamp-3 whitespace-pre-wrap text-[var(--ink)]">{children}</div>
    </div>
  );
}

/** 编号里带着 Alex 那边的时间，是 ULID 的前十位。拿它比，不受这台设备的钟影响。 */
const bornAt = (id: string) => [...id.split("_").at(-1)!.slice(0, 10)].reduce((ms, c) => ms * 32 + "0123456789ABCDEFGHJKMNPQRSTVWXYZ".indexOf(c), 0);
