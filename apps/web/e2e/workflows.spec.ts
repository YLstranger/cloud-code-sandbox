import { test, expect } from "@playwright/test";
import { createWorkspace, login, write } from "./helpers";

const user = process.env.E2E_USER;
const password = process.env.E2E_PASSWORD;
const runsc = process.env.E2E_RUNSC === "1";
test.beforeEach(async ({ page }) => {
  if (!user || !password)
    throw new Error("需要设置测试账号 E2E_USER 和 E2E_PASSWORD。");
  await login(page, user, password);
});

for (const language of ["python", "node"]) {
  test(`真实 API · ${language} 工作区、运行、刷新、快照与重跑`, async ({
    page,
  }) => {
    const name = "e2e-" + language + "-" + Date.now();
    await createWorkspace(page, name, language);
    const python = language === "python";
    const entry = await page.getByLabel("入口文件").inputValue();
    const helper = python ? "helper.py" : "helper.js";
    await page.getByRole("button", { name: "新建文件" }).click();
    await page.getByLabel("文件路径").fill(helper);
    await page.getByRole("button", { name: "确定" }).click();
    await write(
      page,
      python ? 'message = "sandbox:"' : 'module.exports = "sandbox:"',
    );
    await page.locator(".file-tabs").getByTitle(entry).click();
    const program = python
      ? "from helper import message\nprint(message + input())"
      : 'console.log(require("./helper") + require("fs").readFileSync(0,"utf8").trim())';
    await write(page, program);
    await page.getByRole("button", { name: "标准输入" }).click();
    await page.locator("#stdin").fill("verified\n");
    await page.getByRole("button", { name: "运行当前代码" }).click();
    await expect(page).toHaveURL(/run=/);
    const firstURL = page.url();
    await page.reload();
    await expect(
      page.locator(".monaco-editor .view-lines").first(),
    ).toContainText(python ? "from" : "console.log");
    async function checkResult() {
      if (runsc) {
        await expect(page.getByTestId("stdout")).toContainText(
          "sandbox:verified",
          { timeout: 25000 },
        );
        await expect(page.locator(".run-summary")).toContainText("退出码 0");
      } else {
        await expect(page.locator(".run-summary")).toContainText("排队中");
        await page.getByRole("button", { name: "取消运行" }).click();
        await expect(page.locator(".run-summary")).toContainText("已取消");
        await expect(page.getByTestId("stdout")).toHaveText("没有可显示的内容");
      }
    }
    await checkResult();
    if (process.env.E2E_CAPTURE)
      await page.screenshot({ path: "../../.local/editor.png" });
    await write(page, python ? 'print("changed")' : 'console.log("changed")');
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await expect(page.getByRole("status")).toContainText("已保存");
    await page.getByRole("button", { name: "代码快照" }).click();
    await expect(page.getByTestId("snapshot")).toHaveText(program);
    await expect(page.locator(".snapshot pre").last()).toHaveText("verified");
    await page.getByLabel("查看快照文件").selectOption(helper);
    await expect(page.getByTestId("snapshot")).toContainText("sandbox:");
    await page.getByRole("button", { name: "按旧快照重跑" }).click();
    await page.getByRole("button", { name: "确认重跑" }).click();
    await expect(page).not.toHaveURL(firstURL);
    await checkResult();
    await page.getByRole("button", { name: "运行历史" }).click();
    await expect(page.locator(".history-list button")).toHaveCount(2);
    await page.getByRole("link", { name: "返回工作区" }).click();
    if (process.env.E2E_CAPTURE) {
      await expect(
        page.getByRole("button", { name: "重命名 " + name }),
      ).toBeVisible();
      await page.screenshot({ path: "../../.local/list-filled.png" });
    }
    await page.getByRole("button", { name: "重命名 " + name }).click();
    await page.getByLabel("工作区名称").fill(name + "-done");
    await page.getByRole("button", { name: "保存", exact: true }).click();
    await page.getByRole("button", { name: "删除 " + name + "-done" }).click();
    await page.getByRole("button", { name: "确认删除" }).click();
    await expect(page.getByRole("link", { name: name + "-done" })).toHaveCount(
      0,
    );
    await page.getByRole("button", { name: "退出登录" }).click();
    await expect(page.getByLabel("用户名")).toBeVisible();
    await page.reload();
    await expect(page.getByLabel("用户名")).toBeVisible();
  });
}
