import { expect, it } from "vitest";
import { mkdtemp, writeFile, rm, symlink } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { startLibraryRecoveryServer } from "./library-recovery-server";
it("serves recovery assets without exposing APIs or files outside the asset directory", async () => {
  const root = await mkdtemp(join(tmpdir(), "reader-recovery-"));
  const outside = await mkdtemp(join(tmpdir(), "reader-outside-"));
  await writeFile(join(root, "index.html"), "recovery UI");
  await writeFile(join(outside, "secret.js"), "secret");
  let escape = "/escape.js";
  try {
    await symlink(join(outside, "secret.js"), join(root, "escape.js"));
  } catch (error) {
    if (process.platform !== "win32" || (error as NodeJS.ErrnoException).code !== "EPERM") throw error;
    await symlink(outside, join(root, "linked"), "junction");
    escape = "/linked/secret.js";
  }
  const server = await startLibraryRecoveryServer(root);
  try {
    expect(await (await fetch(server.url)).text()).toBe("recovery UI");
    expect((await fetch(server.url + "/api/settings")).status).toBe(404);
    expect((await fetch(server.url + escape)).status).toBe(404);
    expect((await fetch(server.url, { method: "POST" })).status).toBe(405);
  } finally {
    server.stop();
    await rm(root, { recursive: true, force: true });
    await rm(outside, { recursive: true, force: true });
  }
});
