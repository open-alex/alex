import { t } from "@lingui/core/macro";
import { useRef, useState, type ComponentProps } from "react";
import { Button } from "@/components/affect/button-clean";

/** 选文件的按钮，旁边写选了哪个。浏览器自带的控件跟着浏览器的语言走，中文界面里会冒出 “Choose File”。 */
export function FileButton({
  label,
  children,
  onPick,
  ...input
}: { label: string; onPick: (files: File[]) => void } & Omit<ComponentProps<"input">, "type" | "onChange">) {
  const el = useRef<HTMLInputElement>(null);
  const [picked, setPicked] = useState("");
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-2 text-[13px]">
      <input
        {...input}
        ref={el}
        type="file"
        aria-label={label}
        className="hidden"
        onChange={(e) => {
          const files = Array.from(e.target.files ?? []);
          // 清掉才能再选同一个文件。
          e.target.value = "";
          if (!files.length) return;
          setPicked(files[0].webkitRelativePath.split("/")[0] || files[0].name);
          onPick(files);
        }}
      />
      <Button size="sm" variant="secondary" onClick={() => el.current?.click()}>
        {children ?? t`选择文件`}
      </Button>
      {picked && <span className="min-w-0 break-all text-[var(--ink-2)]">{picked}</span>}
    </div>
  );
}
