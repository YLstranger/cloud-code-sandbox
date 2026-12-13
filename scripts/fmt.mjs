import { readdirSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
const root = "apps/server";
const sources = readdirSync(root, { recursive: true }).filter(
  (p) =>
    p.endsWith(".go") &&
    !p.endsWith(".gen.go") &&
    !p.replaceAll("\\", "/").startsWith("internal/platform/db/"),
);
execFileSync("gofmt", ["-w", ...sources.map((p) => join(root, p))], {
  stdio: "inherit",
});
