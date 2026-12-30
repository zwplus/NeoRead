import { t } from "./i18n";
import { useEffect, useId, useState } from "react";
import { Button } from "@neoread/ui/components/button";
import { Textarea } from "@neoread/ui/components/textarea";

export function PromptSettings({
  kind,
  defaultValue = "",
  value,
  disabled,
  onSave,
}: {
  kind: "chat" | "translation";
  defaultValue?: string;
  value: string;
  disabled: boolean;
  onSave: (value: string) => Promise<boolean>;
}) {
  const id = useId();
  const chat = kind === "chat";
  const [draft, setDraft] = useState(value);
  useEffect(() => setDraft(value), [value]);
  return (
    <section>
      <div className="mb-3 flex items-center justify-between gap-3">
        <h3 id={`${id}-title`} className="min-w-0 text-sm font-medium">
          {chat ? t("全局系统提示词") : t("翻译提示词")}
        </h3>
        <div className="flex shrink-0 gap-2">
          <Button
            variant="ghost"
            size="sm"
            disabled={disabled || (value === defaultValue && draft === value)}
            onClick={async () => {
              if (value === defaultValue || (await onSave("")))
                setDraft(defaultValue);
            }}
          >
            {t("恢复默认")}
          </Button>
          <Button
            variant="outline"
            size="sm"
            disabled={
              disabled || draft.trim() === value || (chat && !draft.trim())
            }
            onClick={() => void onSave(draft.trim())}
          >
            {t("保存提示词")}
          </Button>
        </div>
      </div>
      {chat && (
        <p id={id + "-hint"} className="mb-2 text-sm text-muted-foreground">
          {t(
            "适用于工作台和阅读器的所有对话，保存后从下一轮生效。自定义内容替换默认偏好，保留内置规则，不影响翻译。",
          )}
        </p>
      )}
      <Textarea
        aria-describedby={chat ? id + "-hint" : undefined}
        aria-labelledby={`${id}-title`}
        value={draft}
        onChange={(event) => setDraft(event.target.value)}
        disabled={disabled}
        maxLength={6000}
        rows={chat ? 6 : 4}
        placeholder={
          chat ? undefined : t("例如：用自然流畅的中文翻译，保留关键英文术语。")
        }
      />
    </section>
  );
}
