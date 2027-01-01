import { useQuery } from "@tanstack/react-query";
import { api, type ProgressItem } from "@/api/client";
import { extractDeltaBlock } from "@/components/chat/chatUtils";

/** 编号里带着 Alex 那边的时间，是 ULID 的前十位。拿它比，不受这台设备的钟影响。 */
const bornAt = (id: string) => [...id.split("_").at(-1)!.slice(0, 10)].reduce((ms, c) => ms * 32 + "0123456789ABCDEFGHJKMNPQRSTVWXYZ".indexOf(c), 0);

/** 这件事离开 from 那一版以后又有了什么。told 是交代它的话，不管是在哪儿交代的，按时间排。 */
export function useSince(item: ProgressItem, from: string, on: boolean) {
  const thread = item.thread_id;
  const news = useQuery({
    queryKey: ["thread", thread ?? item.mission_id, "since", from, item.generation],
    queryFn: ({ signal }) => Promise.all([api.missionDetail(item.mission_id!), thread ? api.threadDetail(thread, "", signal) : undefined]),
    enabled: on,
    placeholderData: (old) => old,
  });
  const [mission, chat] = news.data ?? [];
  const after = (at: string) => Date.parse(at) > bornAt(from);
  const messages = chat?.messages?.filter((m) => after(m.CreatedAt)) ?? [];
  // 设备不在线时，收下的话先排在事项里，对话里还没有。
  const since = [
    ...messages.filter((m) => m.SenderType === "user").map((m) => ({ at: m.CreatedAt, text: extractDeltaBlock(m.Content).clean })),
    ...(chat?.followups ?? []).filter((w) => w.status !== "apart"),
    ...(mission?.mailbox ?? []).filter((m) => !m.advance).map((m) => ({ at: m.enqueued_at, text: m.instruction })),
  ].filter((w) => after(w.at));
  const told = [...new Set(since.sort((a, b) => Date.parse(a.at) - Date.parse(b.at)).map((w) => w.text))];
  const reply = messages.filter((m) => m.SenderType === "assistant").at(-1)?.Content;
  return { news, told, reply, fresh: on && !!news.data && !news.isPlaceholderData };
}
