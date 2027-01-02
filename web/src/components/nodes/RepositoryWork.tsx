import { t } from "@lingui/core/macro";
import { useMutation } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import type { RepositoryMapData, RepositoryRemoval } from "@/api/client";
import { Button, Spinner } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Mark, Row, Rows } from "@/components/kit/parts";
import { toast } from "@/components/shell/Toast";
import { removing, useBackground } from "./repositories";

const count = (map: RepositoryMapData, state: RepositoryRemoval["State"]) => map.Removals?.filter((r) => r.State === state).length ?? 0;

/** 看着它做完的，说一声结果。中途才打开这一页的也算。 */
export function useWorkDone(map: RepositoryMapData | undefined, done: () => void) {
  const was = useRef<RepositoryMapData>(undefined), after = useRef(done);
  after.current = done;
  useEffect(() => {
    const before = was.current;
    was.current = map;
    if (!before || !map) return;
    const scanned = before.Scanning && !map.Scanning, removed = before.Removals?.some(removing) && !map.Removals?.some(removing);
    if (!scanned && !removed) return;
    after.current();
    if (removed) {
      const gone = map.Removals?.filter((r) => r.State === "done") ?? [], n = gone.length, failed = count(map, "failed");
      if (failed) toast(n ? t`已删除 ${n} 个，${failed} 个没删成` : t`${failed} 个没删成`, { bad: true });
      else if (n === 1) toast([gone[0].Trash ? t`已移进废纸篓：${gone[0].Trash}` : t`已删除工作树`, gone[0].Kept && t`提交留在分支 ${gone[0].Kept}`].filter(Boolean).join(t`，`));
      else if (n) toast(t`已删除 ${n} 个目录`);
    } else if (map.ScanProblem) toast(t`没扫成：${map.ScanProblem}`, { bad: true });
    else toast(t`清单已更新，项目关联保持不变。`);
  }, [map]);
}

/** 清单最上面：后台在做什么、做到哪，还有没做成的。都没有就不占地方。 */
export function RepositoryWork({ map, name }: { map?: RepositoryMapData; name: (r: RepositoryRemoval) => string }) {
  const background = useBackground(), [open, setOpen] = useState(false), seen = useMutation({ mutationFn: background.seenFailed, onSuccess: () => setOpen(false) });
  if (!map) return null;
  const busy = map.Removals?.some(removing), failed = map.Removals?.filter((r) => r.State === "failed") ?? [], n = failed.length;
  const over = count(map, "done") + n, all = map.Removals?.length ?? 0;
  if (!map.Scanning && !map.ScanProblem && !busy && !n) return null;
  return (
    <Stack className="gap-1 px-2 pb-2" data-repository-work>
      {map.Scanning && <Text block role="status" size="xs" tone="soft">{t`正在扫描，完成后清单自动更新`}</Text>}
      {!map.Scanning && map.ScanProblem && <Text block role="alert" size="xs" tone="warn">{t`上次没扫成：${map.ScanProblem}`}</Text>}
      {busy && <Flex><Spinner /><Text role="status" size="xs" tone="soft">{map.Scanning ? t`扫描完接着删除 ${all - over} 个目录` : t`正在删除，做完 ${over} / ${all}`}</Text></Flex>}
      {n > 0 && <Flex className="k-head"><Button variant="ghost" onClick={() => setOpen(true)}><Mark tone="warn" />{t`${n} 个目录没删成`}</Button></Flex>}
      <Dialog open={open && n > 0} onOpenChange={setOpen} title={t`${n} 个目录没删成`} note={t`它们都还在原处。处理好原因以后，到仓库里再删一次。`}
        foot={<Button variant="primary" loading={seen.isPending} onClick={() => seen.mutate()}>{t`知道了`}</Button>}>
        <Rows label={t`没删成的目录`}>{failed.map((r) => <Row key={r.Node + r.Path} title={r.Path.split("/").pop()} note={<Stack className="gap-0.5"><Text block size="xs" tone="soft" className="wrap-anywhere">{name(r)} · {r.Path}</Text><Text block size="xs" tone="warn">{r.Why}</Text></Stack>} />)}</Rows>
        {seen.error && <Text block role="alert" tone="bad">{seen.error.message}</Text>}
      </Dialog>
    </Stack>
  );
}
