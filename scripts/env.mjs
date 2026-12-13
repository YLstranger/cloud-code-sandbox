import { randomBytes } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
const secret = () => randomBytes(32).toString("hex");
const config = readFileSync(".env.example", "utf8")
  .replaceAll("GENERATE_DB_PASSWORD", secret())
  .replace("GENERATE_NODE_TOKEN", secret());
writeFileSync(".env", config, { flag: "wx", mode: 0o600 });
console.log("Created .env with fresh development credentials.");
