import { t } from "@lingui/core/macro";
import type { HostChoice } from "@/api/webAccess";
import { harnessDisplayName } from "@/components/models/modelUtils";
import type { Choice } from "@/lib/choice";
import { Button } from "@/components/kit/button";

/** A refused turn is still editable. Only a button labelled 发送 resubmits it. */
export function HostChoices({ conflict, cancel, pick, disabled }: {
  conflict: HostChoice;
  cancel: () => void;
  pick: (choice: Choice, browse: boolean) => void;
  disabled: boolean;
}) {
  const { current, harness, model, effort, hosts } = conflict;
  const program = harnessDisplayName(harness);
  return <section className="hm-note" data-host-choice role="alert">
    <b>{t`没送到：`}{conflict.reason}</b>
    <div>{hosts.length ? t`请选择 ${program} 的执行设备。换机会新开会话，带上摘要，不会复制本地文件。` : t`目前没有可用设备。等设备上线后再发，或更换执行器。`}</div>
    {hosts.map(({ node, dir }) => {
      const next = { node, harness, model, effort, confirmedHost: true };
      const label = node === current ? t`留在 ${node} 并发送` : t`交给 ${node} 并发送`;
      return <div key={node} className="host-option">
        {dir ? <>
          <Button size="xs" disabled={disabled} onClick={() => pick(next, false)}>{label}</Button>
          <span>{dir === "." ? t`未绑定目录` : dir}</span>
        </> : <>
          <Button size="xs" onClick={() => pick({ ...next, cwd: undefined, cwdNode: undefined }, true)}>{t`选 ${node} 的目录`}</Button>
          <Button size="xs" disabled={disabled} onClick={() => pick({ ...next, cwd: "", cwdNode: undefined, inCopy: false }, false)}>{t`不带项目去 ${node} 并发送`}</Button>
        </>}
      </div>;
    })}
    <Button size="xs" onClick={cancel}>{t`取消切换，保留草稿`}</Button>
  </section>;
}
