import { useRef, useState } from "react";
import type { Document } from "@neoread/core";
import { api, RequestError } from "@neoread/api";
import { Button } from "@neoread/ui/components/button";
import { Input } from "@neoread/ui/components/input";
import { Checkbox } from "@neoread/ui/components/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@neoread/ui/components/dialog";
import { RadioGroup, RadioGroupItem } from "@neoread/ui/components/radio-group";
import { FilePlus2, Unlink } from "lucide-react";
import { toast } from "sonner";
import { refreshLibrary } from "../store";
import { confirmLargePaper } from "../LargePaperDialog";
import { usePaperUI } from "./state";
import { toggleAttachments, useAttachments } from "./attachments";
import { t } from "../i18n";

export async function unlinkSupplement(parent: string, child: string) {
  try {
    await api.unlinkSupplement(parent, child);
    await refreshLibrary();
    toast.success(t("已解除关联，附录已恢复为独立文献"));
  } catch (error) {
    toast.error((error as Error).message);
  }
}

function label(doc: Document) {
  return (
    <span className="min-w-0 flex-1">
      <span className="block truncate text-sm" title={doc.title}>
        {doc.title}
      </span>
      <span className="block truncate text-xs text-muted-foreground">
        {doc.author && doc.author + " · "}
        {(doc.size / 1048576).toFixed(1)} MB · {doc.id.slice(0, 8)}
      </span>
    </span>
  );
}

export function SupplementDialog({
  initial,
  documents,
  onClose,
  openDocument,
}: {
  initial: Document[];
  documents: Document[];
  onClose: () => void;
  openDocument: (doc: Document) => void;
}) {
  const picker = useRef<HTMLInputElement>(null);
  const batch = initial.length > 1;
  const parents = new Set(documents.map((d) => d.supplementOf).filter(Boolean));
  const [parent, setParent] = useState(
    batch ? (initial.find((d) => parents.has(d.id))?.id ?? "") : initial[0].id,
  );
  const [checked, setChecked] = useState<string[]>([]);
  const [search, setSearch] = useState("");
  const [busy, setBusy] = useState(false);
  const existing = documents.filter((d) => d.supplementOf === parent);
  const ids = batch
    ? initial.filter((d) => d.id !== parent).map((d) => d.id)
    : checked;
  const candidates = documents.filter(
    (d) =>
      d.type === "pdf" &&
      d.library === "papers" &&
      !d.supplementOf &&
      d.id !== parent &&
      !parents.has(d.id) &&
      [d.title, d.author, d.id, d.metadata.doi]
        .join(" ")
        .toLocaleLowerCase()
        .includes(search.trim().toLocaleLowerCase()),
  );
  const save = async (file?: File) => {
    setBusy(true);
    let imported = false;
    try {
      let children = ids;
      if (file) {
        let d: Document;
        try {
          d = await api.import(file, "papers", false, "", true);
        } catch (error) {
          if (!(error instanceof RequestError) || error.code !== "large-paper")
            throw error;
          if ((await confirmLargePaper()) !== "papers") return;
          d = await api.import(file, "papers", true, "", true);
        }
        imported = true;
        children = [d.id];
      }
      await api.linkSupplements(parent, children);
      await refreshLibrary();
      usePaperUI.getState().stopPicking();
      useAttachments.setState({ selected: null });
      toggleAttachments(parent, true);
      usePaperUI.getState().select(parent);
      toast.success(t("已关联 {{count}} 份附录", { count: children.length }));
      onClose();
    } catch (error) {
      if (imported) await refreshLibrary().catch(() => {});
      const message =
        error instanceof RequestError && error.status === 409
          ? t("请检查文献是否已关联、移出论文库或在回收站中")
          : (error as Error).message;
      toast.error(
        imported
          ? t("PDF 已在库中，关联未完成：{{message}}", { message })
          : message,
      );
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent
        className="grid-cols-[minmax(0,1fr)] sm:max-w-lg"
        showCloseButton={!busy}
      >
        <DialogHeader>
          <DialogTitle>
            {batch ? t("选择主论文") : t("管理 PDF 附录")}
          </DialogTitle>
          <DialogDescription>
            {batch
              ? t(
                  "其余所选 PDF 将成为附录。每份 PDF 保留各自的译文、批注和对话。",
                )
              : t("附录可独立阅读、翻译和批注。普通附件仍用于预览或下载。")}
          </DialogDescription>
        </DialogHeader>
        {batch ? (
          <RadioGroup
            disabled={busy}
            value={parent}
            onValueChange={(value) => setParent(value as string)}
            aria-label={t("选择主论文")}
            className="max-h-[50vh] overflow-y-auto grid-cols-[minmax(0,1fr)]"
          >
            {initial.map((d) => (
              <label className="paper-merge-option" key={d.id}>
                <RadioGroupItem value={d.id} />
                {label(d)}
                {parents.has(d.id) && (
                  <span className="text-xs">{t("已有附录")}</span>
                )}
              </label>
            ))}
          </RadioGroup>
        ) : (
          <>
            <div className="flex items-center gap-2">
              {label(initial[0])}
              <Button
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => picker.current?.click()}
              >
                <FilePlus2 />
                {t("添加新 PDF")}
              </Button>
              <input
                ref={picker}
                hidden
                type="file"
                accept=".pdf,application/pdf"
                onChange={(event) => {
                  const file = event.target.files?.[0];
                  event.target.value = "";
                  if (file) void save(file);
                }}
              />
            </div>
            {existing.length > 0 && (
              <div className="max-h-[18vh] overflow-y-auto">
                {existing.map((d) => (
                  <div key={d.id} className="flex items-center gap-2">
                    <Button
                      variant="ghost"
                      size="sm"
                      className="min-w-0 flex-1 justify-start"
                      disabled={busy}
                      onClick={() => {
                        onClose();
                        openDocument(d);
                      }}
                    >
                      <span className="truncate">{d.title}</span>
                    </Button>
                    <Button
                      variant="ghost"
                      size="xs"
                      disabled={busy}
                      onClick={() => void unlinkSupplement(parent, d.id)}
                    >
                      <Unlink />
                      {t("解除关联")}
                    </Button>
                  </div>
                ))}
              </div>
            )}
            <Input
              placeholder={t("搜索已有论文 PDF")}
              aria-label={t("搜索已有论文 PDF")}
              value={search}
              onChange={(event) => setSearch(event.target.value)}
            />
            <div className="max-h-[32vh] overflow-y-auto">
              {candidates.slice(0, 200).map((d) => (
                <label key={d.id} className="paper-merge-option">
                  <Checkbox
                    disabled={busy}
                    checked={checked.includes(d.id)}
                    onCheckedChange={(on) =>
                      setChecked((old) =>
                        on ? [...old, d.id] : old.filter((id) => id !== d.id),
                      )
                    }
                  />
                  {label(d)}
                </label>
              ))}
              {candidates.length > 200 && (
                <p className="text-xs">
                  {t("仅显示前 200 项，请搜索缩小范围")}
                </p>
              )}
              {!candidates.length && (
                <p className="text-xs text-muted-foreground">
                  {t("没有可关联的 PDF")}
                </p>
              )}
            </div>
          </>
        )}
        {ids.some((id) => parents.has(id)) && (
          <p className="text-sm" role="alert">
            {t("已有附录的文献只能作为主论文")}
          </p>
        )}
        {ids.length > 31 && <p role="alert">{t("一次最多关联 31 份附录")}</p>}
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={onClose}>
            {t("取消")}
          </Button>
          <Button
            disabled={
              busy ||
              !parent ||
              !ids.length ||
              ids.length > 31 ||
              ids.some((id) => parents.has(id))
            }
            onClick={() => void save()}
          >
            {t("关联为附录")}{" "}
            {parent && ids.length > 0 ? `(${ids.length})` : ""}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
