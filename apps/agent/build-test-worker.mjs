// Go integration tests start hundreds of independent Node processes.
// Inline the locked JS dependencies once per test binary so that each worker
// does not resolve thousands of files. Do not reuse processes or test data.
import "./build.mjs";
import { build, transform } from "esbuild";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";

if (!process.argv[2]) throw new Error("Missing temporary test worker path");

await build({
  entryPoints: ["dist/main.mjs"],
  bundle: true,
  platform: "node",
  format: "esm",
  target: "node22",
  outfile: process.argv[2],
  banner: {
    js: 'import { createRequire as nodeRequire } from "node:module"; const require = nodeRequire(import.meta.url);',
  },
  plugins: [
    {
      name: "preserve-sdk-module-urls",
      setup(builder) {
        // The extension loader resolves arbitrary package names with import.meta.resolve.
        // Let Node load it from its real package directory and preserve ESM conditions.
        builder.onResolve({ filter: /loader\.js$/ }, ({ path, resolveDir }) => {
          const file = resolve(resolveDir, path);
          if (
            /[\\/]pi-coding-agent[\\/]dist[\\/]core[\\/]extensions[\\/]loader\.js$/.test(
              file,
            )
          )
            return { path: pathToFileURL(file).href, external: true };
        });
        // OAuth, native helpers and worker threads locate
        // their resources relative to the original module, not the test bundle.
        builder.onLoad(
          {
            filter:
              /[\\/]node_modules[\\/](@earendil-works|jiti)[\\/].*\.m?js$/,
          },
          async ({ path }) => {
            const contents = await readFile(path, "utf8");
            if (!contents.includes("import.meta.url")) return { contents };
            const { code } = await transform(contents, {
              define: {
                "import.meta.url": JSON.stringify(pathToFileURL(path).href),
              },
            });
            return { contents: code };
          },
        );
      },
    },
  ],
});
