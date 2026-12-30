import { execFileSync } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { mkdir, readFile, rename, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const target = "x86_64-pc-windows-msvc";
const tools = [
  {
    mit: "7255d831d8873121ca5bcf278d8d5485d1221612b02742529703432e8134e87b",
    name: "fd",
    repo: "sharkdp/fd",
    tag: "v10.3.0",
    zip: "318aa2a6fa664325933e81fda60d523fff29444129e91ebf0726b5b3bcd8b059",
    exe: "fd3d4853da7a319a604e1cb03ede88cbf584edd12b89a0991871fb4d9cd3ba5b",
  },
  {
    mit: "970813655a1bf777d2ead189cef71ab73ab92ce04dc864027d61a45de03e6728",
    name: "rg",
    repo: "BurntSushi/ripgrep",
    tag: "15.1.0",
    zip: "124510b94b6baa3380d051fdf4650eaa80a302c876d611e9dba0b2e18d87493a",
    exe: "decdd4992f3f1b9a5ef9898f1b40ab16886d579d6516b4efd3d5eaa19364e408",
  },
];

function verify(bytes, hash, name) {
  if (createHash("sha256").update(bytes).digest("hex") !== hash)
    throw new Error(`SHA-256 校验失败：${name}`);
  return bytes;
}

async function archive(filename, url, hash) {
  const source = process.env.NEOREAD_BUILD_SEARCH_TOOLS;
  const cache =
    source ||
    fileURLToPath(
      new URL("../apps/desktop/bin/search-cache/", import.meta.url),
    );
  const path = join(cache, filename);
  try {
    verify(await readFile(path), hash, path);
    return path;
  } catch (error) {
    if (source || error.code !== "ENOENT") throw error;
  }
  const response = await fetch(url, { signal: AbortSignal.timeout(120_000) });
  if (!response.ok)
    throw new Error(`${filename} 下载失败：HTTP ${response.status}`);
  const bytes = verify(
    Buffer.from(await response.arrayBuffer()),
    hash,
    filename,
  );
  await mkdir(cache, { recursive: true });
  const part = `${path}.${randomUUID()}.part`;
  try {
    await writeFile(part, bytes, { flag: "wx" });
    await rename(part, path);
  } finally {
    await rm(part, { force: true });
  }
  return path;
}

export async function stageSearchTools(staging) {
  const bin = join(staging, "bin");
  await mkdir(bin, { recursive: true });
  const hashes = {};
  for (const { name, repo, tag, zip, exe, mit } of tools) {
    const base = `${repo.split("/")[1]}-${tag}-${target}`;
    const filename = base + ".zip";
    const url = `https://github.com/${repo}/releases/download/${tag}/${filename}`;
    const path = await archive(filename, url, zip);
    // Windows bsdtar needs a seekable ZIP. Verify each extracted member too.
    const extract = (member) =>
      execFileSync(
        join(process.env.SystemRoot, "System32", "tar.exe"),
        ["-xOf", path, `${base}/${member}`],
        { maxBuffer: 16 * 1024 * 1024, windowsHide: true },
      );
    const binary = name + ".exe";
    await writeFile(join(bin, binary), verify(extract(binary), exe, binary));
    hashes[name] = exe;
    const license = verify(
      extract("LICENSE-MIT"),
      mit,
      filename + " LICENSE-MIT",
    ).toString("utf8");
    await writeFile(
      join(bin, name + "-LICENSE.txt"),
      `${repo} ${tag} (${target})\n${url}\nSHA-256: ${zip}\n\n${license}`,
    );
    console.log(
      JSON.stringify({
        event: "package.search_tool",
        name,
        tag,
        target,
        sha256: exe,
      }),
    );
  }
  await writeFile(
    join(staging, "agent", "search-tools.json"),
    JSON.stringify(hashes),
  );
}
