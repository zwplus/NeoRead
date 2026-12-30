import { useState } from "react";
import { Button } from "@neoread/ui/components/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@neoread/ui/components/dialog";
import { combineNotes, type NoteChoice } from "./paper-note-state";
import { t } from "./i18n";

export function NoteComparison({
  latest,
  draft,
  busy,
  error,
  onChoose,
  onDismiss,
}: {
  latest: string;
  draft: string;
  busy: boolean;
  error: string;
  onChoose: (choice: NoteChoice) => void;
  onDismiss?: () => void;
}) {
  const [confirm, setConfirm] = useState(false);
  const tooLong =
    !onDismiss && [...combineNotes(latest, draft)].length > 100000;
  return (
    <Dialog
      open={onDismiss ? true : undefined}
      onOpenChange={(open) => {
        setConfirm(false);
        if (!open && !busy) onDismiss?.();
      }}
    >
      {!onDismiss && (
        <DialogTrigger render={<Button variant="outline" size="xs" />}>
          {t("对比冲突")}
        </DialogTrigger>
      )}
      <DialogContent className="max-h-[90dvh] overflow-auto sm:max-w-4xl">
        <DialogHeader>
          <DialogTitle>{t("笔记冲突")}</DialogTitle>
          <DialogDescription>
            {onDismiss
              ? t(
                  "保留最新会舍弃本机草稿，保留双份会将草稿追加到同一条批注末尾。",
                )
              : t(
                  "自动保存已暂停。保留最新会舍弃本机草稿，保留双份会将草稿追加到同一笔记末尾。",
                )}
          </DialogDescription>
        </DialogHeader>
        <div className="grid min-w-0 gap-3 sm:grid-cols-2">
          {[
            [t("最新保存"), latest],
            [t("本机草稿"), draft],
          ].map(([title, text]) => (
            <section key={title} className="min-w-0">
              <h3 className="mb-2 font-medium">{title}</h3>
              <pre
                tabIndex={0}
                aria-label={title}
                className="h-[24dvh] select-text overflow-auto rounded-md border bg-muted/40 p-3 font-mono text-xs whitespace-pre-wrap [overflow-wrap:anywhere] sm:h-[48dvh]"
              >
                {text || t("（空白笔记）")}
              </pre>
            </section>
          ))}
        </div>
        {tooLong && (
          <p role="alert">
            {t("合并后超过 100000 个字符，请先复制或精简草稿。")}
          </p>
        )}
        {error && (
          <p role="alert" className="text-destructive">
            {error}
          </p>
        )}
        {confirm && (
          <p role="alert">{t("确定用本机草稿覆盖最新保存的笔记？")}</p>
        )}
        <DialogFooter className="flex-wrap">
          {confirm ? (
            <>
              <Button
                variant="outline"
                disabled={busy}
                onClick={() => setConfirm(false)}
              >
                {t("取消")}
              </Button>
              <Button
                variant="destructive"
                disabled={busy}
                onClick={() => {
                  setConfirm(false);
                  onChoose("draft");
                }}
              >
                {t("确认覆盖")}
              </Button>
            </>
          ) : (
            <>
              <Button
                variant="outline"
                disabled={busy}
                onClick={() => onChoose("latest")}
              >
                {t("保留最新")}
              </Button>
              <Button
                variant="outline"
                disabled={busy}
                onClick={() => setConfirm(true)}
              >
                {t("使用本机草稿")}
              </Button>
              <Button
                disabled={busy || tooLong}
                onClick={() => onChoose("both")}
              >
                {t("保留双份")}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
