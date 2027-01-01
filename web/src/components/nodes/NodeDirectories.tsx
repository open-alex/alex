import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api, type NodeInfo } from "@/api/client";
import { HubError } from "@/api/webAccess";
import { Button, Spinner } from "@/components/kit/button";
import { Dialog } from "@/components/kit/dialog";
import { Stack, Text } from "@/components/kit/layout";
import { Row, Rows } from "@/components/kit/parts";

/** 设备没放开任何目录，而本人可以放开。 */
const closed = (e: unknown) => e instanceof HubError && e.status === 422;

/** 网页能浏览、选择这台设备的哪些目录。 */
export function NodeDirectories({ node, close }: { node: NodeInfo; close: () => void }) {
  const online = node.Status === "online", [asking, ask] = useState(false);
  const now = useQuery({
    queryKey: ["openDirectories", node.ID],
    queryFn: ({ signal }) => api.browseProject(node.ID, "", "", false, 0, signal).catch((e) => {
      if (closed(e)) return { roots: [] as string[], may_open: true };
      throw e;
    }),
    enabled: online,
    retry: false,
  });
  const change = useMutation({
    mutationFn: (open: boolean) => api.openDirectories(node.ID, "", open).catch((e) => {
      // 收回以后一个目录都不剩，也是收回了。
      if (open || !closed(e)) throw e;
    }),
    onSuccess: () => {
      ask(false);
      return now.refetch();
    },
  });
  const roots = now.data?.roots ?? [], all = roots.includes("/"), may = online && now.data?.may_open, error = now.error || change.error;
  return (
    <Dialog open onOpenChange={(open) => { if (!open) close(); }} title={t`网页上可以选哪些目录`} note={t`${node.Name}。只管浏览和选择，对话能改哪里的文件仍由它自己的权限决定。`}
      foot={asking
        ? <><Button variant="ghost" disabled={change.isPending} onClick={() => ask(false)}>{t`先不放开`}</Button><Button variant="primary" loading={change.isPending} onClick={() => change.mutate(true)}>{t`确认放开`}</Button></>
        : <><Button variant="ghost" onClick={close}>{t`关闭`}</Button>{may && <Button loading={change.isPending} onClick={() => (all ? change.mutate(false) : ask(true))}>{all ? t`收回` : t`放开全部目录`}</Button>}</>}>
      <Stack className="gap-3">
        {!online ? <Text tone="soft">{t`设备离线，连上后再看`}</Text>
          : now.isLoading ? <Spinner label={t`正在读取…`} />
          : all ? <Text>{t`全部目录`}</Text>
          : roots.length ? <Rows label={t`可选目录`}>{roots.map((root) => <Row key={root} title={<Text mono className="wrap-anywhere">{root}</Text>} />)}</Rows>
          : !error && <Text tone="soft">{t`还没有放开目录`}</Text>}
        {asking && <Text block>{t`放开后，你可以在网页上浏览、选择 ${node.Name} 上的任何目录，随时能收回。`}</Text>}
        {error && <Text block role="alert" tone="bad">{error.message}</Text>}
      </Stack>
    </Dialog>
  );
}
