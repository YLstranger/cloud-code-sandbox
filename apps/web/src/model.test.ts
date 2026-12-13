import { describe, it, expect } from "vitest";
import { advance, emptyLog } from "./events";
import {
  active,
  byteLength,
  duration,
  statusLabel,
  validateCode,
  validatePath,
} from "./model";

describe("workspace validation", () => {
  it.each([
    "",
    "/etc/name",
    "../lib",
    "./entry",
    "C:/sample",
    "a\\b",
    "x//y",
    "a/../b",
    "a b",
    "文".repeat(54),
  ])("rejects %s", (path) => {
    expect(validatePath(path, [])).toBeTruthy();
  });
  it("handles a file where a directory would be required", () => {
    expect(validatePath("lib/example.py", ["lib"])).toBeTruthy();
    expect(validatePath("lib", ["lib/child"])).toBeTruthy();
    expect(validatePath("lib/入口.py", ["lib/example.py"])).toBeUndefined();
  });
  it("requires the correct entry and counts UTF-8 bytes, including stdin", () => {
    const files = { "main.js": 'console.log("你好")' };
    expect(validateCode(files, "main.js", "node")).toBeUndefined();
    expect(validateCode(files, "main.js", "python")).toBeTruthy();
    expect(validateCode(files, "other.js", "node")).toBeTruthy();
    expect(byteLength("中")).toBe(3);
    expect(
      validateCode(files, "main.js", "node", "中".repeat(21846)),
    ).toBeTruthy();
    expect(
      validateCode({ "main.py": "a".repeat(65537) }, "main.py", "python"),
    ).toBeTruthy();
    const manyFiles = Object.fromEntries(
      Array.from({ length: 5 }, (_, i) => [i + ".py", "a".repeat(65536)]),
    );
    expect(validateCode(manyFiles, "0.py", "python")).toBeTruthy();
  });
});
describe("execution events", () => {
  it("does not duplicate resumed chunks, accepts status sequence numbers and rejects gaps", () => {
    const event = { seq: 1, type: "stdout", data: "<div/>", createdAt: "" };
    const one = advance(emptyLog, event);
    expect(advance(one, event)).toBe(one);
    expect(() => advance(one, { ...event, seq: 3 })).toThrow();
    const two = advance(one, { ...event, type: "status", seq: 2 });
    expect(
      advance(two, { ...event, type: "stderr", seq: 3, data: "error" }),
    ).toEqual({ seq: 3, stdout: "<div/>", stderr: "error" });
  });
  it("uses real terminal status in a cancellation race and never invents duration", () => {
    expect(active("starting")).toBe(true);
    expect(active("lost")).toBe(false);
    expect(statusLabel("running", true)).toBe("取消中");
    expect(statusLabel("succeeded", true)).toBe("成功");
    expect(duration({})).toBe("—");
    expect(
      duration({
        startedAt: "2026-01-01T00:00:00.000Z",
        finishedAt: "2026-01-01T00:00:00.250Z",
      }),
    ).toBe("250 ms");
  });
});
