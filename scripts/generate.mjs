import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, resolve } from "node:path";

const check = process.argv.includes("--check");
const server = resolve("apps/server");
const spec = resolve("contracts/openapi.yaml");
const bin = (name) =>
  resolve("bin", name + (process.platform === "win32" ? ".exe" : ""));
const invoke = (file, args) =>
  execFileSync(file, args, {
    cwd: server,
    encoding: "utf8",
    stdio: ["ignore", "pipe", "inherit"],
  });
function generate(path, content) {
  if (check) {
    if (
      readFileSync(path, "utf8").replaceAll("\r\n", "\n") !==
      content.replaceAll("\r\n", "\n")
    ) {
      throw Error(path + " is stale. Run task generate.");
    }
  } else {
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, content);
  }
}
generate(
  "apps/server/internal/model/types.gen.go",
  invoke(bin("oapi-codegen"), ["-config", "oapi.yaml", spec]),
);
generate(
  "packages/api-client/src/generated.ts",
  invoke(process.execPath, [
    resolve("node_modules/openapi-typescript/bin/cli.js"),
    spec,
  ]),
);
invoke(bin("sqlc"), [check ? "diff" : "generate"]);
