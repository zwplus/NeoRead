import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, test, vi } from "vitest";
import { stageSearchTools } from "./windows-search-tools.mjs";

test("explicit offline archives must exist and match the pinned digest without network fallback", async () => {
  const directory = await mkdtemp(join(tmpdir(), "NeoRead 工具 "));
  const fetch = vi.fn();
  try {
    vi.stubEnv("NEOREAD_BUILD_SEARCH_TOOLS", directory);
    vi.stubGlobal("fetch", fetch);
    await expect(stageSearchTools(directory)).rejects.toMatchObject({
      code: "ENOENT",
    });
    await writeFile(
      join(directory, "fd-v10.3.0-x86_64-pc-windows-msvc.zip"),
      "corrupt",
    );
    await expect(stageSearchTools(directory)).rejects.toThrow(
      /SHA-256.*fd-v10/,
    );
    expect(fetch).not.toHaveBeenCalled();
  } finally {
    vi.unstubAllGlobals();
    vi.unstubAllEnvs();
    await rm(directory, { recursive: true, force: true });
  }
});
