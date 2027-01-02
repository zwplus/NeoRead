import { execFileSync } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { beforeAll } from "vitest";

// Build the normal SDK entry in a private module-resolvable location.
// Neither concurrent test files nor a CLI invocation may replace it.
export let agentEntry: string;

beforeAll(async () => {
  const root = fileURLToPath(new URL("../", import.meta.url));
  const dir = await mkdtemp(join(root, "node_modules", ".vitest-agent-"));
  const cleanup = () => rm(dir, { recursive: true, force: true });
  try {
    agentEntry = join(dir, "main.mjs");
    execFileSync(process.execPath, ["build.mjs", agentEntry], { cwd: root });
    return cleanup;
  } catch (error) {
    await cleanup();
    throw error;
  }
});
