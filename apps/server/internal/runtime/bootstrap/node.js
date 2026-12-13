// Embedded in the fixed container command. Never executed on the host.
const fs = require("node:fs");
const path = require("node:path");
const { spawnSync } = require("node:child_process");
const version = fs.readFileSync("/proc/version", "utf8").trim();
const gvisor = require("node:os").release().endsWith("-gvisor") ||
  version.endsWith("#1 SMP Sun Jan 10 15:06:54 PST 2016");
if (process.getuid() !== 65532 || !gvisor) process.exit(78);

const root = "/tmp/project";
const lines = require("node:readline").createInterface({ input: process.stdin });
lines.once("line", (input) => {
  const job = JSON.parse(input);
  fs.mkdirSync(root, { mode: 0o700 });
  for (const [name, content] of Object.entries(job.files)) {
    const file = path.join(root, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, content, { flag: "wx" });
  }
  const file = "/tmp/.stdin";
  fs.writeFileSync(file, job.stdin, { flag: "wx", mode: 0o600 });
  const fd = fs.openSync(file, "r");
  fs.unlinkSync(file);
  fs.writeSync(1, job.marker + "\n");
  lines.once("line", (action) => {
    if (action !== "run") process.exit(78);
    const result = spawnSync("/usr/local/bin/node", ["--", path.join(root, job.entry)], {
      cwd: root,
      stdio: [fd, 1, 2],
      env: { HOME: "/tmp", PATH: "/usr/local/bin:/usr/bin:/bin", LANG: "C.UTF-8" },
    });
    if (result.signal) process.kill(process.pid, result.signal);
    process.exit(result.status ?? 1);
  });
});
lines.once("close", () => process.exit(78));
