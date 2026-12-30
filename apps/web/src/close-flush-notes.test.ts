// @vitest-environment jsdom
import { afterEach, expect, it, vi } from "vitest";
import { api } from "@neoread/api";
import { installCloseFlush } from "./close-flush";
import { getPaperNote, hasPendingPaperNotes } from "./paper-note-state";

vi.mock("@neoread/api", async (importOriginal) => ({
  NoteConflictError: (await importOriginal<typeof import("@neoread/api")>())
    .NoteConflictError,
  api: {
    documentNote: vi.fn(async () => ({
      body: "",
      revision: "rev",
      updatedAt: "",
    })),
    saveDocumentNote: vi.fn(async (_id: string, body: string) => ({
      body,
      revision: "rev",
      updatedAt: "",
    })),
    saveSettings: vi.fn(async () => {}),
  },
}));
vi.mock("./progress", () => ({ flushProgress: vi.fn(async () => {}) }));
vi.mock("./store", () => ({
  useReaderStore: { getState: () => ({ theme: { mode: "light" } }) },
}));
vi.mock("sonner", () => ({ toast: { error: vi.fn() } }));

afterEach(() => {
  vi.clearAllMocks();
  vi.useRealTimers();
  Object.defineProperty(window, "neoreadDesktop", {
    configurable: true,
    value: undefined,
  });
});

it("saves edits made while settings are saving, including another document edited during the final note flush", async () => {
  vi.useFakeTimers();
  let close!: () => Promise<void>;
  Object.defineProperty(window, "neoreadDesktop", {
    configurable: true,
    value: {
      onBeforeClose: (callback: () => Promise<void>) => {
        close = callback;
      },
    },
  });
  const uninstall = installCloseFlush();
  const a = getPaperNote("close-late-a"),
    b = getPaperNote("close-late-b");
  const releaseA = a.subscribe(() => {}),
    releaseB = b.subscribe(() => {});
  await Promise.all([a.load(), b.load()]);
  let settingsStarted!: () => void, finishSettings!: () => void;
  const started = new Promise<void>((resolve) => {
    settingsStarted = resolve;
  });
  vi.mocked(api.saveSettings).mockImplementationOnce((theme) => {
    settingsStarted();
    return new Promise<typeof theme>((resolve) => {
      finishSettings = () => resolve(theme);
    });
  });
  let finishA!: (note: {
    body: string;
    revision: string;
    updatedAt: string;
  }) => void;
  vi.mocked(api.saveDocumentNote).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finishA = resolve;
      }),
  );
  let closed = false;
  const closing = close().then(() => {
    closed = true;
  });
  await started;
  a.edit("typed during settings save");
  finishSettings();
  // Drain promises without firing the five-second autosave timer.
  for (let i = 0; i < 10; i++) await Promise.resolve();
  expect(closed).toBe(false);
  expect(api.saveDocumentNote).toHaveBeenCalledWith(
    a.id,
    "typed during settings save",
    "rev",
  );
  b.edit("another document edited during note save");
  finishA({
    body: "typed during settings save",
    revision: "rev",
    updatedAt: "",
  });
  await closing;
  expect(api.saveDocumentNote).toHaveBeenCalledWith(
    b.id,
    "another document edited during note save",
    "rev",
  );
  expect(hasPendingPaperNotes()).toBe(false);
  releaseA();
  releaseB();
  uninstall();
});

it("retains a failed note and waits for other writes before rejecting close", async () => {
  vi.useFakeTimers();
  let close!: () => Promise<unknown>;
  Object.defineProperty(window, "neoreadDesktop", {
    configurable: true,
    value: {
      onBeforeClose: (callback: () => Promise<unknown>) => {
        close = callback;
      },
    },
  });
  const uninstall = installCloseFlush();
  const a = getPaperNote("close-discard-a"),
    b = getPaperNote("close-discard-b");
  const releaseA = a.subscribe(() => {}),
    releaseB = b.subscribe(() => {});
  await Promise.all([a.load(), b.load()]);
  a.edit("keep this");
  b.edit("save this");
  let finish!: (result: {
    body: string;
    revision: string;
    updatedAt: string;
  }) => void;
  vi.mocked(api.saveDocumentNote)
    .mockRejectedValueOnce(new Error("disk error"))
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
  let closed = false;
  const closing = close().then((result) => {
    closed = true;
    return result;
  });
  await vi.waitFor(() => expect(finish).toBeTypeOf("function"));
  expect(closed).toBe(false);
  finish({ body: "save this", revision: "rev", updatedAt: "" });
  await expect(closing).rejects.toThrow("disk error");
  expect(a.getSnapshot().body).toBe("keep this");
  expect(hasPendingPaperNotes()).toBe(true);
  await close();
  expect(b.getSnapshot().body).toBe("save this");
  expect(hasPendingPaperNotes()).toBe(false);
  await vi.advanceTimersByTimeAsync(15000);
  expect(api.saveDocumentNote).toHaveBeenCalledTimes(3);
  releaseA();
  releaseB();
  uninstall();
});
