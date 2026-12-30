import { t } from "./i18n";
import {
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { Check, ListPlus, Maximize2 } from "lucide-react";
import {
  neoreadLink,
  type Annotation,
  type Document,
  type TOCItem,
} from "@neoread/core";
import { Button } from "@neoread/ui/components/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@neoread/ui/components/dialog";
import { annotationDigest } from "./notes-export";
import { registerTabCloseGuard } from "./document-tab-guards";
import { getPaperNote } from "./paper-note-state";
import { NoteComparison } from "./NoteComparison";
import { NoteEditor } from "./NoteEditor";
import { appendNoteMarkdown } from "./note-images";
import { useDocumentNavigation } from "./navigation-state";
import { citationPlace, paperNoteCitations } from "./paper-note-citations";
import {
  citationHref,
  citationLabel,
} from "./note-editor/note-citation-format";

const statusLabels = () => ({
  loading: t("读取中…"),
  "load-error": t("读取失败"),
  dirty: t("待保存"),
  saving: t("保存中…"),
  saved: t("已保存"),
  conflict: t("笔记冲突"),
});

export function PaperNote({
  document: doc,
  annotations,
  annotationsLoaded = true,
  outline = [],
  active = true,
}: {
  document: Document;
  annotations: Annotation[];
  /** Until then, a cited annotation that is not listed is not deleted. */
  annotationsLoaded?: boolean;
  /** EPUB citations name the chapter from the outline. */
  outline?: TOCItem[];
  active?: boolean;
}) {
  const documentId = doc.id;
  const isBook = doc.library === "books";
  const expandLabel = isBook ? t("展开图书笔记") : t("展开论文笔记");
  const navigation = useDocumentNavigation(documentId).state;
  const citations = useMemo(
    () =>
      paperNoteCitations(
        doc,
        annotations,
        outline,
        navigation,
        annotationsLoaded,
      ),
    [doc, annotations, outline, navigation, annotationsLoaded],
  );
  const note = useMemo(() => getPaperNote(documentId), [documentId]);
  const { body, status, error, conflict } = useSyncExternalStore(
    note.subscribe,
    note.getSnapshot,
  );
  const [expanded, setExpanded] = useState(false);
  const expandButton = useRef<HTMLButtonElement>(null);
  const uploads = useRef(0);
  const unavailable = status === "loading" || status === "load-error";
  useEffect(() => {
    void note.load().catch(() => {});
  }, [note]);
  useEffect(() => {
    if (active) {
      const check = () => {
        if (!document.hidden) void note.checkForUpdates();
      };
      check();
      window.addEventListener("focus", check);
      document.addEventListener("visibilitychange", check);
      const timer = setInterval(check, 10000);
      return () => {
        clearInterval(timer);
        window.removeEventListener("focus", check);
        document.removeEventListener("visibilitychange", check);
      };
    }
    setExpanded(false);
    if (note.hasPending()) void note.flush().catch(() => {});
  }, [active, note]);
  useEffect(
    () =>
      registerTabCloseGuard(documentId, () =>
        note.getSnapshot().status === "saving"
          ? {
              blocked: true,
              message: isBook
                ? t("图书笔记正在保存，请保存完成后再关闭。")
                : t("论文笔记正在保存，请保存完成后再关闭。"),
            }
          : note.getSnapshot().conflict
            ? { blocked: true, message: t("请先处理笔记冲突") }
            : uploads.current
              ? {
                  message: isBook
                    ? t("图书笔记中的图片仍在上传，关闭后可能丢失。")
                    : t("论文笔记中的图片仍在上传，关闭后可能丢失。"),
                }
              : note.hasPending()
                ? {
                    message: isBook
                      ? t("图书笔记还有未保存的修改，关闭后可能丢失。")
                      : t("论文笔记还有未保存的修改，关闭后可能丢失。"),
                  }
                : null,
      ),
    [documentId, note, isBook],
  );
  const save = () => void note.flush().catch(() => {});
  // Expanding or collapsing swaps editors; an upload outlives the one it began in.
  const imageProps = {
    documentId,
    ariaLabel: isBook ? t("编辑图书笔记") : t("编辑论文笔记"),
    onUploadingChange: (uploading: boolean) => {
      uploads.current += uploading ? 1 : -1;
    },
    onOrphanedImage: (markdown: string) => {
      note.edit(appendNoteMarkdown(note.getSnapshot().body, markdown));
      save();
    },
  };
  const digest = unavailable
    ? ""
    : annotationDigest(
        annotations,
        body,
        (a) => neoreadLink({ id: documentId, annotation: a.id }),
        (a) => ({
          href: citationHref(documentId, a),
          label: citationLabel(doc, a, citationPlace(a, outline, navigation)),
        }),
      );
  const feedback = (
    <div className="paper-note-status" aria-live="polite">
      {conflict ? (
        <NoteComparison
          latest={conflict.body}
          draft={body}
          busy={status === "saving"}
          error={error}
          onChoose={(choice) =>
            void note.resolve(choice, conflict, body)?.catch(() => {})
          }
        />
      ) : error ? (
        <>
          <span role="alert">
            {t("{{status}}：{{error}}", {
              status: statusLabels()[status],
              error,
            })}
          </span>
          <Button
            variant="link"
            size="xs"
            onClick={() =>
              void (status === "load-error" ? note.load() : note.flush()).catch(
                () => {},
              )
            }
          >
            {t("重试")}
          </Button>
        </>
      ) : (
        statusLabels()[status]
      )}
    </div>
  );
  const excerpt = (
    <Button
      size="xs"
      variant="ghost"
      disabled={unavailable || !digest}
      title={digest ? undefined : t("所有批注都已摘录")}
      onClick={() => {
        note.edit(
          body.trimEnd() ? `${body.trimEnd()}\n\n${digest}\n` : `${digest}\n`,
        );
        save();
      }}
    >
      <ListPlus />
      {t("摘录批注")}
    </Button>
  );
  return (
    <Dialog
      open={expanded && active}
      onOpenChange={(value) => {
        setExpanded(value);
        if (!value) save();
      }}
    >
      <div className="paper-note">
        {active && !expanded && (
          <NoteEditor
            key={documentId}
            {...imageProps}
            body={body}
            disabled={unavailable}
            onChange={note.edit}
            onBlur={save}
            besideTabs={excerpt}
            citations={citations}
            actions={
              <>
                {feedback}
                <DialogTrigger
                  render={
                    <Button
                      ref={expandButton}
                      variant="ghost"
                      size="icon-xs"
                      aria-label={expandLabel}
                      title={t("展开编辑")}
                    />
                  }
                >
                  <Maximize2 />
                </DialogTrigger>
                <Button
                  size="icon-sm"
                  className="rounded-full"
                  aria-label={t("保存")}
                  title={t("保存")}
                  disabled={unavailable || !!conflict}
                  onClick={save}
                >
                  <Check className="size-3.5" />
                </Button>
              </>
            }
          />
        )}
      </div>
      <DialogContent className="paper-note-dialog" finalFocus={expandButton}>
        <DialogHeader>
          <DialogTitle>{isBook ? t("图书笔记") : t("论文笔记")}</DialogTitle>
        </DialogHeader>
        {expanded && active && (
          <NoteEditor
            key={documentId}
            {...imageProps}
            body={body}
            disabled={unavailable}
            onChange={note.edit}
            onBlur={save}
            besideTabs={excerpt}
            citations={citations}
            actions={
              <>
                {feedback}
                <Button
                  size="icon-sm"
                  className="rounded-full"
                  aria-label={t("保存并收起")}
                  title={t("保存并收起")}
                  disabled={unavailable || !!conflict}
                  onClick={() => {
                    save();
                    setExpanded(false);
                  }}
                >
                  <Check className="size-3.5" />
                </Button>
              </>
            }
          />
        )}
      </DialogContent>
    </Dialog>
  );
}
