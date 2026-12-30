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
it("does not expand a legacy profile without opt-in", async () => {
  const call = vi.fn(async () => result);
  const app = new WebDAVService(root, "library", vault, call);
  await app.run("save", draft);
  const path = join(root, (await readdir(root))[0]);
  const previous = JSON.parse(vault.decryptString(await readFile(path)));
  delete previous.results;
  const { writeFile } = await import("node:fs/promises");
  await writeFile(path, vault.encryptString(JSON.stringify(previous)));
  const restored = new WebDAVService(root, "library", vault, call);
  await restored.start();
  expect((await restored.run("state")).results).toBe(false);
  await restored.run("sync");
  expect(call).toHaveBeenLastCalledWith(
    expect.objectContaining({ results: false }),
  );
  await restored.run("save", { ...draft, results: true });
  await restored.run("sync");
  expect(call).toHaveBeenLastCalledWith(
    expect.objectContaining({ results: true }),
  );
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

it("keeps connection test results exclusive and local to the current draft", async () => {
  const call = vi.fn().mockResolvedValue(result);
  const app = new WebDAVService(root, "library", vault, call);
  await app.run("save", draft);
  const { updated } = await app.run("sync");
  expect(updated).toBeGreaterThan(0);
  const success = await app.run("test", draft);
  expect(success.message).toContain("连接成功");
  expect(success.error).toBe("");
  call.mockResolvedValueOnce({ ...result, error: "拒绝访问" });
  expect(await app.run("test", { ...draft, password: "wrong" })).toMatchObject({
    error: "拒绝访问",
    message: "",
    updated,
  });
  expect(await app.run("state")).toMatchObject({
    error: "",
    message: "",
    updated,
  });
  expect(await app.run("test", draft)).toMatchObject({
    error: "",
    message: success.message,
    updated,
  });
  expect((await app.run("state")).message).toBe("");
  expect((await app.run("save", { ...draft, auto: true })).updated).toBe(
    updated,
  );
  expect(
    (await app.run("save", { ...draft, directory: "Other" })).updated,
  ).toBe(0);
  app.stop();
});
