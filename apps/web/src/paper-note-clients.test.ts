import { afterEach, expect, it, vi } from "vitest";

vi.mock("sonner", () => ({ toast: { error: vi.fn() } }));
vi.mock("./diagnostics", () => ({ reportDiagnostic: vi.fn() }));

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

// Independent module graphs give each simulated renderer its own API client,
// request budget, note cache and save queue. The Go tests race real HTTP clients.
async function client() {
  vi.resetModules();
  const state = await import("./paper-note-state");
  const note = state.getPaperNote("book");
  const release = note.subscribe(() => {});
  await note.load();
  return { note, release, state };
}

function library() {
  vi.useFakeTimers();
  let saved = { body: "initial", revision: "0" };
  let writes = 0;
  let delay: Promise<void> | undefined;
  let offline = false;
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    expect(path).toBe("/api/documents/book/note");
    const wait = delay;
    delay = undefined;
    let response = Response.json(saved);
    if (init.method === "PUT") {
      writes++;
      if (offline) throw new Error("offline");
      const { baseRevision, body } = JSON.parse(init.body as string);
      if (baseRevision !== saved.revision && body !== saved.body)
        response = Response.json(
          { code: "note_conflict", current: saved },
          { status: 409 },
        );
      else {
        saved = { body, revision: String(writes) };
        response = Response.json(saved);
      }
    }
    if (wait) await wait;
    return response;
  });
  return {
    read: () => saved,
    writes: () => writes,
    offline: (value: boolean) => {
      offline = value;
    },
    delay: () => {
      let resume!: () => void;
      delay = new Promise<void>((resolve) => {
        resume = resolve;
      });
      return resume;
    },
  };
}

it("does not let delayed reads or writes overwrite another window, including a queued edit", async () => {
  const db = library();
  const a = await client(),
    b = await client();
  expect(a.note).not.toBe(b.note);
  const resumeRead = db.delay();
  const reading = a.note.checkForUpdates();
  a.note.edit("A");
  await a.note.flush();
  resumeRead();
  await reading;
  expect(a.note.getSnapshot().body).toBe("A");
  await b.note.checkForUpdates();
  expect(b.note.getSnapshot().body).toBe("A");
  const resumeSave = db.delay();
  a.note.edit("A2");
  const saving = a.note.flush();
  expect(db.read().body).toBe("A2");
  a.note.edit("A3");
  await b.note.checkForUpdates();
  b.note.edit("B");
  await b.note.flush();
  resumeSave();
  await expect(saving).rejects.toMatchObject({ status: 409 });
  expect(a.note.getSnapshot()).toMatchObject({
    body: "A3",
    conflict: { body: "B" },
  });
  const writes = db.writes();
  await vi.advanceTimersByTimeAsync(20000);
  await expect(a.state.flushPaperNotes()).rejects.toThrow();
  expect(db.writes()).toBe(writes);
  const compared = a.note.getSnapshot().conflict!;
  b.note.edit("B2");
  await b.note.flush();
  await a.note.resolve("latest", compared, "A3");
  expect(a.note.getSnapshot()).toMatchObject({
    body: "A3",
    conflict: { body: "B2" },
  });
  await a.note.resolve("latest", a.note.getSnapshot().conflict!, "A3");
  expect(a.note.getSnapshot()).toMatchObject({ body: "B2", status: "saved" });
  expect(db.writes()).toBe(writes + 1);
  a.release();
  b.release();
});

it.each(["draft", "both"] as const)(
  "retries a failed blur, validates %s against the compared revision and handles late images",
  async (choice) => {
    const db = library();
    const a = await client(),
      b = await client();
    const draft = "mine ![](assets/a.png)";
    a.note.edit(draft);
    db.offline(true);
    await expect(a.note.flush()).rejects.toThrow("offline");
    db.offline(false);
    b.note.edit("remote");
    await b.note.flush();
    await vi.advanceTimersByTimeAsync(5000);
    const compared = a.note.getSnapshot().conflict!;
    expect(compared.body).toBe("remote");
    const latest =
      "other ![](assets/b.png) [mark](neoread://open?id=book&annotation=x)";
    b.note.edit(latest);
    await b.note.flush();
    await expect(a.note.resolve(choice, compared, draft)).rejects.toMatchObject(
      { status: 409 },
    );
    expect(db.read().body).toBe(latest);
    expect(a.note.getSnapshot().body).toBe(draft);
    const current = a.note.getSnapshot().conflict!;
    const resume = db.delay();
    const resolving = a.note.resolve(choice, current, draft);
    const extra = draft + " ![](assets/late.png)";
    a.note.edit(extra);
    resume();
    await resolving;
    const saved = choice === "both" ? latest + "\n\n---\n\n" + draft : draft;
    expect(db.read().body).toBe(saved);
    expect(a.note.getSnapshot()).toMatchObject({
      body: extra,
      conflict: { body: saved },
    });
    await a.note.resolve("both", a.note.getSnapshot().conflict!, extra);
    expect(db.read().body).toBe(saved + "\n\n---\n\n" + extra);
    expect(a.state.hasPendingPaperNotes()).toBe(false);
    a.release();
    b.release();
  },
);
