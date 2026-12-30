// @vitest-environment jsdom
import { act, StrictMode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { api, NoteConflictError } from "@neoread/api";
import { tabCloseWarning } from "./document-tab-guards";
import type { Annotation } from "@neoread/core";
import { EditorView } from "@codemirror/view";
import { PaperNote } from "./PaperNote";
import { paper } from "./papers/fixtures";
import { insertIntoPaperNote } from "./paper-note-insert";
import { openNoteLink } from "./note-editor/note-links";
import {
  getPaperNote,
  flushPaperNote,
  flushPaperNotes,
} from "./paper-note-state";
vi.mock("@neoread/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@neoread/api")>()),
  api: {
    documentNote: vi.fn(async () => ({
      body: "original",
      revision: "rev",
      updatedAt: "",
    })),
    saveDocumentNote: vi.fn(async (_id: string, body: string) => ({
      body,
      revision: "rev",
      updatedAt: "",
    })),
  },
}));
vi.mock("sonner", () => ({ toast: { error: vi.fn() } }));
vi.mock("./note-editor/note-links", () => ({ openNoteLink: vi.fn() }));
let root: Root,
  host: HTMLDivElement,
  id = 0;
const button = (text: string) =>
  [...document.querySelectorAll<HTMLButtonElement>("button")].find(
    (node) => node.textContent?.trim() === text || node.ariaLabel === text,
  )!;
/** The disabled plain field shown while the note cannot be edited. */
const field = () =>
  host.querySelector<HTMLTextAreaElement>(
    'textarea[aria-label="编辑论文笔记"]',
  );
const richField = () =>
  document.querySelector<HTMLDivElement>(
    '.paper-note-rich .cm-content[aria-label="编辑论文笔记"]',
  );
const view = () => EditorView.findFromDOM(richField()!)!;
const value = () => view().state.doc.toString();
const waitForRich = async () =>
  act(async () => {
    await vi.waitFor(() => expect(richField()).not.toBeNull());
  });
/** Replaces the whole note as typed input. */
const type = async (body: string) => {
  await waitForRich();
  await act(async () =>
    view().dispatch({
      changes: { from: 0, to: view().state.doc.length, insert: body },
      userEvent: "input.type",
    }),
  );
};
const mount = async () =>
  act(async () =>
    root.render(
      <PaperNote document={paper({ id: `editor-${++id}` })} annotations={[]} />,
    ),
  );
beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("PointerEvent", MouseEvent);
  Object.defineProperty(Range.prototype, "getClientRects", {
    configurable: true,
    value: () => [],
  });
  Object.defineProperty(Element.prototype, "scrollIntoView", {
    configurable: true,
    value: () => {},
  });
  Object.defineProperty(Range.prototype, "getBoundingClientRect", {
    configurable: true,
    value: () => new DOMRect(),
  });
  vi.clearAllMocks();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});
it("keeps a failed read disabled and allows retrying without writing an empty note", async () => {
  vi.mocked(api.documentNote).mockRejectedValueOnce(new Error("offline"));
  await mount();
  expect(field()!.disabled).toBe(true);
  expect(host.querySelector('[role="alert"]')?.textContent).toContain(
    "offline",
  );
  await act(async () => button("重试").click());
  await waitForRich();
  expect(field()).toBeNull();
  expect(value()).toBe("original");
  expect(api.saveDocumentNote).not.toHaveBeenCalled();
});
it("retains unsaved edits on blur failure and retries with the same base", async () => {
  await mount();
  vi.mocked(api.saveDocumentNote).mockRejectedValueOnce(new Error("offline"));
  await type("local text");
  await act(async () =>
    richField()!.dispatchEvent(new FocusEvent("focusout", { bubbles: true })),
  );
  await act(async () => {
    await vi.waitFor(() => expect(value()).toBe("local text"));
  });
  expect(tabCloseWarning("editor-" + id)).toBeTruthy();
  await act(async () => {
    button("重试").click();
  });
  expect(tabCloseWarning(`editor-${id}`)).toBeNull();
  expect(button("重试")).toBeUndefined();
});
it("loads the note byte for byte and never saves merely by opening, focusing and closing", async () => {
  const original = "##  Original\n\n* list\n\n$x_{1}$\n\\* 转义 <br />\n";
  vi.mocked(api.documentNote).mockResolvedValueOnce({
    body: original,
    revision: "rev",
    updatedAt: "",
  });
  await mount();
  await act(async () => button("展开论文笔记").click());
  await waitForRich();
  expect(value()).toBe(original);
  await act(async () => richField()!.focus());
  await act(async () => button("Close").click());
  await waitForRich();
  expect(value()).toBe(original);
  expect(api.saveDocumentNote).not.toHaveBeenCalled();
  expect(button("编辑")).toBeUndefined();
  expect(button("源码")).toBeUndefined();
});

it("shares mixed Chinese/English edits immediately with the expanded editor and native-close flush", async () => {
  await mount();
  const noteId = `editor-${id}`;
  await act(async () => button("展开论文笔记").click());
  await type("## Source 中文\n\n最新 draft 中文 English $x_{2}$\n");
  expect(getPaperNote(noteId).getSnapshot().body).toBe(
    "## Source 中文\n\n最新 draft 中文 English $x_{2}$\n",
  );
  expect(richField()!.querySelector(".katex")).not.toBeNull();
  await act(async () => {
    await flushPaperNotes();
  });
  expect(await flushPaperNote(noteId)).toBe(
    "## Source 中文\n\n最新 draft 中文 English $x_{2}$\n",
  );
  await act(async () => button("Close").click());
  await waitForRich();
  expect(value()).toContain("Source 中文");
});

it("keeps unsupported existing HTML as literal text and never renders it", async () => {
  const original = "before\n\n<div data-x=old>keep this</div>\n\nafter";
  vi.mocked(api.documentNote).mockResolvedValueOnce({
    body: original,
    revision: "rev",
    updatedAt: "",
  });
  await mount();
  await act(async () => button("展开论文笔记").click());
  await waitForRich();
  expect(value()).toBe(original);
  expect(richField()!.textContent).toContain("<div data-x=old>");
  expect(document.querySelector("[data-x=old]")).toBeNull();
  expect(api.saveDocumentNote).not.toHaveBeenCalled();
});

it("isolates pending editor mounts under StrictMode", async () => {
  await act(async () =>
    root.render(
      <StrictMode>
        <PaperNote
          document={paper({ id: `editor-${++id}` })}
          annotations={[]}
        />
      </StrictMode>,
    ),
  );
  await act(async () => button("展开论文笔记").click());
  await type("latest 快速切换");
  expect(document.querySelectorAll(".paper-note-rich .cm-editor")).toHaveLength(
    1,
  );
  await act(async () => button("Close").click());
  await waitForRich();
  expect(document.querySelectorAll(".paper-note-rich .cm-editor")).toHaveLength(
    1,
  );
  expect(value()).toBe("latest 快速切换");
});
it("lets application shortcuts bubble from the editor and toolbar", async () => {
  await mount();
  await act(async () => button("展开论文笔记").click());
  await waitForRich();
  const globalShortcut = vi.fn();
  window.addEventListener("keydown", globalShortcut);
  await act(async () =>
    richField()!.dispatchEvent(
      new KeyboardEvent("keydown", { key: "k", metaKey: true, bubbles: true }),
    ),
  );
  await act(async () =>
    button("链接").dispatchEvent(
      new KeyboardEvent("keydown", { key: "o", ctrlKey: true, bubbles: true }),
    ),
  );
  window.removeEventListener("keydown", globalShortcut);
  expect(globalShortcut).toHaveBeenCalledTimes(2);
});

it("syncs an external draft into the editor before subsequent typing", async () => {
  await mount();
  const note = getPaperNote(`editor-${id}`);
  await act(async () => button("展开论文笔记").click());
  await waitForRich();
  const originalDOM = richField();
  await act(async () => note.edit("## External change\n\nnew text\n\n$x_2$"));
  expect(richField()).toBe(originalDOM);
  expect(value()).toBe("## External change\n\nnew text\n\n$x_2$");
  await act(async () =>
    view().dispatch({
      changes: { from: view().state.doc.length, insert: " appended" },
      userEvent: "input.type",
    }),
  );
  expect(note.getSnapshot().body).toBe(
    "## External change\n\nnew text\n\n$x_2$ appended",
  );
});

it("flushes the shared draft when the note tab becomes inactive and keeps the draft until a successful retry", async () => {
  await mount();
  const noteId = `editor-${id}`;
  await type("Pending tab draft");
  expect(tabCloseWarning(noteId)?.message).toContain("论文笔记");
  vi.mocked(api.saveDocumentNote).mockRejectedValueOnce(new Error("offline"));
  await act(async () =>
    root.render(
      <PaperNote
        document={paper({ id: noteId })}
        annotations={[]}
        active={false}
      />,
    ),
  );
  expect(richField()).toBeNull();
  expect(api.saveDocumentNote).toHaveBeenLastCalledWith(
    noteId,
    "Pending tab draft",
    "rev",
  );
  expect(tabCloseWarning(noteId)).toBeTruthy();
  await act(async () =>
    root.render(
      <PaperNote document={paper({ id: noteId })} annotations={[]} />,
    ),
  );
  await waitForRich();
  expect(value()).toBe("Pending tab draft");
  await act(async () => button("重试").click());
  expect(tabCloseWarning(noteId)).toBeNull();
});
it("preserves the exact draft and returns focus after expanded editing", async () => {
  await mount();
  await act(async () => button("展开论文笔记").click());
  const raw = "# My note\n\n[原文](reader://document/p)\n\n**bold**";
  await type(raw);
  await act(async () => button("Close").click());
  await act(async () => {
    await vi.waitFor(() =>
      expect(document.activeElement).toBe(button("展开论文笔记")),
    );
  });
  await waitForRich();
  expect(value()).toBe(raw);
  expect(api.saveDocumentNote).toHaveBeenLastCalledWith(
    `editor-${id}`,
    raw,
    "rev",
  );
});
it("uses NeoRead links for excerpts while retaining legacy content", async () => {
  const noteId = `editor-${++id}`;
  const annotations: Annotation[] = [
    {
      id: "mark",
      documentId: noteId,
      kind: "highlight",
      location: { type: "pdf", page: 1 },
      quote: "Evidence",
      note: "",
      color: "yellow",
      createdAt: "2026-10-01",
    },
  ];
  await act(async () =>
    root.render(
      <PaperNote document={paper({ id: noteId })} annotations={annotations} />,
    ),
  );
  const legacy =
    "## Existing note\n\n[source](reader://open?id=old)\n\n$x_{1}$\n\n  ";
  await type(legacy);
  await act(async () => button("摘录批注").click());
  expect(value().startsWith(legacy.trimEnd() + "\n\n")).toBe(true);
  expect(value()).toContain(`neoread://open?id=${noteId}&annotation=mark`);
  expect(api.saveDocumentNote).toHaveBeenLastCalledWith(noteId, value(), "rev");
  expect(button("摘录批注").disabled).toBe(true);
});

it("autosaves edits after five seconds", async () => {
  await mount();
  await waitForRich();
  vi.useFakeTimers();
  try {
    await type("Main contribution");
    expect(api.saveDocumentNote).not.toHaveBeenCalled();
    await act(async () => vi.advanceTimersByTime(5000));
    expect(api.saveDocumentNote).toHaveBeenCalledExactlyOnceWith(
      `editor-${id}`,
      "Main contribution",
      "rev",
    );
  } finally {
    vi.useRealTimers();
  }
});
it("closes expanded editing when its document becomes inactive without rewriting Markdown", async () => {
  await mount();
  await act(async () => button("展开论文笔记").click());
  await waitForRich();
  await act(async () =>
    root.render(
      <PaperNote
        document={paper({ id: `editor-${id}` })}
        annotations={[]}
        active={false}
      />,
    ),
  );
  expect(document.querySelector('[role="dialog"]')).toBeNull();
  expect(richField()).toBeNull();
  expect(api.saveDocumentNote).not.toHaveBeenCalled();
});

const citedDoc = "a".repeat(32);
const citedMark: Annotation = {
  id: "b".repeat(32),
  documentId: citedDoc,
  kind: "highlight",
  location: { type: "pdf", page: 2 },
  quote: "Evidence\ntext",
  note: "",
  color: "#6cc58c",
  createdAt: "2026-10-01",
};
const citedPaper = paper({
  id: citedDoc,
  author: "Ada Lovelace",
  metadata: { date: "1843" },
});
const citedLink = `neoread://open?id=${citedDoc}&annotation=${citedMark.id}&page=2`;
it("cites an annotation from the picker, shows its chip and opens it", async () => {
  await act(async () =>
    root.render(<PaperNote document={citedPaper} annotations={[citedMark]} />),
  );
  await waitForRich();
  await act(async () => button("插入引用").click());
  expect(
    document.querySelector('input[aria-label="搜索本书批注"]'),
  ).not.toBeNull();
  await act(async () =>
    document.querySelector<HTMLButtonElement>(".note-cite-item")!.click(),
  );
  // Never clicked into, the note takes the citation at its end.
  expect(value()).toBe(
    `original\n\n> “Evidence text” ([Lovelace, 1843, p. 2](${citedLink}))\n`,
  );
  expect(document.querySelector(".note-cite-picker")).toBeNull();
  const chip = document.querySelector<HTMLElement>(".cm-note-cite");
  expect(chip?.style.getPropertyValue("--cite-color")).toBe("#6cc58c");
  await act(async () =>
    chip!.dispatchEvent(new MouseEvent("mouseover", { bubbles: true })),
  );
  expect(document.querySelector(".note-cite-card")?.textContent).toContain(
    "Evidence",
  );
  await act(async () => button("跳转").click());
  expect(openNoteLink).toHaveBeenCalledWith(citedLink);

  // The reader's 「引用到笔记」 goes to the open editor's caret.
  let where = "";
  await act(async () => {
    where = await insertIntoPaperNote(citedDoc, "> reader");
  });
  expect(where).toBe("caret");
  expect(value()).toContain("> reader");
});
it("appends a reader citation to the end and saves it when the note is closed", async () => {
  const closedDoc = "c".repeat(32);
  await act(async () =>
    root.render(
      <PaperNote
        document={paper({ id: closedDoc })}
        annotations={[]}
        active={false}
      />,
    ),
  );
  let where = "";
  await act(async () => {
    where = await insertIntoPaperNote(closedDoc, "> reader");
  });
  expect(where).toBe("end");
  expect(api.saveDocumentNote).toHaveBeenLastCalledWith(
    closedDoc,
    "original\n\n> reader\n",
    "rev",
  );
});

it("compares literal Markdown, confirms overwrites and shows a second conflict in the expanded editor", async () => {
  await mount();
  await act(async () => button("展开论文笔记").click());
  await type("draft ![](assets/local.png)");
  vi.mocked(api.saveDocumentNote)
    .mockRejectedValueOnce(
      new NoteConflictError({
        body: "<script>other</script>",
        revision: "remote",
      }),
    )
    .mockRejectedValueOnce(
      new NoteConflictError({ body: "newer", revision: "newer" }),
    );
  await act(async () => button("保存并收起").click());
  await waitForRich();
  await act(async () => button("展开论文笔记").click());
  await waitForRich();
  await act(async () => button("对比冲突").click());
  expect(
    document.querySelector('pre[aria-label="最新保存"]')?.textContent,
  ).toBe("<script>other</script>");
  expect(document.querySelector("pre script")).toBeNull();
  await act(async () => button("使用本机草稿").click());
  expect(api.saveDocumentNote).toHaveBeenCalledTimes(1);
  await act(async () => button("确认覆盖").click());
  expect(
    document.querySelector('pre[aria-label="最新保存"]')?.textContent,
  ).toBe("newer");
  expect(
    document.querySelector('pre[aria-label="本机草稿"]')?.textContent,
  ).toBe("draft ![](assets/local.png)");
  await act(async () => button("保留双份").click());
  expect(value()).toBe("newer\n\n---\n\ndraft ![](assets/local.png)");
  expect(api.saveDocumentNote).toHaveBeenLastCalledWith(
    "editor-" + id,
    value(),
    "newer",
  );
});

it("refreshes a clean book note on focus and protects the sidebar draft after a second update", async () => {
  const doc = paper({ id: "book-editor", library: "books" });
  await act(async () =>
    root.render(<PaperNote document={doc} annotations={[]} />),
  );
  const editor = () =>
    document.querySelector<HTMLElement>(
      '.cm-content[aria-label="编辑图书笔记"]',
    );
  await act(async () => {
    await vi.waitFor(() => expect(editor()).not.toBeNull());
  });
  const refocus = async (body: string) => {
    vi.mocked(api.documentNote).mockResolvedValueOnce({ body, revision: body });
    await act(async () => window.dispatchEvent(new Event("focus")));
  };
  await refocus("short");
  const book = getPaperNote(doc.id);
  expect(book.getSnapshot().body).toBe("short");
  await act(async () => book.edit("book draft"));
  await refocus("sync");
  expect(book.getSnapshot()).toMatchObject({
    body: "book draft",
    conflict: { body: "sync" },
  });
  expect(tabCloseWarning(doc.id)?.blocked).toBe(true);
  await act(async () => button("对比冲突").click());
  vi.mocked(api.documentNote).mockResolvedValueOnce({
    body: "sync",
    revision: "sync",
  });
  await act(async () => button("保留最新").click());
  expect(book.getSnapshot()).toMatchObject({ body: "sync", status: "saved" });
  expect(tabCloseWarning(doc.id)).toBeNull();
  expect(api.saveDocumentNote).not.toHaveBeenCalled();
});
