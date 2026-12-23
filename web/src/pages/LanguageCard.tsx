import { t } from "@lingui/core/macro";
import { useMutation } from "@tanstack/react-query";
import { Languages } from "lucide-react";
import { api } from "@/api/client";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { followLanguage, language, type Language } from "@/i18n";

/** 两种语言都写着自己的名字，看不懂当前语言也找得到。 */
export function LanguageCard() {
  const save = useMutation({
    mutationFn: async (next: Language) => {
      await api.updateConfig({ ...(await api.config()), language: next === "en" ? "en" : undefined });
      return next;
    },
    onSuccess: followLanguage,
  });
  return (
    <Card>
      <CardHeader
        icon={<Languages className="size-4" strokeWidth={1.75} />}
        title="语言 / Language"
        description={t`网页、提示和飞书卡片用这种语言。你和 Alex 说什么语言不受影响。`}
      />
      <CardContent className="flex flex-col gap-2">
        <SegmentedControl
          size="sm"
          aria-label="语言 / Language"
          value={save.variables ?? language}
          onChange={(v) => save.mutate(v as Language)}
          options={[
            { value: "zh", label: "中文" },
            { value: "en", label: "English" },
          ]}
        />
        {save.isError && <p role="alert" className="m-0 text-[12px] text-[var(--danger-fg)]">{save.error.message}</p>}
      </CardContent>
    </Card>
  );
}
