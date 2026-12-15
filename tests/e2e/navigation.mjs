import { expect } from "@playwright/test";

export async function signedIn(page) {
  await expect(page.locator("header h1")).toHaveText(
    /^(全部项目|任务板|项目工具|收件箱|目标|知识库|执行记录|功能演化)$/,
  );
}

export async function navigate(page, name, role = "link") {
  await signedIn(page);
  const menu = page.getByRole("button", { name: "打开导航" });
  if (await menu.isVisible()) await menu.click();
  await page.getByRole(role, { name, exact: true }).click();
}

export async function openTool(page, name) {
  await expect(
    page.getByRole("heading", { name: "任务板", exact: true }),
  ).toBeVisible();
  await navigate(page, "项目工具");
  if (name) await page.getByRole("link", { name, exact: true }).click();
}

export async function login(page, config) {
  await page.goto("/");
  await page
    .getByRole("textbox", { name: "邮箱" })
    .fill(config.env.CLOUDLET_DEV_EMAIL);
  await page
    .getByLabel("密码", { exact: true })
    .fill(config.env.CLOUDLET_DEV_PASSWORD);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await signedIn(page);
}
