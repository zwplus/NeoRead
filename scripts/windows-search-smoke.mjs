// Run against the relocated Windows package. The provider is in memory and
// the actual Pi worker, tool implementations and child processes are unchanged.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { subscribe } from "node:diagnostics_channel";
import { once } from "node:events";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { Socket } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { fileURLToPath, pathToFileURL } from "node:url";

const file = "合成 文档.txt";
const needle = "离线检索";
const fixture = "仅宿主 可见.txt";
const restricted = (permission) =>
  ["read-only", "workspace-write"].includes(permission);

async function runWorker(resources, permission) {
  const scoped = restricted(permission);
  const spawned = [];
  subscribe("child_process", ({ process: child }) => {
    child.once("spawn", () => spawned.push(child.spawnfile));
  });
  Socket.prototype.connect = () => {
    throw new Error("Network disabled");
  };
  globalThis.fetch = async (url, init) => {
    const request = new Request(url, init);
    assert.equal(request.url, "http://127.0.0.1:1/v1/chat/completions");
    const { messages, tools } = await request.json();
    const names = tools.map((tool) => tool.function.name);
    assert.ok(names.includes("find"));
    assert.equal(names.includes("grep"), !scoped);
    const results = messages
      .filter((m) => m.role === "tool")
      .map((m) => m.content);
    const calls = [["find", "*.txt"]];
    if (!scoped) calls.push(["grep", needle]);
    const next = calls[results.length];
    let delta;
    if (next) {
      const [name, pattern] = next;
      delta = {
        tool_calls: [
          {
            index: 0,
            id: "call-" + name,
            type: "function",
            function: { name, arguments: JSON.stringify({ pattern }) },
          },
        ],
      };
    } else {
      assert.equal(results.length, calls.length);
      assert.ok(
        results[0].includes(scoped ? fixture : file),
        JSON.stringify(results),
      );
      if (!scoped) {
        assert.ok(
          results[1].includes(file) && results[1].includes(needle),
          JSON.stringify(results),
        );
      }
      const paths = spawned.filter((path) =>
        /(?:^|[\\/])(?:fd|rg|fdfind)(?:\.exe)?$/i.test(path),
      );
      assert.deepEqual(
        paths,
        scoped
          ? []
          : ["fd.exe", "rg.exe"].map((name) => join(resources, "bin", name)),
      );
      console.error(JSON.stringify({ permission, paths, results }));
      delta = { content: "search smoke passed" };
    }
    const event = {
      choices: [
        { index: 0, delta, finish_reason: next ? "tool_calls" : "stop" },
      ],
    };
    return new Response(
      "data: " + JSON.stringify(event) + "\n\ndata: [DONE]\n\n",
      { headers: { "content-type": "text/event-stream" } },
    );
  };
  await import(pathToFileURL(join(resources, "agent.asar/dist/main.mjs")).href);
}

async function exercise(app, home, permission) {
  const agentDir = join(home, permission);
  const directory = join(home, "中文 工作区");
  await mkdir(agentDir);
  // Default starts cold. Full access also has invalid alternatives on both
  // Pi's cache path and PATH; using either must fail this test.
  const stale = permission === "full-access";
  if (stale) {
    await mkdir(join(agentDir, "bin"));
    for (const name of ["fd.exe", "rg.exe"])
      await writeFile(join(agentDir, "bin", name), "invalid");
  }
  const child = spawn(
    join(app, "NeoRead Plus.exe"),
    [fileURLToPath(import.meta.url), join(app, "resources"), permission],
    {
      cwd: home,
      env: {
        SystemRoot: process.env.SystemRoot,
        PATH: stale ? join(agentDir, "bin") : "",
        USERPROFILE: home,
        HOME: home,
        APPDATA: home,
        LOCALAPPDATA: home,
        TEMP: home,
        TMP: home,
        ELECTRON_RUN_AS_NODE: "1",
        PI_OFFLINE: "1",
        PI_CODING_AGENT_DIR: agentDir,
      },
      stdio: ["pipe", "pipe", "inherit"],
      timeout: 30000,
      windowsHide: true,
    },
  );
  const route = { threadId: "test", turnId: "test", attemptId: "test" };
  const send = (frame) => child.stdin.write(JSON.stringify(frame) + "\n");
  const approvals = [];
  let final;
  createInterface({ input: child.stdout }).on("line", (line) => {
    const { id, method, params, result, error } = JSON.parse(line);
    if (method === "item/approval") {
      approvals.push(params.name);
      send({ id, result: { ...route, decision: "approve" } });
    } else if (method === "workspace/operation") {
      const { op, path } = params.args;
      assert.equal(path, ".");
      assert.ok(["stat", "list"].includes(op));
      const value = op === "stat" ? true : [{ name: fixture }];
      send({
        id,
        result: {
          ...route,
          content: [{ type: "text", text: JSON.stringify({ value }) }],
        },
      });
    } else if (id === "test") final = result ?? error;
  });
  const done = once(child, "close");
  send({
    id: "init",
    method: "initialize",
    params: {
      versions: [2],
      capabilities: [
        "multiplex",
        "history",
        "checkpoints",
        "items",
        "approval",
      ],
    },
  });
  send({
    id: "test",
    method: "turn/start",
    params: {
      threadId: "test",
      turnId: "test",
      input: {
        runId: "test",
        prompt: "Search",
        system: "Search",
        key: "synthetic",
        effort: "off",
        disableRetry: true,
        tools: [],
        workspace: { directory, agentDir, permission },
        model: {
          id: "test",
          name: "test",
          provider: "neoread",
          api: "openai-completions",
          baseUrl: "http://127.0.0.1:1/v1",
          input: ["text"],
          reasoning: false,
          contextWindow: 32000,
          maxTokens: 2048,
          cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
        },
      },
    },
  });
  const [code] = await done;
  assert.equal(code, 0, JSON.stringify(final));
  assert.equal(final?.text, "search smoke passed");
  assert.deepEqual(approvals, permission === "default" ? ["find", "grep"] : []);
}

export async function searchSmoke(app) {
  const home = await mkdtemp(join(tmpdir(), "NeoRead 搜索 "));
  try {
    await mkdir(join(home, "中文 工作区"));
    await writeFile(
      join(home, "中文 工作区", file),
      "首行\n" + needle + " 成功\n",
    );
    for (const name of ["fd", "rg"]) {
      const license = await readFile(
        join(app, "resources/bin", name + "-LICENSE.txt"),
        "utf8",
      );
      assert.match(license, /Permission is hereby granted/);
    }
    for (const permission of [
      "default",
      "full-access",
      "read-only",
      "workspace-write",
    ])
      await exercise(app, home, permission);
  } finally {
    await rm(home, { recursive: true, force: true, maxRetries: 4 });
  }
}

if (process.versions.electron)
  await runWorker(process.argv[2], process.argv[3]);
