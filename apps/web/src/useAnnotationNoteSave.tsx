import { useEffect, useRef, useState } from "react";
import { api, NoteConflictError } from "@neoread/api";
import type { Annotation } from "@neoread/core";
import { NoteComparison } from "./NoteComparison";
import { combineNotes, type NoteChoice } from "./paper-note-state";
import { t } from "./i18n";

type Comparison = {
  latest: string;
  draft: string;
  error: string;
  choose: (choice?: NoteChoice) => void;
};

// The popover and the sidebar already keep their own drafts and disable
// editing during save. Hold that save open while the reader compares versions.
export function useAnnotationNoteSave(documentId: string) {
  const [comparison, setComparison] = useState<Comparison>();
  const waiting = useRef<Comparison | undefined>(undefined);
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      waiting.current?.choose();
    };
  }, [documentId]);

  async function save(
    annotation: Annotation,
    draft: string,
  ): Promise<Annotation | undefined> {
    let base = annotation.note;
    let body = draft;
    let keepLatest = false;
    let repeated = false;
    for (;;) {
      try {
        if (keepLatest) {
          const items = await api.annotations(documentId);
          const current = items.find((item) => item.id === annotation.id);
          if (!current) throw new Error(t("原文批注已删除"));
          if (current.note === base) return current;
          base = current.note;
        } else {
          return await api.updateAnnotationNote(
            documentId,
            annotation.id,
            body,
            base,
          );
        }
      } catch (error) {
        if (!(error instanceof NoteConflictError)) throw error;
        base = error.current.body;
      }
      if (!mounted.current) return;
      if (waiting.current) throw new Error(t("请先处理笔记冲突"));
      const choice = await new Promise<NoteChoice | undefined>((choose) => {
        const prompt = {
          latest: base,
          draft,
          choose,
          error: repeated ? t("笔记再次更改，请重新对比。") : "",
        };
        waiting.current = prompt;
        setComparison(prompt);
      });
      waiting.current = undefined;
      setComparison(undefined);
      if (!choice) return;
      repeated = true;
      keepLatest = choice === "latest";
      body = choice === "both" ? combineNotes(base, draft) : draft;
    }
  }
  const dialog = comparison && (
    <NoteComparison
      latest={comparison.latest}
      draft={comparison.draft}
      error={comparison.error}
      busy={false}
      onChoose={comparison.choose}
      onDismiss={() => comparison.choose()}
    />
  );
  return { save, dialog };
}
