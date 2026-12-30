// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { api, NoteConflictError } from "@neoread/api";
import type { Annotation } from "@neoread/core";
import { useAnnotationNoteSave } from "./useAnnotationNoteSave";

it("rechecks the compared annotation after another writer and keeps its original ID", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  const root = createRoot(
    document.body.appendChild(document.createElement("div")),
  );
  const base = {
    id: "highlight",
    documentId: "doc",
    note: "original",
  } as Annotation;
  const conflict = (body: string) =>
    new NoteConflictError({ body, revision: body });
  const persist = vi
    .spyOn(api, "updateAnnotationNote")
    .mockRejectedValueOnce(conflict("other"))
    .mockRejectedValueOnce(conflict("newer"))
    .mockImplementation(async (_doc, _id, note) => ({ ...base, note }));
  let pending!: Promise<Annotation | undefined>;
  function Editor() {
    const editor = useAnnotationNoteSave("doc");
    return (
      <>
        {editor.dialog}
        <button
          onClick={() => {
            pending = editor.save(base, "draft");
          }}
        >
          Save
        </button>
      </>
    );
  }
  const click = (label: string) =>
    act(async () => {
      [...document.querySelectorAll("button")]
        .find((item) => item.textContent === label)!
        .click();
    });
  try {
    await act(async () => root.render(<Editor />));
    await click("Save");
    await click("保留双份");
    expect(persist).toHaveBeenLastCalledWith(
      "doc",
      "highlight",
      "other\n\n---\n\ndraft",
      "other",
    );
    expect(
      document.querySelector('pre[aria-label="最新保存"]')?.textContent,
    ).toBe("newer");
    await click("使用本机草稿");
    await click("确认覆盖");
    expect(persist).toHaveBeenLastCalledWith(
      "doc",
      "highlight",
      "draft",
      "newer",
    );
    await expect(pending).resolves.toEqual({ ...base, note: "draft" });
  } finally {
    await act(async () => root.unmount());
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});
