import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Copy } from "lucide-react";
import { useState } from "react";
import { api, type Consent, type NodeInfo } from "@/api/client";
import { handsIn } from "@/components/desktop/DesktopSetup";
import { Button, IconButton, Retry, Spinner } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Notice } from "@/components/kit/page";
import { Fold, Row, Rows, Tag } from "@/components/kit/parts";
import { toast } from "@/components/shell/Toast";

/** 派活和远程桌面都要用的，趁人在那台 Mac 旁边办好。control 只在想让 Agent 操作别的程序时才要。 */
const WANTED = new Set<Consent["name"]>(["files", "screen", "hands"]);
const wanting = (of: Consent[]) => of.filter((it) => WANTED.has(it.name) && it.state !== "given");

/** 现在允许了哪些，只看不问。watch 是人正在那边点，隔一会儿再看一次。 */
function useConsents(n: NodeInfo | undefined, watch = false) {
  return useQuery({ queryKey: ["consents", n?.ID], queryFn: () => api.consents(n!.ID), enabled: n?.Ways?.consents === "open", staleTime: watch ? 0 : 60_000, retry: false,
    refetchInterval: (q) => watch && q.state.data?.consents?.some((it) => it.state !== "given") ? 3000 : false });
}

function words(it: Consent, system?: string): { title: string; at: string; why: string } {
  const hands = handsIn(system);
  switch (it.name) {
    case "files": return { title: t`读写这台 Mac 上的文件`, at: t`完全磁盘访问权限`, why: t`派的活碰到桌面、文稿和别的程序的数据时，不会停在弹窗上等人点。给了以后，上面的 Agent 能读到你的所有文件，包括邮件和信息。` };
    case "screen": return { title: t`远程桌面：看画面`, at: t`录屏与系统录音`, why: t`这里只是先允许，不会替你打开远程桌面。` };
    case "hands": return { title: t`远程桌面：用鼠标和键盘`, at: hands, why: t`只给远程桌面用，派的活用不到。` };
    case "control": return { title: t`让 Agent 操作别的程序`, at: hands, why: t`派的活能替你在这台 Mac 上点按钮、打字。不给不影响别的功能。` };
  }
}

/** 一台 Mac 的系统授权：每项做什么用、推荐不推荐、给了没有，在哪里允许。 */
export function ConsentList({ of: n }: { of: NodeInfo }) {
  const qc = useQueryClient(), now = useConsents(n, true), system = now.data?.system, all = now.data?.consents ?? [];
  const ask = useMutation({ mutationFn: (name: Consent["name"]) => api.consents(n.ID, name), onSuccess: (got) => { qc.setQueryData(["consents", n.ID], got); void qc.invalidateQueries({ queryKey: ["nodes"] }); }, onError: (e) => toast(e.message, { bad: true }) });
  const programs = Array.from(new Set(all.filter((it) => it.state !== "given").map((it) => it.program)));
  const copy = (path: string) => navigator.clipboard.writeText(path).then(() => toast(t`复制好了`), () => toast(t`这个浏览器不让写剪贴板`, { bad: true }));
  if (now.error && !now.data) return <Flex className="justify-between"><Text tone="bad" role="alert">{now.error.message}</Text><Retry onClick={() => void now.refetch()} /></Flex>;
  if (!now.data) return <Flex role="status"><Spinner /><Text tone="soft">{t`正在看它允许了哪些`}</Text></Flex>;
  return (
    <Stack className="gap-3" data-consents={n.ID}>
      {programs.length ? <Text block tone="soft">{t`只能在 ${n.Name} 的屏幕上点，趁人在旁边一次办好。点「去允许」，那边会打开系统设置的对应一页，打开开关以后这里会自己变。`}</Text>
        : <Text block tone="soft">{t`都允许了，不用再到 ${n.Name} 旁边点。`}</Text>}
      {n.Service === "none" && <Notice>{t`它是在终端里前台跑的，系统会把文件和操作程序这两项算在那个终端上。先装成后台服务再来允许。`}</Notice>}
      <Rows label={t`系统授权`}>{all.map((it) => {
        const { title, at, why } = words(it, system), called = it.program.split("/").at(-1) ?? "", given = it.state === "given";
        return <Row key={it.name} hooks={{ "data-consent": it.name, "data-state": it.state }} title={title}
          note={<Stack className="gap-0.5"><Text size="xs" tone="soft">{why}</Text>{!given && <Text size="xs" tone="soft">{t`「${at}」里打开「${called}」`}</Text>}</Stack>}
          value={given ? <Tag tone="good">{t`已允许`}</Tag> : it.state === "unknown" ? <Tag tone="faint">{t`查不到`}</Tag> : WANTED.has(it.name) ? <Tag tone="warn">{t`推荐`}</Tag> : <Tag tone="faint">{t`按需`}</Tag>}
          control={[!given && <Button key="ask" aria-label={t`去允许：${title}`} loading={ask.isPending && ask.variables === it.name} onClick={() => ask.mutate(it.name)}>{t`去允许`}</Button>]} />;
      })}</Rows>
      {!!programs.length && <>
        <Fold name={t`清单里没有它？`}>
          <Stack className="gap-1 pt-1">
            <Text size="xs" tone="soft">{t`点系统清单下面的加号，选对应的文件：`}</Text>
            {programs.map((path) => <Flex key={path}><Text size="xs" mono className="wrap-anywhere">{path}</Text><IconButton size="xs" label={t`复制这个路径`} icon={<Copy />} onClick={() => copy(path)} /></Flex>)}
          </Stack>
        </Fold>
        <Text block size="xs" tone="soft">{t`公司的电脑先确认规定。不想给的可以空着，以后在设备页的「系统授权」里随时能补。`}</Text>
      </>}
    </Stack>
  );
}

/** 设备资料里的一行。不是 Mac 的没有这一行。 */
export function ConsentRow({ of: n }: { of: NodeInfo }) {
  const [open, setOpen] = useState(false), now = useConsents(n), all = now.data?.consents ?? [];
  if (n.Ways?.consents !== "open" || !(all.length || now.error)) return null;
  const lacks = wanting(all), given = all.filter((it) => it.state === "given").length;
  const note = now.error ? now.error.message : lacks.length ? t`推荐的还差：${lacks.map((it) => words(it, now.data?.system).title).join(t`、`)}` : given === all.length ? t`都允许了` : t`推荐的都允许了`;
  return (
    <>
      <Row hooks={{ "data-node-consents": "" }} title={t`系统授权`} note={note} control={[<Button key="see" aria-label={t`查看系统授权`} onClick={() => setOpen(true)}>{lacks.length ? t`去允许` : t`查看`}</Button>]} />
      <Dialog open={open} onOpenChange={setOpen} title={t`${n.Name} 的系统授权`} foot={<Button variant="primary" onClick={() => setOpen(false)}>{t`完成`}</Button>}>
        {open && <ConsentList of={n} />}
      </Dialog>
    </>
  );
}
