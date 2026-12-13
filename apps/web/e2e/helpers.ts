import { expect, type Page } from "@playwright/test";

export async function login(page: Page, username: string, password: string) {
  await page.goto("/");
  await expect(page.getByLabel("用户名")).toBeVisible();
  if (process.env.E2E_CAPTURE)
    await page.screenshot({ path: "../../.local/login.png" });
  await page.getByLabel("用户名").fill(username);
  await page.getByLabel("密码", { exact: true }).fill(password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await expect(page.getByRole("heading", { name: "我的工作区" })).toBeVisible();
  if (process.env.E2E_CAPTURE)
    await page.screenshot({ path: "../../.local/list.png" });
}
export async function createWorkspace(
  page: Page,
  name: string,
  language = "python",
) {
  await page.getByRole("button", { name: "新建工作区" }).click();
  await page.getByLabel("工作区名称").fill(name);
  await page.locator(`input[value="${language}"]`).check();
  await page.getByRole("button", { name: "创建并打开" }).click();
  await expect(page.getByRole("heading", { name })).toBeVisible();
  await expect(page.locator(".monaco-editor").first()).toBeVisible();
}
export async function write(page: Page, code: string) {
  await page
    .locator(".monaco-editor .view-lines")
    .first()
    .click({ position: { x: 10, y: 10 } });
  await page.keyboard.press("ControlOrMeta+a");
  await page.keyboard.insertText(code);
  await expect(page.getByText("未保存", { exact: true })).toBeVisible();
}
