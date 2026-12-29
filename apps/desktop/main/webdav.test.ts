import { mkdtemp, readFile, readdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { WebDAVService } from "./webdav";
import { defaultDAV } from "../../../packages/neoread-core/src/webdav";
let root: string;
const draft = {
  ...defaultDAV,
  account: "test@example.invalid",
  password: "fake-app-password",
};
const result = { sent: 1, received: 2, conflicts: 0 };
const vault = {
  isEncryptionAvailable: () => true,
  getSelectedStorageBackend: () => "gnome_libsecret" as const,
  encryptString: (s: string) =>
    Buffer.from("wrapped:" + Buffer.from(s).toString("base64")),
  decryptString: (b: Buffer) =>
    Buffer.from(b.toString().slice(8), "base64").toString(),
};
beforeEach(async () => {
  root = await mkdtemp(join(tmpdir(), "neoread-vault-"));
  vi.useFakeTimers();
});
afterEach(async () => {
  vi.useRealTimers();
  await rm(root, { recursive: true, force: true });
});
it("starts offline, encrypts credentials and does not disclose them to another destination or renderer", async () => {
  const call = vi.fn(async () => result);
  const app = new WebDAVService(root, "library", vault, call);
  await app.start();
  await vi.advanceTimersByTimeAsync(1000000);
  expect(call).not.toHaveBeenCalled();
  const state = await app.run("save", draft);
  expect(state.configured).toBe(true);
  const data = await readFile(join(root, (await readdir(root))[0]), "utf8");
  for (const secret of [draft.account, draft.password]) {
    expect(data).not.toContain(secret);
    expect(JSON.stringify(state)).not.toContain(secret);
  }
  const restored = new WebDAVService(root, "library", vault, call);
  await restored.start();
  await vi.advanceTimersByTimeAsync(1000000);
  const bad = await restored.run("test", {
    ...draft,
    address: "https://other.invalid",
    password: "",
  });
  expect(bad.error).toBeTruthy();
  expect(call).not.toHaveBeenCalled();
  await restored.run("sync");
  expect(call).toHaveBeenCalledWith(expect.objectContaining(draft));
  await restored.run("clear");
  expect(await readdir(root)).toEqual([]);
});
it("does not persist when the OS vault is unavailable", async () => {
  const app = new WebDAVService(
    root,
    "library",
    { ...vault, isEncryptionAvailable: () => false },
    async () => result,
  );
  expect((await app.run("save", draft)).error).toBeTruthy();
  expect(await readdir(root)).toEqual([]);
});
it("retries only when automatic sync is enabled and sanitizes thrown errors", async () => {
  const call = vi
    .fn()
    .mockRejectedValueOnce(new Error(draft.password))
    .mockResolvedValue(result);
  const app = new WebDAVService(root, "library", vault, call);
  await app.run("save", { ...draft, auto: true });
  await vi.advanceTimersByTimeAsync(600000);
  const state = await app.run("state");
  expect(state.error).toBeTruthy();
  expect(JSON.stringify(state)).not.toContain(draft.password);
  await vi.advanceTimersByTimeAsync(600000);
  expect(call).toHaveBeenCalledTimes(2);
  expect((await app.run("state")).error).toBe("");
  await app.run("save", { ...draft, account: "", password: "" });
  await vi.advanceTimersByTimeAsync(1200000);
  expect(call).toHaveBeenCalledTimes(2);
  app.stop();
});
