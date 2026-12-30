import { createHash } from "node:crypto";
import { mkdir, mkdtemp, open, rename, rm } from "node:fs/promises";
import { join } from "node:path";
import { installerChecksum, type ReleaseUpdate } from "./updates";

type Request = (url: string, init: RequestInit) => Promise<Response>;
type RecordEvent = (event: string) => void;
/** Total is undefined when the server omits Content-Length. */
export type DownloadProgress = (received: number, total?: number) => void;

const limit = 1024 * 1024 * 1024;
const idleMs = 120_000;

async function readBody(
  response: Response,
  max: number,
  consume: (chunk: Uint8Array) => Promise<void>,
  signal: AbortSignal,
  onInterrupted?: () => void,
) {
  if (!response.ok || !response.body) {
    void response.body?.cancel().catch(() => {});
    throw new Error(`更新下载失败 (${response.status})`);
  }
  const reader = response.body.getReader();
  const cancel = () => {
    void reader.cancel().catch(() => {});
  };
  signal.addEventListener("abort", cancel, { once: true });
  let size = 0;
  try {
    while (true) {
      signal.throwIfAborted();
      const { done, value } = await reader.read().catch((error) => {
        onInterrupted?.();
        throw error;
      });
      signal.throwIfAborted();
      if (done) break;
      if (!value.byteLength) continue;
      size += value.byteLength;
      if (size > max) throw new Error("更新文件超过大小限制");
      await consume(value);
    }
  } finally {
    signal.removeEventListener("abort", cancel);
    cancel();
    reader.releaseLock();
  }
}

async function transfer(
  url: string,
  request: Request,
  write: (chunk: Uint8Array) => Promise<void>,
  progress: DownloadProgress | undefined,
  record: RecordEvent,
) {
  let received = 0;
  let total: number | undefined;
  // One in-memory resume only. Keep the same file and SHA-256 state.
  for (let attempt = 0; ; attempt++) {
    const controller = new AbortController();
    const { signal } = controller;
    const timer = setTimeout(() => controller.abort(), idleMs);
    let interrupted = false;
    let writing = false;
    try {
      const response = await request(url, {
        signal,
        credentials: "omit",
        ...(received && { headers: { Range: `bytes=${received}-` } }),
      });
      const header = response.headers.get("content-length");
      const length = header === null ? undefined : Number(header);
      if (!received) {
        if (
          response.status === 206 ||
          (length !== undefined &&
            (!Number.isSafeInteger(length) || length < 0 || length > limit))
        ) {
          void response.body?.cancel().catch(() => {});
          throw new Error("更新文件大小或范围无效");
        }
        total = length;
        progress?.(0, total);
      } else if (
        !total ||
        response.status !== 206 ||
        response.headers.get("content-range") !==
          `bytes ${received}-${total - 1}/${total}` ||
        (length !== undefined && length !== total - received)
      ) {
        void response.body?.cancel().catch(() => {});
        throw new Error("服务器未返回匹配的续传内容，请重新下载");
      }
      await readBody(
        response,
        Math.min(total ?? limit, limit) - received,
        async (chunk) => {
          writing = true;
          await write(chunk);
          received += chunk.byteLength;
          progress?.(received, total);
          writing = false;
          timer.refresh();
        },
        signal,
        () => {
          interrupted = true;
        },
      );
      if (total === undefined || received === total) return received;
      interrupted = true;
      throw new Error("更新下载提前结束，请稍后重试");
    } catch (error) {
      const timeout = signal.aborted && !writing;
      if (timeout) record("update.download_idle");
      else if (interrupted) record("update.download_interrupted");
      if (
        attempt === 1 ||
        !(timeout || interrupted) ||
        !received ||
        !total ||
        received >= total
      ) {
        if (timeout)
          throw new Error("更新下载连续 2 分钟无进展，请稍后重试", {
            cause: error,
          });
        throw error;
      }
      record("update.download_resume");
    } finally {
      clearTimeout(timer);
    }
  }
}

export async function downloadUpdate(
  update: ReleaseUpdate,
  directory: string,
  request: Request,
  onProgress?: DownloadProgress,
  onEvent?: RecordEvent,
): Promise<string> {
  const record: RecordEvent = (event) => {
    try {
      onEvent?.(event);
    } catch {
      // Diagnostics must never affect verification or mask the original error.
    }
  };
  // Only selectRelease can supply these URLs; they are never renderer-controlled.
  const signal = AbortSignal.timeout(60_000);
  const chunks: Buffer[] = [];
  await readBody(
    await request(update.checksumURL, { signal, credentials: "omit" }),
    64 * 1024,
    async (chunk) => {
      chunks.push(Buffer.from(chunk));
    },
    signal,
  );
  const expected = installerChecksum(
    Buffer.concat(chunks).toString("utf8"),
    update.installer,
  );
  await mkdir(directory, { recursive: true });
  const temporary = await mkdtemp(join(directory, "neoread-update-"));
  const path = join(temporary, update.installer);
  const partial = `${path}.part`;
  try {
    const digest = createHash("sha256");
    const file = await open(partial, "wx", 0o600);
    let size: number;
    let synced = false;
    try {
      size = await transfer(
        update.downloadURL,
        request,
        async (chunk) => {
          await file.writeFile(chunk);
          digest.update(chunk);
        },
        onProgress,
        record,
      );
      await file.sync();
      synced = true;
    } finally {
      await file.close().catch((error) => {
        if (synced) throw error;
        record("update.close_failed");
      });
    }
    if (size < 1024 * 1024 || digest.digest("hex") !== expected)
      throw new Error("安装包完整性校验失败，请稍后重试");
    await rename(partial, path);
    record("update.download_verified");
    return path;
  } catch (error) {
    record("update.download_failed");
    // Windows can hold a delete-pending file briefly after close.
    await rm(temporary, {
      recursive: true,
      force: true,
      maxRetries: 4,
      retryDelay: 200,
    }).catch(() => record("update.cleanup_failed"));
    throw error;
  }
}
