import { type Page, test, expect } from "@playwright/test";
import { write } from "./helpers";

// Browser-only fixtures test rendering and transport failures. No sandbox executes here.
async function fixtures(
  page: Page,
  { conflict = false, loggedIn = true } = {},
) {
  const now = new Date().toISOString();
  const workspace = {
    id: "one",
    name: "测试工作区",
    language: "python",
    revision: 1,
    files: { "main.py": 'print("hello")' },
    entry: "main.py",
    updatedAt: now,
  };
  let done = false;
  let submits = 0;
  const cursors: string[] = [];
  await page.route("**/api/**", async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const json = (body: unknown, status = 200) =>
      route.fulfill({ json: body, status });
    const run = {
      id: "test",
      workspaceId: workspace.id,
      status: done ? "succeeded" : "running",
      createdAt: now,
      cancelRequested: false,
      lastSeq: done ? 3 : 1,
      cleaned: done,
      truncated: false,
      outputIncomplete: false,
    };
    switch (url.pathname) {
      case "/api/me":
        return loggedIn
          ? json({ id: "1", username: "developer" })
          : json({ code: "unauthorized", message: "请先登录" }, 401);
      case "/api/workspaces":
        return json([workspace]);
      case "/api/workspaces/one":
        if (req.method() === "PUT" && conflict)
          return json({ code: "conflict", message: "工作区版本冲突" }, 409);
        return json(workspace);
      case "/api/workspaces/one/runs":
        if (req.method() === "POST") submits++;
        return json(conflict ? [] : [run]);
      case "/api/runs/test":
        return json(run);
      case "/api/runs/test/events": {
        const cursor = url.searchParams.get("after") || "0";
        cursors.push(cursor);
        const chunks = [
          { seq: 1, type: "stdout", data: "<img src=x onerror=alert(1)>" },
        ];
        if (cursor !== "0") {
          done = true;
          chunks.push(
            { seq: 2, type: "stdout", data: " resumed" },
            { seq: 3, type: "status", data: "succeeded" },
          );
        }
        return route.fulfill({
          contentType: "text/event-stream",
          body: chunks
            .map(
              (chunk) =>
                `id: ${chunk.seq}\ndata: ${JSON.stringify({ ...chunk, createdAt: now })}\n\n`,
            )
            .join(""),
        });
      }
      default:
        throw new Error("未声明测试路由 " + url.pathname);
    }
  });
  return { cursors, count: () => submits };
}

test("浏览器模拟 · 日志断开后按游标续传，纯文本展示并去重", async ({
  page,
}) => {
  const { cursors } = await fixtures(page);
  await page.goto("/workspaces/one");
  const output = page.getByTestId("stdout");
  await expect(output).toHaveText("<img src=x onerror=alert(1)> resumed");
  await expect(output.locator("img")).toHaveCount(0);
  expect(cursors).toContain("1");
  await expect(page.locator(".run-summary")).toContainText("成功");
});

test("浏览器模拟 · 保存冲突阻止运行并保留本地代码", async ({ page }) => {
  const fixture = await fixtures(page, { conflict: true });
  await page.goto("/workspaces/one");
  await write(page, 'print("local")');
  await page.getByRole("button", { name: "运行当前代码" }).click();
  await expect(page.getByText("工作区版本冲突")).toBeVisible();
  expect(fixture.count()).toBe(0);
  await expect(
    page.locator(".monaco-editor .view-lines").first(),
  ).toContainText("local");
});

test("浏览器模拟 · 窄屏登录和编辑面板", async ({ page }) => {
  await fixtures(page, { loggedIn: false });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/");
  await expect(page.getByLabel("用户名")).toBeVisible();
  await page.unrouteAll();
  await fixtures(page, { conflict: true });
  await page.goto("/workspaces/one");
  await page.getByRole("button", { name: "文件和历史" }).click();
  await expect(page.getByRole("button", { name: "新建文件" })).toBeVisible();
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(390);
});

test("浏览器模拟 · 提交断线不会自动重跑，手动重试复用幂等键并提示配额", async ({
  page,
}) => {
  await fixtures(page, { conflict: true });
  const keys: string[] = [];
  await page.route("**/api/workspaces/one/runs", (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    keys.push(route.request().headers()["idempotency-key"]);
    if (keys.length === 1) return route.abort();
    return route.fulfill({
      status: 429,
      json: { code: "quota_exceeded", message: "已达到运行配额，请稍后重试" },
    });
  });
  await page.goto("/workspaces/one");
  const submit = page.getByRole("button", { name: "运行当前代码" });
  await submit.click();
  await expect(
    page.getByText("无法连接服务，请检查网络后重试。"),
  ).toBeVisible();
  expect(keys).toHaveLength(1);
  await submit.click();
  await expect(page.getByText("已达到运行配额，请稍后重试")).toBeVisible();
  expect(keys[0]).toBeTruthy();
  expect(keys).toEqual([keys[0], keys[0]]);
});

test("浏览器模拟 · 非法路径、嵌套文件重命名和入口切换", async ({ page }) => {
  await fixtures(page, { conflict: true });
  await page.goto("/workspaces/one");
  await page.getByRole("button", { name: "新建文件" }).click();
  await page.getByLabel("文件路径").fill("../invalid.py");
  await page.getByRole("button", { name: "确定" }).click();
  await expect(page.getByText(/请使用 160 字节以内/)).toBeVisible();
  await page.getByLabel("文件路径").fill("lib/old.py");
  await page.getByRole("button", { name: "确定" }).click();
  await write(page, 'print("renamed")');
  await page.getByRole("button", { name: "重命名 lib/old.py" }).click();
  await page.getByLabel("文件路径").fill("lib/new.py");
  await page.getByRole("button", { name: "确定" }).click();
  await page.getByLabel("入口文件").selectOption("lib/new.py");
  await expect(
    page.locator(".monaco-editor .view-lines").first(),
  ).toContainText("renamed");
  await page.getByRole("button", { name: "删除 lib/new.py" }).click();
  await page.getByRole("button", { name: "确认删除" }).click();
  await expect(page.getByLabel("入口文件")).toHaveValue("main.py");
  await expect(
    page.locator(".monaco-editor .view-lines").first(),
  ).toContainText("hello");
});
