import { execFileSync } from "node:child_process";
import { resolve } from "node:path";
const run = (cmd, ...args) =>
  execFileSync(cmd, args, { cwd: resolve("apps/server"), encoding: "utf8" });
const unformatted = run("gofmt", "-l", "cmd", "internal", "migrations").trim();
if (unformatted) throw Error("Run task fmt for " + unformatted);
const dependencies = (cmd) =>
  run("go", "list", "-deps", "./cmd/" + cmd).split(/\r?\n/);
for (const dep of dependencies("api")) {
  if (
    /\/internal\/(runtime|runner)(\/|$)/.test(dep) &&
    dep.startsWith("example.com/cloud-code-sandbox/server/")
  )
    throw Error("API imports Runner: " + dep);
}
for (const dep of dependencies("runner")) {
  if (
    /github.com\/(jackc|pressly|gin-gonic|alexedwards)\/|^example.com\/cloud-code-sandbox\/server\/internal\/(identity|workspace|execution|platform)(\/|$)/.test(
      dep,
    )
  )
    throw Error("Runner imports control plane: " + dep);
}
const source = run(
  "go",
  "list",
  "-f",
  '{{join .Imports " "}}',
  "./internal/runtime",
  "./internal/runner",
  "./internal/execution",
  "./internal/workspace",
  "./internal/platform/httpapi",
);
if (source.split(/\s/).includes("os/exec"))
  throw Error("Do not spawn host programs in runtime or business packages");
