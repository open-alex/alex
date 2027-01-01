import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation } from "@tanstack/react-query";
import { Check, Copy } from "lucide-react";
import { useEffect, useState } from "react";
import type { FeishuRegisterPollResponse, FeishuRegisterStartResponse } from "@/api/client";
import { unreached } from "@/api/webAccess";
import { Away, Button, Spinner } from "@/components/kit/button";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Facts } from "@/components/kit/parts";

/** Names one person or one bot to Feishu. Enough of it to tell two apart. */
export const masked = (id = "") => id.length <= 12 ? id : `${id.slice(0, 8)}••••${id.slice(-4)}`;

/** A code the owner confirms with their own Feishu: it makes a new bot, or gives the one there is what it lacks (again). */
export function Scan({ again, begin: get, ask: look, onEnd }: { again?: boolean; begin: () => Promise<FeishuRegisterStartResponse>; ask: (session: string) => Promise<FeishuRegisterPollResponse>; onEnd: (done: FeishuRegisterPollResponse) => void }) {
  const [calls] = useState({ get, look, onEnd }), [code, setCode] = useState<FeishuRegisterStartResponse>(), [problem, setProblem] = useState(""), [now, setNow] = useState(() => Date.now()), [copied, setCopied] = useState(false);
  const begin = useMutation({ mutationFn: calls.get, onSuccess: (next) => { setProblem(""); setNow(Date.now()); setCode(next); }, onError: (e: Error) => setProblem(e.message) }), { mutate: start } = begin;
  useEffect(() => start(), [start]);
  useEffect(() => {
    if (!code) return;
    let closed = false, timer = 0;
    const end = (why: string) => { setCode(undefined); setProblem(why); }, over = () => Date.now() >= Date.parse(code.expires_at);
    const again = (wait: number) => { timer = window.setTimeout(() => void ask(wait), wait * 1000); };
    const ask = async (wait: number) => {
      // Being cut off for a moment is no answer. The code is good until its time is over.
      const res = await calls.look(code.session_id).catch((e: Error): FeishuRegisterPollResponse => unreached(e) ? { status: "pending" } : { status: "failed", error: e.message });
      if (closed) return;
      if (res.status === "completed") calls.onEnd(res);
      else if (res.status === "pending") again(res.interval_sec ?? wait);
      else end(res.status === "denied" ? t`你在飞书里取消了。` : res.status === "expired" ? t`二维码过期了。` : res.error ?? t`没有完成。`);
    };
    again(code.interval_sec);
    const clock = window.setInterval(() => { setNow(Date.now()); if (over()) end(t`二维码过期了。`); }, 1000);
    return () => { closed = true; clearTimeout(timer); clearInterval(clock); };
  }, [code, calls]);

  if (!code) return problem
    ? <Stack className="items-start gap-3"><Text role="alert">{problem}{" "}<Text tone="soft">{again ? t`没有改动。` : t`还没有建机器人，也没有存下什么。`}</Text></Text><Button loading={begin.isPending} onClick={() => start()}>{t`重新取二维码`}</Button></Stack>
    : <Flex className="min-h-44 justify-center" role="status"><Spinner /><Text tone="soft">{t`正在取二维码…`}</Text></Flex>;
  const left = Math.max(0, Math.floor((Date.parse(code.expires_at) - now) / 1000)), app = code.brand === "lark" ? "Lark" : t`飞书`;
  const copy = () => void navigator.clipboard?.writeText(code.create_url).then(() => { setCopied(true); window.setTimeout(() => setCopied(false), 1500); });
  return (
    <Flex className="items-start gap-5 max-md:flex-col max-md:items-center">
      {/* The Hub draws it from the address alone, so there is nothing of anyone else's in it. */}
      <Stack role="img" aria-label={again ? t`补权限的二维码` : t`建机器人的二维码`} className="size-44 shrink-0 rounded-lg bg-white p-1.5 [&>svg]:size-full" dangerouslySetInnerHTML={{ __html: code.qr_svg }} />
      <Stack className="flex-1 gap-3 self-stretch">
        <Text block className="leading-6">{again ? t`用你自己的飞书扫码确认。机器人不换，群也不用重拉，只补上缺的。` : <Trans>用你自己的{app}扫码，谁扫的机器人就认谁。名字和头像在打开的页面里改。</Trans>}</Text>
        <Flex wrap><Away href={code.create_url} variant="primary">{t`在${app}里打开`}</Away><Button variant="ghost" icon={copied ? <Check /> : <Copy />} onClick={copy}>{copied ? t`已复制链接` : t`复制链接`}</Button></Flex>
        <Facts of={[[t`确认码`, code.user_code], [t`还有效`, `${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}`]]} />
        <Flex role="status"><Spinner /><Text size="xs" tone="soft">{t`确认以后这里自动往下走`}</Text></Flex>
      </Stack>
    </Flex>
  );
}
