import { t } from "@lingui/core/macro";
import { SkinEditor } from "./SkinEditor";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { largest, setSize, setTheme, smallest, step, useSize, useTheme, type Lettering, type Theme } from "@/lib/appearance";

function Size({ kind, label }: { kind: Lettering; label: string }) {
  const percent = useSize(kind);
  return (
    <label className="grid grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1 text-[13px]">
      <span>{label}</span>
      <span className="tabular-nums text-[12px] text-[var(--ink-3)]" aria-hidden>{percent}%</span>
      <input
        type="range"
        className="alex-slider col-span-2"
        aria-label={label}
        aria-valuetext={percent + "%"}
        min={smallest}
        max={largest}
        step={step}
        value={percent}
        onChange={(e) => setSize(kind, Number(e.target.value))}
      />
    </label>
  );
}

export function AppearanceCard() {
  const theme = useTheme();
  const text = useSize("text"), code = useSize("code");
  return (
    <Card>
      <CardHeader title={t`外观`} description={t`只影响这个浏览器，手机和电脑可以不一样。`} />
      <CardContent className="flex flex-col gap-4">
        <SegmentedControl
          size="sm"
          aria-label={t`主题`}
          value={theme}
          onChange={(v) => setTheme(v as Theme)}
          options={[
            { value: "system", label: t`跟随系统` },
            { value: "light", label: t`浅色` },
            { value: "dark", label: t`深色` },
          ]}
        />
        <SkinEditor />
        <Size kind="text" label={t`对话正文`} />
        <Size kind="code" label={t`代码和命令输出`} />
        <section aria-label={t`示例`} className="flex min-w-0 flex-col gap-3 rounded-lg border border-[var(--hairline)] p-3">
          <div data-user-message className="flex justify-end">
            <div className="rounded-[16px] bg-[var(--fill-strong)] px-3.5 py-2.5 leading-[1.6]">{t`登录页改好了吗？`}</div>
          </div>
          <MarkdownMessage content={t`改好了，验证码能收到，输错五次会锁住。先看 \`登录\` 这一组检查的结果。` + "\n\n```bash\nmake regression\n```"} />
          <div className="alex-shell-card">
            <div className="alex-shell-body">{"$ make regression\n" + t`25 项通过，没有失败`}</div>
          </div>
        </section>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <Button
            size="sm"
            variant="secondary"
            disabled={text === 100 && code === 100}
            onClick={() => { setSize("text", 100); setSize("code", 100); }}
          >{t`恢复默认字号`}</Button>
          <p className="m-0 text-[12px] text-[var(--ink-3)]">{t`菜单和按钮的字用浏览器的缩放来调。`}</p>
        </div>
      </CardContent>
    </Card>
  );
}
