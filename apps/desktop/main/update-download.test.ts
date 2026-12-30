import { createHash } from "node:crypto";
import { mkdtemp, open, readFile, readdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, it, onTestFinished, vi } from "vitest";
import { downloadUpdate } from "./update-download";
const update = {
  version: "0.2.0",
  installer: "NeoRead-0.2.0-mac-arm64.dmg",
  downloadURL: "https://github.com/installer",
  checksumURL: "https://github.com/checksum",
};
it("downloads to a private directory only after SHA256 verification", async () => {
  const directory = await mkdtemp(join(tmpdir(), "neoread-update-test-"));
  const bytes = new Uint8Array(1024 * 1024 + 1).fill(42);
  const hash = createHash("sha256").update(bytes).digest("hex");
  try {
    const progress: Array<[number, number | undefined]> = [];
    const path = await downloadUpdate(
      update,
      directory,
      async (url) =>
        url === update.checksumURL
          ? new Response(`${hash}  ${update.installer}\n`)
          : new Response(bytes, {
              headers: { "content-length": String(bytes.length) },
            }),
      (received, total) => progress.push([received, total]),
    );
    expect(await readFile(path)).toEqual(Buffer.from(bytes));
    expect(progress[0]).toEqual([0, bytes.length]);
    expect(progress.at(-1)).toEqual([bytes.length, bytes.length]);
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
});
it("removes corrupt or interrupted downloads and never returns a path", async () => {
  const directory = await mkdtemp(join(tmpdir(), "neoread-update-test-"));
  try {
    const checksums = `${"0".repeat(64)}  ${update.installer}\n`;
    await expect(
      downloadUpdate(update, directory, async (url) =>
        url === update.checksumURL
          ? new Response(checksums)
          : new Response(new Uint8Array(1024 * 1024 + 1)),
      ),
    ).rejects.toThrow("完整性");
    expect(await readdir(directory)).toEqual([]);
    await expect(
      downloadUpdate(update, directory, async (url) => {
        if (url === update.checksumURL) return new Response(checksums);
        throw new Error("connection lost");
      }),
    ).rejects.toThrow("connection lost");
    expect(await readdir(directory)).toEqual([]);
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
});
vi.mock("node:fs/promises", async (importOriginal) => {
  const fs = await importOriginal<typeof import("node:fs/promises")>();
  return { ...fs, rm: vi.fn(fs.rm), open: vi.fn(fs.open) };
});

const windows = {
  ...update,
  installer: "NeoReadPlus-0.15.3-win-x64.exe",
  downloadURL:
    "https://github.com/zwplus/NeoRead/releases/download/v0.15.3/NeoReadPlus-0.15.3-win-x64.exe",
};
const payload = new Uint8Array(1024 * 1024 + 4).fill(42);
const split = 400_000;
const manifest = () =>
  new Response(
    `${createHash("sha256").update(payload).digest("hex")}  ${windows.installer}\n`,
  );
const first = () =>
  new Response(payload.slice(0, split), {
    headers: { "content-length": String(payload.length) },
  });
const rest = (offset = split, bytes = payload.slice(split)) =>
  new Response(bytes, {
    status: 206,
    headers: {
      "content-length": String(bytes.length),
      "content-range": `bytes ${offset}-${payload.length - 1}/${payload.length}`,
    },
  });
async function testDirectory() {
  const directory = await mkdtemp(join(tmpdir(), "neoread-update-test-"));
  onTestFinished(async () => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    await rm(directory, { recursive: true, force: true });
  });
  return directory;
}

it("resumes an early EOF once from the same release and checks the entire file", async () => {
  const directory = await testDirectory();
  const calls: RequestInit[] = [];
  const progress: number[] = [];
  const path = await downloadUpdate(
    windows,
    directory,
    async (url, init) => {
      expect(init.credentials).toBe("omit");
      if (url === windows.checksumURL) return manifest();
      expect(url).toBe(windows.downloadURL);
      calls.push(init);
      return calls.length === 1 ? first() : rest();
    },
    (n) => progress.push(n),
  );
  expect(calls).toHaveLength(2);
  expect(calls[0].headers).toBeUndefined();
  expect(calls[1].headers).toEqual({ Range: `bytes=${split}-` });
  expect(progress).toEqual([0, split, payload.length]);
  expect((await readFile(path)).equals(payload)).toBe(true);
});

it.each([
  ["ignored range", () => new Response(payload), "续传"],
  ["wrong offset", () => rest(split + 1), "续传"],
  ["wrong hash", () => rest(split, payload.slice(split).fill(7)), "完整性"],
  [
    "second interruption",
    () =>
      new Response(payload.slice(split, split + 1), {
        status: 206,
        headers: {
          "content-range": `bytes ${split}-${payload.length - 1}/${payload.length}`,
        },
      }),
    "提前结束",
  ],
] as const)(
  "fails closed on %s without further retries",
  async (_name, response, reason) => {
    const directory = await testDirectory();
    let calls = 0;
    await expect(
      downloadUpdate(windows, directory, async (url) => {
        if (url === windows.checksumURL) return manifest();
        return ++calls === 1 ? first() : response();
      }),
    ).rejects.toThrow(reason);
    expect(calls).toBe(2);
    expect(await readdir(directory)).toEqual([]);
  },
);

it("keeps a moving download alive beyond 30 minutes", async () => {
  const directory = await testDirectory();
  vi.useFakeTimers();
  let elapsed = 0;
  const path = await downloadUpdate(windows, directory, async (url, init) => {
    if (url === windows.checksumURL) return manifest();
    let offset = 0;
    return new Response(
      new ReadableStream(
        {
          pull(controller) {
            vi.advanceTimersByTime(60_000);
            elapsed += 60_000;
            expect(init.signal?.aborted).toBe(false);
            controller.enqueue(payload.slice(offset, offset + 32768));
            offset += 32768;
            if (offset >= payload.length) controller.close();
          },
        },
        { highWaterMark: 0 },
      ),
    );
  });
  expect(elapsed).toBeGreaterThan(30 * 60_000);
  expect((await readFile(path)).equals(payload)).toBe(true);
  expect(vi.getTimerCount()).toBe(0);
});

it("cancels a stalled reader and resumes with a fresh signal", async () => {
  const directory = await testDirectory();
  vi.useFakeTimers();
  const record = vi.fn();
  const cancel = vi.fn();
  const stalled = new ReadableStream(
    {
      start(controller) {
        controller.enqueue(payload.slice(0, split));
      },
      pull() {
        vi.advanceTimersByTime(120_000);
      },
      cancel,
    },
    { highWaterMark: 0 },
  );
  const path = await downloadUpdate(
    windows,
    directory,
    async (url, init) => {
      if (url === windows.checksumURL) return manifest();
      expect(init.signal?.aborted).toBe(false);
      return init.headers
        ? rest()
        : new Response(stalled, {
            headers: { "content-length": String(payload.length) },
          });
    },
    undefined,
    record,
  );
  expect(cancel).toHaveBeenCalledTimes(1);
  expect(stalled.locked).toBe(false);
  expect(record.mock.calls.flat()).toEqual([
    "update.download_idle",
    "update.download_resume",
    "update.download_verified",
  ]);
  expect((await readFile(path)).equals(payload)).toBe(true);
});

it("closes before bounded Windows cleanup and preserves the original failure", async () => {
  const directory = await testDirectory();
  const record = vi.fn();
  const original = new Error("connection lost");
  const cleanup = vi.mocked(rm);
  const fs =
    await vi.importActual<typeof import("node:fs/promises")>(
      "node:fs/promises",
    );
  const close = vi.fn();
  vi.mocked(open).mockImplementationOnce(async (...args) => {
    const handle = await fs.open(...args);
    const release = handle.close.bind(handle);
    handle.close = async () => {
      await release();
      close();
    };
    return handle;
  });
  cleanup.mockRejectedValueOnce(
    Object.assign(new Error("directory not empty"), { code: "ENOTEMPTY" }),
  );
  await expect(
    downloadUpdate(
      windows,
      directory,
      async (url) => {
        if (url === windows.checksumURL) return manifest();
        throw original;
      },
      undefined,
      record,
    ),
  ).rejects.toBe(original);
  expect(close).toHaveBeenCalledTimes(1);
  expect(close.mock.invocationCallOrder[0]).toBeLessThan(
    cleanup.mock.invocationCallOrder.at(-1)!,
  );
  expect(cleanup).toHaveBeenLastCalledWith(expect.any(String), {
    recursive: true,
    force: true,
    maxRetries: 4,
    retryDelay: 200,
  });
  expect(record.mock.calls.flat()).toEqual([
    "update.download_failed",
    "update.cleanup_failed",
  ]);
});

it("preserves a disk error without retrying even when diagnostics also fail", async () => {
  const directory = await testDirectory();
  const failure = Object.assign(new Error("disk full"), { code: "ENOSPC" });
  const fs =
    await vi.importActual<typeof import("node:fs/promises")>(
      "node:fs/promises",
    );
  vi.mocked(open).mockImplementationOnce(async (...args) => {
    const handle = await fs.open(...args);
    handle.writeFile = async () => {
      throw failure;
    };
    return handle;
  });
  let requests = 0;
  await expect(
    downloadUpdate(
      windows,
      directory,
      async (url) => {
        if (url === windows.checksumURL) return manifest();
        requests++;
        return first();
      },
      undefined,
      () => {
        throw new Error("diagnostics unavailable");
      },
    ),
  ).rejects.toBe(failure);
  expect(requests).toBe(1);
  expect(await readdir(directory)).toEqual([]);
});

it("resumes a read error after a written chunk without duplicating bytes", async () => {
  const directory = await testDirectory();
  const record = vi.fn();
  const body = new ReadableStream(
    {
      start(controller) {
        controller.enqueue(payload.slice(0, split));
      },
      pull(controller) {
        controller.error(new Error("reset"));
      },
    },
    { highWaterMark: 0 },
  );
  const path = await downloadUpdate(
    windows,
    directory,
    async (url, init) => {
      if (url === windows.checksumURL) return manifest();
      return init.headers
        ? rest()
        : new Response(body, {
            headers: { "content-length": String(payload.length) },
          });
    },
    undefined,
    record,
  );
  expect(body.locked).toBe(false);
  expect(record.mock.calls.flat()).toEqual([
    "update.download_interrupted",
    "update.download_resume",
    "update.download_verified",
  ]);
  expect((await readFile(path)).equals(payload)).toBe(true);
});
