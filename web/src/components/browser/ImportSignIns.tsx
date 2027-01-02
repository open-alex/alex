import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { KeyRound, ShieldAlert } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { api, type BrowserBrought, type BrowserSite } from "@/api/client";
import { Button } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { CheckField, Find, PickField, SwitchField } from "@/components/kit/form";
import { Spinner } from "@/components/kit/button";

/** 把本人自己浏览器里的登录、浏览记录和书签，导入 Alex 的浏览器。数据只在本人的设备之间走，中间的总台看不到。 */
export function ImportSignIns({ at, here, open, onOpenChange, onDone }: { /** 导入到哪，见 api.openBrowser */ at: string; /** 它在哪台设备上 */ here?: string; open: boolean; onOpenChange: (open: boolean) => void; onDone: (got: BrowserBrought) => void }) {
  const nodesQ = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, enabled: open });
  const online = (nodesQ.data ?? []).filter((n) => n.Status === "online");
  const [device, setDevice] = useState("");
  const from = device || (online.find((n) => n.ID === here) ?? online[0])?.ID || "";

  const sourcesQ = useQuery({ queryKey: ["browser-sources", from], queryFn: () => api.browserSources(from), enabled: open && !!from, retry: false });
  const sources = sourcesQ.data ?? [];
  const [sourceId, setSourceId] = useState("");
  const source = sources.find((s) => s.id === sourceId) ?? sources.find((s) => !s.blocked) ?? sources[0];
  useEffect(() => void (source && source.id !== sourceId && setSourceId(source.id)), [source, sourceId]);

  const sitesQ = useQuery({ queryKey: ["browser-sites", from, source?.id], queryFn: () => api.browserSites(from, source!.id), enabled: open && !!source && !source.blocked, retry: false });
  const sites = sitesQ.data ?? [];

  const [chosen, setChosen] = useState<Record<string, boolean>>({});
  const [passwords, setPasswords] = useState(false);
  const [history, setHistory] = useState(false);
  const [marks, setMarks] = useState(false);
  const [find, setFind] = useState("");
  useEffect(() => { setChosen({}); setFind(""); }, [source?.id, from]);

  const pick = useMemo(() => sites.filter((s) => s.name.includes(find.trim())), [sites, find]);
  const want = sites.filter((s) => chosen[s.name]).map((s) => s.name);
  const canWord = sites.some((s) => s.password);

  const run = useMutation({
    mutationFn: () => api.importBrowser(at, from, { source: source!.id, sites: want, passwords: passwords && want.length > 0, history, marks }),
    onSuccess: (got) => { onDone(got); onOpenChange(false); },
  });

  const devices = online.map((n) => ({ value: n.ID, label: n.Name }));
  const blocked = source?.blocked;
  const failed = (sourcesQ.error ?? sitesQ.error ?? run.error) as Error | null;

  return (
    <Dialog open={open} onOpenChange={(o) => { if (!run.isPending) onOpenChange(o); }} size="md"
      title={t`从你自己的浏览器导入登录`}
      note={t`选中的站点的 Cookie 会装进 Alex 的浏览器，之后各对话都用得上。数据只在你的设备之间传，经过总台时它看不到内容。`}
      foot={<>
        <Button variant="ghost" onClick={() => onOpenChange(false)} disabled={run.isPending}>{t`取消`}</Button>
        <Button variant="primary" loading={run.isPending} disabled={want.length === 0 && !history && !marks} onClick={() => run.mutate()}>{t`导入`}</Button>
      </>}>
      {devices.length > 1 && <PickField name={t`从哪台设备`} of={devices} value={from} onChange={setDevice} />}
      {sources.length > 1 && (
        <PickField name={t`哪个浏览器`} value={source?.id} onChange={setSourceId}
          of={sources.map((s) => ({ value: s.id, label: s.profile ? `${s.browser} · ${s.profile}` : s.browser, note: s.blocked ? t`没授权` : undefined }))} />
      )}
      {(sourcesQ.isLoading || sitesQ.isLoading) && <p className="flex items-center gap-2 text-sm text-faint"><Spinner />{t`正在读这个浏览器`}</p>}
      {failed && <p role="alert" className="text-sm text-bad">{failed.message}</p>}
      {blocked && (
        <div className="flex flex-col gap-2 rounded-md bg-fill p-3 text-sm">
          <p className="flex items-center gap-2 font-medium"><ShieldAlert className="size-4 text-bad" />{t`系统没让 Alex 读这个浏览器`}</p>
          <p className="text-faint">{t`在那台 Mac 上打开「系统设置 → 隐私与安全性 → 完全磁盘访问权限」，打开 alex，再点重试。开着的时候，那台 Mac 上的 Agent 能读到你的所有文件。不想一直开着，导完可以关掉，已经导入的登录不受影响。`}</p>
          <Button size="sm" variant="secondary" loading={sourcesQ.isFetching} onClick={() => sourcesQ.refetch()}>{t`重试`}</Button>
        </div>
      )}
      {sourcesQ.isSuccess && !source && <p className="text-sm text-faint">{t`这台设备上没有用过 Chrome 这类浏览器，Safari 的导不了。`}</p>}
      {sitesQ.isSuccess && !sites.length && <p className="text-sm text-faint">{t`这个浏览器里没有登录过的站点。`}</p>}
      {sites.length > 0 && (
        <>
          <div className="flex items-center justify-between gap-2">
            <Find hint={t`找站点`} value={find} onChange={setFind} grow />
            <div className="flex shrink-0 gap-2 text-xs">
              <button type="button" className="text-link" onClick={() => setChosen(Object.fromEntries(sites.map((s) => [s.name, true])))}>{t`全选`}</button>
              <button type="button" className="text-link" onClick={() => setChosen({})}>{t`全不选`}</button>
            </div>
          </div>
          <div className="-mx-1 flex max-h-64 flex-col overflow-y-auto">
            {pick.map((s) => <Site key={s.name} site={s} on={!!chosen[s.name]} onChange={(v) => setChosen((was) => ({ ...was, [s.name]: v }))} />)}
            {pick.length === 0 && <p className="px-1 py-2 text-sm text-faint">{t`没有这个站点`}</p>}
          </div>
          {canWord && <SwitchField name={t`连同这些站点保存的密码`} checked={passwords} onChange={setPasswords}
            note={t`新版 Chrome 存的密码取不出来，取不出来时会说明，登录照常导入。`} />}
        </>
      )}
      {sitesQ.isSuccess && (
        <>
          <SwitchField name={t`浏览记录`} checked={history} onChange={setHistory} note={t`最近 90 天的，写网址时给你提示。`} />
          <SwitchField name={t`书签`} checked={marks} onChange={setMarks} note={t`点网址栏时列出来，写网址时也能找到。`} />
        </>
      )}
    </Dialog>
  );
}

function Site({ site, on, onChange }: { site: BrowserSite; on: boolean; onChange: (on: boolean) => void }) {
  return (
    <div className="rounded px-1 hover:bg-fill">
      <CheckField name={<span className="flex items-center gap-1.5">{site.name}{site.password && <KeyRound className="size-3 text-faint" aria-label={t`有密码`} />}</span>} checked={on} onChange={onChange} />
    </div>
  );
}
