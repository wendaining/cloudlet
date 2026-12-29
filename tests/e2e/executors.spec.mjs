import { test, expect } from "@playwright/test";
import { randomUUID } from "node:crypto";
import { loadConfig } from "../../scripts/development/config.mjs";
import { login, navigate } from "./navigation.mjs";

test("分派时核对执行端，未联系时仍可排队并取得同名启动命令", async ({
  page,
}, info) => {
  test.setTimeout(90000);
  await login(page, await loadConfig());
  await navigate(page, "全部项目");
  await page
    .getByRole("textbox", { name: "项目名称" })
    .fill("执行端检查 " + randomUUID().slice(0, 8));
  await page.getByRole("button", { name: "创建项目", exact: true }).click();
  await expect(page.locator("header h1")).toHaveText("任务板");
  const id = new URL(page.url()).pathname.split("/")[2];
  const path = `/api/v1/projects/${id}`;
  const create = await page.request.post(path + "/tasks", {
    data: { title: "按项目核对执行端名称" },
  });
  expect(create.status()).toBe(201);
  const task = await create.json();
  await page.goto(`/projects/${id}/tasks/${task.id}`);
  await page.getByRole("button", { name: "交给 Agent" }).click();
  const dialog = page.getByRole("dialog", { name: "交给 Agent" });
  await expect(dialog).toContainText("可以先分派");
  const name = dialog.getByLabel("执行端名称");
  await name.fill("evaluation-private");
  await dialog.getByRole("button", { name: "确认分派" }).click();
  await expect(dialog).toContainText("请避开 evaluation- 前缀");
  await name.fill("release-local");
  await dialog.getByRole("button", { name: "确认分派" }).click();
  await page.getByRole("button", { name: "查看连接说明" }).click();
  const connect = page.getByRole("dialog", { name: "连接本地 Codex" });
  const list = connect.getByRole("region", { name: "我的执行端" });
  await expect(list).toContainText("尚未联系");
  await expect(list).toContainText("排队 1");
  await expect(connect).toContainText("--name 'release-local'");
  await expect(connect).toContainText("--project " + id);
  await expect(connect).not.toContainText("--sandbox workspace-write");
  const write = connect.getByRole("checkbox", {
    name: "允许 Codex 修改工作目录",
  });
  await write.check();
  await expect(connect).toContainText("--sandbox workspace-write");
  await write.uncheck();
  await expect(connect).not.toContainText("--sandbox workspace-write");
  const groups = connect.getByRole("checkbox", { name: /只领取项目中/ });
  await groups.check();
  await expect(connect).toContainText("--all-plans --parallel 2");
  await expect(connect).toContainText("--worktrees");
  await connect.getByRole("combobox", { name: "本机并发上限" }).click();
  await page
    .locator(".ant-select-item-option-content")
    .filter({ hasText: /^3$/u })
    .click();
  await expect(connect).toContainText("--all-plans --parallel 3");
  await groups.uncheck();
  await expect(connect).not.toContainText("--worktrees");
  const claim = await page.request.post(path + "/runs/claim", {
    data: { agent: "release-local" },
  });
  expect(claim.ok()).toBeTruthy();
  const { run } = await claim.json();
  expect(run.task_id).toBe(task.id);
  await expect(list).toContainText("最近联系", { timeout: 12000 });
  await expect(list).toContainText("执行中 1");
  await expect(list).toContainText("排队 0");
  await expect(list.locator("time")).toHaveAttribute("datetime", /^\d{4}-/);
  await page.screenshot({
    path: info.outputPath("personal-executor.png"),
    fullPage: true,
  });
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
  await page.keyboard.press("Escape");
  const cancelled = await page.request.post(
    path + "/runs/" + run.id + "/cancel",
    { data: { reason: "已核对执行端联系和执行数量" } },
  );
  expect(cancelled.ok()).toBeTruthy();
  await page.reload();
  await page.getByRole("button", { name: "交给 Agent" }).click();
  await name.click();
  await page
    .locator(".ant-select-item-option")
    .filter({ hasText: "release-local" })
    .click();
  await expect(name).toHaveValue("release-local");
  await expect(dialog).toContainText("最近联系");
  await expect(dialog).toContainText("执行中 0");
  await expect(dialog).not.toContainText("可以先分派");
});
